// Package cli provides TamuMux's scriptable and interactive entry points.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/integrations"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/tui"
	"github.com/jeelo-byte/tamumux/internal/version"
)

type commandError struct {
	code int
	err  error
}

func (e commandError) Error() string { return e.err.Error() }
func (e commandError) Unwrap() error { return e.err }

func failure(code int, format string, args ...any) error {
	return commandError{code: code, err: fmt.Errorf(format, args...)}
}

type app struct {
	ctx         context.Context
	in          io.Reader
	out, errOut io.Writer
	machine     bool
	paths       config.Paths
	client      *ipc.Client
}

// Run executes a command and returns an api.Exit* constant.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &app{ctx: ctx, in: stdin, out: stdout, errOut: stderr}
	profile, help, showVersion, rest, err := globals(args, &a.machine)
	if err != nil {
		return a.report(err)
	}
	if showVersion {
		return a.report(a.showVersion())
	}
	if help {
		return a.report(a.help(rest))
	}
	a.paths, err = config.ResolvePaths(profile)
	if err != nil {
		return a.report(err)
	}
	a.client = ipc.NewClient(a.paths)
	return a.report(a.dispatch(rest))
}

func globals(args []string, machine *bool) (string, bool, bool, []string, error) {
	var profile string
	var help, version bool
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, equals := strings.Cut(arg, "=")
		switch name {
		case "--key", "-key":
			return "", false, false, nil, failure(api.ExitUsage, "upstream keys are forbidden on command lines; use --key-stdin or the masked terminal prompt")
		case "--profile":
			if !equals {
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "-") {
					return "", false, false, nil, failure(api.ExitUsage, "--profile requires a name")
				}
				value = args[i]
			}
			if value == "" {
				return "", false, false, nil, failure(api.ExitUsage, "--profile requires a name")
			}
			profile = value
		case "--json":
			*machine = true
			if equals {
				parsed, err := strconv.ParseBool(value)
				if err != nil {
					return "", false, false, nil, failure(api.ExitUsage, "--json expects true or false")
				}
				*machine = parsed
			}
		case "--help", "-h":
			help = true
		case "--version":
			version = true
		default:
			rest = append(rest, arg)
		}
	}
	return profile, help, version, rest, nil
}

func (a *app) report(err error) int {
	if err == nil {
		return api.ExitOK
	}
	code := api.ExitError
	var failure commandError
	if errors.As(err, &failure) {
		code = failure.code
	}
	message := api.RedactSecrets(err.Error())
	if a.machine {
		_ = json.NewEncoder(a.errOut).Encode(map[string]any{"error": message, "exit_code": code})
	} else {
		fmt.Fprintln(a.errOut, "tamumux:", message)
	}
	return code
}

func (a *app) emit(value any, human string) error {
	if a.machine || human == "" {
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(value)
	}
	_, err := fmt.Fprintln(a.out, human)
	return err
}

func (a *app) control(err error, fallbackCode int) error {
	if err == nil {
		return nil
	}
	var typed commandError
	if errors.As(err, &typed) {
		return err
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "control api (401)") || strings.Contains(message, "control api (403)") ||
		strings.Contains(message, "vault") || strings.Contains(message, "keychain") ||
		errors.Is(err, os.ErrPermission) {
		fallbackCode = api.ExitAuthVault
	} else if !strings.Contains(message, "control api (") {
		ctx, cancel := context.WithTimeout(a.ctx, time.Second)
		defer cancel()
		if a.client.Ping(ctx) != nil {
			return failure(api.ExitDaemonDown, "local service unavailable for profile %q; run tamumux start", a.paths.Profile)
		}
	}
	return commandError{code: fallbackCode, err: err}
}

func (a *app) dispatch(args []string) error {
	if len(args) == 0 {
		if !a.machine && terminal(a.in) && terminal(a.out) {
			return tui.Run(a.ctx, a.client, a.in, a.out)
		}
		return a.status(true)
	}
	name, args := args[0], args[1:]
	switch name {
	case "owners":
		return a.owners(args)
	case "groups":
		return a.groups(args)
	case "accounts":
		return a.accounts(args)
	case "keys":
		return a.keys(args)
	case "models":
		return a.models(args)
	case "routes":
		return a.routes(args)
	case "limits":
		return a.limits(args)
	case "usage":
		return a.usage(args)
	case "connect", "disconnect", "opencode":
		return a.integration(name, args)
	case "connections":
		return a.connections(args)
	case "events", "logs":
		return a.events(args)
	case "update":
		return a.update(args)
	case "help":
		return a.help(args)
	case "status", "version", "init", "start", "doctor", "stop":
		flags := options(name)
		drain := true
		if name == "stop" {
			flags.BoolVar(&drain, "drain", true, "wait for active requests")
		}
		if _, err := parse(flags, args, 0, ""); err != nil {
			return err
		}
		switch name {
		case "status":
			return a.status(false)
		case "version":
			return a.showVersion()
		case "init":
			return a.init()
		case "start":
			if err := a.client.EnsureRunning(a.ctx); err != nil {
				return failure(api.ExitDaemonDown, "%v", err)
			}
			return a.status(false)
		case "stop":
			if err := a.control(a.client.Shutdown(a.ctx, drain), api.ExitError); err != nil {
				return err
			}
			return a.emit(map[string]bool{"shutdown_requested": true}, "Service shutdown requested.")
		case "doctor":
			report, err := a.client.Doctor(a.ctx)
			if err := a.control(err, api.ExitError); err != nil {
				return err
			}
			if err := a.emit(report, ""); err != nil {
				return err
			}
			if !report.OK {
				return failure(api.ExitError, "one or more diagnostics failed")
			}
			return nil
		}
	}
	return failure(api.ExitUsage, "unknown command %q; run tamumux --help", name)
}

func terminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func (a *app) init() error {
	if err := a.paths.EnsureDirs(); err != nil {
		return err
	}
	_, err := os.Stat(a.paths.ConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		err = config.SaveSettings(a.paths, config.DefaultSettings())
	} else if err == nil {
		_, err = config.LoadSettings(a.paths)
	}
	if err != nil {
		return err
	}
	return a.emit(map[string]string{"profile": a.paths.Profile, "config": a.paths.ConfigFile},
		"Profile "+a.paths.Profile+" is ready. Run tamumux start to launch the service.")
}

func (a *app) status(bare bool) error {
	status, err := a.client.Status(a.ctx)
	if err == nil {
		return a.emit(status, fmt.Sprintf("TamuMux %s is running (%s).\n%s\n%d accounts, %d keys, %d active requests",
			status.Version, a.paths.Profile, status.InferenceURL, status.AccountsCount, status.CredentialsCount, status.ActiveInFlight))
	}
	err = a.control(err, api.ExitError)
	var fail commandError
	if !errors.As(err, &fail) || fail.code != api.ExitDaemonDown {
		return err
	}
	settings, settingsErr := config.LoadSettings(a.paths)
	if settingsErr != nil {
		return settingsErr
	}
	offline := api.ServiceStatus{Profile: a.paths.Profile, Version: version.Version,
		InferencePort: settings.InferencePort, InferenceURL: fmt.Sprintf("http://127.0.0.1:%d/v1", settings.InferencePort)}
	if writeErr := a.emit(offline, "TamuMux is stopped. Run tamumux start or tamumux --help."); writeErr != nil {
		return writeErr
	}
	if bare && !a.machine {
		return nil
	}
	return err
}

func (a *app) showVersion() error {
	v := version.Get()
	return a.emit(v, fmt.Sprintf("TamuMux %s (%s, %s/%s)", v.Version, v.Commit, v.OS, v.Arch))
}

func options(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

func parse(f *flag.FlagSet, args []string, count int, positional string) ([]string, error) {
	var flags, positions []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positions = append(positions, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positions = append(positions, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if item := f.Lookup(name); item != nil && !hasValue {
			boolFlag, isBool := item.Value.(interface{ IsBoolFlag() bool })
			if !isBool || !boolFlag.IsBoolFlag() {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
					return nil, failure(api.ExitUsage, "--%s requires a value", name)
				}
				i++
				flags = append(flags, args[i])
			}
		}
	}
	if err := f.Parse(flags); err != nil {
		return nil, failure(api.ExitUsage, "%v", err)
	}
	if len(positions) != count {
		return nil, failure(api.ExitUsage, "usage: tamumux %s %s [options]", f.Name(), positional)
	}
	return positions, nil
}

func subcommand(group string, args []string, allowed ...string) (string, []string, error) {
	if len(args) != 0 {
		for _, name := range allowed {
			if args[0] == name {
				return name, args[1:], nil
			}
		}
	}
	return "", nil, failure(api.ExitUsage, "usage: tamumux %s <%s>", group, strings.Join(allowed, "|"))
}

var helpText = map[string]string{
	"": `Usage: tamumux [--profile NAME] [--json] COMMAND

Open the terminal dashboard by running tamumux in an interactive terminal.

  init, start, stop, status, doctor, version
  owners, groups, accounts, keys, models, routes, limits, usage
  connections, connect, disconnect, opencode, events, logs, update

Use tamumux COMMAND --help for command help.`,
	"owners":      "owners list | add NAME [--kind individual|org_pool] [--approval-ref REF] [--notes NOTES]",
	"groups":      "groups list | add NAME | rename ID NAME | remove ID --yes | add-key GROUP_ID ALIAS [--key-stdin] [--test] | set-active GROUP_ID CRED_ID | local-key GROUP_ID | rotate-key GROUP_ID --yes | limits GROUP_ID [--commercial DOLLARS] [--hosted DOLLARS] [--warn PCT] [--hard-cap true|false]",
	"accounts":    "accounts list | add NAME --bucket ID [--owner ID] | rename ID NAME | enable ID | pause ID | priority ID NUMBER | remove ID --yes",
	"keys":        "keys list | add ACCOUNT ALIAS [--key-stdin] | test ID | replace ID [--key-stdin] | prioritize ID NUMBER | disable ID | enable ID | remove ID --yes | local-copy | rotate-local --yes",
	"models":      "models list | refresh | price-list | price-sync | price-set MODEL --input MICROUSD --output MICROUSD [--cached MICROUSD] [--bucket KEY] [--source LABEL] | price-reset PRICE_ID",
	"routes":      "routes show | set [--strategy STRATEGY] [--unknown POLICY] [--fallback-consent] [--experimental-pool] | simulate MODEL [--endpoint PATH] [--stream] [--tools]",
	"limits":      "limits show | set BUCKET [--daily-microusd AMOUNT] [--hard] | snapshot BUCKET MICROUSD [--at RFC3339] [--note NOTE]",
	"usage":       "usage show [--range today|month|30d|custom] [--from RFC3339 --to RFC3339] | reconcile BUCKET MICROUSD [--at RFC3339] | export [--format csv|json]",
	"connections": "connections [list] shows local integrations for " + strings.Join(integrations.ClientIDs(), ", "),
	"connect":     "connect <" + strings.Join(integrations.ClientIDs(), "|") + "> [--config PATH] [--model ID] [--adopt] [--preview] [--verify]",
	"disconnect":  "disconnect <" + strings.Join(integrations.ClientIDs(), "|") + "> [--config PATH] [--preview]",
	"opencode":    "opencode install [--config PATH] [--model ID] [--adopt] [--preview] | status [--verify] | remove [--config PATH] [--preview] | demo",
	"events":      "events list [--limit NUMBER] [--search TEXT] | follow",
	"logs":        "logs list [--limit NUMBER] [--search TEXT] | follow",
	"update":      "update check | apply [--version-tag VERSION] [--force] | rollback [--backup DIR] --confirm-data-loss",
	"init":        "init prepares the selected TamuMux profile.",
	"start":       "start launches tamumuxd for the selected profile.",
	"stop":        "stop [--drain=false] requests service shutdown.",
	"status":      "status prints service status and budget metadata.",
	"doctor":      "doctor runs service diagnostics.",
	"version":     "version prints build and platform information.",
}

func (a *app) help(args []string) error {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	help, ok := helpText[name]
	if !ok {
		return failure(api.ExitUsage, "unknown command %q", name)
	}
	return a.emit(map[string]string{"help": help}, help)
}
