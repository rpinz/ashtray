package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/daemon"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
	"golang.org/x/sys/unix"
)

var version = "dev"

func main() {
	var ready *os.File
	if os.Getenv("ASHTRAY_GO_READY_FD") == "3" {
		ready = os.NewFile(3, "startup")
	}
	notify := func() {
		if ready != nil {
			_, _ = fmt.Fprintln(ready, "ready")
			_ = ready.Close()
			ready = nil
		}
	}
	err := runWithReady(os.Args[1:], notify)
	if err != nil {
		if ready != nil {
			_, _ = fmt.Fprintln(ready, "error:", err)
			_ = ready.Close()
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	return runWithReady(args, nil)
}

func runWithReady(args []string, ready func()) (result error) {
	home := ""
	smokeConfig := ""
	command := ""
	foreground := false
	check := false
	var filters []string
	var receiverPeers []string
	var masterURL, slaveName, sharedSecret, receiverListen, receiverTLSCert, receiverTLSKey, dashboardListen, dashboardAuthFile, dashboardTLSCert, dashboardTLSKey string
	var metricsListen, metricsAuthFile, metricsTLSCert, metricsTLSKey string
	autoAssign, autoConfig, perlBootstrap := false, false, false
	allowLegacyDynamic, allowSenderHTTP, allowReceiverHTTP := false, false, false
	quiet, verbose, debug := false, false, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case (arg == "start" || arg == "stop" || arg == "restart" || arg == "serve") && command == "":
			command = arg
		case arg == "--no-fork" || arg == "-d":
			foreground = true
		case arg == "--debug":
			debug, foreground = true, true
		case arg == "--check":
			check = true
		case arg == "--auto-assign":
			autoAssign = true
		case arg == "--auto-config":
			autoConfig = true
		case arg == "--perl-bootstrap":
			perlBootstrap = true
		case arg == "--allow-legacy-dynamic-registration":
			allowLegacyDynamic = true
		case arg == "--allow-protocol2-http-sender":
			allowSenderHTTP = true
		case arg == "--allow-protocol2-http-receiver":
			allowReceiverHTTP = true
		case arg == "--filter":
			i++
			if i == len(args) || args[i] == "" {
				return errors.New("--filter requires a pattern")
			}
			filters = append(filters, args[i])
		case strings.HasPrefix(arg, "--filter="):
			pattern := strings.TrimPrefix(arg, "--filter=")
			if pattern == "" {
				return errors.New("--filter requires a pattern")
			}
			filters = append(filters, pattern)
		case arg == "--quiet":
			quiet = true
		case arg == "--verbose":
			verbose = true
		case arg == "--home":
			i++
			if i == len(args) {
				return errors.New("--home requires a directory")
			}
			home = args[i]
		case strings.HasPrefix(arg, "--home="):
			home = strings.TrimPrefix(arg, "--home=")
		case arg == "--smokeping-config":
			i++
			if i == len(args) || args[i] == "" {
				return errors.New("--smokeping-config requires a file")
			}
			smokeConfig = args[i]
		case strings.HasPrefix(arg, "--smokeping-config="):
			smokeConfig = strings.TrimPrefix(arg, "--smokeping-config=")
			if smokeConfig == "" {
				return errors.New("--smokeping-config requires a file")
			}
		case arg == "--dashboard-listen":
			i++
			if i == len(args) || args[i] == "" {
				return errors.New("--dashboard-listen requires an address")
			}
			dashboardListen = args[i]
		case strings.HasPrefix(arg, "--dashboard-listen="):
			dashboardListen = strings.TrimPrefix(arg, "--dashboard-listen=")
			if dashboardListen == "" {
				return errors.New("--dashboard-listen requires an address")
			}
		case arg == "--metrics-listen":
			i++
			if i == len(args) || args[i] == "" {
				return errors.New("--metrics-listen requires an address")
			}
			metricsListen = args[i]
		case strings.HasPrefix(arg, "--metrics-listen="):
			metricsListen = strings.TrimPrefix(arg, "--metrics-listen=")
			if metricsListen == "" {
				return errors.New("--metrics-listen requires an address")
			}
		case arg == "--dashboard-auth-file":
			i++
			if i == len(args) || args[i] == "" {
				return errors.New("--dashboard-auth-file requires a file")
			}
			dashboardAuthFile = args[i]
		case strings.HasPrefix(arg, "--dashboard-auth-file="):
			dashboardAuthFile = strings.TrimPrefix(arg, "--dashboard-auth-file=")
			if dashboardAuthFile == "" {
				return errors.New("--dashboard-auth-file requires a file")
			}
		case arg == "--dashboard-tls-cert" || arg == "--dashboard-tls-key":
			i++
			if i == len(args) || args[i] == "" {
				return fmt.Errorf("%s requires a file", arg)
			}
			if arg == "--dashboard-tls-cert" {
				dashboardTLSCert = args[i]
			} else {
				dashboardTLSKey = args[i]
			}
		case strings.HasPrefix(arg, "--dashboard-tls-cert="):
			dashboardTLSCert = strings.TrimPrefix(arg, "--dashboard-tls-cert=")
			if dashboardTLSCert == "" {
				return errors.New("--dashboard-tls-cert requires a file")
			}
		case strings.HasPrefix(arg, "--dashboard-tls-key="):
			dashboardTLSKey = strings.TrimPrefix(arg, "--dashboard-tls-key=")
			if dashboardTLSKey == "" {
				return errors.New("--dashboard-tls-key requires a file")
			}
		case arg == "--receiver-tls-cert" || arg == "--receiver-tls-key":
			i++
			if i == len(args) || args[i] == "" {
				return fmt.Errorf("%s requires a file", arg)
			}
			if arg == "--receiver-tls-cert" {
				receiverTLSCert = args[i]
			} else {
				receiverTLSKey = args[i]
			}
		case strings.HasPrefix(arg, "--receiver-tls-cert="):
			receiverTLSCert = strings.TrimPrefix(arg, "--receiver-tls-cert=")
			if receiverTLSCert == "" {
				return errors.New("--receiver-tls-cert requires a file")
			}
		case strings.HasPrefix(arg, "--receiver-tls-key="):
			receiverTLSKey = strings.TrimPrefix(arg, "--receiver-tls-key=")
			if receiverTLSKey == "" {
				return errors.New("--receiver-tls-key requires a file")
			}
		case arg == "--metrics-auth-file" || arg == "--metrics-tls-cert" || arg == "--metrics-tls-key":
			i++
			if i == len(args) || args[i] == "" {
				return fmt.Errorf("%s requires a file", arg)
			}
			switch arg {
			case "--metrics-auth-file":
				metricsAuthFile = args[i]
			case "--metrics-tls-cert":
				metricsTLSCert = args[i]
			case "--metrics-tls-key":
				metricsTLSKey = args[i]
			}
		case strings.HasPrefix(arg, "--metrics-auth-file="):
			metricsAuthFile = strings.TrimPrefix(arg, "--metrics-auth-file=")
			if metricsAuthFile == "" {
				return errors.New("--metrics-auth-file requires a file")
			}
		case strings.HasPrefix(arg, "--metrics-tls-cert="):
			metricsTLSCert = strings.TrimPrefix(arg, "--metrics-tls-cert=")
			if metricsTLSCert == "" {
				return errors.New("--metrics-tls-cert requires a file")
			}
		case strings.HasPrefix(arg, "--metrics-tls-key="):
			metricsTLSKey = strings.TrimPrefix(arg, "--metrics-tls-key=")
			if metricsTLSKey == "" {
				return errors.New("--metrics-tls-key requires a file")
			}
		case arg == "--master-url" || arg == "--slave-name" || arg == "--shared-secret" || arg == "--receiver-listen" || arg == "--receiver-peer":
			i++
			if i == len(args) || args[i] == "" {
				return fmt.Errorf("%s requires a value", arg)
			}
			switch arg {
			case "--master-url":
				masterURL = args[i]
			case "--slave-name":
				slaveName = args[i]
			case "--shared-secret":
				sharedSecret = args[i]
			case "--receiver-listen":
				receiverListen = args[i]
			case "--receiver-peer":
				receiverPeers = append(receiverPeers, args[i])
			}
		case arg == "--help" || arg == "-h":
			fmt.Println("Go preview: ashtray [--home DIR] [--smokeping-config FILE] [--allow-legacy-dynamic-registration] [--allow-protocol2-http-sender|--allow-protocol2-http-receiver] [--dashboard-listen HOST:PORT] [--dashboard-auth-file FILE] [--dashboard-tls-cert FILE --dashboard-tls-key FILE] [--metrics-listen HOST:PORT] [--metrics-auth-file FILE] [--metrics-tls-cert FILE --metrics-tls-key FILE] [--filter PATTERN] [--master-url URL --slave-name NAME --shared-secret FILE [--auto-assign|--auto-config|--perl-bootstrap] | --receiver-listen ADDR [--receiver-tls-cert FILE --receiver-tls-key FILE] [--receiver-peer NAME=SECRET_FILE ...]] [--quiet|--verbose|--debug] [--version] start [--no-fork] | stop | restart | serve; ashtray --smokeping-config FILE --check")
			return nil
		case arg == "--version":
			fmt.Println("ashtray-go", version)
			return nil
		default:
			return fmt.Errorf("unsupported argument %q", arg)
		}
	}
	if check && (command != "" || smokeConfig == "") {
		return errors.New("--check requires --smokeping-config and no command")
	}
	if len(filters) != 0 && (smokeConfig == "" || check || (command != "start" && command != "restart")) {
		return errors.New("--filter requires --smokeping-config with start or restart")
	}
	slaveMode := masterURL != ""
	receiverMode := receiverListen != ""
	if allowLegacyDynamic && (smokeConfig == "" || slaveMode || (!check && command != "start" && command != "restart")) {
		return errors.New("--allow-legacy-dynamic-registration requires native dashboard start, restart or --check")
	}
	if allowSenderHTTP && !slaveMode || allowReceiverHTTP && !receiverMode {
		return errors.New("protocol-2 HTTP opt-ins require the corresponding sender or receiver mode")
	}
	if _, enabled := os.LookupEnv("ASHTRAY_PERL_SENDER_EXPORT_CONFIG"); enabled &&
		command != "stop" && !receiverMode {
		return errors.New("Perl sender export requires a native SmokePing receiver")
	}
	_, maintenanceSet := os.LookupEnv("ASHTRAY_MAINTENANCE_FILE")
	if maintenanceSet && command != "stop" && (smokeConfig == "" || slaveMode || command == "serve") {
		return errors.New("maintenance requires standalone local native SmokePing probes")
	}
	_, incidentConfigSet := os.LookupEnv("ASHTRAY_INCIDENT_TRACE_CONFIG")
	_, incidentVantageSet := os.LookupEnv("ASHTRAY_INCIDENT_TRACE_VANTAGE")
	if (incidentConfigSet || incidentVantageSet) && (slaveMode || command == "serve") {
		return errors.New("incident diagnostics require a local native dashboard, not sender or standalone dashboard mode")
	}
	if _, statusSet := os.LookupEnv("ASHTRAY_PUBLIC_STATUS_CONFIG"); statusSet &&
		command != "stop" && (smokeConfig == "" || slaveMode || command == "serve") {
		return errors.New("public status requires a native dashboard, not sender or standalone dashboard mode")
	}
	var dashboardTLS *tls.Config
	if dashboardTLSCert != "" || dashboardTLSKey != "" {
		if check || slaveMode || (command != "start" && command != "restart" && command != "serve") {
			return errors.New("--dashboard-tls-cert and --dashboard-tls-key require dashboard start, restart or serve")
		}
		if dashboardTLSCert == "" || dashboardTLSKey == "" {
			return errors.New("--dashboard-tls-cert and --dashboard-tls-key must be supplied together")
		}
		var err error
		dashboardTLSCert, err = filepath.Abs(dashboardTLSCert)
		if err != nil {
			return fmt.Errorf("dashboard TLS certificate path: %w", err)
		}
		dashboardTLSKey, err = filepath.Abs(dashboardTLSKey)
		if err != nil {
			return fmt.Errorf("dashboard TLS key path: %w", err)
		}
		dashboardTLS, err = web.LoadDashboardTLS(dashboardTLSCert, dashboardTLSKey)
		if err != nil {
			return err
		}
	}
	if dashboardAuthFile != "" {
		if slaveMode || (!check && command != "start" && command != "restart" && command != "serve") ||
			(check && !incidentConfigSet && !incidentVantageSet) {
			return errors.New("--dashboard-auth-file requires dashboard start, restart or serve")
		}
		var err error
		dashboardAuthFile, err = filepath.Abs(dashboardAuthFile)
		if err != nil {
			return fmt.Errorf("dashboard auth path: %w", err)
		}
		if _, err := web.LoadDashboardAuth(dashboardAuthFile); err != nil {
			return err
		}
	}
	if dashboardListen != "" {
		if check || slaveMode || (command != "start" && command != "restart") {
			return errors.New("--dashboard-listen requires start or restart without sender mode")
		}
		if _, _, err := net.SplitHostPort(dashboardListen); err != nil {
			return fmt.Errorf("invalid --dashboard-listen address: %w", err)
		}
	}
	if metricsListen != "" {
		if check || slaveMode || (command != "start" && command != "restart") {
			return errors.New("--metrics-listen requires start or restart outside sender mode")
		}
		host, _, err := net.SplitHostPort(metricsListen)
		if err != nil || host == "" {
			return errors.New("--metrics-listen requires an explicit HOST:PORT")
		}
	}
	distributed := slaveMode || receiverMode || slaveName != "" || sharedSecret != "" || len(receiverPeers) != 0
	if distributed && (slaveMode == receiverMode || smokeConfig == "" || (check && (!maintenanceSet || !receiverMode)) || (!check && command != "start" && command != "restart") ||
		(slaveName == "") != (sharedSecret == "") || (slaveMode && (slaveName == "" || len(receiverPeers) != 0))) {
		return errors.New("distributed mode requires --smokeping-config and start or restart; use --master-url with --slave-name and --shared-secret, or --receiver-listen with --receiver-peer NAME=FILE")
	}
	if (autoAssign || autoConfig || perlBootstrap) && (!slaveMode || len(filters) != 0 ||
		autoAssign && autoConfig || perlBootstrap && (autoAssign || autoConfig)) {
		return errors.New("--auto-assign, --auto-config and --perl-bootstrap require sender mode and cannot be combined with each other or --filter")
	}
	if os.Getenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE") == "1" && (autoAssign || autoConfig || perlBootstrap) {
		return errors.New("coordinated sender maintenance requires static Go sender configuration")
	}
	var receiverTLS *tls.Config
	if receiverTLSCert != "" || receiverTLSKey != "" {
		if !receiverMode || check || (command != "start" && command != "restart") {
			return errors.New("receiver TLS requires --receiver-listen with start or restart")
		}
		if receiverTLSCert == "" || receiverTLSKey == "" {
			return errors.New("--receiver-tls-cert and --receiver-tls-key must be supplied together")
		}
		var err error
		receiverTLSCert, err = filepath.Abs(receiverTLSCert)
		if err != nil {
			return fmt.Errorf("receiver TLS certificate path: %w", err)
		}
		receiverTLSKey, err = filepath.Abs(receiverTLSKey)
		if err != nil {
			return fmt.Errorf("receiver TLS key path: %w", err)
		}
		receiverTLS, err = web.LoadReceiverTLS(receiverTLSCert, receiverTLSKey)
		if err != nil {
			return err
		}
	}
	var metricsTLS *tls.Config
	if metricsAuthFile != "" || metricsTLSCert != "" || metricsTLSKey != "" {
		if slaveMode || check || (command != "start" && command != "restart") {
			return errors.New("metrics security requires start or restart outside sender mode")
		}
		if metricsTLSCert != "" || metricsTLSKey != "" {
			if metricsTLSCert == "" || metricsTLSKey == "" {
				return errors.New("--metrics-tls-cert and --metrics-tls-key must be supplied together")
			}
			var err error
			metricsTLSCert, err = filepath.Abs(metricsTLSCert)
			if err != nil {
				return fmt.Errorf("metrics TLS certificate path: %w", err)
			}
			metricsTLSKey, err = filepath.Abs(metricsTLSKey)
			if err != nil {
				return fmt.Errorf("metrics TLS key path: %w", err)
			}
			metricsTLS, err = web.LoadMetricsTLS(metricsTLSCert, metricsTLSKey)
			if err != nil {
				return err
			}
		}
		if metricsAuthFile != "" {
			var err error
			metricsAuthFile, err = filepath.Abs(metricsAuthFile)
			if err != nil {
				return fmt.Errorf("metrics auth path: %w", err)
			}
			if _, err := web.LoadMetricsAuth(metricsAuthFile); err != nil {
				return err
			}
		}
	}
	if sharedSecret != "" {
		var err error
		sharedSecret, err = filepath.Abs(sharedSecret)
		if err != nil {
			return fmt.Errorf("shared secret path: %w", err)
		}
	}
	var receiverSenders []app.SmokeMasterSender
	for _, peer := range receiverPeers {
		name, path, ok := strings.Cut(peer, "=")
		if !ok || name == "" || path == "" {
			return errors.New("--receiver-peer requires NAME=SECRET_FILE")
		}
		path, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("receiver secret path: %w", err)
		}
		receiverSenders = append(receiverSenders, app.SmokeMasterSender{Name: name, SecretFile: path})
	}
	if slaveMode {
		master, err := url.Parse(masterURL)
		if err != nil || master.Scheme != "https" && !(master.Scheme == "http" && allowSenderHTTP) || master.Host == "" || master.User != nil || master.Fragment != "" {
			return errors.New("SmokePing sender requires a valid HTTPS master URL; HTTP requires --allow-protocol2-http-sender")
		}
	}
	if receiverMode && !check && receiverTLS == nil && !allowReceiverHTTP {
		return errors.New("SmokePing receiver requires TLS; plaintext protocol-2 requires --allow-protocol2-http-receiver")
	}
	if receiverMode && slaveName != "" {
		receiverSenders = append(receiverSenders, app.SmokeMasterSender{Name: slaveName, SecretFile: sharedSecret})
	}
	if command == "" && !check {
		return errors.New("a start, stop, restart or serve command is required")
	}
	if smokeConfig != "" {
		if command == "serve" {
			return errors.New("--smokeping-config cannot be used with serve")
		}
		var err error
		smokeConfig, err = filepath.Abs(smokeConfig)
		if err != nil {
			return fmt.Errorf("SmokePing config path: %w", err)
		}
		if home == "" {
			home = os.Getenv("ASHTRAY_HOME")
			if home == "" {
				home = filepath.Dir(smokeConfig)
			}
		}
	}
	var diagnostics io.Writer = os.Stderr
	if quiet && !verbose && !debug {
		diagnostics = io.Discard
		previous := log.Writer()
		log.SetOutput(io.Discard)
		defer log.SetOutput(previous)
	}
	if home == "" {
		var candidates []string
		if envHome := os.Getenv("ASHTRAY_HOME"); envHome != "" {
			candidates = append(candidates, envHome)
		}
		candidates = append(candidates, ".ashtray")
		if userHome, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates, filepath.Join(userHome, ".ashtray"))
		}
		if configDir, err := os.UserConfigDir(); err == nil {
			candidates = append(candidates, filepath.Join(configDir, "ashtray"))
		}
		var err error
		home, err = findConfigHome(candidates)
		if err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	warnUnsupportedReload := func(reason string) {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-hup:
					logging.Printf("ashtray", "WARNING", "configuration reload is unsupported (%s); restart required", reason)
				}
			}
		}()
	}
	if command == "serve" {
		warnUnsupportedReload("standalone dashboard")
		cfg, err := app.LoadDashboardConfig(home)
		if err != nil {
			return err
		}
		cfg.DashboardAuthFile = dashboardAuthFile
		for _, warning := range cfg.Warnings {
			fmt.Fprintln(diagnostics, "warning:", warning)
		}
		if !quiet || verbose || debug {
			closeLogging, err := configureLogging(cfg.Logging)
			if err != nil {
				return err
			}
			defer func() { result = errors.Join(result, closeLogging()) }()
		}
		listener, err := net.Listen("tcp", cfg.Bind)
		if err != nil {
			return fmt.Errorf("listen %s: %w", cfg.Bind, err)
		}
		defer listener.Close()
		if dashboardTLS != nil {
			listener = tls.NewListener(listener, dashboardTLS)
		}
		fmt.Fprintln(diagnostics, "Go preview dashboard listening on", listener.Addr())
		return app.RunDashboard(ctx, listener, cfg)
	}
	var cfg app.Config
	var err error
	var initialAssignments []smokeping.SenderAssignment
	var perlConfig smokeping.PerlSenderConfiguration
	if smokeConfig != "" {
		if perlBootstrap {
			perlConfig, err = smokeping.FetchPerlSenderConfig(ctx, masterURL, slaveName, sharedSecret)
			if err == nil {
				cfg, err = app.LoadSmokePingPerlSenderConfiguration(home, smokeConfig, slaveName, perlConfig)
			}
		} else if autoAssign || autoConfig {
			assignments, fetchErr := smokeping.FetchSenderAssignments(ctx, masterURL, slaveName, sharedSecret)
			if fetchErr != nil {
				return fetchErr
			}
			initialAssignments = assignments
			if autoConfig {
				cfg, err = app.LoadSmokePingSenderBootstrap(home, smokeConfig, slaveName, assignments)
			} else {
				cfg, err = app.LoadSmokePingSenderAssignments(home, smokeConfig, slaveName, assignments)
			}
		} else if slaveMode {
			cfg, err = app.LoadSmokePingSenderConfig(home, smokeConfig, filters, slaveName)
		} else {
			cfg, err = app.LoadSmokePingConfigFiltered(home, smokeConfig, filters)
		}
	} else {
		cfg, err = app.LoadConfig(home)
	}
	if err != nil {
		return err
	}
	cfg.AllowLegacyDynamicRegistration = allowLegacyDynamic
	if command != "stop" {
		if err := app.ValidateLegacyDynamicRegistration(cfg); err != nil {
			return err
		}
	}
	if dashboardListen != "" {
		if cfg.DashboardOutput == "" {
			return errors.New("--dashboard-listen requires an enabled dashboard")
		}
		cfg.Bind = dashboardListen
	}
	if dashboardAuthFile != "" && cfg.DashboardOutput == "" {
		return errors.New("--dashboard-auth-file requires an enabled dashboard")
	}
	if dashboardTLS != nil && cfg.DashboardOutput == "" {
		return errors.New("dashboard TLS requires an enabled dashboard")
	}
	cfg.DashboardAuthFile = dashboardAuthFile
	if metricsListen != "" && cfg.DashboardOutput == "" {
		return errors.New("--metrics-listen requires an enabled dashboard")
	}
	if (metricsAuthFile != "" || metricsTLS != nil) && len(cfg.Prometheus) == 0 && metricsListen == "" {
		return errors.New("metrics security requires a configured Prometheus output")
	}
	cfg.MetricsListen, cfg.MetricsAuthFile, cfg.MetricsTLS = metricsListen, metricsAuthFile, metricsTLS
	for _, warning := range cfg.Warnings {
		fmt.Fprintln(diagnostics, "warning:", warning)
	}
	if slaveMode {
		configureSmokeSender(&cfg, masterURL, slaveName, sharedSecret)
		cfg.SmokeSlave.AllowProtocol2HTTP = allowSenderHTTP
	}
	if receiverMode {
		if len(receiverSenders) == 0 {
			names := make([]string, 0, len(cfg.SmokeNativeSlaves))
			for name := range cfg.SmokeNativeSlaves {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				receiverSenders = append(receiverSenders, app.SmokeMasterSender{
					Name: name, SecretsFile: cfg.SmokeSlaveSecrets, DisplayName: cfg.SmokeNativeSlaves[name].DisplayName,
					Color: cfg.SmokeNativeSlaves[name].Color, Location: cfg.SmokeNativeSlaves[name].Location,
				})
			}
			if len(receiverSenders) == 0 {
				return errors.New("receiver requires --receiver-peer or a native Slaves section")
			}
		}
		cfg.SmokeMaster = &app.SmokeMasterConfig{Listen: receiverListen, Senders: receiverSenders, TLS: receiverTLS, AllowProtocol2HTTP: allowReceiverHTTP}
	}
	if check {
		if _, err := app.LoadLocalMaintenancePauseFromEnvironment(cfg); err != nil {
			return fmt.Errorf("maintenance: %w", err)
		}
		if err := app.ValidatePublicStatusConfigFromEnvironment(cfg); err != nil {
			return fmt.Errorf("public status: %w", err)
		}
		if err := app.ValidateIncidentDiagnostics(cfg); err != nil {
			return fmt.Errorf("incident diagnostics: %w", err)
		}
		fmt.Printf("Supported SmokePing configuration syntax OK: %s\n", smokeConfig)
		return nil
	}
	if command == "stop" || command == "restart" {
		if err := daemon.Stop(cfg.PIDFile, 15*time.Second); err != nil {
			return fmt.Errorf("stop: %w", err)
		}
		if command == "stop" {
			return nil
		}
	}
	if !foreground {
		return startDaemon(home, cfg.RuntimeDir, smokeConfig, filters, masterURL, slaveName, sharedSecret, receiverListen, receiverTLSCert, receiverTLSKey, dashboardListen, dashboardAuthFile, dashboardTLSCert, dashboardTLSKey, metricsListen, metricsAuthFile, metricsTLSCert, metricsTLSKey, receiverSenders, autoAssign, autoConfig, perlBootstrap, quiet, verbose, allowLegacyDynamic, allowSenderHTTP, allowReceiverHTTP, diagnostics)
	}
	if !quiet || verbose || debug {
		closeLogging, err := configureLogging(cfg.Logging)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, closeLogging()) }()
	}
	lock, err := daemon.Acquire(cfg.PIDFile)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, lock.Close()) }()
	if perlBootstrap {
		if err := app.PreflightProbes(ctx, cfg); err != nil {
			return err
		}
		sender, err := smokeping.NewSlaveOutput(ctx, *cfg.SmokeSlave)
		if err != nil {
			return err
		}
		if err := sender.AcceptPerlSenderConfig(perlConfig); err != nil {
			return err
		}
	}
	reloadUnsupported := "distributed SmokePing mode"
	if smokeConfig != "" && !distributed {
		if err := smokeReloadScope(cfg); err == nil {
			return runSmokeReload(ctx, cfg, home, smokeConfig, filters, dashboardTLS, hup, ready, diagnostics)
		} else {
			reloadUnsupported = err.Error()
		}
	}
	if smokeConfig != "" {
		warnUnsupportedReload(reloadUnsupported)
	}
	if smokeConfig == "" && ashtrayReloadScope(cfg) == nil {
		return runAshtrayReload(ctx, cfg, home, dashboardListen, dashboardTLS, hup, ready, diagnostics)
	}
	var listener net.Listener
	if cfg.DashboardOutput != "" {
		listener, err = net.Listen("tcp", cfg.Bind)
		if err != nil {
			return fmt.Errorf("listen %s: %w", cfg.Bind, err)
		}
		defer listener.Close()
		if dashboardTLS != nil {
			listener = tls.NewListener(listener, dashboardTLS)
		}
		fmt.Fprintln(diagnostics, "Go preview dashboard listening on", listener.Addr())
	}
	if verbose || debug {
		fmt.Fprintf(diagnostics, "Go preview starting %d probes\n", len(cfg.Probes)+len(cfg.SmokeDNSProbes)+len(cfg.SmokeQstatProbes)+len(cfg.SmokeIRTTProbes)+len(cfg.SmokeNFSProbes)+len(cfg.SmokeAnotherDNSProbes)+len(cfg.SmokeAnotherSSHProbes)+len(cfg.SmokeSSHProbes)+len(cfg.SmokeEchoPingProbes)+len(cfg.SmokeCurlProbes)+len(cfg.SmokeTCPProbes)+len(cfg.MTRProbes)+len(cfg.CommandProbes)+len(cfg.LogProbes)+len(cfg.CustomProbes))
	}
	if autoConfig || autoAssign {
		fetch := func(ctx context.Context) ([]smokeping.SenderAssignment, error) {
			return smokeping.FetchSenderAssignments(ctx, masterURL, slaveName, sharedSecret)
		}
		if autoAssign {
			return runAutoAssignSender(ctx, cfg, initialAssignments, smokeConfig, slaveName, time.Minute, fetch, ready)
		}
		return runAutoConfigSender(ctx, cfg, initialAssignments, smokeConfig, slaveName, time.Minute, fetch, ready)
	}
	if perlBootstrap {
		fetch := func(ctx context.Context, generation int64) (*smokeping.PerlSenderConfiguration, error) {
			return smokeping.FetchPerlSenderConfigUpdate(ctx, masterURL, slaveName, sharedSecret, generation)
		}
		return runPerlConfigSender(ctx, cfg, perlConfig, smokeConfig, slaveName, time.Minute, fetch, ready)
	}
	if smokeConfig == "" {
		return app.RunReadyReload(ctx, listener, cfg, ready, hup, func() (app.Config, error) {
			return app.LoadConfig(home)
		})
	}
	return app.RunReady(ctx, listener, cfg, ready)
}

func configureLogging(cfg *logging.Config) (func() error, error) {
	if cfg == nil {
		return func() error { return nil }, nil
	}
	manager, err := logging.Open(cfg, os.Stdout, os.Stderr)
	if err != nil {
		return nil, err
	}
	restore := logging.Install(manager)
	return func() error {
		restore()
		return manager.Close()
	}, nil
}

func findConfigHome(candidates []string) (string, error) {
	for _, home := range candidates {
		for _, extension := range []string{"yml", "yaml", "json"} {
			path := filepath.Join(home, "config."+extension)
			if _, err := os.Stat(path); err == nil {
				return home, nil
			} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return "", fmt.Errorf("check configuration %q: %w", path, err)
			}
		}
	}
	return "", fmt.Errorf("no configuration found in %s", strings.Join(candidates, ", "))
}

func startDaemon(home, runtimeDir, smokeConfig string, filters []string, masterURL, slaveName, sharedSecret, receiverListen, receiverTLSCert, receiverTLSKey, dashboardListen, dashboardAuthFile, dashboardTLSCert, dashboardTLSKey, metricsListen, metricsAuthFile, metricsTLSCert, metricsTLSKey string, receiverSenders []app.SmokeMasterSender, autoAssign, autoConfig, perlBootstrap, quiet, verbose, allowLegacyDynamic, allowSenderHTTP, allowReceiverHTTP bool, diagnostics io.Writer) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return err
	}
	logPath := filepath.Join(runtimeDir, "ashtray-go.log")
	logFD, err := unix.Open(logPath, unix.O_APPEND|unix.O_CREAT|unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return fmt.Errorf("open daemon log: %w", err)
	}
	logFile := os.NewFile(uintptr(logFD), logPath)
	defer logFile.Close()
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer read.Close()
	args := []string{"--home", home, "start", "--no-fork"}
	if allowLegacyDynamic {
		args = append(args, "--allow-legacy-dynamic-registration")
	}
	if allowSenderHTTP {
		args = append(args, "--allow-protocol2-http-sender")
	}
	if allowReceiverHTTP {
		args = append(args, "--allow-protocol2-http-receiver")
	}
	if smokeConfig != "" {
		args = append(args, "--smokeping-config", smokeConfig)
	}
	if dashboardListen != "" {
		args = append(args, "--dashboard-listen", dashboardListen)
	}
	if dashboardAuthFile != "" {
		args = append(args, "--dashboard-auth-file", dashboardAuthFile)
	}
	if dashboardTLSCert != "" {
		args = append(args, "--dashboard-tls-cert", dashboardTLSCert, "--dashboard-tls-key", dashboardTLSKey)
	}
	if metricsListen != "" {
		args = append(args, "--metrics-listen", metricsListen)
	}
	if metricsAuthFile != "" {
		args = append(args, "--metrics-auth-file", metricsAuthFile)
	}
	if metricsTLSCert != "" {
		args = append(args, "--metrics-tls-cert", metricsTLSCert, "--metrics-tls-key", metricsTLSKey)
	}
	for _, filter := range filters {
		args = append(args, "--filter", filter)
	}
	if masterURL != "" {
		args = append(args, "--master-url", masterURL, "--slave-name", slaveName, "--shared-secret", sharedSecret)
		if autoAssign {
			args = append(args, "--auto-assign")
		}
		if autoConfig {
			args = append(args, "--auto-config")
		}
		if perlBootstrap {
			args = append(args, "--perl-bootstrap")
		}
	}
	if receiverListen != "" {
		args = append(args, "--receiver-listen", receiverListen)
		if receiverTLSCert != "" {
			args = append(args, "--receiver-tls-cert", receiverTLSCert, "--receiver-tls-key", receiverTLSKey)
		}
		for _, sender := range receiverSenders {
			if sender.SecretFile != "" {
				args = append(args, "--receiver-peer", sender.Name+"="+sender.SecretFile)
			}
		}
	}
	if quiet {
		args = append(args, "--quiet")
	}
	if verbose {
		args = append(args, "--verbose")
	}
	cmd := exec.Command(executable, args...)
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_READY_FD=3")
	cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = logFile, logFile, []*os.File{write}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		write.Close()
		return fmt.Errorf("start daemon: %w", err)
	}
	_ = write.Close()
	lines := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(io.LimitReader(read, 4096)).ReadString('\n')
		lines <- strings.TrimSpace(line)
	}()
	select {
	case line := <-lines:
		if line != "ready" {
			_ = cmd.Wait()
			return fmt.Errorf("daemon startup failed: %s (see %s)", line, logPath)
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("daemon startup timed out (see %s)", logPath)
	}
	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("release daemon process: %w", err)
	}
	fmt.Fprintln(diagnostics, "Go preview daemon started; log:", logPath)
	return nil
}
