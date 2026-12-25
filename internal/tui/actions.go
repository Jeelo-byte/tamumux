package tui

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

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
	if key == "U" && m.update != nil && m.update.UpdateAvailable {
		m.promptApplyUpdate()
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
		case "a":
			m.quickAddKey(selected)
		case "m":
			return m.do(func() tea.Msg {
				mods, err := client.ListModels(m.ctx, true)
				if err != nil {
					return actionResult{err: err}
				}
				return actionResult{message: fmt.Sprintf("Refreshed %d model(s).", len(mods))}
			})
		case "o":
			return m.do(func() tea.Msg {
				r, err := client.InstallIntegration(m.ctx, "opencode", ipc.IntegrationActionRequest{SyncServiceEnv: true})
				if err != nil {
					return actionResult{err: err}
				}
				if strings.TrimSpace(r.Diff) != "" {
					return actionResult{message: r.Message, detail: strings.TrimSpace(r.Message + "\n" + r.Diff)}
				}
				return actionResult{message: r.Message}
			})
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
		case "enter":
			if selected.detail != "" {
				m.detail, m.detailOffset = selected.detail, 0
				m.overviewDetail = selected.id
			}
		case "b":
			switch item := selected.payload.(type) {
			case api.BucketStatus:
				m.manualSnapshot(item.Bucket)
			case api.AccountUsageSummary:
				for _, bucket := range m.data.status.Buckets {
					if bucket.Bucket.ID == item.BucketID {
						m.manualSnapshot(bucket.Bucket)
						break
					}
				}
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

func (m *Model) quickAddKey(selected row) {
	if len(m.data.groups) > 0 {
		groupID := selectedGroupID(selected)
		if groupID == "" {
			groupID = "default"
		}
		m.addGroupKeyForm(groupID)
		return
	}
	client := m.client
	if account, ok := selected.payload.(api.AccountUsageSummary); ok {
		m.keyForm(account.AccountID, nil)
		return
	}
	if len(m.data.accounts) > 0 {
		accountID := m.data.accounts[0].ID
		switch item := selected.payload.(type) {
		case api.Account:
			accountID = item.ID
		case api.Credential:
			accountID = item.AccountID
		}
		m.keyForm(accountID, nil)
		return
	}
	if summaries := m.data.status.AccountSummaries; len(summaries) > 0 {
		m.keyForm(summaries[0].AccountID, nil)
		return
	}
	buckets := append([]api.BucketStatus(nil), m.data.status.Buckets...)
	defaultOwner := m.data.status.ActiveOwnerID
	if defaultOwner == "" {
		defaultOwner = "default"
	}
	findBucket := func(key api.BucketKey, id string) (api.BudgetBucket, bool) {
		var fallback api.BudgetBucket
		hasFallback := false
		for _, bs := range buckets {
			if bs.Bucket.BucketKey == key || bs.Bucket.ID == id {
				if bs.Bucket.OwnerID == "" || bs.Bucket.OwnerID == defaultOwner {
					return bs.Bucket, true
				}
				if !hasFallback {
					fallback, hasFallback = bs.Bucket, true
				}
			}
		}
		return fallback, hasFallback
	}
	commercialBkt, hasCommercial := findBucket(api.BucketCommercialCloud, "commercial_cloud")
	hostedBkt, hasHosted := findBucket(api.BucketTAMUSHosted, "tamus_hosted")
	defaultBucket := "both"
	defaultName := "TAMU"
	if len(buckets) > 0 && !(hasCommercial && hasHosted) {
		switch {
		case hasCommercial:
			defaultBucket = commercialBkt.ID
			defaultName = "TAMU Commercial"
		case hasHosted:
			defaultBucket = hostedBkt.ID
			defaultName = "TAMU Hosted"
		default:
			defaultBucket = buckets[0].Bucket.ID
			defaultName = "TAMU Commercial"
		}
	}
	m.form = &form{
		title: "Quick add API key",
		note: "One TAMU key covers Commercial Cloud ($20/day) & TAMUS Hosted ($100/day).\n" +
			"Use \"both\" to set up both budgets with one key, or enter a single bucket ID.",
		fields: []field{
			{label: "Account name", value: defaultName},
			{label: "Bucket ID (both or ID)", value: defaultBucket},
			{label: "Key alias", value: "tamu-primary"},
			{label: "Upstream key", masked: true},
		},
		submit: func(values []string) (tea.Cmd, error) {
			name, bucketID, alias, secret := values[0], values[1], values[2], values[3]
			if err := valueRequired(name, "Account name"); err != nil {
				return nil, err
			}
			if err := valueRequired(bucketID, "Bucket ID"); err != nil {
				return nil, err
			}
			if alias == "" || secret == "" || strings.IndexFunc(secret, func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
				return nil, fmt.Errorf("enter an alias and one nonempty key without whitespace")
			}
			type accountTarget struct {
				ownerID  string
				bucketID string
				name     string
			}
			var targets []accountTarget
			if strings.EqualFold(bucketID, "both") {
				cID, cOwner := "commercial_cloud", defaultOwner
				hID, hOwner := "tamus_hosted", defaultOwner
				if len(buckets) > 0 {
					if !hasCommercial || !hasHosted {
						return nil, fmt.Errorf("both commercial_cloud and tamus_hosted buckets are required for \"both\"")
					}
					cID = commercialBkt.ID
					if commercialBkt.OwnerID != "" {
						cOwner = commercialBkt.OwnerID
					}
					hID = hostedBkt.ID
					if hostedBkt.OwnerID != "" {
						hOwner = hostedBkt.OwnerID
					}
				}
				cName, hName := "TAMU Commercial", "TAMU Hosted"
				if !strings.EqualFold(name, "TAMU") && !strings.EqualFold(name, "TAMU Commercial") && !strings.EqualFold(name, "TAMU Hosted") {
					cName, hName = name+" Commercial", name+" Hosted"
				}
				targets = []accountTarget{
					{ownerID: cOwner, bucketID: cID, name: cName},
					{ownerID: hOwner, bucketID: hID, name: hName},
				}
			} else {
				ownerID := defaultOwner
				resolvedBucketID := bucketID
				if len(buckets) > 0 {
					found := false
					for _, bs := range buckets {
						if bs.Bucket.ID == bucketID {
							ownerID = bs.Bucket.OwnerID
							resolvedBucketID = bs.Bucket.ID
							found = true
							break
						}
					}
					if !found {
						for _, bs := range buckets {
							if string(bs.Bucket.BucketKey) == bucketID && (bs.Bucket.OwnerID == "" || bs.Bucket.OwnerID == defaultOwner) {
								ownerID = bs.Bucket.OwnerID
								resolvedBucketID = bs.Bucket.ID
								found = true
								break
							}
						}
					}
					if !found {
						return nil, fmt.Errorf("choose \"both\" or a bucket ID displayed in Overview")
					}
				}
				targets = []accountTarget{{ownerID: ownerID, bucketID: resolvedBucketID, name: name}}
			}
			return func() tea.Msg {
				reqs := make([]ipc.UpsertCredentialRequest, 0, len(targets))
				for _, target := range targets {
					acc, err := client.UpsertAccount(m.ctx, api.Account{
						OwnerID:           target.ownerID,
						BudgetBucketID:    target.bucketID,
						ProviderType:      api.ProviderTAMU,
						Name:              target.name,
						BaseURL:           "https://chat-api.tamu.ai",
						UpstreamPrefix:    "/openai",
						Enabled:           true,
						Priority:          1,
						Weight:            1,
						SupportsTools:     true,
						SupportsResponses: true,
						SupportsStreaming: true,
					})
					if err != nil {
						return actionResult{err: fmt.Errorf("%s", api.RedactSecrets(err.Error(), secret))}
					}
					reqs = append(reqs, ipc.UpsertCredentialRequest{
						AccountID: acc.ID,
						Alias:     alias,
						Secret:    secret,
						Priority:  1,
						Enabled:   true,
					})
				}
				if len(reqs) == 1 {
					return saveAndVerifyKey(m.ctx, client, reqs[0])
				}
				return saveAndVerifyKeys(m.ctx, client, reqs)
			}, nil
		},
	}
}

func saveAndVerifyKeys(ctx context.Context, client *ipc.Client, reqs []ipc.UpsertCredentialRequest) tea.Msg {
	saved := make([]api.Credential, 0, len(reqs))
	for _, req := range reqs {
		cred, err := client.UpsertCredential(ctx, req)
		if err != nil {
			return actionResult{err: fmt.Errorf("%s", api.RedactSecrets(err.Error(), req.Secret))}
		}
		saved = append(saved, cred)
	}
	alias := saved[0].Alias
	secret := reqs[0].Secret
	var firstRes ipc.TestCredentialResult
	for i, cred := range saved {
		res, terr := client.TestCredential(ctx, cred.ID)
		if terr != nil {
			return actionResult{message: fmt.Sprintf("Key %s saved to both TAMU buckets (test error: %s).", alias, api.RedactSecrets(terr.Error(), secret))}
		}
		if !res.OK {
			return actionResult{message: fmt.Sprintf("Key %s saved to both TAMU buckets (test failed: HTTP %d).", alias, res.HTTPStatus)}
		}
		if i == 0 {
			firstRes = res
		}
	}
	count := firstRes.ModelsCount
	if mods, merr := client.ListModels(ctx, true); merr == nil && len(mods) > 0 {
		count = len(mods)
	}
	return actionResult{message: fmt.Sprintf("Key %s saved to Commercial Cloud & TAMUS Hosted and verified (%d models, %d ms).", alias, count, firstRes.LatencyMs)}
}

func saveAndVerifyKey(ctx context.Context, client *ipc.Client, req ipc.UpsertCredentialRequest) tea.Msg {
	saved, err := client.UpsertCredential(ctx, req)
	if err != nil {
		return actionResult{err: fmt.Errorf("%s", api.RedactSecrets(err.Error(), req.Secret))}
	}
	res, terr := client.TestCredential(ctx, saved.ID)
	if terr != nil {
		return actionResult{message: fmt.Sprintf("Key %s (%s) saved (test error: %s).", saved.Alias, saved.ID, api.RedactSecrets(terr.Error(), req.Secret))}
	}
	if !res.OK {
		return actionResult{message: fmt.Sprintf("Key %s (%s) saved (test failed: HTTP %d).", saved.Alias, saved.ID, res.HTTPStatus)}
	}
	count := res.ModelsCount
	if mods, merr := client.ListModels(ctx, true); merr == nil && len(mods) > 0 {
		count = len(mods)
	}
	return actionResult{message: fmt.Sprintf("Key %s (%s) saved & verified (%d models, %d ms).", saved.Alias, saved.ID, count, res.LatencyMs)}
}

func (m *Model) testKeysBatch(accountID string) tea.Cmd {
	client, ctx := m.client, m.ctx
	keys := append([]api.Credential(nil), m.data.keys...)
	return m.do(func() tea.Msg {
		total, passed, failed := 0, 0, 0
		for _, c := range keys {
			if accountID != "" && c.AccountID != accountID {
				continue
			}
			if !c.Enabled || !c.HasSecret {
				continue
			}
			total++
			res, err := client.TestCredential(ctx, c.ID)
			if err == nil && res.OK {
				passed++
			} else {
				failed++
			}
		}
		if total == 0 {
			return actionResult{message: "No enabled keys with secrets to test."}
		}
		return actionResult{message: fmt.Sprintf("Tested %d key(s): %d passed, %d failed.", total, passed, failed)}
	})
}

func (m *Model) keyAction(key string, selected row) tea.Cmd {
	client := m.client
	switch key {
	case "g":
		m.groupNameForm(api.Owner{Kind: api.OwnerIndividual})
		return nil
	case "a":
		m.quickAddKey(selected)
		return nil
	}
	if groupID := selectedGroupID(selected); groupID != "" {
		if handled, cmd := m.groupAction(key, selected, groupID); handled {
			return cmd
		}
	} else if len(m.data.groups) > 0 && (key == "l" || key == "r" || key == "L" || key == "A") {
		m.feedback = "Select a group or key first."
		return nil
	}
	groupKey, isGroupKey := selected.payload.(api.KeyPoolStatus)
	if isGroupKey {
		selected.payload = groupKey.Credential
	}
	switch key {
	case "T":
		return m.testKeysBatch("")
	case "P":
		return m.toggleExperimentalPooling()
	case "l":
		m.confirm("Show the local bearer key?", "The key will be visible in this terminal. Keep it private.", func() tea.Msg {
			localKey, err := client.LocalKey(m.ctx)
			return actionResult{detail: localKey, err: err}
		})
		return nil
	case "n":
		if len(m.data.status.Buckets) == 0 {
			m.feedback = "Configure a budget bucket before adding an account."
			return nil
		}
		first := m.data.status.Buckets[0].Bucket
		buckets := append([]api.BucketStatus(nil), m.data.status.Buckets...)
		m.form = &form{title: "Add account", fields: []field{
			{label: "Account name"},
			{label: "Bucket ID", value: first.ID},
			{label: "Provider (tamu/openai_compatible)", value: string(api.ProviderTAMU)},
			{label: "Base URL", value: "https://chat-api.tamu.ai"},
			{label: "Prefix", value: "/openai"},
			{label: "Optional key alias"},
			{label: "Optional API key", masked: true},
		},
			submit: func(values []string) (tea.Cmd, error) {
				if err := valueRequired(values[0], "Account name"); err != nil {
					return nil, err
				}
				provider := api.ProviderType(strings.ToLower(values[2]))
				if provider != api.ProviderTAMU && provider != api.ProviderOpenAICompatible {
					return nil, fmt.Errorf("provider must be tamu or openai_compatible")
				}
				if err := valueRequired(values[3], "Base URL"); err != nil {
					return nil, err
				}
				if err := valueRequired(values[4], "Prefix"); err != nil {
					return nil, err
				}
				optionalSecret := values[6]
				if optionalSecret != "" && strings.IndexFunc(optionalSecret, func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
					return nil, fmt.Errorf("supply one nonempty key without whitespace")
				}
				for _, status := range buckets {
					bucket := status.Bucket
					if bucket.ID != values[1] {
						continue
					}
					alias := values[5]
					if alias == "" {
						alias = "primary"
					}
					return func() tea.Msg {
						acc, err := client.UpsertAccount(m.ctx, api.Account{
							OwnerID:           bucket.OwnerID,
							BudgetBucketID:    bucket.ID,
							ProviderType:      provider,
							Name:              values[0],
							BaseURL:           values[3],
							UpstreamPrefix:    values[4],
							Enabled:           true,
							Priority:          1,
							Weight:            1,
							SupportsTools:     true,
							SupportsResponses: true,
							SupportsStreaming: true,
						})
						if err != nil {
							return actionResult{err: fmt.Errorf("%s", api.RedactSecrets(err.Error(), optionalSecret))}
						}
						if optionalSecret == "" {
							return actionResult{message: "Account saved."}
						}
						return saveAndVerifyKey(m.ctx, client, ipc.UpsertCredentialRequest{
							AccountID: acc.ID,
							Alias:     alias,
							Secret:    optionalSecret,
							Priority:  1,
							Enabled:   true,
						})
					}, nil
				}
				return nil, fmt.Errorf("choose a bucket ID displayed in Overview")
			}}
		return nil
	case "r":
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
			return details(fmt.Sprintf("%s\nID: %s\nOwner: %s\nBudget: %s\nPriority %d  Weight %d  Concurrency %d\nTools: %t  Responses: %t  Streaming: %t",
				item.Name, item.ID, item.OwnerID, item.BudgetBucketID, item.Priority, item.Weight, item.MaxConcurrency,
				item.SupportsTools, item.SupportsResponses, item.SupportsStreaming))
		case "e":
			m.accountEdit(item)
		case "t":
			return m.testKeysBatch(item.ID)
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
			return m.do(func() tea.Msg {
				res, err := client.TestCredential(m.ctx, item.ID)
				if err != nil {
					return actionResult{err: err}
				}
				if !res.OK {
					return actionResult{err: fmt.Errorf("credential test failed (HTTP %d)", res.HTTPStatus)}
				}
				return actionResult{message: fmt.Sprintf("Key %s OK (%d models, %d ms).", item.Alias, res.ModelsCount, res.LatencyMs)}
			})
		case "p":
			req := credentialRequest(item)
			req.Enabled = !req.Enabled
			return m.do(m.saveKey(req))
		case "d":
			warning := "Removes it from the local vault.\nRevoke the upstream key with the provider."
			if isGroupKey {
				warning = "Removes it from the local vault. The upstream key remains valid at TAMU until you revoke it there."
			}
			m.confirm("Remove key "+item.Alias+" locally?", warning,
				m.operation("Local credential removed.", func(ctx context.Context) error { return client.DeleteCredential(ctx, item.ID) }))
		}
	}
	return nil
}

func boolFlag(v bool) string {
	if v {
		return "y"
	}
	return "n"
}

func parseBoolFlag(raw string, label string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "y", "yes", "true", "1":
		return true, nil
	case "n", "no", "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be y or n", label)
	}
}

func (m *Model) accountEdit(item api.Account) {
	client := m.client
	m.form = &form{title: "Edit account", fields: []field{
		{label: "Name", value: item.Name}, {label: "Priority", value: strconv.Itoa(item.Priority)},
		{label: "Weight", value: strconv.Itoa(item.Weight)}, {label: "Concurrency", value: strconv.Itoa(item.MaxConcurrency)},
		{label: "Tools (y/n)", value: boolFlag(item.SupportsTools)},
		{label: "Responses (y/n)", value: boolFlag(item.SupportsResponses)}},
		submit: func(values []string) (tea.Cmd, error) {
			priority, e1 := strconv.Atoi(values[1])
			weight, e2 := strconv.Atoi(values[2])
			maxActive, e3 := strconv.Atoi(values[3])
			tools, e4 := parseBoolFlag(values[4], "Tools")
			responses, e5 := parseBoolFlag(values[5], "Responses")
			if values[0] == "" || e1 != nil || e2 != nil || e3 != nil || priority < 0 || weight < 1 || maxActive < 0 {
				return nil, fmt.Errorf("enter a name, positive weight and non-negative priority and concurrency")
			}
			if e4 != nil {
				return nil, e4
			}
			if e5 != nil {
				return nil, e5
			}
			next := item
			next.Name, next.Priority, next.Weight, next.MaxConcurrency = values[0], priority, weight, maxActive
			next.SupportsTools, next.SupportsResponses = tools, responses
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
	client, ctx := m.client, m.ctx
	m.form = &form{title: title,
		fields: []field{{label: "Alias", value: req.Alias}, {label: "Upstream key", masked: true}},
		submit: func(values []string) (tea.Cmd, error) {
			if values[0] == "" || values[1] == "" || strings.IndexFunc(values[1], func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
				return nil, fmt.Errorf("enter an alias and one nonempty key without whitespace")
			}
			next := req
			next.Alias, next.Secret = values[0], values[1]
			return func() tea.Msg {
				return saveAndVerifyKey(ctx, client, next)
			}, nil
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
		return m.do(func() tea.Msg {
			mods, err := client.ListModels(ctx, true)
			if err != nil {
				return actionResult{err: err}
			}
			return actionResult{message: fmt.Sprintf("Refreshed %d model(s).", len(mods))}
		})
	case "y":
		return m.do(func() tea.Msg {
			st, err := client.SyncPricingCatalog(ctx)
			if err != nil {
				return actionResult{err: err}
			}
			if st.SourceURL == "disabled" {
				return actionResult{message: "Online pricing catalog sync is disabled."}
			}
			return actionResult{message: fmt.Sprintf("Synced %d online model prices.", st.SyncedCount)}
		})
	case "p":
		if model, ok := selected.payload.(api.ModelInfo); ok {
			m.form = &form{
				title: "Set price for " + model.ID,
				fields: []field{
					{label: "Input microUSD per MTok"},
					{label: "Output microUSD per MTok"},
				},
				submit: func(values []string) (tea.Cmd, error) {
					inRate, err1 := strconv.ParseInt(values[0], 10, 64)
					outRate, err2 := strconv.ParseInt(values[1], 10, 64)
					if err1 != nil || err2 != nil || inRate < 0 || outRate < 0 {
						return nil, fmt.Errorf("enter non-negative whole microdollar rates")
					}
					return m.operation("Model price saved.", func(ctx context.Context) error {
						_, err := client.UpsertModelPrice(ctx, api.ModelPrice{
							ModelID:               model.ID,
							BucketKey:             model.BucketKey,
							InputMicroUSDPerMTok:  inRate,
							OutputMicroUSDPerMTok: outRate,
							SourceLabel:           "manual",
						})
						return err
					}), nil
				},
			}
		}
	case "P":
		return m.toggleExperimentalPooling()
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
				out, err := client.SimulateRoute(ctx, api.SimulateRouteRequest{
					Model:      model.ID,
					Endpoint:   "/v1/chat/completions",
					Stream:     true,
					NeedsTools: true,
				})
				if err != nil {
					return actionResult{err: err}
				}
				lines := []string{model.ID, "Routing simulation: " + out.Reason}
				if out.Selected != nil {
					lines = append(lines, "Selected: "+out.Selected.AccountName+" / "+out.Selected.CredentialAlias)
				}
				for _, cand := range out.Candidates {
					lines = append(lines, fmt.Sprintf("  %s/%s score=%.3f p%d w%d", cand.AccountName, cand.CredentialAlias, cand.Score, cand.Priority, cand.Weight))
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
	fileBacked := integrations.FileBacked(item.ID)
	snippet := integrations.Snippet(item.ID, m.data.status.InferencePort, "")
	install := func(req ipc.IntegrationActionRequest) tea.Cmd {
		return func() tea.Msg {
			r, err := client.InstallIntegration(ctx, item.ID, req)
			if err != nil {
				return actionResult{err: err}
			}
			var detail string
			if req.DryRun || strings.TrimSpace(r.Diff) != "" || strings.ContainsRune(r.Message, '\n') {
				detail = strings.TrimSpace(r.Message + "\n" + r.Diff)
			}
			message, _, _ := strings.Cut(r.Message, "\n")
			return actionResult{message: message, detail: detail}
		}
	}
	switch key {
	case "enter", "v":
		if key == "enter" && !fileBacked {
			return details(item.Name + "\n" + snippet)
		}
		return m.do(func() tea.Msg {
			r, err := client.VerifyIntegration(ctx, item.ID)
			if err != nil {
				return actionResult{err: err}
			}
			detail := integrationDetails(r)
			if !fileBacked {
				detail += "\n\n" + snippet
			}
			return actionResult{detail: detail}
		})
	case "i", "p":
		if !fileBacked {
			return details(item.Name + "\n" + snippet)
		}
		req := ipc.IntegrationActionRequest{DryRun: key == "p", SyncServiceEnv: key == "i" && item.ID == "opencode"}
		integrations.FillModelSelection(item.ID, &req, m.data.models)
		return m.do(install(req))
	case "c":
		if !fileBacked {
			return details(item.Name + "\n" + snippet)
		}
		m.form = &form{title: "Configure " + item.Name, fields: []field{{label: "Model ID (see Models view)"}},
			submit: func(values []string) (tea.Cmd, error) {
				if err := valueRequired(values[0], "Model ID"); err != nil {
					return nil, err
				}
				return install(ipc.IntegrationActionRequest{ModelID: values[0], SyncServiceEnv: item.ID == "opencode"}), nil
			}}
	case "d":
		if !fileBacked {
			return details("Remove the local connection in " + item.Name + " settings.")
		}
		m.confirm("Disconnect "+item.Name+"?", "TamuMux will remove configuration entries it installed.",
			func() tea.Msg {
				r, err := client.RemoveIntegration(ctx, item.ID, ipc.IntegrationActionRequest{})
				return actionResult{message: r.Message, err: err}
			})
	}
	return nil
}

func integrationDetails(s api.IntegrationStatus) string {
	lines := []string{s.Name}
	if s.Version != "" {
		lines = append(lines, "Version: "+s.Version)
	}
	if s.ConfigPath != "" {
		lines = append(lines, "Config: "+s.ConfigPath)
	}
	if s.ID == "opencode" {
		lines = append(lines, fmt.Sprintf("Plugin installed: %t", s.PluginInstalled))
		if s.PluginPath != "" {
			lines = append(lines, "Plugin path: "+s.PluginPath)
		}
	}
	lines = append(lines,
		fmt.Sprintf("Gateway self-test passed: %t", s.SelfTestPassed),
		fmt.Sprintf("Client traffic seen: %t", s.ClientTrafficSeen),
	)
	if s.Notes != "" {
		lines = append(lines, s.Notes)
	}
	if s.Limitation != "" {
		lines = append(lines, s.Limitation)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) toggleExperimentalPooling() tea.Cmd {
	client := m.client
	if m.data.routing.ExperimentalMultiAccountPool {
		return m.do(m.operation("Experimental multi-account pooling disabled.", func(ctx context.Context) error {
			current, err := client.GetRoutingPolicy(ctx)
			if err != nil {
				return err
			}
			current.ExperimentalMultiAccountPool = false
			_, err = client.UpdateRoutingPolicy(ctx, current)
			return err
		}))
	}
	m.confirm(
		"Enable Experimental Multi-Account Pooling?",
		"Experimental feature: allows pooling and swapping across multiple TAMU accounts/API keys simultaneously. Sharing or pooling keys across multiple Texas A&M accounts may violate TAMU AI acceptable-use policies. You are responsible for policy compliance.",
		m.operation("Experimental multi-account pooling enabled.", func(ctx context.Context) error {
			current, err := client.GetRoutingPolicy(ctx)
			if err != nil {
				return err
			}
			current.ExperimentalMultiAccountPool = true
			_, err = client.UpdateRoutingPolicy(ctx, current)
			return err
		}),
	)
	return nil
}

func (m *Model) promptApplyUpdate() {
	client, ctx := m.client, m.ctx
	width := max(1, m.size.Width)
	version := m.update.LatestVersion
	title := "Apply update " + version + "?"
	if strings.TrimSpace(version) == "" {
		title = "Apply available update?"
	}
	warning := "TamuMux will verify the signed download, back up your data, update the service, CLI/TUI, updater and bundled desktop app together, then restart the service."
	exitForSetup := runtime.GOOS == "windows" && (m.update.PackageManager == "inno" || m.update.PackageManager == "winget")
	if exitForSetup {
		warning += " This terminal dashboard will close for Setup. Run tamumux again when it finishes."
	}
	if m.update.ManagedExternally {
		warning += " " + m.update.Diagnostic
	}
	m.confirm(
		title,
		warning,
		func() tea.Msg {
			r, err := client.ApplyUpdate(ctx, ipc.UpdateApplyRequest{Version: version})
			if err != nil {
				return actionResult{message: "Update failed. See details above.", detail: ansi.Hardwrap(api.RedactSecrets(err.Error()), width, false)}
			}
			if !r.OK {
				return actionResult{message: "Update could not start.", detail: ansi.Hardwrap(r.Warning+" "+r.Message, width, false)}
			}
			if exitForSetup && r.RestartPending {
				return tea.Quit()
			}
			return actionResult{message: r.Message, update: &api.UpdateCheckResult{LatestVersion: version}}
		},
	)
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
		m.promptApplyUpdate()
	case "b":
		m.confirm("Roll back TamuMux?", "Restoring a previous backup can discard changes made since that backup.", func() tea.Msg {
			r, err := client.RollbackUpdate(ctx, ipc.UpdateRollbackRequest{ConfirmDataLoss: true})
			return actionResult{message: r.Message, err: err}
		})
	}
	return nil
}
