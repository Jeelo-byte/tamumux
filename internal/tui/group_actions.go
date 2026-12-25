package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func selectedGroupID(selected row) string {
	switch item := selected.payload.(type) {
	case api.PoolGroupSummary:
		return item.Owner.ID
	case api.KeyPoolStatus:
		return item.OwnerID
	}
	return ""
}

func (m *Model) groupAction(key string, selected row, groupID string) (bool, tea.Cmd) {
	client := m.client
	group, isGroup := selected.payload.(api.PoolGroupSummary)
	item, isKey := selected.payload.(api.KeyPoolStatus)
	if isKey {
		for _, candidate := range m.data.groups {
			if candidate.Owner.ID == groupID {
				group = candidate
				break
			}
		}
	}

	switch key {
	case "enter", "A":
		if isKey && (key == "A" || (group.Owner.ID != "" && !group.PoolingEnabled)) {
			return true, m.do(m.operation("Active key set.", func(ctx context.Context) error {
				return client.SetGroupActiveKey(ctx, groupID, item.Credential.ID)
			}))
		}
		if key == "A" {
			m.feedback = "Select an upstream key to make active."
			return true, nil
		}
		return true, details(selected.detail)
	case "e":
		if isGroup {
			m.groupNameForm(group.Owner)
			return true, nil
		}
	case "L":
		m.groupLimitsForm(groupID, group)
		return true, nil
	case "l":
		m.confirm("Show group local API key?", "The key will be visible in this terminal. Keep it private.", func() tea.Msg {
			localKey, err := client.GroupLocalKey(m.ctx, groupID)
			return actionResult{detail: localKey, err: err}
		})
		return true, nil
	case "r":
		m.confirm("Rotate group local API key?", "Clients using this group will need the new key. The new key will be visible in this terminal.", func() tea.Msg {
			localKey, err := client.RotateGroupLocalKey(m.ctx, groupID)
			return actionResult{message: "Group local API key rotated.", detail: localKey, err: err}
		})
		return true, nil
	case "d":
		if isGroup {
			if groupID == "default" {
				m.feedback = "The Default group cannot be deleted."
				return true, nil
			}
			m.confirm("Delete group "+group.Owner.Name+"?", "Removes the group, its local API key, and its locally saved upstream credentials.",
				m.operation("Group deleted.", func(ctx context.Context) error { return client.DeleteGroup(ctx, groupID) }))
			return true, nil
		}
	}
	return false, nil
}

func (m *Model) groupNameForm(owner api.Owner) {
	title, saved := "New Group / Pool", "Group created."
	if owner.ID != "" {
		title, saved = "Rename Group", "Group renamed."
	}
	m.form = &form{title: title, fields: []field{{label: "Group name", value: owner.Name}},
		submit: func(values []string) (tea.Cmd, error) {
			if err := valueRequired(values[0], "Group name"); err != nil {
				return nil, err
			}
			next := owner
			next.Name = values[0]
			return m.operation(saved, func(ctx context.Context) error {
				_, err := m.client.SaveGroup(ctx, next)
				return err
			}), nil
		}}
}

func (m *Model) addGroupKeyForm(groupID string) {
	m.form = &form{title: "Add API Key", fields: []field{
		{label: "Group ID", value: groupID},
		{label: "Key alias"},
		{label: "Upstream key", masked: true},
	}, submit: func(values []string) (tea.Cmd, error) {
		if err := valueRequired(values[0], "Group ID"); err != nil {
			return nil, err
		}
		if values[1] == "" || values[2] == "" || strings.IndexFunc(values[2], func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
			return nil, fmt.Errorf("enter an alias and one nonempty key without whitespace")
		}
		req := ipc.AddGroupKeyRequest{Alias: values[1], Secret: values[2], TestAfter: true}
		return func() tea.Msg {
			result, err := m.client.AddGroupKey(m.ctx, values[0], req)
			if err != nil {
				return actionResult{err: fmt.Errorf("%s", api.RedactSecrets(err.Error(), req.Secret))}
			}
			switch {
			case result.Test == nil:
				return actionResult{message: "Key saved."}
			case !result.Test.OK:
				return actionResult{message: fmt.Sprintf("Key saved. Test failed (HTTP %d).", result.Test.HTTPStatus)}
			default:
				return actionResult{message: "Key saved and verified."}
			}
		}, nil
	}}
}

func (m *Model) groupLimitsForm(groupID string, group api.PoolGroupSummary) {
	commercial, hosted := group.Commercial.DailyLimitMicroUSD, group.Hosted.DailyLimitMicroUSD
	warn, hard := "", ""
	// Group totals sum per-key limits. Prefill from individual buckets because
	// the limits endpoint applies the supplied values to each bucket.
	commFound, hostFound := false, false
	for _, status := range m.data.status.Buckets {
		bucket := status.Bucket
		if bucket.OwnerID != groupID {
			continue
		}
		switch bucket.BucketKey {
		case api.BucketCommercialCloud:
			if !commFound {
				commercial = bucket.DailyLimitMicroUSD
				warn, hard = strconv.Itoa(bucket.WarnThresholdPct), boolFlag(bucket.HardCapEnabled)
				commFound = true
			}
		case api.BucketTAMUSHosted:
			if !hostFound {
				hosted = bucket.DailyLimitMicroUSD
				hostFound = true
			}
		}
	}
	for _, item := range group.Keys {
		if !commFound && item.Commercial != nil {
			bucket := item.Commercial.Bucket
			commercial = bucket.DailyLimitMicroUSD
			warn, hard = strconv.Itoa(bucket.WarnThresholdPct), boolFlag(bucket.HardCapEnabled)
			commFound = true
		}
		if !hostFound && item.Hosted != nil {
			hosted = item.Hosted.Bucket.DailyLimitMicroUSD
			hostFound = true
		}
	}
	dollars := func(micro int64) string {
		return fmt.Sprintf("%d.%06d", micro/1_000_000, micro%1_000_000)
	}
	m.form = &form{title: "Edit Group Limits", note: "Limits apply to each bucket in this group. Blank warning and hard cap fields keep current settings.",
		fields: []field{
			{label: "Commercial limit ($)", value: dollars(commercial)},
			{label: "TAMUS Hosted limit ($)", value: dollars(hosted)},
			{label: "Warn at (%)", value: warn},
			{label: "Hard cap (yes/no)", value: hard},
		}, submit: func(values []string) (tea.Cmd, error) {
			comm, err := limitMicroUSD(values[0])
			if err != nil {
				return nil, fmt.Errorf("Commercial limit: %w", err)
			}
			host, err := limitMicroUSD(values[1])
			if err != nil {
				return nil, fmt.Errorf("TAMUS Hosted limit: %w", err)
			}
			req := ipc.GroupLimitsUpdate{CommercialDailyLimitMicroUSD: &comm, HostedDailyLimitMicroUSD: &host}
			if values[2] != "" {
				pct, err := strconv.Atoi(values[2])
				if err != nil || pct < 0 || pct > 100 {
					return nil, fmt.Errorf("warning threshold must be an integer from 0 to 100")
				}
				req.WarnThresholdPct = &pct
			}
			if values[3] != "" {
				enabled, err := parseBoolFlag(values[3], "Hard cap")
				if err != nil {
					return nil, err
				}
				req.HardCapEnabled = &enabled
			}
			return m.operation("Group limits updated.", func(ctx context.Context) error {
				return m.client.UpdateGroupLimits(ctx, groupID, req)
			}), nil
		}}
}

func limitMicroUSD(value string) (int64, error) {
	whole, fraction, _ := strings.Cut(value, ".")
	if value == "" || value == "." || len(fraction) > 6 ||
		strings.ContainsFunc(whole+fraction, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, fmt.Errorf("enter a nonnegative dollar amount with at most six decimal places")
	}
	micro, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", 6-len(fraction)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("dollar amount is too large")
	}
	return micro, nil
}
