package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/integrations"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func (a *app) integration(group string, args []string) error {
	id, op := "", group
	var err error
	if group == "opencode" {
		id = "opencode"
		op, args, err = subcommand(group, args, "install", "status", "remove", "demo")
	} else {
		id, args, err = subcommand(group, args, integrations.ClientIDs()...)
	}
	if err != nil {
		return err
	}
	f := options(group + " " + op)
	var req ipc.IntegrationActionRequest
	var verify, noSyncKey bool
	f.StringVar(&req.ConfigPath, "config", "", "client configuration path")
	if op == "install" || op == "connect" {
		f.StringVar(&req.ModelID, "model", "", "gateway model ID")
		if integrations.FileBacked(id) {
			f.BoolVar(&req.SyncServiceEnv, "sync-env", true, "sync the local bearer key to the client")
			f.BoolVar(&noSyncKey, "no-sync-key", false, "skip local bearer key sync")
			if id == "opencode" {
				f.BoolVar(&req.Adopt, "adopt", false, "adopt and replace an existing tamumux provider block")
			}
		}
	}
	if op != "demo" && op != "status" {
		f.BoolVar(&req.DryRun, "preview", false, "print the proposed configuration changes")
	}
	if op == "status" || op == "connect" {
		f.BoolVar(&verify, "verify", false, "perform a local gateway self-test")
	}
	if _, err := parse(f, args, 0, ""); err != nil {
		return err
	}
	if req.ConfigPath != "" {
		req.ConfigPath, err = filepath.Abs(req.ConfigPath)
		if err != nil {
			return err
		}
	}
	m := integrations.NewManager(a.paths)
	if op == "demo" {
		result, err := integrations.Demo(a.ctx)
		if err != nil {
			return failure(api.ExitRouteFailed, "%v", err)
		}
		return a.emit(result, fmt.Sprintf("OpenCode %s streamed a synthetic response and completed a local read tool round trip.", result.Version))
	}
	if verify {
		status, err := m.VerifyConfig(a.ctx, id, req.ConfigPath)
		if controlErr := a.control(err, api.ExitRouteFailed); controlErr != nil {
			_ = a.emit(status, integrationStatusText(status))
			return controlErr
		}
		return a.emit(status, integrationStatusText(status))
	}
	if op == "status" {
		s, err := m.Status(a.ctx, id, req.ConfigPath)
		if err != nil {
			return err
		}
		if current, err := a.client.Status(a.ctx); err == nil {
			integrations.ObserveTraffic(&s, current.ConfirmedClientSeen)
		}
		return a.emit(s, integrationStatusText(s))
	}

	remove := op == "remove" || op == "disconnect"
	req.SyncServiceEnv = req.SyncServiceEnv && !noSyncKey && !req.DryRun
	online := a.client.Ping(a.ctx) == nil
	if !online && req.SyncServiceEnv {
		if err := a.client.EnsureRunning(a.ctx); err != nil {
			return a.control(err, api.ExitDaemonDown)
		}
		online = true
	}
	action := m.Install
	if remove {
		action = m.Remove
	}
	if online {
		action = a.client.InstallIntegration
		if remove {
			action = a.client.RemoveIntegration
		}
	}
	if !remove && online && (req.ModelID == "" || id == "claude-code") && integrations.FileBacked(id) {
		if models, err := a.client.ListModels(a.ctx, false); err == nil {
			integrations.FillModelSelection(id, &req, models)
		}
	}
	if !req.DryRun && !a.machine {
		preview := req
		preview.DryRun = true
		preview.SyncServiceEnv = false
		change, err := action(a.ctx, id, preview)
		if err != nil {
			return err
		}
		if change.Diff != "" {
			fmt.Fprint(a.errOut, change.Diff)
		}
	}
	result, err := action(a.ctx, id, req)
	if err != nil {
		return err
	}
	message := result.Message
	if req.DryRun && result.Diff != "" {
		message += "\n" + result.Diff
	}
	if result.BackupPath != "" {
		message += "\nBackup: " + result.BackupPath
	}
	return a.emit(result, strings.TrimSpace(message))
}

func (a *app) connections(args []string) error {
	if len(args) > 0 && args[0] == "list" {
		args = args[1:]
	}
	if _, err := parse(options("connections"), args, 0, ""); err != nil {
		return err
	}
	list, err := a.client.ListIntegrations(a.ctx)
	if err != nil {
		list = integrations.NewManager(a.paths).List(a.ctx)
	}
	if status, err := a.client.Status(a.ctx); err == nil {
		for i := range list {
			integrations.ObserveTraffic(&list[i], status.ConfirmedClientSeen)
		}
	}
	lines := make([]string, 0, len(list))
	for _, item := range list {
		lines = append(lines, fmt.Sprintf("%-12s %s  detected=%t configured=%t traffic=%t",
			item.ID, item.Name, item.Detected, item.Configured, item.ClientTrafficSeen))
	}
	return a.emit(list, strings.Join(lines, "\n"))
}

func integrationStatusText(s api.IntegrationStatus) string {
	text := fmt.Sprintf("%s  detected=%t supported=%t configured=%t\nGateway self-test passed: %t\nClient traffic seen: %t",
		s.Name, s.Detected, s.Supported, s.Configured, s.SelfTestPassed, s.ClientTrafficSeen)
	if s.Version != "" {
		text += "\nVersion: " + s.Version
	}
	if s.ConfigPath != "" {
		text += "\nConfig: " + s.ConfigPath
	}
	if s.Notes != "" {
		text += "\n" + s.Notes
	}
	if s.Limitation != "" {
		text += "\n" + s.Limitation
	}
	return text
}

func (a *app) events(args []string) error {
	op, args, err := subcommand("events", args, "list", "follow")
	if err != nil {
		return err
	}
	f := options("events " + op)
	limit := 50
	search := ""
	if op == "list" {
		f.IntVar(&limit, "limit", 50, "maximum number of events")
		f.StringVar(&search, "search", "", "text filter")
	}
	if _, err := parse(f, args, 0, ""); err != nil {
		return err
	}
	if op == "list" {
		if limit < 1 {
			return failure(api.ExitUsage, "limit must be positive")
		}
		items, err := a.client.ListAuditEvents(a.ctx, limit, search)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		var lines []string
		for i := range items {
			item := &items[i]
			item.MessageRedacted = api.RedactSecrets(item.MessageRedacted)
			lines = append(lines, fmt.Sprintf("%s [%s] %s %s", item.Timestamp.Format(time.RFC3339), item.Level, item.Category, item.MessageRedacted))
		}
		return a.emit(items, nonemptyLines(lines, "No matching events."))
	}
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	var outputErr error
	err = a.client.SubscribeEvents(ctx, func(event api.ControlEvent) {
		event.Payload = nil
		event.Summary = api.RedactSecrets(event.Summary)
		if a.machine {
			outputErr = json.NewEncoder(a.out).Encode(event)
		} else {
			_, outputErr = fmt.Fprintf(a.out, "%s %s %s\n", event.Timestamp.Format(time.RFC3339), event.Type, event.Summary)
		}
		if outputErr != nil {
			cancel()
		}
	})
	if outputErr != nil {
		return outputErr
	}
	if a.ctx.Err() != nil {
		return nil
	}
	return a.control(err, api.ExitError)
}

func (a *app) update(args []string) error {
	op, args, err := subcommand("update", args, "check", "apply", "rollback")
	if err != nil {
		return err
	}
	f := options("update " + op)
	var apply ipc.UpdateApplyRequest
	var rollback ipc.UpdateRollbackRequest
	switch op {
	case "apply":
		f.StringVar(&apply.Version, "version-tag", "", "desired release version")
		f.BoolVar(&apply.Force, "force", false, "ask the updater to check again")
	case "rollback":
		f.StringVar(&rollback.BackupDir, "backup", "", "backup directory")
		f.BoolVar(&rollback.ConfirmDataLoss, "confirm-data-loss", false, "allow restoring an older data snapshot")
	}
	if _, err := parse(f, args, 0, ""); err != nil {
		return err
	}
	if op == "check" {
		info, err := a.client.CheckUpdate(a.ctx)
		if err := a.control(err, api.ExitUpdateError); err != nil {
			return err
		}
		text := "Installed version: " + info.CurrentVersion
		if info.LatestVersion != "" {
			text += "\nLatest version: " + info.LatestVersion
		}
		if info.LastFailure != "" {
			text += "\nPrevious update: " + info.LastFailure
		}
		if info.UpdateAvailable {
			text += "\nRun tamumux update apply to update all installed components."
		} else if info.Diagnostic == "" {
			text += "\nTamuMux is up to date."
		}
		if info.Diagnostic != "" {
			text += "\n" + info.Diagnostic
		}
		return a.emit(info, text)
	}
	var result ipc.UpdateActionResult
	if op == "apply" {
		result, err = a.client.ApplyUpdate(a.ctx, apply)
	} else {
		if !rollback.ConfirmDataLoss {
			return failure(api.ExitUsage, "rollback requires --confirm-data-loss because restoring a backup can discard recent changes")
		}
		result, err = a.client.RollbackUpdate(a.ctx, rollback)
	}
	if err := a.control(err, api.ExitUpdateError); err != nil {
		return err
	}
	if err := a.emit(result, result.Message); err != nil {
		return err
	}
	if !result.OK {
		return failure(api.ExitUpdateError, "the updater did not accept the request")
	}
	return nil
}
