// Command smokeinfo reports statistics from SmokePing RRD archives.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

var version = "dev"

const usage = `Usage: smokeinfo [options] CONFIG
  --start TIME       RRDtool start time (default end-24h)
  --end TIME         RRDtool end time (default now)
  --filter PATTERN   Filter target paths
  --mode MODE        plain, recursive, or regexp
  --separator TEXT   Output separator (default ;)
  --format FORMAT    Bounded floating-point format (default %le)
  --no-head          Omit column names
  --rrdtool PATH     RRDtool executable (default rrdtool)
  -h, --help         Show help
  --version          Show version
`

type options struct {
	start, end, filter, mode, separator, format, rrdtool string
	config                                               string
	unknown                                              string
	filterSet, noHead, help, showVersion                 bool
}

var numericFormat = regexp.MustCompile(`^%([-+ #0]*)([0-9]{0,3})(?:\.([0-9]{1,2}))?l?([eEfFgG])$`)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func parseOptions(args []string) (options, error) {
	opt := options{start: "end-24h", end: "now", mode: "plain", separator: ";", format: "%le", rrdtool: "rrdtool"}
	endOptions := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOptions && arg == "--" {
			endOptions = true
			continue
		}
		if endOptions || !strings.HasPrefix(arg, "-") {
			if opt.config != "" {
				return options{}, errors.New("exactly one configuration file is required")
			}
			opt.config = arg
			continue
		}
		if arg == "-h" || arg == "--help" || arg == "--man" {
			opt.help = true
			continue
		}
		if arg == "--version" {
			opt.showVersion = true
			continue
		}
		if arg == "--no-head" {
			opt.noHead = true
			continue
		}
		if arg == "-n" || arg == "--noaction" || arg == "--no-action" {
			return options{}, errors.New(`no-action is not supported`)
		}
		key, value, hasValue := strings.Cut(arg, "=")
		switch key {
		case "--start", "--end", "--filter", "--mode", "--separator", "--format", "--rrdtool":
			if !hasValue {
				i++
				if i == len(args) {
					return options{}, fmt.Errorf("%s requires a value", key)
				}
				value = args[i]
			}
			switch key {
			case "--start":
				opt.start = value
			case "--end":
				opt.end = value
			case "--filter":
				opt.filter, opt.filterSet = value, true
			case "--mode":
				opt.mode = value
			case "--separator":
				opt.separator = value
			case "--format":
				opt.format = value
			case "--rrdtool":
				opt.rrdtool = value
			}
		default:
			return options{}, fmt.Errorf("unsupported option %q", arg)
		}
	}
	if opt.help || opt.showVersion {
		return opt, nil
	}
	if opt.config == "" || opt.start == "" || opt.end == "" || opt.rrdtool == "" ||
		len(opt.separator) > 32 || strings.ContainsAny(opt.separator, "\x00\r\n") {
		return options{}, errors.New("invalid or missing SmokeInfo arguments")
	}
	if opt.mode != "plain" && opt.mode != "recursive" && opt.mode != "regexp" {
		return options{}, fmt.Errorf("invalid filter mode %q", opt.mode)
	}
	match := numericFormat.FindStringSubmatch(opt.format)
	if match == nil {
		return options{}, errors.New("format must be a single bounded floating-point conversion")
	}
	width := 0
	if match[2] != "" {
		width, _ = strconv.Atoi(match[2])
		if width > 128 {
			return options{}, errors.New("format width exceeds 128")
		}
	}
	if match[3] != "" {
		precision, _ := strconv.Atoi(match[3])
		if precision > 15 {
			return options{}, errors.New("format precision exceeds 15")
		}
	}
	opt.format = "%" + match[1] + match[2]
	if match[3] != "" {
		opt.format += "." + match[3]
	} else if match[4] == "g" || match[4] == "G" {
		opt.format += ".6"
	}
	opt.format += match[4]
	opt.unknown = "NaN"
	if width > len(opt.unknown) {
		pad := strings.Repeat(" ", width-len(opt.unknown))
		if strings.Contains(match[1], "-") {
			opt.unknown += pad
		} else if strings.Contains(match[1], "0") {
			opt.unknown = strings.Repeat("0", width-len(opt.unknown)) + opt.unknown
		} else {
			opt.unknown = pad + opt.unknown
		}
	}
	return opt, nil
}

type infoNode struct {
	path  string
	pings int
}

func selectNodes(cfg smokeping.Config, opt options) ([]infoNode, error) {
	var expression *regexp.Regexp
	if opt.filterSet && opt.mode == "regexp" {
		var err error
		expression, err = regexp.Compile(opt.filter)
		if err != nil {
			return nil, fmt.Errorf("invalid filter: %w", err)
		}
	}
	children := make(map[string][]string)
	for _, node := range cfg.TargetNodes {
		parent := path.Dir(node.Path)
		if parent == "." {
			parent = ""
		}
		children[parent] = append(children[parent], node.Path)
	}
	targets := make(map[string]smokeping.Target, len(cfg.Targets))
	for _, target := range cfg.Targets {
		targets[target.Path] = target
	}
	var result []infoNode
	add := func(node infoNode) {
		if opt.filterSet {
			switch opt.mode {
			case "plain":
				if !strings.HasPrefix(node.path, opt.filter) || strings.Contains(strings.TrimPrefix(node.path, opt.filter), "/") {
					return
				}
			case "recursive":
				if !strings.HasPrefix(node.path, opt.filter) {
					return
				}
			case "regexp":
				if !expression.MatchString(node.path) {
					return
				}
			}
		}
		result = append(result, node)
	}
	var visit func(string)
	visit = func(parent string) {
		for _, child := range children[parent] {
			visit(child)
			target, ok := targets[child]
			if !ok || target.Dynamic || strings.Contains(target.Host, "/") {
				continue
			}
			pings := cfg.Pings
			if probe := cfg.Probes[target.Probe]; probe.Pings != 0 {
				pings = probe.Pings
			}
			if target.Pings != 0 {
				pings = target.Pings
			}
			nodePath := "/" + target.Path
			if !target.NoMasterPoll {
				add(infoNode{path: nodePath, pings: pings})
			}
			for _, sender := range target.Slaves {
				add(infoNode{path: nodePath + "~" + sender, pings: pings})
			}
		}
	}
	visit("")
	return result, nil
}

func run(ctx context.Context, args []string, output io.Writer) error {
	opt, err := parseOptions(args)
	if err != nil {
		return err
	}
	if opt.help {
		_, err := io.WriteString(output, usage)
		return err
	}
	if opt.showVersion {
		_, err := fmt.Fprintf(output, "smokeinfo %s\n", version)
		return err
	}
	cfg, err := smokeping.ParseFile(opt.config)
	if err != nil {
		return fmt.Errorf("parse SmokePing config: %w", err)
	}
	nodes, err := selectNodes(cfg, opt)
	if err != nil {
		return err
	}
	if !opt.noHead {
		if _, err := fmt.Fprint(output, "# "+strings.Join([]string{"node_path", "med_avg", "med_min", "med_max", "med_now", "loss_avg", "loss_max", "loss_now"}, opt.separator)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(output); err != nil {
		return err
	}
	var failures []error
	for _, node := range nodes {
		filename := filepath.Join(cfg.DataDir, filepath.FromSlash(strings.TrimPrefix(node.path, "/"))+".rrd")
		stats, err := rrd.GetSmokeInfoStatistics(ctx, opt.rrdtool, filename, opt.start, opt.end, node.pings)
		values := []string{"?", "?", "?", "?", "?", "?", "?"}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", node.path, err))
		} else {
			for i, value := range []float64{stats.MedianAverage, stats.MedianMinimum, stats.MedianMaximum, stats.MedianLast,
				stats.LossAverage, stats.LossMaximum, stats.LossLast} {
				if math.IsNaN(value) {
					values[i] = opt.unknown
				} else {
					values[i] = fmt.Sprintf(opt.format, value)
				}
			}
		}
		if _, err := fmt.Fprintln(output, node.path+opt.separator+strings.Join(values, opt.separator)); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.Join(failures...)
}
