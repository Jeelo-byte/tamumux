// Package tui implements TamuMux's keyboard dashboard.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	bindings "github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/integrations"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

type View int

const (
	Overview View = iota
	Keys
	Models
	Usage
	Events
	Integrations
	Updates
	viewCount
)

var tabNames = [...]string{"Overview", "Keys", "Models", "Usage", "Events", "Integrations", "Updates"}

var nav = struct {
	up, down, next, previous bindings.Binding
}{
	bindings.NewBinding(bindings.WithKeys("up", "k")),
	bindings.NewBinding(bindings.WithKeys("down", "j")),
	bindings.NewBinding(bindings.WithKeys("tab", "right")),
	bindings.NewBinding(bindings.WithKeys("shift+tab", "left")),
}

type viewData struct {
	status   api.ServiceStatus
	groups   []api.PoolGroupSummary
	accounts []api.Account
	keys     []api.Credential
	models   []api.ModelInfo
	routing  api.RoutingPolicy
	usage    api.UsageReport
	events   []api.AuditEvent
	clients  []api.IntegrationStatus
}

type loaded struct {
	view      View
	rangeName string
	data      viewData
	offline   bool
	err       error
}
type heartbeat struct{}
type liveEvent api.ControlEvent
type streamEnded struct{}
type actionResult struct {
	message string
	detail  string
	err     error
	update  *api.UpdateCheckResult
}
type autoUpdateResult struct {
	update *api.UpdateCheckResult
}

type field struct {
	label, value string
	masked       bool
}

type form struct {
	title    string
	note     string
	fields   []field
	selected int
	submit   func([]string) (tea.Cmd, error)
}

type confirmation struct {
	title, warning string
	accept         tea.Cmd
}

// Model implements the Bubble Tea model for the keyboard dashboard.
type Model struct {
	ctx                                       context.Context
	client                                    *ipc.Client
	view                                      View
	size                                      tea.WindowSizeMsg
	data                                      viewData
	usageRange                                string
	selection                                 int
	search                                    string
	searching                                 bool
	showHelp                                  bool
	dialog                                    *confirmation
	form                                      *form
	detail                                    string
	detailOffset                              int
	overviewDetail                            string
	feedback                                  string
	update                                    *api.UpdateCheckResult
	autoUpdateChecked                         bool
	live                                      []api.ControlEvent
	incoming                                  chan api.ControlEvent
	streamOpen                                bool
	refreshing, refreshPending, busy, offline bool
}

func New(ctx context.Context, client *ipc.Client) *Model {
	return &Model{
		ctx: ctx, client: client, usageRange: "today",
		size:    tea.WindowSizeMsg{Width: 80, Height: 24},
		offline: true, incoming: make(chan api.ControlEvent, 1),
	}
}

func Run(ctx context.Context, client *ipc.Client, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	program := tea.NewProgram(New(ctx, client), tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithAltScreen())
	_, err := program.Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func (m *Model) Init() tea.Cmd {
	m.streamOpen = true
	return tea.Batch(m.refresh(), m.stream(), m.nextEvent(), tick())
}

func tick() tea.Cmd {
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return heartbeat{} })
}

func (m *Model) stream() tea.Cmd {
	ctx, client, events := m.ctx, m.client, m.incoming
	return func() tea.Msg {
		_ = client.SubscribeEvents(ctx, func(ev api.ControlEvent) {
			ev.Payload = nil
			select {
			case events <- ev:
			default:
			}
		})
		return streamEnded{}
	}
}

func (m *Model) nextEvent() tea.Cmd {
	ctx, events := m.ctx, m.incoming
	return func() tea.Msg {
		select {
		case event := <-events:
			return liveEvent(event)
		case <-ctx.Done():
			return nil
		}
	}
}

func (m *Model) refresh() tea.Cmd {
	if m.refreshing {
		m.refreshPending = true
		return nil
	}
	m.refreshing = true
	client, ctx, view, rangeName := m.client, m.ctx, m.view, m.usageRange
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		msg := loaded{view: view, rangeName: rangeName}
		d := &msg.data
		d.status, msg.err = client.Status(ctx)
		if msg.err != nil {
			msg.offline = true
			return msg
		}
		if view == Overview || view == Keys {
			groups, err := client.ListGroups(ctx)
			d.groups = groups
			if err != nil || len(groups) == 0 {
				d.groups = d.status.Groups
			}
		}
		switch view {
		case Overview:
			d.accounts, _ = client.ListAccounts(ctx)
			d.routing, _ = client.GetRoutingPolicy(ctx)
		case Keys:
			if len(d.groups) == 0 {
				d.accounts, msg.err = client.ListAccounts(ctx)
				if msg.err == nil {
					d.keys, msg.err = client.ListCredentials(ctx)
				}
			}
			d.routing, _ = client.GetRoutingPolicy(ctx)
		case Models:
			d.models, msg.err = client.ListModels(ctx, false)
			if msg.err == nil {
				d.routing, msg.err = client.GetRoutingPolicy(ctx)
			}
		case Usage:
			d.usage, msg.err = client.UsageReport(ctx, api.UsageQuery{Range: rangeName})
		case Events:
			d.events, msg.err = client.ListAuditEvents(ctx, 100, "")
		case Integrations:
			d.clients, msg.err = client.ListIntegrations(ctx)
			for i := range d.clients {
				integrations.ObserveTraffic(&d.clients[i], d.status.ConfirmedClientSeen)
			}
			d.models, _ = client.ListModels(ctx, false)
		}
		return msg
	}
}

func (m *Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.size = msg
	case loaded:
		m.refreshing = false
		m.offline = msg.offline
		var cmds []tea.Cmd
		if !msg.offline {
			if old := m.data.status.Version; old != "" && old != msg.data.status.Version {
				m.update = nil
				m.feedback = "Service updated to " + msg.data.status.Version + ". Reopen tamumux to load the new dashboard."
			}
			m.data.status = msg.data.status
			if msg.view == m.view && msg.rangeName == m.usageRange && msg.err == nil {
				m.data = msg.data
				m.clampSelection()
			}
			if msg.err != nil {
				m.feedback = api.RedactSecrets(msg.err.Error())
			}
			if !m.autoUpdateChecked {
				m.autoUpdateChecked = true
				if !isDevVersion(msg.data.status.Version) {
					cmds = append(cmds, m.autoCheckUpdate())
				}
			}
		}
		if m.refreshPending {
			m.refreshPending = false
			cmds = append(cmds, m.refresh())
		}
		if len(cmds) == 1 {
			return m, cmds[0]
		}
		if len(cmds) > 1 {
			return m, tea.Batch(cmds...)
		}
	case autoUpdateResult:
		if msg.update != nil {
			m.update = msg.update
		}
	case heartbeat:
		var connect tea.Cmd
		if !m.streamOpen {
			m.streamOpen = true
			connect = m.stream()
		}
		if m.offline || !m.streamOpen || connect != nil {
			return m, tea.Batch(connect, tick(), m.refresh())
		}
		return m, tick()
	case streamEnded:
		m.streamOpen = false
		return m, m.refresh()
	case liveEvent:
		m.live = append([]api.ControlEvent{api.ControlEvent(msg)}, m.live...)
		if len(m.live) > 25 {
			m.live = m.live[:25]
		}
		return m, tea.Batch(m.nextEvent(), m.refresh())
	case actionResult:
		m.busy = false
		if msg.err != nil {
			m.feedback = api.RedactSecrets(msg.err.Error())
		} else {
			m.feedback, m.detail, m.detailOffset = msg.message, msg.detail, 0
			m.overviewDetail = ""
			if msg.update != nil {
				m.update = msg.update
			}
		}
		return m, m.refresh()
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *Model) key(msg tea.KeyMsg) tea.Cmd {
	value := msg.String()
	if value == "ctrl+c" {
		return tea.Quit
	}
	if m.dialog != nil {
		switch value {
		case "y", "enter":
			action := m.dialog.accept
			m.dialog = nil
			return m.do(action)
		case "n", "esc", "q":
			m.dialog = nil
		}
		return nil
	}
	if m.form != nil {
		return m.formKey(msg)
	}
	if m.searching {
		switch value {
		case "esc":
			m.search, m.searching = "", false
		case "enter":
			m.searching = false
		default:
			m.search = inputKey(m.search, msg)
		}
		m.selection = 0
		return nil
	}
	if m.showHelp || m.detail != "" {
		switch value {
		case "esc", "enter", "?":
			m.showHelp, m.detail = false, ""
			m.overviewDetail = ""
		case "j", "down":
			m.detailOffset = min(m.detailOffset+1, max(0, strings.Count(m.detail, "\n")))
		case "k", "up":
			m.detailOffset = max(0, m.detailOffset-1)
		case "q":
			return tea.Quit
		}
		return nil
	}
	switch {
	case value == "q":
		return tea.Quit
	case value == "?":
		m.showHelp = true
	case value == "/":
		m.searching = true
	case value == "esc":
		m.search, m.feedback = "", ""
	case len(value) == 1 && value[0] >= '1' && value[0] <= '0'+byte(viewCount):
		m.view = View(value[0] - '1')
		return m.onNewView()
	case bindings.Matches(msg, nav.next):
		m.view = (m.view + 1) % viewCount
		return m.onNewView()
	case bindings.Matches(msg, nav.previous):
		m.view = (m.view + viewCount - 1) % viewCount
		return m.onNewView()
	case bindings.Matches(msg, nav.down):
		m.selection++
		m.clampSelection()
	case bindings.Matches(msg, nav.up):
		m.selection--
		m.clampSelection()
	case !m.busy:
		return m.action(value)
	}
	return nil
}

func (m *Model) onNewView() tea.Cmd {
	m.selection, m.search, m.feedback = 0, "", ""
	return m.refresh()
}

func (m *Model) clampSelection() {
	count := len(m.filteredRows())
	m.selection = max(0, min(m.selection, count-1))
}

func inputKey(value string, msg tea.KeyMsg) string {
	switch msg.Type {
	case tea.KeyBackspace, tea.KeyCtrlH:
		if r := []rune(value); len(r) > 0 {
			return string(r[:len(r)-1])
		}
	case tea.KeyCtrlU:
		return ""
	case tea.KeySpace:
		if len(value) < 4096 {
			return value + " "
		}
	case tea.KeyRunes:
		runes := string(msg.Runes)
		if len(value)+len(runes) <= 4096 {
			return value + runes
		}
	}
	return value
}

func (m *Model) formKey(msg tea.KeyMsg) tea.Cmd {
	f := m.form
	switch msg.String() {
	case "esc":
		m.form = nil
	case "tab":
		f.selected = (f.selected + 1) % len(f.fields)
	case "shift+tab":
		f.selected = (f.selected + len(f.fields) - 1) % len(f.fields)
	case "enter":
		if f.selected+1 < len(f.fields) {
			f.selected++
			return nil
		}
		values := make([]string, len(f.fields))
		for i, input := range f.fields {
			values[i] = strings.TrimSpace(input.value)
		}
		action, err := f.submit(values)
		if err != nil {
			m.feedback = err.Error()
			return nil
		}
		m.form = nil
		return m.do(action)
	default:
		current := &f.fields[f.selected]
		current.value = inputKey(current.value, msg)
	}
	return nil
}

func (m *Model) do(action tea.Cmd) tea.Cmd {
	if action != nil {
		m.feedback, m.busy = "Working…", true
	}
	return action
}

func (m *Model) operation(success string, run func(context.Context) error) tea.Cmd {
	ctx := m.ctx
	return func() tea.Msg {
		err := run(ctx)
		return actionResult{message: success, err: err}
	}
}

func (m *Model) confirm(title, warning string, action tea.Cmd) {
	m.dialog = &confirmation{title: title, warning: warning, accept: action}
}

func details(text string) tea.Cmd {
	return func() tea.Msg { return actionResult{detail: text} }
}

func isDevVersion(v string) bool {
	v = strings.TrimSpace(v)
	return v == "" || v == "dev" || strings.HasPrefix(strings.ToLower(v), "dev") || v == "0.0.0"
}

func (m *Model) autoCheckUpdate() tea.Cmd {
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		settings, err := client.GetSettings(ctx)
		if err != nil || !settings.AutoCheckUpdates {
			return autoUpdateResult{}
		}
		r, err := client.CheckUpdate(ctx)
		if err != nil {
			return autoUpdateResult{}
		}
		return autoUpdateResult{update: &r}
	}
}

func valueRequired(value, label string) error {
	if value == "" {
		return fmt.Errorf("%s is required", label)
	}
	return nil
}
