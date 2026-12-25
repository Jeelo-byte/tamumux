package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func orderedGroups(groups []api.PoolGroupSummary) []api.PoolGroupSummary {
	ordered := append([]api.PoolGroupSummary(nil), groups...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Owner.ID == "default" && ordered[j].Owner.ID != "default"
	})
	return ordered
}

func poolUsage(spend, limit int64) string {
	return api.FormatMicroUSD(spend) + "/" + displayLimit(limit)
}

func groupRow(group api.PoolGroupSummary, now time.Time) row {
	mode := "Single active key"
	if group.PoolingEnabled {
		mode = "Auto-pooling"
	} else {
		for _, key := range group.Keys {
			if key.IsActive || (group.ActiveCredentialID != "" && group.ActiveCredentialID == key.Credential.ID) {
				mode += " (" + key.Credential.Alias + ")"
				break
			}
		}
	}
	count := fmt.Sprintf("%d keys", len(group.Keys))
	if len(group.Keys) == 1 {
		count = "1 key"
	}
	usage := "Com " + poolUsage(group.Commercial.ObservedSpendMicroUSD, group.Commercial.DailyLimitMicroUSD) +
		" · Host " + poolUsage(group.Hosted.ObservedSpendMicroUSD, group.Hosted.DailyLimitMicroUSD)
	name := group.Owner.Name
	if name == "" {
		name = group.Owner.ID
	}
	if group.Owner.ID == "default" && name == "default" {
		name = "Default"
	}
	line := fmt.Sprintf("[GROUP] %s • %s • %s • %s", name, mode, count, usage)
	if group.LocalKeyMasked != "" {
		line += " • Key " + group.LocalKeyMasked
	}
	lines := []string{name, "Group ID: " + group.Owner.ID, mode + " · " + count, usage}
	if group.LocalKeyMasked != "" {
		lines = append(lines, "Local API key: "+group.LocalKeyMasked)
	}
	for _, key := range group.Keys {
		keyRow := groupKeyRow(group, key, now)
		lines = append(lines, "", keyRow.detail)
	}
	return row{text: line, detail: strings.Join(lines, "\n"), id: "group:" + group.Owner.ID, payload: group}
}

func groupKeyRow(group api.PoolGroupSummary, key api.KeyPoolStatus, now time.Time) row {
	cred := key.Credential
	state := key.EffectiveStatus
	active := key.IsActive || (group.ActiveCredentialID != "" && group.ActiveCredentialID == cred.ID)
	if state == "active" && (group.PoolingEnabled || !active) {
		state = "ready"
	}
	state = strings.ToUpper(strings.ReplaceAll(state, "_", " "))
	last := "unused"
	if cred.LastUsedAt != nil {
		last = max(0, now.Sub(*cred.LastUsedAt)).Truncate(time.Second).String() + " ago"
	}
	usage := func(bucket *api.BucketStatus) string {
		if bucket == nil {
			return "unavailable"
		}
		return poolUsage(bucket.LocalSpendWindowMicroUSD, bucket.Bucket.DailyLimitMicroUSD)
	}
	line := fmt.Sprintf("  [%s] %s (%s) • Com %s • Host %s • %s", state, cred.Alias, cred.ID,
		usage(key.Commercial), usage(key.Hosted), last)
	secondary := key.StatusDetail
	if (state == "COOLDOWN" || state == "RATE LIMITED") && cred.CooldownUntil != nil {
		if secondary != "" {
			secondary += " · "
		}
		secondary += "Retry in " + resetCountdown(*cred.CooldownUntil, now)
	}
	info := fmt.Sprintf("[%s] %s (%s)\nCom %s · Host %s • %s\nGroup ID: %s",
		state, cred.Alias, cred.ID, usage(key.Commercial), usage(key.Hosted), last, key.OwnerID)
	if secondary != "" {
		info += "\n" + secondary
	}
	if cred.LastTestedAt != nil {
		info += "\nLast tested: " + cred.LastTestedAt.Local().Format("Jan 02 15:04")
	}
	if cred.LastErrorCode != "" {
		info += "\nLast error: " + cred.LastErrorCode
	}
	return row{text: line, detail: info, secondary: secondary, payload: key}
}
