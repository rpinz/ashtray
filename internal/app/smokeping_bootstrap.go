package app

import (
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/rpinz/ashtray/internal/smokeping"
	"golang.org/x/net/dns/dnsmessage"
)

var bootstrapTargetPath = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*$`)

func supportsAutomaticEchoPing(name string) bool {
	switch name {
	case "EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingSmtp":
		return true
	default:
		return false
	}
}

func supportsAutomaticSenderProbe(name string) bool {
	switch name {
	case "FPing", "FPing6", "RemoteFPing", "NFSping", "DNS", "AnotherDNS", "AnotherSSH", "SSH", "TCPPing", "TraceroutePing", "IRTT", "Qstat", "SipSak", "WebProxyFilter", "SendEmail", "Curl", "AnotherCurl":
		return true
	default:
		return smokeping.IsEchoPing(name)
	}
}

// LoadSmokePingPerlSenderConfiguration applies already authenticated, typed
// Perl assignments while keeping sender-local probe controls.
func LoadSmokePingPerlSenderConfiguration(home, path, sender string, remote smokeping.PerlSenderConfiguration) (Config, error) {
	if remote.Generation <= 0 {
		return Config{}, fmt.Errorf("invalid Perl sender configuration generation")
	}
	local, err := smokeping.ParseFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("parse local SmokePing config: %w", err)
	}
	if local.SerialProbes != remote.Serial {
		return Config{}, fmt.Errorf("Perl sender scheduling mode differs from local configuration")
	}
	assignments := make([]smokeping.SenderAssignment, len(remote.Assignments))
	for i, assignment := range remote.Assignments {
		if assignment.Config != nil && assignment.Config.Probe == "DNS" {
			for _, target := range local.Targets {
				if target.Path == assignment.Path && target.Probe == "DNS" && target.DNSTransport != "" {
					return Config{}, fmt.Errorf("encrypted DNS targets cannot be assigned by Perl")
				}
			}
		}
		assignments[i] = assignment
		if assignment.Config != nil {
			settings := *assignment.Config
			if probe := local.Probes[settings.Probe]; probe != nil {
				settings.ProcessTimeout = probe.ProcessTimeout
			}
			assignments[i].Config = &settings
		}
	}
	cfg, err := LoadSmokePingSenderBootstrap(home, path, sender, assignments)
	if err != nil {
		return Config{}, err
	}
	if remote.SSHInitHost != "" {
		localProbe := local.Probes["SSH"]
		if localProbe == nil || len(cfg.SmokeSSHProbes) == 0 {
			return Config{}, fmt.Errorf("unexpected Perl SSH initialization host")
		}
		allowed := localProbe.SSHInitHost
		if allowed == "" {
			allowed = "127.0.0.1"
		}
		if remote.SSHInitHost != allowed {
			return Config{}, fmt.Errorf("Perl SSH initialization host differs from sender-local configuration")
		}
		for i := range cfg.SmokeSSHProbes {
			cfg.SmokeSSHProbes[i].InitHost = allowed
		}
	}
	if len(remote.ForkControls) > 0 && runtime.GOOS != "linux" {
		return Config{}, fmt.Errorf("Perl fork scheduling requires Linux process-group cancellation")
	}
	usedTimeouts := make(map[string]bool)
	for family, control := range remote.ForkControls {
		curlFamily := family == "Curl" || family == "AnotherCurl"
		echoFamily := supportsAutomaticEchoPing(family)
		localEchoFamily := smokeping.IsEchoPing(family) && !echoFamily
		if (family != "DNS" && family != "AnotherDNS" && family != "AnotherSSH" && family != "SSH" && family != "TCPPing" && family != "TraceroutePing" && family != "Qstat" && family != "SipSak" && family != "IRTT" && family != "WebProxyFilter" && family != "SendEmail" && !curlFamily && !echoFamily && !localEchoFamily) ||
			control.Forks < 1 || control.Forks > 64 || control.TimeoutSeconds < 0 || control.TimeoutSeconds > 86400 {
			return Config{}, fmt.Errorf("unsupported or invalid Perl fork family %q", family)
		}
		if control.Timeout < 0 || control.Timeout > 300*time.Second ||
			(control.Timeout != 0 && (!echoFamily || control.TimeoutSeconds != 0)) ||
			(echoFamily && control.TimeoutSeconds > 300) {
			return Config{}, fmt.Errorf("invalid Perl fractional fork timeout")
		}
		if (curlFamily || localEchoFamily) && control.TimeoutSeconds != 0 {
			return Config{}, fmt.Errorf("Perl %s fork timeout must be sender-local", family)
		}
		batch := perlForkBatchConfig{
			family: family, forks: control.Forks,
			probeTimeout: time.Duration(control.TimeoutSeconds) * time.Second,
		}
		if control.Timeout != 0 {
			batch.probeTimeout = control.Timeout
		}
		for _, assignment := range assignments {
			if assignment.Config.Probe != family {
				continue
			}
			step := time.Duration(assignment.Config.Step) * time.Second
			if batch.step != 0 && batch.step != step {
				return Config{}, fmt.Errorf("inconsistent Perl fork family step")
			}
			batch.step = step
			timeout := remote.ForkTargetTimeouts[assignment.Path]
			expectedTimeout := assignment.Config.DNSTimeout
			if family == "AnotherDNS" && assignment.Config.AnotherDNS != nil {
				expectedTimeout = assignment.Config.AnotherDNS.Timeout
			} else if family == "AnotherSSH" && assignment.Config.AnotherSSH != nil {
				expectedTimeout = assignment.Config.AnotherSSH.Timeout
			} else if family == "WebProxyFilter" && assignment.Config.WebProxyFilter != nil {
				expectedTimeout = assignment.Config.WebProxyFilter.Timeout
			} else if echoFamily && assignment.Config.EchoPing != nil {
				expectedTimeout, err = time.ParseDuration(assignment.Config.EchoPing.Timeout + "s")
				if err != nil {
					return Config{}, fmt.Errorf("invalid Perl EchoPing target timeout for %q", assignment.Path)
				}
			}
			if timeout < 0 || (timeout != 0 && timeout != expectedTimeout) {
				return Config{}, fmt.Errorf("invalid Perl fork target timeout for %q", assignment.Path)
			}
			usedTimeouts[assignment.Path] = true
			if curlFamily {
				if timeout != 0 {
					return Config{}, fmt.Errorf("Perl Curl target timeout must be sender-local")
				}
				found := false
				for _, probe := range cfg.SmokeCurlProbes {
					if probe.Name == smokeSourceID(assignment.Path) {
						if probe.Options.Timeout <= 0 {
							return Config{}, fmt.Errorf("Perl Curl fork scheduling requires a positive sender-local timeout for %q", assignment.Path)
						}
						timeout = time.Duration(probe.Options.Timeout) * time.Second
						found = true
						break
					}
				}
				if !found {
					return Config{}, fmt.Errorf("missing sender-local Perl Curl target %q", assignment.Path)
				}
			}
			if localEchoFamily {
				if timeout != 0 {
					return Config{}, fmt.Errorf("Perl EchoPing target timeout must be sender-local")
				}
				found := false
				for _, probe := range cfg.SmokeEchoPingProbes {
					if probe.Name == smokeSourceID(assignment.Path) {
						timeout, err = time.ParseDuration(probe.Options.Timeout + "s")
						if err != nil || timeout <= 0 {
							return Config{}, fmt.Errorf("Perl EchoPing fork scheduling requires a positive sender-local timeout for %q", assignment.Path)
						}
						found = true
						break
					}
				}
				if !found {
					return Config{}, fmt.Errorf("missing sender-local Perl EchoPing target %q", assignment.Path)
				}
			}
			batch.targets = append(batch.targets, perlForkTargetConfig{
				name: smokeSourceID(assignment.Path), pings: assignment.Pings, timeout: timeout,
			})
		}
		if batch.step <= 0 || len(batch.targets) == 0 {
			return Config{}, fmt.Errorf("Perl fork family %q has no assigned targets", family)
		}
		cfg.perlForkBatches = append(cfg.perlForkBatches, batch)
	}
	for path := range remote.ForkTargetTimeouts {
		if !usedTimeouts[path] {
			return Config{}, fmt.Errorf("unexpected Perl fork target timeout for %q", path)
		}
	}
	return cfg, nil
}

// LoadSmokePingSenderBootstrap combines authenticated target settings with local executables.
func LoadSmokePingSenderBootstrap(home, path, sender string, assignments []smokeping.SenderAssignment) (Config, error) {
	local, err := smokeping.ParseFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("parse local SmokePing config: %w", err)
	}
	if sender == "" || len(assignments) == 0 || len(assignments) > 1000 {
		return Config{}, fmt.Errorf("invalid sender bootstrap assignments")
	}
	var combined smokeping.Config
	combined.Probes = make(map[string]*smokeping.ProbeConfig)
	combined.SerialProbes, combined.Offset = local.SerialProbes, local.Offset
	seen := make(map[string]bool, len(assignments))
	for _, assignment := range assignments {
		settings := assignment.Config
		if len(assignment.Path) > 4096 || !bootstrapTargetPath.MatchString(assignment.Path) || seen[assignment.Path] || settings == nil ||
			!supportsAutomaticSenderProbe(settings.Probe) {
			return Config{}, fmt.Errorf("unsupported or invalid sender bootstrap target %q", assignment.Path)
		}
		seen[assignment.Path] = true
		localProbe := local.Probes[settings.Probe]
		if localProbe == nil {
			return Config{}, fmt.Errorf("sender bootstrap target %q needs a local %s probe declaration", assignment.Path, settings.Probe)
		}
		binary := localProbe.Binary
		if override := local.Slaves[sender].BinaryOverrides[settings.Probe]; override != "" {
			binary = override
		}
		var localTarget *smokeping.Target
		if settings.Probe == "DNS" {
			for _, target := range local.Targets {
				if target.Path == assignment.Path && target.Probe == settings.Probe {
					localTarget = &target
					break
				}
			}
			if settings.DNSTransport != "" && localTarget == nil {
				return Config{}, fmt.Errorf("encrypted DNS target %q needs a matching sender-local target", assignment.Path)
			}
		}
		if settings.Probe == "Curl" || settings.Probe == "AnotherCurl" ||
			(smokeping.IsEchoPing(settings.Probe) && !supportsAutomaticEchoPing(settings.Probe)) {
			for _, target := range local.Targets {
				if target.Path == assignment.Path && target.Probe == settings.Probe {
					localTarget = &target
					break
				}
			}
			if localTarget == nil {
				return Config{}, fmt.Errorf("sender bootstrap target %q needs a matching local %s target for URL or plugin settings", assignment.Path, settings.Probe)
			}
		}
		parsed, err := parseBootstrapTarget(assignment, localProbe, localTarget)
		if err != nil {
			return Config{}, fmt.Errorf("sender bootstrap target %q: %w", assignment.Path, err)
		}
		if local.SerialProbes {
			offset := local.Offset
			if offset == "" {
				offset = "random"
			}
			if parsed.Step != local.Step || settings.Offset != offset {
				return Config{}, fmt.Errorf("sender bootstrap target %q schedule differs from local concurrentprobes = no settings", assignment.Path)
			}
		}
		probe := parsed.Probes[settings.Probe]
		probe.Binary = binary
		probe.SSHInitHost = localProbe.SSHInitHost
		probe.Step, probe.Pings = parsed.Step, parsed.Pings
		if settings.Probe != "FPing" && settings.Probe != "FPing6" && settings.Probe != "RemoteFPing" && settings.Probe != "NFSping" {
			probe.Pings = 0
		}
		if previous := combined.Probes[settings.Probe]; previous != nil && !reflect.DeepEqual(previous, probe) {
			return Config{}, fmt.Errorf("inconsistent %s settings in sender bootstrap", settings.Probe)
		}
		combined.Probes[settings.Probe] = probe
		if len(combined.Targets) == 0 {
			combined.DataDir, combined.Step, combined.Pings, combined.Archives = parsed.DataDir, parsed.Step, parsed.Pings, parsed.Archives
		}
		target := parsed.Targets[0]
		target.Path = assignment.Path
		if settings.Probe != "FPing" && settings.Probe != "FPing6" && settings.Probe != "RemoteFPing" && settings.Probe != "NFSping" {
			target.Pings = parsed.Pings
		}
		combined.Targets = append(combined.Targets, target)
		combined.TargetNodes = append(combined.TargetNodes, smokeping.TargetNode{Path: assignment.Path, Label: target.Label, Measured: true})
	}
	return translateSmokePingConfig(home, filepath.Clean(path), combined, sender)
}

// parseBootstrapTarget uses the native parser to validate every wire setting.
func parseBootstrapTarget(assignment smokeping.SenderAssignment, localProbe *smokeping.ProbeConfig, localTarget *smokeping.Target) (smokeping.Config, error) {
	settings := assignment.Config
	for _, value := range []string{settings.Host, settings.Probe, settings.Offset, settings.Protocol, settings.SourceAddress, settings.Interface, settings.TOS, settings.FWMark, settings.DNSLookup, settings.DNSServer, settings.DNSTransport} {
		if !validBootstrapValue(value) {
			return smokeping.Config{}, fmt.Errorf("invalid sender bootstrap value")
		}
	}
	if settings.ProcessTimeout < 0 || settings.DNSTimeout < 0 {
		return smokeping.Config{}, fmt.Errorf("invalid sender bootstrap process timeout")
	}
	if settings.Probe != "DNS" && settings.DNSTransport != "" {
		return smokeping.Config{}, fmt.Errorf("unexpected encrypted DNS bootstrap settings")
	}
	if settings.Probe != "FPing" && settings.Probe != "FPing6" && settings.Probe != "RemoteFPing" && settings.Probe != "NFSping" {
		if settings.Protocol != "" || settings.SourceAddress != "" || settings.Interface != "" || settings.TOS != "" || settings.FWMark != "" ||
			settings.MinIntervalMillis != 0 || settings.PacketSize != 0 || settings.HostIntervalMillis != nil ||
			settings.TimeoutMillis != nil || settings.ProcessTimeout != 0 || settings.BlazeMode || settings.UseStdout {
			return smokeping.Config{}, fmt.Errorf("invalid non-FPing bootstrap settings")
		}
	} else if settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
		settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 {
		return smokeping.Config{}, fmt.Errorf("invalid FPing bootstrap settings")
	}
	if settings.Probe != "AnotherDNS" && settings.AnotherDNS != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected AnotherDNS bootstrap settings")
	}
	if settings.Probe != "AnotherSSH" && settings.AnotherSSH != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected AnotherSSH bootstrap settings")
	}
	if settings.Probe != "SSH" && settings.SSH != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected SSH bootstrap settings")
	}
	if settings.Probe != "TCPPing" && settings.TCPPort != 0 {
		return smokeping.Config{}, fmt.Errorf("unexpected TCPPing bootstrap settings")
	}
	if settings.Probe != "NFSping" && settings.NFSTCP {
		return smokeping.Config{}, fmt.Errorf("unexpected NFSping bootstrap settings")
	}
	if settings.Probe != "TraceroutePing" && settings.TraceroutePing != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected TraceroutePing bootstrap settings")
	}
	if settings.Probe != "IRTT" && settings.IRTT != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected IRTT bootstrap settings")
	}
	if settings.Probe != "Qstat" && settings.Qstat != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected Qstat bootstrap settings")
	}
	if settings.Probe != "SipSak" && settings.SipSak != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected SipSak bootstrap settings")
	}
	if !supportsAutomaticEchoPing(settings.Probe) && settings.EchoPing != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected EchoPing bootstrap settings")
	}
	if settings.Probe != "WebProxyFilter" && settings.WebProxyFilter != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected WebProxyFilter bootstrap settings")
	}
	if settings.Probe != "SendEmail" && settings.SendEmail != nil {
		return smokeping.Config{}, fmt.Errorf("unexpected SendEmail bootstrap settings")
	}
	if settings.Probe == "NFSping" && (settings.Protocol != "" || settings.SourceAddress != "" ||
		settings.Interface != "" || settings.TOS != "" || settings.FWMark != "" || settings.PacketSize != 0 ||
		settings.ProcessTimeout != 0 || settings.UseStdout) {
		return smokeping.Config{}, fmt.Errorf("invalid NFSping bootstrap settings")
	}
	var text strings.Builder
	fmt.Fprintf(&text, "*** General ***\ndatadir = /tmp\n*** Database ***\nstep = %d\npings = %d\nAVERAGE 0.5 1 100\n*** Probes ***\n+ %s\n",
		settings.Step, assignment.Pings, settings.Probe)
	if settings.Probe != "AnotherDNS" && settings.Probe != "AnotherSSH" && settings.Probe != "WebProxyFilter" && settings.Probe != "SendEmail" {
		text.WriteString("binary = /bin/true\n")
	}
	if settings.Probe == "RemoteFPing" {
		if localProbe.RemoteHost == "" || localProbe.RemoteBinary == "" ||
			!validBootstrapValue(localProbe.RemoteHost) || !validBootstrapValue(localProbe.RemoteBinary) ||
			!validBootstrapValue(localProbe.RemoteUser) || localProbe.RemotePort < 0 || localProbe.RemotePort > 65535 {
			return smokeping.Config{}, fmt.Errorf("invalid local RemoteFPing settings")
		}
		fmt.Fprintf(&text, "rhost = %s\nrbinary = %s\n", localProbe.RemoteHost, localProbe.RemoteBinary)
		if localProbe.RemoteUser != "" {
			fmt.Fprintf(&text, "ruser = %s\n", localProbe.RemoteUser)
		}
		if localProbe.RemotePort != 0 {
			fmt.Fprintf(&text, "rport = %d\n", localProbe.RemotePort)
		}
	}
	if settings.Offset != "" {
		fmt.Fprintf(&text, "offset = %s\n", settings.Offset)
	}
	if smokeping.IsEchoPing(settings.Probe) && !supportsAutomaticEchoPing(settings.Probe) {
		if localTarget == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 {
			return smokeping.Config{}, fmt.Errorf("invalid EchoPing bootstrap settings")
		}
		options := localTarget.EchoPing
		fmt.Fprintf(&text, "*** Targets ***\nprobe = %s\n+ target\nhost = %s\n", settings.Probe, settings.Host)
		for _, field := range []struct{ name, value string }{
			{"timeout", options.Timeout}, {"waittime", options.WaitTime}, {"priority", options.Priority},
			{"tos", options.TOS}, {"ipversion", options.IPVersion}, {"url", options.URL}, {"port", options.Port},
			{"plugin", options.Plugin}, {"dns_request", options.DNSRequest}, {"dns_type", options.DNSType},
			{"whois_request", options.WhoisRequest}, {"ldap_request", options.LDAPRequest},
			{"ldap_base", options.LDAPBase}, {"ldap_scope", options.LDAPScope},
		} {
			if !validBootstrapValue(field.value) {
				return smokeping.Config{}, fmt.Errorf("invalid local EchoPing bootstrap value")
			}
			if field.value != "" {
				fmt.Fprintf(&text, "%s = %s\n", field.name, field.value)
			}
		}
		if settings.Probe == "EchoPingHttp" || settings.Probe == "EchoPingHttps" {
			for _, field := range []struct {
				name  string
				value bool
			}{
				{"ignore_cache", options.IgnoreCache}, {"revalidate_data", options.RevalidateData},
				{"accept_redirects", options.AcceptRedirects},
			} {
				fmt.Fprintf(&text, "%s = %s\n", field.name, [2]string{"no", "yes"}[boolToInt(field.value)])
			}
		}
		if settings.Probe == "EchoPingDNS" {
			fmt.Fprintf(&text, "dns_tcp = %s\n", [2]string{"no", "yes"}[boolToInt(options.DNSTCP)])
		}
		parsed, err := parseBootstrapConfig(text.String())
		if err != nil {
			return smokeping.Config{}, fmt.Errorf("invalid EchoPing bootstrap target or local plugin settings")
		}
		if parsed.Targets[0].EchoPing != options {
			return smokeping.Config{}, fmt.Errorf("invalid local EchoPing bootstrap defaults")
		}
		return parsed, nil
	}
	if settings.Probe == "Curl" || settings.Probe == "AnotherCurl" {
		if localTarget == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 {
			return smokeping.Config{}, fmt.Errorf("invalid Curl bootstrap settings")
		}
		localCurl := &localTarget.Curl
		fmt.Fprintf(&text, "*** Targets ***\nprobe = %s\n+ target\nhost = %s\ntimeout = %d\ninsecure_ssl = %d\n",
			settings.Probe, settings.Host, localCurl.Timeout, boolToInt(localCurl.Insecure))
		for _, field := range []struct{ name, value string }{
			{"urlformat", localCurl.URLFormat}, {"agent", localCurl.Agent}, {"interface", localCurl.Interface},
			{"expect", localCurl.Expect}, {"write_out", localCurl.WriteOut},
		} {
			if !validBootstrapValue(field.value) {
				return smokeping.Config{}, fmt.Errorf("invalid local Curl bootstrap value")
			}
			if field.value != "" {
				fmt.Fprintf(&text, "%s = %s\n", field.name, field.value)
			}
		}
		for _, field := range []struct {
			name  string
			value bool
		}{
			{"follow_redirects", localCurl.Follow}, {"include_redirects", localCurl.IncludeRedirects},
			{"fail_on_http_error", localCurl.FailOnHTTPError},
		} {
			fmt.Fprintf(&text, "%s = %s\n", field.name, [2]string{"no", "yes"}[boolToInt(field.value)])
		}
		if settings.Probe == "Curl" {
			fmt.Fprintf(&text, "require_zero_status = %s\n", [2]string{"no", "yes"}[boolToInt(localCurl.RequireSuccess)])
		}
		parsed, err := parseBootstrapConfig(text.String())
		if err != nil {
			return smokeping.Config{}, fmt.Errorf("invalid Curl bootstrap target or local transfer settings")
		}
		if parsed.Targets[0].Curl != *localCurl {
			return smokeping.Config{}, fmt.Errorf("invalid local Curl bootstrap defaults")
		}
		return parsed, nil
	}
	if settings.Probe == "Qstat" {
		options := settings.Qstat
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 || options.Game == "" {
			return smokeping.Config{}, fmt.Errorf("invalid Qstat bootstrap settings")
		}
		for _, field := range []struct{ name, value string }{
			{"game", options.Game}, {"port", options.Port}, {"timeout", options.Timeout},
			{"sourceaddress", options.SourceAddress}, {"sourceport", options.SourcePort},
		} {
			if !validBootstrapValue(field.value) {
				return smokeping.Config{}, fmt.Errorf("invalid Qstat bootstrap value")
			}
			if field.value != "" {
				fmt.Fprintf(&text, "%s = %s\n", field.name, field.value)
			}
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = Qstat\n+ target\nhost = %s\n", settings.Host)
		parsed, err := parseBootstrapConfig(text.String())
		if err == nil && parsed.Probes["Qstat"].Qstat != *options {
			return smokeping.Config{}, fmt.Errorf("invalid Qstat bootstrap defaults")
		}
		return parsed, err
	}
	if settings.Probe == "WebProxyFilter" {
		options := settings.WebProxyFilter
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 ||
			options.Timeout < time.Second || options.Timeout > 300*time.Second || options.Timeout%time.Second != 0 ||
			options.MinInterval < 0 || options.MinInterval > 24*time.Hour ||
			!validBootstrapValueLimit(options.DenyREText, 64<<10) || options.DenyREText == "" ||
			!validBootstrapValue(options.UserAgent) || options.UserAgent == "" || len(options.MoreHosts) >= assignment.Pings {
			return smokeping.Config{}, fmt.Errorf("invalid WebProxyFilter bootstrap settings")
		}
		for _, host := range options.MoreHosts {
			if !validBootstrapValue(host) || strings.Contains(host, ",") || host == "" {
				return smokeping.Config{}, fmt.Errorf("invalid WebProxyFilter bootstrap host")
			}
		}
		fmt.Fprintf(&text, "min_interval = %s\nuseragent = %s\nmaxsize = %d\n*** Targets ***\nprobe = WebProxyFilter\n+ target\nhost = %s\ntimeout = %d\ndeny_re = %s\n",
			formatBootstrapSeconds(options.MinInterval), options.UserAgent, options.MaxSize, settings.Host, options.Timeout/time.Second, options.DenyREText)
		if len(options.MoreHosts) != 0 {
			fmt.Fprintf(&text, "more_hosts = %s\n", strings.Join(options.MoreHosts, ","))
		}
		parsed, err := parseBootstrapConfig(text.String())
		if err != nil {
			return smokeping.Config{}, err
		}
		actual := parsed.Targets[0].WebProxyFilter
		if actual.DenyREText != options.DenyREText || actual.Timeout != options.Timeout ||
			actual.MinInterval != options.MinInterval || actual.UserAgent != options.UserAgent || actual.MaxSize != options.MaxSize ||
			!slices.Equal(actual.MoreHosts, options.MoreHosts) {
			return smokeping.Config{}, fmt.Errorf("invalid WebProxyFilter bootstrap options")
		}
		return parsed, nil
	}
	if settings.Probe == "SendEmail" {
		options := settings.SendEmail
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 || !validBootstrapValue(options.Options.From) ||
			!validBootstrapValue(options.Options.To) || !validBootstrapValue(options.Options.Subject) ||
			options.Port < 1 || options.Port > 65535 {
			return smokeping.Config{}, fmt.Errorf("invalid SendEmail bootstrap settings")
		}
		fmt.Fprintf(&text, "from = %s\nto = %s\nsubject = %s\nbodysize = %d\n*** Targets ***\nprobe = SendEmail\n+ target\nhost = %s\nport = %d\n",
			options.Options.From, options.Options.To, options.Options.Subject, options.Options.BodySize, settings.Host, options.Port)
		parsed, err := parseBootstrapConfig(text.String())
		if err == nil && (parsed.Probes["SendEmail"].SendEmail != options.Options || parsed.Targets[0].Port != options.Port) {
			return smokeping.Config{}, fmt.Errorf("invalid SendEmail bootstrap options")
		}
		return parsed, err
	}
	if settings.Probe == "DNS" {
		lookup, server := settings.DNSLookup, settings.DNSServer
		timeout, requireNoError, requireAnswers := settings.DNSTimeout, settings.DNSRequireNoError, settings.DNSRequireAnswers
		transport, endpoint, tlsServerName, recordType, port := "", "", "", "", 0
		if localTarget != nil && localTarget.DNSTransport != "" {
			if settings.Host != localTarget.Host || settings.DNSTransport != "" && settings.DNSTransport != localTarget.DNSTransport ||
				settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
				settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 {
				return smokeping.Config{}, fmt.Errorf("encrypted DNS endpoint and query controls must remain sender-local")
			}
			lookup, server, timeout = localTarget.Lookup, localTarget.Server, localTarget.DNSTimeout
			requireNoError, requireAnswers = localTarget.DNSRequireNoError, localTarget.DNSRequireAnswers
			transport, endpoint, tlsServerName, recordType, port = localTarget.DNSTransport, localTarget.DNSEndpoint,
				localTarget.DNSTLSServerName, localTarget.DNSRecordType, localTarget.DNSPort
		} else if settings.DNSTransport != "" {
			return smokeping.Config{}, fmt.Errorf("encrypted DNS transport differs from sender-local configuration")
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = DNS\n+ target\nhost = %s\nlookup = %s\n",
			settings.Host, lookup)
		if server != "" {
			fmt.Fprintf(&text, "server = %s\n", server)
		}
		fmt.Fprintf(&text, "timeout = %d.%09d\nrequire_noerror = %d\nrequire_answers = %d\n",
			timeout/time.Second, timeout%time.Second,
			boolToInt(requireNoError), requireAnswers)
		if transport != "" {
			fmt.Fprintf(&text, "transport = %s\n", transport)
			if endpoint != "" {
				fmt.Fprintf(&text, "endpoint = %s\n", endpoint)
			}
			if tlsServerName != "" {
				fmt.Fprintf(&text, "tls_server_name = %s\n", tlsServerName)
			}
			if recordType != "" {
				fmt.Fprintf(&text, "recordtype = %s\n", recordType)
			}
			if port != 0 {
				fmt.Fprintf(&text, "port = %d\n", port)
			}
		}
		return parseBootstrapConfig(text.String())
	}
	if settings.Probe == "AnotherDNS" {
		options := settings.AnotherDNS
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 ||
			!validBootstrapValue(options.Lookup) ||
			options.Timeout%time.Second != 0 || options.Timeout <= 0 || options.MinInterval < 0 {
			return smokeping.Config{}, fmt.Errorf("invalid AnotherDNS bootstrap settings")
		}
		recordTypes := map[dnsmessage.Type]string{
			dnsmessage.TypeA: "A", dnsmessage.TypeAAAA: "AAAA", dnsmessage.TypeCNAME: "CNAME",
			dnsmessage.TypeMX: "MX", dnsmessage.TypeNS: "NS", dnsmessage.TypePTR: "PTR",
			dnsmessage.TypeSOA: "SOA", dnsmessage.TypeSRV: "SRV", dnsmessage.TypeTXT: "TXT",
		}
		recordType, ok := recordTypes[options.RecordType]
		if !ok {
			return smokeping.Config{}, fmt.Errorf("invalid AnotherDNS record type")
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = AnotherDNS\n+ target\nhost = %s\nlookup = %s\nport = %d\nipversion = %d\nrecordtype = %s\ntimeout = %d\nmininterval = %d.%09d\nauthoritative = %d\nrequire_noerror = %d\nrequire_nxdomain = %d\nrequire_answers = %d\n",
			settings.Host, options.Lookup, options.Port, options.IPVersion, recordType, options.Timeout/time.Second,
			options.MinInterval/time.Second, options.MinInterval%time.Second, boolToInt(options.Authoritative),
			boolToInt(options.RequireNoError), boolToInt(options.RequireNXDomain), options.RequireAnswers)
		return parseBootstrapConfig(text.String())
	}
	if settings.Probe == "AnotherSSH" {
		options := settings.AnotherSSH
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 ||
			!validBootstrapValue(options.Greeting) || !validBootstrapValue(options.Interval) ||
			options.Timeout%time.Second != 0 || options.Timeout <= 0 || options.MinInterval < 0 {
			return smokeping.Config{}, fmt.Errorf("invalid AnotherSSH bootstrap settings")
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = AnotherSSH\n+ target\nhost = %s\nport = %d\ngreeting = %s\ninterval = %s\ntimeout = %d\nmininterval = %d.%09d\n",
			settings.Host, options.Port, options.Greeting, options.Interval, options.Timeout/time.Second,
			options.MinInterval/time.Second, options.MinInterval%time.Second)
		return parseBootstrapConfig(text.String())
	}
	if settings.Probe == "SSH" {
		options := settings.SSH
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 ||
			!validBootstrapValue(options.KeyType) || !validBootstrapValue(options.AddressFamily) {
			return smokeping.Config{}, fmt.Errorf("invalid SSH bootstrap settings")
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = SSH\n+ target\nhost = %s\nport = %d\nkeytype = %s\nssh_af = %s\n",
			settings.Host, options.Port, options.KeyType, options.AddressFamily)
		return parseBootstrapConfig(text.String())
	}
	if settings.Probe == "TCPPing" {
		if settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 || settings.TCPPort < 0 || settings.TCPPort > 65535 {
			return smokeping.Config{}, fmt.Errorf("invalid TCPPing bootstrap settings")
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = TCPPing\n+ target\nhost = %s\n", settings.Host)
		if settings.TCPPort != 0 {
			fmt.Fprintf(&text, "port = %d\n", settings.TCPPort)
		}
		return parseBootstrapConfig(text.String())
	}
	if settings.Probe == "TraceroutePing" {
		options := settings.TraceroutePing
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 || !validBootstrapValue(options.DestHost) {
			return smokeping.Config{}, fmt.Errorf("invalid TraceroutePing bootstrap settings")
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = TraceroutePing\n+ target\nhost = %s\ndesthost = %s\nminttl = %d\nmaxttl = %d\nwait = %s\n",
			settings.Host, options.DestHost, options.MinTTL, options.MaxTTL, strconv.FormatFloat(options.Wait, 'f', -1, 64))
		return parseBootstrapConfig(text.String())
	}
	if settings.Probe == "IRTT" {
		options := settings.IRTT
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 || options.SampleInterval <= 0 {
			return smokeping.Config{}, fmt.Errorf("invalid IRTT bootstrap settings")
		}
		for _, value := range []string{options.Metric, options.DSCP, options.LocalAddress, options.IPVersion, options.Fill, options.ServerFill} {
			if !validBootstrapValue(value) {
				return smokeping.Config{}, fmt.Errorf("invalid IRTT bootstrap value")
			}
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = IRTT\n+ target\nhost = %s\nmetric = %s\ninterval = %d.%09d\nlength = %d\n",
			settings.Host, options.Metric, options.SampleInterval/time.Second, options.SampleInterval%time.Second, options.Length)
		for _, field := range []struct{ name, value string }{
			{"dscp", options.DSCP}, {"localaddr", options.LocalAddress}, {"ipversion", options.IPVersion},
			{"fill", options.Fill}, {"serverfill", options.ServerFill},
		} {
			if field.value != "" {
				fmt.Fprintf(&text, "%s = %s\n", field.name, field.value)
			}
		}
		return parseBootstrapConfig(text.String())
	}
	if settings.Probe == "SipSak" {
		options := settings.SipSak
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 || !validBootstrapValue(options.User) ||
			options.Timeout < time.Millisecond || options.Timeout > 300*time.Second {
			return smokeping.Config{}, fmt.Errorf("invalid SipSak bootstrap settings")
		}
		keepSecond := "no"
		if options.KeepSecond {
			keepSecond = "yes"
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = SipSak\n+ target\nhost = %s\nkeep_second = %s\nsipsak_timeout = %s\n",
			settings.Host, keepSecond, formatBootstrapSeconds(options.Timeout))
		if options.User != "" {
			fmt.Fprintf(&text, "user = %s\n", options.User)
		}
		if options.Port != 0 {
			fmt.Fprintf(&text, "port = %d\n", options.Port)
		}
		parsed, err := parseBootstrapConfig(text.String())
		if err == nil && parsed.Targets[0].SipSak != *options {
			return smokeping.Config{}, fmt.Errorf("invalid SipSak bootstrap options")
		}
		return parsed, err
	}
	if supportsAutomaticEchoPing(settings.Probe) {
		options := settings.EchoPing
		if options == nil || settings.DNSLookup != "" || settings.DNSServer != "" || settings.DNSTimeout != 0 ||
			settings.DNSRequireNoError || settings.DNSRequireAnswers != 0 || options.Timeout == "" {
			return smokeping.Config{}, fmt.Errorf("invalid EchoPing bootstrap settings")
		}
		fmt.Fprintf(&text, "*** Targets ***\nprobe = %s\n+ target\nhost = %s\n", settings.Probe, settings.Host)
		for _, field := range []struct{ name, value string }{
			{"timeout", options.Timeout}, {"waittime", options.WaitTime}, {"size", options.Size},
			{"fill", options.Fill}, {"priority", options.Priority}, {"tos", options.TOS}, {"ipversion", options.IPVersion},
		} {
			if !validBootstrapValue(field.value) {
				return smokeping.Config{}, fmt.Errorf("invalid EchoPing bootstrap value")
			}
			if field.value != "" {
				fmt.Fprintf(&text, "%s = %s\n", field.name, field.value)
			}
		}
		if options.UDP {
			text.WriteString("udp = yes\n")
		}
		parsed, err := parseBootstrapConfig(text.String())
		if err != nil {
			return smokeping.Config{}, err
		}
		actual := parsed.Targets[0].EchoPing
		if (smokeping.SenderEchoPingConfig{Timeout: actual.Timeout, WaitTime: actual.WaitTime, Size: actual.Size,
			Fill: actual.Fill, Priority: actual.Priority, TOS: actual.TOS, IPVersion: actual.IPVersion, UDP: actual.UDP}) != *options {
			return smokeping.Config{}, fmt.Errorf("invalid EchoPing bootstrap defaults")
		}
		return parsed, nil
	}
	fmt.Fprintf(&text, "mininterval = %d.%03d\n", settings.MinIntervalMillis/1000, settings.MinIntervalMillis%1000)
	if settings.HostIntervalMillis != nil {
		fmt.Fprintf(&text, "hostinterval = %d.%03d\n", *settings.HostIntervalMillis/1000, *settings.HostIntervalMillis%1000)
	}
	if settings.TimeoutMillis != nil {
		fmt.Fprintf(&text, "timeout = %d.%03d\n", *settings.TimeoutMillis/1000, *settings.TimeoutMillis%1000)
	}
	if settings.ProcessTimeout > 0 {
		fmt.Fprintf(&text, "process_timeout = %d.%09d\n", settings.ProcessTimeout/time.Second, settings.ProcessTimeout%time.Second)
	}
	if settings.PacketSize != 0 {
		fmt.Fprintf(&text, "packetsize = %d\n", settings.PacketSize)
	}
	for _, field := range []struct{ name, value string }{
		{"protocol", settings.Protocol}, {"sourceaddress", settings.SourceAddress},
		{"interface", settings.Interface}, {"tos", settings.TOS}, {"fwmark", settings.FWMark},
	} {
		if field.value != "" {
			fmt.Fprintf(&text, "%s = %s\n", field.name, field.value)
		}
	}
	fmt.Fprintf(&text, "blazemode = %t\n", settings.BlazeMode)
	if settings.Probe == "NFSping" {
		fmt.Fprintf(&text, "tcp = %t\n", settings.NFSTCP)
	} else if settings.Probe != "RemoteFPing" {
		fmt.Fprintf(&text, "usestdout = %t\n", settings.UseStdout)
	} else {
		if settings.UseStdout {
			return smokeping.Config{}, fmt.Errorf("invalid RemoteFPing bootstrap stdout setting")
		}
	}
	fmt.Fprintf(&text, "*** Targets ***\nprobe = %s\n+ target\nhost = %s\n", settings.Probe, settings.Host)
	return parseBootstrapConfig(text.String())
}

func validBootstrapValue(value string) bool {
	return validBootstrapValueLimit(value, 1024)
}

func validBootstrapValueLimit(value string, limit int) bool {
	return len(value) <= limit && strings.TrimSpace(value) == value && !strings.Contains(value, "#") &&
		!strings.HasSuffix(value, `\`) && strings.IndexFunc(value, unicode.IsControl) < 0
}

func formatBootstrapSeconds(duration time.Duration) string {
	seconds := float64(duration) / float64(time.Second)
	if time.Duration(seconds*float64(time.Second)) < duration {
		seconds = math.Nextafter(seconds, math.Inf(1))
	}
	return strconv.FormatFloat(seconds, 'f', -1, 64)
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func parseBootstrapConfig(text string) (smokeping.Config, error) {
	parsed, err := smokeping.Parse(strings.NewReader(text))
	if err != nil {
		return smokeping.Config{}, fmt.Errorf("invalid remote probe settings: %w", err)
	}
	if len(parsed.Targets) != 1 || parsed.Targets[0].Dynamic {
		return smokeping.Config{}, fmt.Errorf("invalid remote target")
	}
	return parsed, nil
}
