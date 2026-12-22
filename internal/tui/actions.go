package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/integrations"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func (m *Model) action(key string) tea.Cmd {
	client := m.client
	if key == "f5" {
		return m.refresh()
	}
	if m.offline {
		if key == "s" || key == "enter" {
			return m.do(m.operation("Local service started.", client.EnsureRunning))
		}
		return nil
	}
	rows := m.filteredRows()
	var selected row
	if m.selection < len(rows) {
		selected = rows[m.selection]
	}
	switch m.view {
	case Overview:
		switch key {
		case "s":
			m.confirm("Stop local service?", "Connected clients will need the service running to send requests.",
				m.operation("Shutdown requested.", func(ctx context.Context) error { return client.Shutdown(ctx, true) }))
		case "r":
			m.confirm("Rotate the local bearer key?", "Update connected clients after rotating this key.",
				m.operation("Local key rotated.", func(ctx context.Context) error { _, err := client.RotateLocalKey(ctx); return err }))
		case "l":
			m.confirm("Show the local bearer key?", "The key will be visible in this terminal. Keep it private.", func() tea.Msg {
				key, err := client.LocalKey(m.ctx)
				return actionResult{detail: key, err: err}
			})
		case "b", "enter":
			if b, ok := selected.payload.(api.BucketStatus); ok {
				m.manualSnapshot(b.Bucket)
			}
		}
	case Keys:
		return m.keyAction(key, selected)
	case Models:
		return m.modelAction(key, selected)
	case Usage:
		switch key {
		case "t":
			m.usageRange = "today"
			return m.onNewView()
		case "m":
			m.usageRange = "month"
			return m.onNewView()
		case "d":
			m.usageRange = "30d"
			return m.onNewView()
		case "b", "enter":
			if b, ok := selected.payload.(api.BucketStatus); ok {
				m.manualSnapshot(b.Bucket)
			}
		}
	case Events:
		if key == "enter" && selected.detail != "" {
			return details(selected.detail)
		}
	case Integrations:
		if item, ok := selected.payload.(api.IntegrationStatus); ok {
			return m.integrationAction(key, item)
		}
	case Updates:
		return m.updateAction(key)
	}
	return nil
}

func (m *Model) keyAction(key string, selected row) tea.Cmd {
	client := m.client
	if key == "n" {
		if len(m.data.status.Buckets) == 0 {
			m.feedback = "Configure a budget bucket before adding an account."
			return nil
		}
		first := m.data.status.Buckets[0].Bucket
		buckets := append([]api.BucketStatus(nil), m.data.status.Buckets...)
		m.form = &form{title: "Add TAMU account", fields: []field{{label: "Account name"}, {label: "Bucket ID", value: first.ID}},
			submit: func(values []string) (tea.Cmd, error) {
				if err := valueRequired(values[0], "Account name"); err != nil {
					return nil, err
				}
				for _, status := range buckets {
					bucket := status.Bucket
					if bucket.ID != values[1] {
						continue
					}
					return m.operation("Account saved.", func(ctx context.Context) error {
						_, err := client.UpsertAccount(ctx, api.Account{OwnerID: bucket.OwnerID,
							BudgetBucketID: bucket.ID, ProviderType: api.ProviderTAMU, Name: values[0],
							BaseURL: "https://chat-api.tamu.ai", UpstreamPrefix: "/openai", Enabled: true,
							Priority: 1, Weight: 1, SupportsStreaming: true})
						return err
					}), nil
				}
				return nil, fmt.Errorf("choose a bucket ID displayed in Overview")
			}}
		return nil
	}
	if key == "r" {
		m.confirm("Rotate local bearer key?", "Every connected client needs the new key after rotation.",
			m.operation("Local bearer key rotated.", func(ctx context.Context) error {
				_, err := client.RotateLocalKey(ctx)
				return err
			}))
		return nil
	}
	switch item := selected.payload.(type) {
	case api.Account:
		switch key {
		case "enter":
			return details(fmt.Sprintf("%s\nID: %s\nOwner: %s\nBudget: %s\nPriority %d  Weight %d  Concurrency %d",
				item.Name, item.ID, item.OwnerID, item.BudgetBucketID, item.Priority, item.Weight, item.MaxConcurrency))
		case "a":
			m.keyForm(item.ID, nil)
		case "e":
			m.accountEdit(item)
		case "p":
			item.Enabled = !item.Enabled
			return m.do(m.operation("Account updated.", func(ctx context.Context) error {
				_, err := client.UpsertAccount(ctx, item)
				return err
			}))
		case "d":
			m.confirm("Remove account "+item.Name+" locally?", "Removes the local account and credentials.\nRevoke upstream keys with the provider.",
				m.operation("Local account removed.", func(ctx context.Context) error { return client.DeleteAccount(ctx, item.ID) }))
		}
	case api.Credential:
		switch key {
		case "enter":
			return details(selected.detail)
		case "x":
			m.keyForm(item.AccountID, &item)
		case "e":
			m.priorityForm(item)
		case "t":
			return m.do(m.operation("Credential test passed.", func(ctx context.Context) error {
				res, err := client.TestCredential(ctx, item.ID)
				if err == nil && !res.OK {
					return fmt.Errorf("credential test failed (HTTP %d)", res.HTTPStatus)
				}
				return err
			}))
		case "p":
			req := credentialRequest(item)
			req.Enabled = !req.Enabled
			return m.do(m.saveKey(req))
		case "d":
			m.confirm("Remove key "+item.Alias+" locally?", "Removes it from the local vault.\nRevoke the upstream key with the provider.",
				m.operation("Local credential removed.", func(ctx context.Context) error { return client.DeleteCredential(ctx, item.ID) }))
		}
	}
	return nil
}

func (m *Model) accountEdit(item api.Account) {
	client := m.client
	m.form = &form{title: "Edit account", fields: []field{
		{label: "Name", value: item.Name}, {label: "Priority", value: strconv.Itoa(item.Priority)},
		{label: "Weight", value: strconv.Itoa(item.Weight)}, {label: "Concurrency", value: strconv.Itoa(item.MaxConcurrency)}},
		submit: func(values []string) (tea.Cmd, error) {
			priority, e1 := strconv.Atoi(values[1])
			weight, e2 := strconv.Atoi(values[2])
			maxActive, e3 := strconv.Atoi(values[3])
			if values[0] == "" || e1 != nil || e2 != nil || e3 != nil || priority < 0 || weight < 1 || maxActive < 0 {
				return nil, fmt.Errorf("enter a name, positive weight and non-negative priority and concurrency")
			}
			next := item
			next.Name, next.Priority, next.Weight, next.MaxConcurrency = values[0], priority, weight, maxActive
			return m.operation("Account updated.", func(ctx context.Context) error {
				_, err := client.UpsertAccount(ctx, next)
				return err
			}), nil
		}}
}

func credentialRequest(c api.Credential) ipc.UpsertCredentialRequest {
	return ipc.UpsertCredentialRequest{ID: c.ID, AccountID: c.AccountID, Alias: c.Alias, Enabled: c.Enabled, Priority: c.Priority}
}

func (m *Model) keyForm(accountID string, item *api.Credential) {
	req := ipc.UpsertCredentialRequest{AccountID: accountID, Priority: 1, Enabled: true}
	title := "Add upstream key"
	if item != nil {
		req, title = credentialRequest(*item), "Replace upstream key"
	}
	m.form = &form{title: title,
		fields: []field{{label: "Alias", value: req.Alias}, {label: "Upstream key", masked: true}},
		submit: func(values []string) (tea.Cmd, error) {
			if values[0] == "" || values[1] == "" || strings.IndexFunc(values[1], func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
				return nil, fmt.Errorf("enter an alias and one nonempty key without whitespace")
			}
			next := req
			next.Alias, next.Secret = values[0], values[1]
			return m.saveKey(next), nil
		}}
}

func (m *Model) saveKey(req ipc.UpsertCredentialRequest) tea.Cmd {
	client := m.client
	return m.operation("Credential saved.", func(ctx context.Context) error {
		_, err := client.UpsertCredential(ctx, req)
		if err != nil {
			return fmt.Errorf("%s", api.RedactSecrets(err.Error(), req.Secret))
		}
		return nil
	})
}

func (m *Model) priorityForm(item api.Credential) {
	m.form = &form{title: "Set credential priority", fields: []field{{label: "Priority", value: strconv.Itoa(item.Priority)}},
		submit: func(values []string) (tea.Cmd, error) {
			priority, err := strconv.Atoi(values[0])
			if err != nil || priority < 0 {
				return nil, fmt.Errorf("priority must be a non-negative integer")
			}
			req := credentialRequest(item)
			req.Priority = priority
			return m.saveKey(req), nil
		}}
}

func (m *Model) manualSnapshot(bucket api.BudgetBucket) {
	client := m.client
	m.form = &form{title: "Manual balance snapshot for " + bucket.Name,
		fields: []field{{label: "Remaining (microdollars, $1 = 1000000)"}, {label: "Captured at (RFC3339)", value: time.Now().UTC().Format(time.RFC3339)}},
		submit: func(values []string) (tea.Cmd, error) {
			balance, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || balance < 0 {
				return nil, fmt.Errorf("enter a non-negative whole number of microdollars")
			}
			at, err := time.Parse(time.RFC3339, values[1])
			if err != nil {
				return nil, fmt.Errorf("capture time must use RFC3339, e.g. 2026-12-22T12:00:00Z")
			}
			return m.operation("Manual balance snapshot saved.", func(ctx context.Context) error {
				_, err := client.RecordSnapshot(ctx, api.BalanceSnapshot{BucketID: bucket.ID, CapturedAt: at,
					ReportedRemainingMicroUSD: balance, Provenance: api.SnapshotManual})
				return err
			}), nil
		}}
}

func (m *Model) modelAction(key string, selected row) tea.Cmd {
	client, ctx := m.client, m.ctx
	switch key {
	case "r":
		return m.do(m.operation("Model discovery refreshed.", func(ctx context.Context) error { _, err := client.ListModels(ctx, true); return err }))
	case "s":
		policy := m.data.routing
		m.form = &form{title: "Set routing strategy",
			fields: []field{{label: "usage_aware, priority or weighted_round_robin", value: string(policy.DefaultStrategy)}},
			submit: func(values []string) (tea.Cmd, error) {
				strategy := api.RoutingStrategy(values[0])
				switch strategy {
				case api.StrategyUsageAware, api.StrategyPriority, api.StrategyWeightedRoundRobin:
				default:
					return nil, fmt.Errorf("choose a listed strategy")
				}
				return m.operation("Routing strategy saved.", func(ctx context.Context) error {
					current, err := client.GetRoutingPolicy(ctx)
					if err != nil {
						return err
					}
					current.DefaultStrategy = strategy
					_, err = client.UpdateRoutingPolicy(ctx, current)
					return err
				}), nil
			}}
	case "enter":
		if model, ok := selected.payload.(api.ModelInfo); ok {
			return m.do(func() tea.Msg {
				out, err := client.SimulateRoute(ctx, api.SimulateRouteRequest{Model: model.ID, Endpoint: "/v1/chat/completions"})
				if err != nil {
					return actionResult{err: err}
				}
				lines := []string{model.ID, "Routing simulation: " + out.Reason}
				if out.Selected != nil {
					lines = append(lines, "Selected: "+out.Selected.AccountName+" / "+out.Selected.CredentialAlias)
				}
				if out.WarningMessage != "" {
					lines = append(lines, out.WarningMessage)
				}
				for _, exclusion := range out.Exclusions {
					lines = append(lines, exclusion.AccountName+": "+exclusion.ReasonCode+" "+exclusion.Detail)
				}
				return actionResult{detail: strings.Join(lines, "\n")}
			})
		}
	}
	return nil
}

func (m *Model) integrationAction(key string, item api.IntegrationStatus) tea.Cmd {
	client, ctx := m.client, m.ctx
	switch key {
	case "enter", "v":
		return m.do(func() tea.Msg {
			r, err := client.VerifyIntegration(ctx, item.ID)
			if err != nil {
				return actionResult{err: err}
			}
			return actionResult{detail: integrationDetails(r)}
		})
	case "i", "p":
		if item.ID != "opencode" && item.ID != "continue" {
			return details(integrations.Snippet(item.ID, m.data.status.InferencePort, ""))
		}
		m.form = &form{title: "Configure " + item.Name, fields: []field{{label: "Model ID (see Models view)"}},
			submit: func(values []string) (tea.Cmd, error) {
				if err := valueRequired(values[0], "Model ID"); err != nil {
					return nil, err
				}
				return func() tea.Msg {
					r, err := client.InstallIntegration(ctx, item.ID, ipc.IntegrationActionRequest{ModelID: values[0], DryRun: key == "p"})
					return actionResult{detail: strings.TrimSpace(r.Message + "\n" + r.Diff), err: err}
				}, nil
			}}
	case "d":
		m.confirm("Disconnect "+item.Name+"?", "TamuMux will remove configuration entries it installed.",
			func() tea.Msg {
				r, err := client.RemoveIntegration(ctx, item.ID, ipc.IntegrationActionRequest{})
				return actionResult{message: r.Message, err: err}
			})
	}
	return nil
}

func integrationDetails(s api.IntegrationStatus) string {
	return fmt.Sprintf("%s\nGateway self-test passed: %t\nClient traffic seen: %t\n%s\n%s",
		s.Name, s.SelfTestPassed, s.ClientTrafficSeen, s.Notes, s.Limitation)
}

func (m *Model) updateAction(key string) tea.Cmd {
	client, ctx := m.client, m.ctx
	switch key {
	case "c", "enter":
		return m.do(func() tea.Msg {
			r, err := client.CheckUpdate(ctx)
			return actionResult{update: &r, message: "Update check finished.", err: err}
		})
	case "a":
		if m.update == nil || !m.update.UpdateAvailable {
			m.feedback = "Check for updates first."
			return nil
		}
		version := m.update.LatestVersion
		m.confirm("Apply update "+version+"?", "The service may restart after the update is staged.", func() tea.Msg {
			r, err := client.ApplyUpdate(ctx, ipc.UpdateApplyRequest{Version: version})
			return actionResult{message: r.Message, err: err}
		})
	case "b":
		m.confirm("Roll back TamuMux?", "Restoring a previous backup can discard changes made since that backup.", func() tea.Msg {
			r, err := client.RollbackUpdate(ctx, ipc.UpdateRollbackRequest{ConfirmDataLoss: true})
			return actionResult{message: r.Message, err: err}
		})
	}
	return nil
}
