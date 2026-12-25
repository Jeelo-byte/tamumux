package tui

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/jeelo-byte/tamumux/internal/api"
)

type row struct {
	text, detail string
	secondary    string
	id           string
	payload      any
}

func (m *Model) filteredRows() []row {
	rows := m.rows()
	query := strings.ToLower(strings.TrimSpace(m.search))
	if query == "" {
		return rows
	}
	var visible []row
	for _, r := range rows {
		if strings.Contains(strings.ToLower(r.text+" "+r.detail), query) {
			visible = append(visible, r)
		}
	}
	return visible
}

func (m *Model) rows() []row {
	if m.offline {
		return nil
	}
	var rows []row
	switch m.view {
	case Overview:
		return m.overviewRows()
	case Keys:
		if len(m.data.groups) > 0 {
			now := time.Now()
			for _, group := range orderedGroups(m.data.groups) {
				rows = append(rows, groupRow(group, now))
				for _, key := range group.Keys {
					rows = append(rows, groupKeyRow(group, key, now))
				}
			}
			return rows
		}
		for _, account := range m.data.accounts {
			state := "PAUSED"
			if account.Enabled {
				state = "ACTIVE"
			}
			caps := "no-tools"
			if account.SupportsTools {
				caps = "tools"
			}
			rows = append(rows, row{
				text:   fmt.Sprintf("[%s] %s • %s • p%d [%s]", state, account.Name, account.BudgetBucketID, account.Priority, caps),
				detail: account.ID + " " + account.OwnerID, payload: account})
			for _, cred := range m.data.keys {
				if cred.AccountID != account.ID {
					continue
				}
				rows = append(rows, credentialRow(cred))
			}
		}
		for _, cred := range m.data.keys {
			found := false
			for _, account := range m.data.accounts {
				if cred.AccountID == account.ID {
					found = true
					break
				}
			}
			if !found {
				rows = append(rows, credentialRow(cred))
			}
		}
	case Models:
		for _, model := range m.data.models {
			flags := []string{string(model.BucketKey)}
			if model.Stale {
				flags = append(flags, "STALE")
			}
			if !model.HasKnownPrice {
				flags = append(flags, "UNPRICED")
			}
			if model.SupportsStreaming {
				flags = append(flags, "stream")
			}
			if model.SupportsTools {
				flags = append(flags, "tools")
			}
			rows = append(rows, row{text: model.ID + "  [" + strings.Join(flags, " · ") + "]", payload: model})
		}
	case Usage:
		for _, bucket := range m.data.usage.Buckets {
			rows = append(rows, budgetRow(bucket))
		}
		for _, item := range m.data.usage.ByModel {
			extra := ""
			if item.InputTokens > 0 && item.CachedTokens > 0 {
				mHit := max(0.0, min(100.0, float64(item.CachedTokens)*100/float64(item.InputTokens)))
				extra = fmt.Sprintf("  cached %.0f%%", mHit)
				if item.CacheSavingsMicroUSD > 0 {
					extra += " (saved " + api.FormatMicroUSD(item.CacheSavingsMicroUSD) + ")"
				}
			}
			rows = append(rows, row{text: fmt.Sprintf("%s  %d requests  %s%s  %d unknown  %d ms avg",
				item.Label, item.Requests, api.FormatMicroUSD(item.KnownCostMicroUSD), extra, item.UnknownCostCount, item.AvgLatencyMs)})
		}
	case Events:
		for _, ev := range m.live {
			line := fmt.Sprintf("%s  %s  %s", ev.Timestamp.Local().Format("15:04:05"), ev.Type, ev.Summary)
			rows = append(rows, row{text: line, detail: line})
		}
		for _, ev := range m.data.events {
			line := fmt.Sprintf("%s  [%s] %s  %s", ev.Timestamp.Local().Format("15:04:05"), strings.ToUpper(ev.Level), ev.Category, ev.MessageRedacted)
			rows = append(rows, row{text: line, detail: line + "\n" + ev.ReasonCode + " " + ev.LocalRequestID})
		}
	case Integrations:
		for _, item := range m.data.clients {
			state := "SETUP"
			if item.Configured {
				state = "CONFIGURED"
			}
			if item.Limitation != "" {
				state = "WARN"
			}
			if item.ClientTrafficSeen {
				state = "TRAFFIC SEEN"
			}
			line := fmt.Sprintf("[%s] %s  %s", state, item.Name, item.Version)
			if item.ID == "opencode" {
				if item.PluginInstalled {
					line += " [plugin]"
				} else {
					line += " [no plugin]"
				}
			}
			rows = append(rows, row{text: line, detail: integrationDetails(item), payload: item})
		}
	}
	return rows
}

func credentialRow(cred api.Credential) row {
	state := strings.ToUpper(string(cred.State))
	if !cred.Enabled {
		state = "DISABLED"
	}
	if state == "" && cred.Enabled {
		state = "ACTIVE"
	}
	last := "unused"
	if cred.LastUsedAt != nil {
		last = cred.LastUsedAt.Local().Format("Jan 02 15:04")
	}
	tested := "never"
	if cred.LastTestedAt != nil {
		tested = cred.LastTestedAt.Local().Format("Jan 02 15:04")
	}
	detail := fmt.Sprintf("Key %s\nID: %s\nAccount: %s\nState: [%s]\nLast use: %s\nLast tested: %s",
		cred.Alias, cred.ID, cred.AccountID, state, last, tested)
	if cred.LastErrorCode != "" {
		detail += "\nLast error: " + cred.LastErrorCode
	}
	return row{text: fmt.Sprintf("  [%s] %s (%s) • p%d • %s", state, cred.Alias, cred.ID, cred.Priority, last),
		detail: detail, payload: cred}
}

func budgetRow(status api.BucketStatus) row {
	state := "ACTIVE"
	switch {
	case status.Bucket.ExhaustedUntil != nil && status.Bucket.ExhaustedUntil.After(time.Now()), status.HardStopped:
		state = "EXHAUSTED"
	case status.WarningTriggered, status.HasUnknownCosts:
		state = "WARN"
	}
	balance := "remaining unknown"
	if status.ProjectedRemainingMicroUSD != nil {
		balance = api.FormatMicroUSD(*status.ProjectedRemainingMicroUSD) + " projected"
	}
	reset := ""
	if !status.ResetAt.IsZero() {
		d := max(0, time.Until(status.ResetAt)).Round(time.Minute)
		reset = "  reset " + d.String()
	}
	return row{text: fmt.Sprintf("[%s] %s  %s / %s  %s%s", state, status.Bucket.Name,
		api.FormatMicroUSD(status.LocalSpendWindowMicroUSD), api.FormatMicroUSD(status.Bucket.DailyLimitMicroUSD), balance, reset),
		detail: status.Bucket.ID + " " + status.EvidenceLabel + " " + status.CoverageLabel, payload: status}
}

const legacyKeysFooter = "a add · n acct · t test · x repl · e edit · p pause · d del · r rot · P pool"

var footer = [...]string{
	"Enter detail · a add · m models · o setup · b snap · l key · r rot · s stop",
	"g new group · a add key · A active · L limits · l local key · r rot · t test · x repl · e rename · p pause · d del · P pool",
	"r refresh · Enter simulate · p set price · y sync prices · s strategy · P pool",
	"t today · m month · d 30 days · b snapshot",
	"Enter details · / filter",
	"i one-click setup · p preview · v verify · c custom · d disconnect",
	"c check · a apply · b rollback",
}

func formatUpdateTag(version string) string {
	v := strings.TrimSpace(version)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if v == "" {
		return ""
	}
	return "v" + v
}

func (m *Model) View() string {
	width, height := max(1, m.size.Width), max(1, m.size.Height)
	running := "[OFFLINE]"
	if !m.offline {
		running = "[ACTIVE]"
	}
	heading := "TamuMux  " + running
	if m.data.status.Profile != "" {
		heading += "  " + m.data.status.Profile
	}
	if m.update != nil && m.update.UpdateAvailable {
		if tag := formatUpdateTag(m.update.LatestVersion); tag != "" {
			heading += "  [UPDATE " + tag + " · U apply]"
		} else {
			heading += "  [UPDATE · U apply]"
		}
	}
	var tabs []string
	for i, label := range tabNames {
		if View(i) == m.view {
			label = "[" + label + "]"
		}
		tabs = append(tabs, label)
	}
	controls := m.controls()
	controlLines := wrapLines(controls, width)
	footerHeight := len(controlLines) + 2
	body := m.body(max(1, height-3-footerHeight))
	content := append([]string{heading, strings.Join(tabs, "  "), ""}, body...)
	for len(content) < height-footerHeight {
		content = append(content, "")
	}
	if len(content) > max(0, height-footerHeight) {
		content = content[:max(0, height-footerHeight)]
	}
	feedback := m.feedback
	if m.searching {
		feedback = "/ " + m.search + "_"
	} else if m.search != "" {
		feedback = "Filter: " + m.search
	}
	content = append(content, feedback)
	content = append(content, controlLines...)
	content = append(content, "Tab switch view · ↑/↓ or j/k move · / search · ? help · q quit")
	if len(content) > height {
		content = content[:height]
	}
	for i, line := range content {
		content[i] = ansi.Truncate(terminalText(line), width, "…")
	}
	if len(content) > 0 && os.Getenv("NO_COLOR") == "" {
		content[0] = lipgloss.NewStyle().Bold(true).Render(content[0])
	}
	return strings.Join(content, "\n")
}

func (m *Model) controls() string {
	switch {
	case m.detail != "":
		return "↑/↓ or j/k scroll · Esc close"
	case m.offline:
		return "Enter or s start service"
	case m.view == Keys && len(m.data.groups) == 0:
		return "g new group · " + legacyKeysFooter
	default:
		return footer[m.view]
	}
}

func terminalText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(value))
}

func (m *Model) body(height int) []string {
	switch {
	case m.dialog != nil:
		width := max(20, m.size.Width)
		lines := append([]string{m.dialog.title, ""}, wrapLines(m.dialog.warning, width)...)
		return append(lines, "", "Enter or y confirm · Esc or n cancel")
	case m.form != nil:
		lines := []string{m.form.title}
		if m.form.note != "" {
			lines = append(lines, wrapLines(m.form.note, max(1, m.size.Width))...)
		}
		lines = append(lines, "")
		for i, f := range m.form.fields {
			cursor := "  "
			if i == m.form.selected {
				cursor = "› "
			}
			value := f.value
			if f.masked {
				value = strings.Repeat("•", len([]rune(value)))
			}
			lines = append(lines, cursor+f.label+": "+value)
		}
		return append(lines, "", "Tab next field · Enter continue/save · Ctrl+U clear · Esc cancel")
	case m.showHelp:
		lines := []string{"Keyboard shortcuts", ""}
		if m.view == Keys {
			lines = append(lines, wrapLines(footer[Keys], max(1, m.size.Width))...)
			if len(m.data.groups) == 0 {
				lines = append(lines, "n new account · e edit account or key priority")
			}
			lines = append(lines, "T test all keys · Enter details or activate key in single-key mode", "")
		}
		return append(lines, "1 - 7             Jump to view", "Tab / Shift+Tab   Next / previous view",
			"↑ / ↓ or k / j    Move selection", "Enter            Open or run selected action",
			"/                Filter the current list", "Esc              Close dialog or clear filter",
			"F5               Refresh the current view", "U                Apply available update",
			"?                Toggle help", "q / Ctrl+C       Quit", "", m.controls())

	case m.detail != "":
		detail := m.detail
		if m.overviewDetail != "" {
			for _, item := range m.overviewRows() {
				if item.id == m.overviewDetail {
					detail = item.detail
					break
				}
			}
		}
		lines := strings.Split(detail, "\n")
		return lines[min(m.detailOffset, len(lines)-1):]
	case m.offline:
		return []string{"Local service is stopped or unavailable.", "", "Press Enter or s to start tamumuxd."}
	}
	var header []string
	empty := "No entries available."
	switch m.view {
	case Overview:
		header = m.overviewHeader()
		empty = "No budget buckets or accounts available."
	case Keys:
		header = []string{"Accounts and keys (1 TAMU key covers Commercial $20/day + Hosted $100/day)"}
		if len(m.data.groups) > 0 {
			header = []string{"Groups / Pools"}
		}
		if m.data.routing.ExperimentalMultiAccountPool {
			header = append(header, "[EXPERIMENTAL POOLING ON]  Multi-account pooling enabled (P to disable)")
		}
		empty = "No accounts yet. Press a to add a TAMU key (sets up both buckets), or n."
	case Models:
		line := fmt.Sprintf("Models (%d) • %s", len(m.data.models), m.data.routing.DefaultStrategy)
		if m.data.routing.ExperimentalMultiAccountPool {
			line += "  [EXPERIMENTAL POOLING ON]"
		}
		header = []string{line}
		empty = "No cached models. Press r to refresh discovery."
	case Usage:
		r := m.data.usage
		hitPct := 0.0
		if r.InputTokens > 0 {
			hitPct = max(0.0, min(100.0, float64(r.CachedTokens)*100/float64(r.InputTokens)))
		}
		header = []string{
			fmt.Sprintf("Usage (%s)  •  %d requests  •  %d failures", m.usageRange, r.TotalRequests, r.TotalFailures),
			fmt.Sprintf("Estimated local cost %s  •  Est. saved %s  •  %d unknown  •  %s",
				api.FormatMicroUSD(r.KnownCostMicroUSD), api.FormatMicroUSD(r.CacheSavingsMicroUSD), r.UnknownCostCount, r.CoverageLabel),
			fmt.Sprintf("Tokens  processed %d  uncached %d  cached %d (%.0f%%)  output %d  reasoning %d",
				r.ProcessedTokens, r.UncachedInputTokens, r.CachedTokens, hitPct, r.OutputTokens, r.ReasoningTokens),
		}
		empty = "No recorded usage."
	case Events:
		header = []string{"Live events and recent activity"}
		empty = "No events yet."
	case Integrations:
		header = []string{"Local client connections"}
	case Updates:
		lines := []string{"Installed version: " + m.data.status.Version}
		if m.update == nil {
			return append(lines, "Press c to check for updates.")
		}
		if m.update.LatestVersion != "" {
			lines = append(lines, "Latest version: "+m.update.LatestVersion)
		}
		if m.update.LastFailure != "" {
			lines = append(lines, strings.Split(ansi.Hardwrap(m.update.LastFailure, max(1, m.size.Width), false), "\n")...)
		}
		if m.update.Diagnostic != "" {
			lines = append(lines, wrapLines(m.update.Diagnostic, m.size.Width)...)
		} else if !m.update.UpdateAvailable && m.update.CurrentVersion != "" {
			lines = append(lines, "TamuMux is up to date.")
		}
		if m.update.CanRollback {
			lines = append(lines, "Rollback available: "+m.update.RollbackVersion)
		}
		if m.update.ReleaseNotes != "" {
			lines = append(lines, strings.Split(m.update.ReleaseNotes, "\n")...)
		}
		return lines
	}
	rows := m.filteredRows()
	if len(rows) == 0 {
		if m.search != "" {
			empty = "No matches."
		}
		return append(header, "", empty)
	}
	room := max(1, height-len(header)-1)
	showSecondary := room > 1
	rowHeight := func(r row) int {
		if r.secondary != "" && showSecondary {
			return 2
		}
		return 1
	}
	start := min(m.selection, len(rows)-1)
	used := rowHeight(rows[start])
	for start > 0 && used+rowHeight(rows[start-1]) <= room {
		start--
		used += rowHeight(rows[start])
	}
	lines := append(header, "")
	for i := start; i < len(rows) && room >= rowHeight(rows[i]); i++ {
		marker := "  "
		if i == m.selection {
			marker = "› "
		}
		lines = append(lines, marker+rows[i].text)
		if rowHeight(rows[i]) == 2 {
			lines = append(lines, "    "+rows[i].secondary)
		}
		room -= rowHeight(rows[i])
	}
	return lines
}

func wrapLines(text string, width int) []string {
	var out []string
	for _, paragraph := range strings.Split(text, "\n") {
		if paragraph == "" || width <= 0 || ansi.StringWidth(paragraph) <= width {
			out = append(out, paragraph)
			continue
		}
		words := strings.Fields(paragraph)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		current := words[0]
		for _, w := range words[1:] {
			if ansi.StringWidth(current)+1+ansi.StringWidth(w) <= width {
				current += " " + w
			} else {
				out = append(out, current)
				current = w
			}
		}
		out = append(out, current)
	}
	return out
}
