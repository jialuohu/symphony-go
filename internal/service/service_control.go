package service

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const defaultLaunchAgentLabel = "com.jialuohu.symphony"

type launchAgentOptions struct {
	Label     string
	PlistPath string
	Workflow  string
	LogsRoot  string
	Port      int
	EnvFile   string
	Binary    string
}

type launchctlRunner interface {
	Run(context.Context, string, ...string) (string, error)
}

type execLaunchctlRunner struct{}

func (execLaunchctlRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runService(args []string) int {
	return runServiceWithRunner(args, execLaunchctlRunner{}, os.Stdout, os.Stderr)
}

func runServiceWithRunner(args []string, runner launchctlRunner, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "expected service subcommand: install, start, stop, status, uninstall")
		return 2
	}
	command := args[0]
	opts, err := parseServiceOptions(command, args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(stderr, err)
		return 2
	}
	switch command {
	case "install":
		return serviceInstall(opts, stdout, stderr)
	case "start":
		return serviceStart(opts, runner, stdout, stderr)
	case "stop":
		return serviceStop(opts, runner, stdout, stderr)
	case "status":
		return serviceStatus(opts, runner, stdout, stderr)
	case "uninstall":
		return serviceUninstall(opts, runner, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown service subcommand: %s\n", command)
		return 2
	}
}

func parseServiceOptions(command string, args []string) (launchAgentOptions, error) {
	opts := defaultLaunchAgentOptions()
	fs := flag.NewFlagSet("symphony service "+command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.Label, "label", opts.Label, "LaunchAgent label")
	fs.StringVar(&opts.PlistPath, "plist", opts.PlistPath, "LaunchAgent plist path")
	fs.StringVar(&opts.Workflow, "workflow", opts.Workflow, "workflow path")
	fs.StringVar(&opts.LogsRoot, "logs-root", opts.LogsRoot, "logs/state root")
	fs.IntVar(&opts.Port, "port", opts.Port, "loopback HTTP observability port")
	fs.StringVar(&opts.EnvFile, "env-file", opts.EnvFile, "shell env file to source before starting")
	fs.StringVar(&opts.Binary, "binary", opts.Binary, "symphony binary path")
	if err := fs.Parse(args); err != nil {
		return launchAgentOptions{}, err
	}
	if fs.NArg() != 0 {
		return launchAgentOptions{}, fmt.Errorf("unexpected service arguments: %s", strings.Join(fs.Args(), " "))
	}
	opts.PlistPath = expandUserPath(opts.PlistPath)
	opts.Workflow = expandUserPath(opts.Workflow)
	opts.LogsRoot = expandUserPath(opts.LogsRoot)
	opts.EnvFile = expandUserPath(opts.EnvFile)
	opts.Binary = expandUserPath(opts.Binary)
	return opts, nil
}

func defaultLaunchAgentOptions() launchAgentOptions {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "~"
	}
	workflow := "WORKFLOW.md"
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		workflow = filepath.Join(cwd, "WORKFLOW.md")
	}
	return launchAgentOptions{
		Label:     defaultLaunchAgentLabel,
		PlistPath: filepath.Join(home, "Library", "LaunchAgents", defaultLaunchAgentLabel+".plist"),
		Workflow:  workflow,
		LogsRoot:  filepath.Join(home, ".local", "state", "symphony"),
		Port:      4000,
		EnvFile:   filepath.Join(home, ".config", "symphony", "env"),
		Binary:    filepath.Join(home, ".local", "bin", "symphony"),
	}
}

func serviceInstall(opts launchAgentOptions, stdout, stderr io.Writer) int {
	if err := os.MkdirAll(filepath.Dir(opts.PlistPath), 0o755); err != nil {
		fmt.Fprintf(stderr, "create_launchagents_dir: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(opts.LogsRoot, 0o755); err != nil {
		fmt.Fprintf(stderr, "create_logs_root: %v\n", err)
		return 1
	}
	if err := os.WriteFile(opts.PlistPath, []byte(launchAgentPlist(opts)), 0o644); err != nil {
		fmt.Fprintf(stderr, "write_launchagent_plist: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "installed %s\n", opts.PlistPath)
	return 0
}

func serviceStart(opts launchAgentOptions, runner launchctlRunner, stdout, stderr io.Writer) int {
	out, err := runner.Run(context.Background(), "launchctl", "bootstrap", "gui/"+strconv.Itoa(os.Getuid()), opts.PlistPath)
	return serviceLaunchctlResult("started", out, err, stdout, stderr)
}

func serviceStop(opts launchAgentOptions, runner launchctlRunner, stdout, stderr io.Writer) int {
	out, err := runner.Run(context.Background(), "launchctl", "bootout", launchctlServiceTarget(opts.Label))
	return serviceLaunchctlResult("stopped", out, err, stdout, stderr)
}

func serviceStatus(opts launchAgentOptions, runner launchctlRunner, stdout, stderr io.Writer) int {
	out, err := runner.Run(context.Background(), "launchctl", "print", launchctlServiceTarget(opts.Label))
	if out != "" {
		fmt.Fprint(stdout, out)
	}
	if err != nil {
		fmt.Fprintf(stderr, "launchctl status failed: %v\n", err)
		return 1
	}
	return 0
}

func serviceUninstall(opts launchAgentOptions, runner launchctlRunner, stdout, stderr io.Writer) int {
	if out, err := runner.Run(context.Background(), "launchctl", "bootout", launchctlServiceTarget(opts.Label)); err != nil {
		if out != "" {
			fmt.Fprint(stderr, out)
		}
	}
	if err := os.Remove(opts.PlistPath); err != nil && !os.IsNotExist(err) {
		fmt.Fprintf(stderr, "remove_launchagent_plist: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "uninstalled %s\n", opts.PlistPath)
	return 0
}

func serviceLaunchctlResult(action, out string, err error, stdout, stderr io.Writer) int {
	if out != "" {
		fmt.Fprint(stdout, out)
	}
	if err != nil {
		fmt.Fprintf(stderr, "launchctl %s failed: %v\n", action, err)
		return 1
	}
	fmt.Fprintf(stdout, "%s\n", action)
	return 0
}

func launchctlServiceTarget(label string) string {
	return "gui/" + strconv.Itoa(os.Getuid()) + "/" + label
}

func launchAgentPlist(opts launchAgentOptions) string {
	command := "set -a; source " + serviceShellQuote(opts.EnvFile) + "; set +a; exec " +
		serviceShellQuote(opts.Binary) + " --logs-root " + serviceShellQuote(opts.LogsRoot) +
		" --port " + strconv.Itoa(opts.Port) + " " + serviceShellQuote(opts.Workflow)
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + xmlText(opts.Label) + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/zsh</string>
    <string>-lc</string>
    <string>` + xmlText(command) + `</string>
  </array>
  <key>WorkingDirectory</key>
  <string>` + xmlText(filepath.Dir(opts.Workflow)) + `</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>` + xmlText(filepath.Join(opts.LogsRoot, "launchd.out.log")) + `</string>
  <key>StandardErrorPath</key>
  <string>` + xmlText(filepath.Join(opts.LogsRoot, "launchd.err.log")) + `</string>
</dict>
</plist>
`
}

func expandUserPath(path string) string {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err == nil {
			return home
		}
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func serviceShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func xmlText(value string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
	).Replace(value)
}
