package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/updater"
	"github.com/jeelo-byte/tamumux/internal/version"
	"github.com/jeelo-byte/tamumux/internal/widgets"
)

// Event names emitted to the React frontend.
const (
	EventControl    = "tamumux:event"      // api.ControlEvent forwarded from tamumuxd SSE
	EventConnection = "tamumux:connection" // ConnectionState changes
	EventMenu       = "tamumux:menu"       // native menu actions routed to the UI
	EventNotice     = "tamumux:notice"     // host-side notices (e.g. "Endpoint URL copied")
)

const (
	defaultCallTimeout = 30 * time.Second
	longCallTimeout    = 3 * time.Minute
)

// App is the Wails-bound desktop host. Every exported method is callable from the
// frontend as window.go.main.App.<Method>. All state lives in tamumuxd; the GUI is a
// thin authenticated IPC client so CLI/TUI/GUI always observe the same backend.
type App struct {
	ctx    context.Context
	cancel context.CancelFunc
	paths  config.Paths
	client *ipc.Client
	tray   *nativeTray
	atoll  *widgets.AtollClient

	mu            sync.RWMutex
	connected     bool
	lastErr       string
	lastEvent     time.Time
	eventsSeq     int64
	atollRetryAt  time.Time
	widgetTrigger chan struct{}
}

// ConnectionState describes the live IPC event stream health.
type ConnectionState struct {
	Connected   bool      `json:"connected"`
	Error       string    `json:"error,omitempty"`
	LastEventAt time.Time `json:"last_event_at"`
	Profile     string    `json:"profile"`
	CheckedAt   time.Time `json:"checked_at"`
}

// DesktopInfo describes the GUI host and profile it is bound to.
type DesktopInfo struct {
	UpdateFailure   string       `json:"update_failure,omitempty"`
	Profile         string       `json:"profile"`
	RootDir         string       `json:"root_dir"`
	ControlEndpoint string       `json:"control_endpoint"`
	GUI             version.Info `json:"gui"`
	DaemonBinary    string       `json:"daemon_binary,omitempty"`
	DaemonBinaryErr string       `json:"daemon_binary_error,omitempty"`
}

// LocalKeyResult never carries the full local key to the webview: the host copies it
// straight to the OS clipboard and returns only a masked hint.
type LocalKeyResult struct {
	Copied bool   `json:"copied"`
	Masked string `json:"masked"`
}

// ExportResult reports a sanitized usage export written via a native save dialog.
type ExportResult struct {
	Saved  bool   `json:"saved"`
	Path   string `json:"path,omitempty"`
	Bytes  int    `json:"bytes"`
	Format string `json:"format"`
}

func NewApp(paths config.Paths) *App {
	app := &App{
		paths:         paths,
		client:        ipc.NewClient(paths),
		atoll:         widgets.NewAtollClient("", ""),
		widgetTrigger: make(chan struct{}, 1),
	}
	app.tray = newNativeTray(app)
	return app
}

// --- Wails lifecycle (unexported so they are not bound to JS) ---

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	evCtx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	go a.runEventLoop(evCtx)
	go a.runWidgetLoop(evCtx)
}

func (a *App) beforeClose(ctx context.Context) bool {
	// Closing the window only closes the GUI. tamumuxd is a detached background
	// process and keeps serving IDE traffic on 127.0.0.1.
	return false
}

func (a *App) shutdown(ctx context.Context) {
	if a.cancel != nil {
		a.cancel()
	}
	if a.tray != nil {
		a.tray.Close()
	}
	if a.atoll != nil {
		dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.atoll.Dismiss(dctx)
		cancel()
	}
}

func (a *App) onSecondInstance(data interface{}) {
	if a.ctx == nil {
		return
	}
	wailsruntime.WindowUnminimise(a.ctx)
	wailsruntime.WindowShow(a.ctx)
}

// --- live event stream with auto-reconnect ---

func (a *App) runEventLoop(ctx context.Context) {
	backoff := time.Second
	sleep := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	for ctx.Err() == nil {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := a.client.Ping(pctx)
		cancel()
		if err != nil {
			a.setConnected(false, err)
			if !sleep(backoff) {
				return
			}
			if backoff < 8*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		a.setConnected(true, nil)
		// Tell the UI to resync everything after (re)connecting so nothing is missed
		// while the daemon was down or restarting.
		a.emit(EventControl, api.ControlEvent{Type: "resync", Timestamp: time.Now().UTC(), Summary: "event stream connected"})
		a.syncWidgets()
		err = a.client.SubscribeEvents(ctx, func(ev api.ControlEvent) {
			a.mu.Lock()
			a.lastEvent = time.Now().UTC()
			a.eventsSeq = ev.Sequence
			a.mu.Unlock()
			a.emit(EventControl, ev)
			a.syncWidgets()
		})
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("event stream closed by tamumuxd")
		}
		a.setConnected(false, err)
		if !sleep(time.Second) {
			return
		}
	}
}

func (a *App) setConnected(ok bool, err error) {
	a.mu.Lock()
	changed := a.connected != ok
	a.connected = ok
	msg := ""
	if err != nil {
		msg = classifyErr(err).Error()
	}
	if msg != a.lastErr {
		changed = true
	}
	a.lastErr = msg
	a.mu.Unlock()
	if changed {
		a.emit(EventConnection, a.GetConnectionState())
		a.syncWidgets()
	}
}

func (a *App) syncWidgets() {
	if a.widgetTrigger == nil {
		return
	}
	select {
	case a.widgetTrigger <- struct{}{}:
	default:
	}
}

func (a *App) runWidgetLoop(ctx context.Context) {
	a.refreshWidgets(ctx)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.widgetTrigger:
			a.refreshWidgets(ctx)
		case <-ticker.C:
			a.refreshWidgets(ctx)
		}
	}
}

func (a *App) refreshWidgets(ctx context.Context) {
	st, _ := a.GetStatus()
	sett, err := config.LoadSettings(a.paths)
	if err != nil {
		sett = config.DefaultSettings()
	}
	if st.Running {
		if s, err := a.GetSettings(); err == nil {
			sett = s
		}
	}
	if a.tray != nil {
		a.tray.Update(st, sett.MenuBarEnabled)
	}
	if a.atoll != nil {
		if !sett.AtollWidgetEnabled {
			dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = a.atoll.Dismiss(dctx)
			cancel()
			return
		}
		a.mu.RLock()
		retryAt := a.atollRetryAt
		a.mu.RUnlock()
		if time.Now().Before(retryAt) {
			return
		}
		sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := a.atoll.Sync(sctx, st)
		cancel()
		if err != nil {
			a.mu.Lock()
			a.atollRetryAt = time.Now().Add(30 * time.Second)
			a.mu.Unlock()
		}
	}
}

func (a *App) emit(name string, data interface{}) {
	if a.ctx == nil {
		return
	}
	wailsruntime.EventsEmit(a.ctx, name, data)
}

func (a *App) notice(level, msg string) {
	a.emit(EventNotice, map[string]string{"level": level, "message": msg})
}

func (a *App) call(timeout time.Duration) (context.Context, context.CancelFunc) {
	base := a.ctx
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(base, timeout)
}

// classifyErr tags transport failures so the UI can offer a one-click "Start Service".
func classifyErr(err error) error {
	if err == nil {
		return nil
	}
	s := err.Error()
	low := strings.ToLower(s)
	if errors.Is(err, os.ErrNotExist) ||
		strings.Contains(low, "control token") ||
		strings.Contains(low, "pipe") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "no such file") ||
		strings.Contains(low, "cannot find the file") ||
		strings.Contains(low, "dial") ||
		strings.Contains(low, "eof") {
		if strings.HasPrefix(s, "daemon_unreachable:") {
			return err
		}
		return fmt.Errorf("daemon_unreachable: TamuMux service is not running or not reachable (%s)", api.RedactSecrets(s))
	}
	return errors.New(api.RedactSecrets(s))
}

func maskKey(k string) string {
	if k == "" {
		return ""
	}
	prefix := ""
	if strings.HasPrefix(k, "tmx_local_") {
		prefix = "tmx_local_"
	}
	tail := ""
	if len(k) > 4 {
		tail = k[len(k)-4:]
	}
	return prefix + "••••••••" + tail
}

// ================= Bound methods: host / window =================

func (a *App) GetConnectionState() ConnectionState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return ConnectionState{
		Connected:   a.connected,
		Error:       a.lastErr,
		LastEventAt: a.lastEvent,
		Profile:     a.paths.Profile,
		CheckedAt:   time.Now().UTC(),
	}
}

func (a *App) GetDesktopInfo() DesktopInfo {
	info := DesktopInfo{
		UpdateFailure:   updater.LastFailure(a.paths),
		Profile:         a.paths.Profile,
		RootDir:         a.paths.RootDir,
		ControlEndpoint: a.paths.ControlSocket,
		GUI:             version.Get(),
	}
	if bin, err := ipc.FindDaemonBinary(); err == nil {
		info.DaemonBinary = bin
	} else {
		info.DaemonBinaryErr = err.Error()
	}
	return info
}

// GetVersion returns the GUI build info (the daemon version is in GetStatus).
func (a *App) GetVersion() version.Info { return version.Get() }

func (a *App) ShowWindow() {
	if a.ctx != nil {
		wailsruntime.WindowUnminimise(a.ctx)
		wailsruntime.WindowShow(a.ctx)
	}
}

func (a *App) HideWindow() {
	if a.ctx != nil {
		wailsruntime.WindowMinimise(a.ctx)
	}
}

// QuitWindow closes the GUI only; tamumuxd keeps running in the background.
func (a *App) QuitWindow() {
	if a.ctx != nil {
		wailsruntime.Quit(a.ctx)
	}
}

// StopServiceAndQuit drains tamumuxd, stops it, then closes the GUI.
func (a *App) StopServiceAndQuit() error {
	ctx, cancel := a.call(longCallTimeout)
	defer cancel()
	if err := a.client.Ping(ctx); err == nil {
		if err := a.client.Shutdown(ctx, true); err != nil {
			return classifyErr(err)
		}
	}
	a.QuitWindow()
	return nil
}

func (a *App) SetWindowTheme(theme string) {
	if a.ctx == nil {
		return
	}
	switch theme {
	case "dark":
		wailsruntime.WindowSetDarkTheme(a.ctx)
	case "light":
		wailsruntime.WindowSetLightTheme(a.ctx)
	default:
		wailsruntime.WindowSetSystemDefaultTheme(a.ctx)
	}
}

func (a *App) OpenExternalURL(url string) error {
	if !strings.HasPrefix(url, "https://") {
		return errors.New("only https URLs may be opened")
	}
	if a.ctx != nil {
		wailsruntime.BrowserOpenURL(a.ctx, url)
	}
	return nil
}

// ================= Service lifecycle =================

// GetStatus never fails just because the daemon is down: it returns Running=false
// so the UI can render the offline banner with a Start Service button.
func (a *App) GetStatus() (api.ServiceStatus, error) {
	ctx, cancel := a.call(5 * time.Second)
	defer cancel()
	st, err := a.client.Status(ctx)
	if err != nil {
		ce := classifyErr(err)
		if strings.HasPrefix(ce.Error(), "daemon_unreachable:") {
			return api.ServiceStatus{
				Running:         false,
				Profile:         a.paths.Profile,
				ControlEndpoint: a.paths.ControlSocket,
				Version:         version.Version,
			}, nil
		}
		return api.ServiceStatus{}, ce
	}
	return st, nil
}

func (a *App) StartService() (api.ServiceStatus, error) {
	ctx, cancel := a.call(20 * time.Second)
	defer cancel()
	if err := a.client.EnsureRunning(ctx); err != nil {
		return api.ServiceStatus{}, classifyErr(err)
	}
	st, err := a.client.Status(ctx)
	return st, classifyErr(err)
}

func (a *App) StopService(drain bool) error {
	ctx, cancel := a.call(longCallTimeout)
	defer cancel()
	return classifyErr(a.client.Shutdown(ctx, drain))
}

func (a *App) GetSettings() (config.Settings, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	s, err := a.client.GetSettings(ctx)
	return s, classifyErr(err)
}

func (a *App) UpdateSettings(s config.Settings) (config.Settings, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.UpdateSettings(ctx, s)
	if err == nil {
		a.mu.Lock()
		a.atollRetryAt = time.Time{}
		a.mu.Unlock()
		a.syncWidgets()
	}
	return out, classifyErr(err)
}

// GetLocalKey is a deliberate, confirmed copy: the key goes straight from IPC to the
// OS clipboard and never enters the webview. Only a masked hint is returned.
func (a *App) GetLocalKey(confirm bool) (LocalKeyResult, error) {
	if !confirm {
		return LocalKeyResult{}, errors.New("copying the local key requires explicit confirmation")
	}
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	key, err := a.client.LocalKey(ctx)
	if err != nil {
		return LocalKeyResult{}, classifyErr(err)
	}
	res := LocalKeyResult{Masked: maskKey(key)}
	if a.ctx != nil {
		if err := wailsruntime.ClipboardSetText(a.ctx, key); err != nil {
			return res, fmt.Errorf("copy to clipboard failed: %w", err)
		}
		res.Copied = true
	}
	return res, nil
}

// RotateLocalKey regenerates the stable local bearer key (confirmed) and copies the
// new key to the clipboard so IDE configs can be updated.
func (a *App) RotateLocalKey(confirm bool) (LocalKeyResult, error) {
	if !confirm {
		return LocalKeyResult{}, errors.New("rotating the local key requires explicit confirmation")
	}
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	key, err := a.client.RotateLocalKey(ctx)
	if err != nil {
		return LocalKeyResult{}, classifyErr(err)
	}
	res := LocalKeyResult{Masked: maskKey(key)}
	// Rotation already succeeded in the vault. Clipboard failure must not look
	// like a failed rotate; Copied stays false so the UI can warn and retry copy.
	if a.ctx != nil {
		if err := wailsruntime.ClipboardSetText(a.ctx, key); err == nil {
			res.Copied = true
		}
	}
	return res, nil
}

// CopyEndpointURL copies the OpenAI-compatible base URL to the clipboard.
func (a *App) CopyEndpointURL() (string, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/v1", config.DefaultInferencePort)
	ctx, cancel := a.call(5 * time.Second)
	defer cancel()
	if st, err := a.client.Status(ctx); err == nil && st.InferenceURL != "" {
		url = st.InferenceURL
	} else if s, err := config.LoadSettings(a.paths); err == nil {
		url = fmt.Sprintf("http://127.0.0.1:%d/v1", s.InferencePort)
	}
	if a.ctx != nil {
		if err := wailsruntime.ClipboardSetText(a.ctx, url); err != nil {
			return url, err
		}
	}
	return url, nil
}

// CopyAnthropicURL copies the Anthropic Messages base URL (without /v1) to the clipboard.
func (a *App) CopyAnthropicURL() (string, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d", config.DefaultInferencePort)
	ctx, cancel := a.call(5 * time.Second)
	defer cancel()
	if st, err := a.client.Status(ctx); err == nil && st.AnthropicURL != "" {
		url = st.AnthropicURL
	} else if s, err := config.LoadSettings(a.paths); err == nil {
		url = fmt.Sprintf("http://127.0.0.1:%d", s.InferencePort)
	}
	if a.ctx != nil {
		if err := wailsruntime.ClipboardSetText(a.ctx, url); err != nil {
			return url, err
		}
	}
	return url, nil
}

// CopyText writes a frontend snippet to the host clipboard.
func (a *App) CopyText(text string) error {
	if a.ctx == nil {
		return errors.New("desktop clipboard unavailable")
	}
	return wailsruntime.ClipboardSetText(a.ctx, text)
}

func (a *App) RunDoctor() (api.DoctorReport, error) {
	ctx, cancel := a.call(longCallTimeout)
	defer cancel()
	r, err := a.client.Doctor(ctx)
	return r, classifyErr(err)
}

// ================= Accounts & keys =================

func (a *App) ListOwners() ([]api.Owner, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListOwners(ctx)
	return out, classifyErr(err)
}

func (a *App) CreateOwner(o api.Owner) (api.Owner, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.CreateOwner(ctx, o)
	return out, classifyErr(err)
}

func (a *App) ListGroups() ([]api.PoolGroupSummary, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListGroups(ctx)
	return out, classifyErr(err)
}

func (a *App) SaveGroup(o api.Owner) (api.PoolGroupSummary, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.SaveGroup(ctx, o)
	return out, classifyErr(err)
}

func (a *App) DeleteGroup(id string) error {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	return classifyErr(a.client.DeleteGroup(ctx, id))
}

func (a *App) GetGroupLocalKey(groupID string, confirm bool) (LocalKeyResult, error) {
	if !confirm {
		return LocalKeyResult{}, errors.New("copying the local key requires explicit confirmation")
	}
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	key, err := a.client.GroupLocalKey(ctx, groupID)
	if err != nil {
		return LocalKeyResult{}, classifyErr(err)
	}
	res := LocalKeyResult{Masked: maskKey(key)}
	if a.ctx != nil {
		if err := wailsruntime.ClipboardSetText(a.ctx, key); err != nil {
			return res, fmt.Errorf("copy to clipboard failed: %w", err)
		}
		res.Copied = true
	}
	return res, nil
}

func (a *App) RotateGroupLocalKey(groupID string, confirm bool) (LocalKeyResult, error) {
	if !confirm {
		return LocalKeyResult{}, errors.New("rotating the local key requires explicit confirmation")
	}
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	key, err := a.client.RotateGroupLocalKey(ctx, groupID)
	if err != nil {
		return LocalKeyResult{}, classifyErr(err)
	}
	res := LocalKeyResult{Masked: maskKey(key)}
	if a.ctx != nil {
		if err := wailsruntime.ClipboardSetText(a.ctx, key); err == nil {
			res.Copied = true
		}
	}
	return res, nil
}

func (a *App) SetGroupActiveKey(groupID, credID string) error {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	return classifyErr(a.client.SetGroupActiveKey(ctx, groupID, credID))
}

func (a *App) AddGroupKey(groupID string, req ipc.AddGroupKeyRequest) (ipc.AddGroupKeyResult, error) {
	timeout := defaultCallTimeout
	if req.TestAfter {
		timeout = time.Minute
	}
	ctx, cancel := a.call(timeout)
	defer cancel()
	out, err := a.client.AddGroupKey(ctx, groupID, req)
	req.Secret = ""
	if err != nil {
		return out, classifyErr(err)
	}
	return out, nil
}

func (a *App) UpdateGroupLimits(groupID string, req ipc.GroupLimitsUpdate) error {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	return classifyErr(a.client.UpdateGroupLimits(ctx, groupID, req))
}

func (a *App) ListBuckets() ([]api.BucketStatus, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListBuckets(ctx)
	return out, classifyErr(err)
}

func (a *App) UpsertBucket(b api.BudgetBucket) (api.BudgetBucket, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.UpsertBucket(ctx, b)
	return out, classifyErr(err)
}

func (a *App) ListAccounts() ([]api.Account, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListAccounts(ctx)
	return out, classifyErr(err)
}

func (a *App) UpsertAccount(acc api.Account) (api.Account, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.UpsertAccount(ctx, acc)
	return out, classifyErr(err)
}

func (a *App) DeleteAccount(id string) error {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	return classifyErr(a.client.DeleteAccount(ctx, id))
}

func (a *App) ListCredentials() ([]api.Credential, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListCredentials(ctx)
	return out, classifyErr(err)
}

// UpsertCredential forwards a new/replacement secret over authenticated local IPC
// straight into the OS vault. The response is metadata only (never the secret).
func (a *App) UpsertCredential(req ipc.UpsertCredentialRequest) (api.Credential, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.UpsertCredential(ctx, req)
	req.Secret = ""
	if err != nil {
		return out, classifyErr(err)
	}
	return out, nil
}

func (a *App) DeleteCredential(id string) error {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	return classifyErr(a.client.DeleteCredential(ctx, id))
}

func (a *App) TestCredential(id string) (ipc.TestCredentialResult, error) {
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	out, err := a.client.TestCredential(ctx, id)
	out.Error = api.RedactSecrets(out.Error)
	return out, classifyErr(err)
}

// ================= Routing & limits =================

func (a *App) GetRoutingPolicy() (api.RoutingPolicy, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.GetRoutingPolicy(ctx)
	return out, classifyErr(err)
}

func (a *App) UpdateRoutingPolicy(p api.RoutingPolicy) (api.RoutingPolicy, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.UpdateRoutingPolicy(ctx, p)
	return out, classifyErr(err)
}

func (a *App) SimulateRoute(req api.SimulateRouteRequest) (api.SimulateRouteResponse, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.SimulateRoute(ctx, req)
	return out, classifyErr(err)
}

func (a *App) ListModels(refresh bool) ([]api.ModelInfo, error) {
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	out, err := a.client.ListModels(ctx, refresh)
	return out, classifyErr(err)
}

func (a *App) ListModelPrices() ([]api.ModelPrice, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListModelPrices(ctx)
	return out, classifyErr(err)
}

func (a *App) UpsertModelPrice(p api.ModelPrice) (api.ModelPrice, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.UpsertModelPrice(ctx, p)
	return out, classifyErr(err)
}

func (a *App) DeleteModelPrice(id string) error {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	return classifyErr(a.client.DeleteModelPrice(ctx, id))
}

func (a *App) GetPricingCatalogStatus() (api.PricingCatalogStatus, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.PricingCatalogStatus(ctx)
	return out, classifyErr(err)
}

func (a *App) SyncPricingCatalog() (api.PricingCatalogStatus, error) {
	ctx, cancel := a.call(30 * time.Second)
	defer cancel()
	out, err := a.client.SyncPricingCatalog(ctx)
	return out, classifyErr(err)
}

// ================= Usage =================

func (a *App) UsageReport(q api.UsageQuery) (api.UsageReport, error) {
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	out, err := a.client.UsageReport(ctx, q)
	return out, classifyErr(err)
}

func (a *App) RecordSnapshot(s api.BalanceSnapshot) (api.BalanceSnapshot, error) {
	if s.Provenance == "" {
		s.Provenance = api.SnapshotManual
	}
	if s.CapturedAt.IsZero() {
		s.CapturedAt = time.Now().UTC()
	}
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.RecordSnapshot(ctx, s)
	return out, classifyErr(err)
}

func (a *App) ListSnapshots(bucketID string) ([]api.BalanceSnapshot, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListSnapshots(ctx, bucketID)
	return out, classifyErr(err)
}

// ExportUsage fetches a sanitized CSV/JSON export from tamumuxd and writes it via a
// native save dialog. Cancelling the dialog returns Saved=false without error.
func (a *App) ExportUsage(q api.UsageQuery, format string) (ExportResult, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format != "csv" && format != "json" {
		return ExportResult{}, fmt.Errorf("unsupported export format %q (use csv or json)", format)
	}
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	data, err := a.client.ExportUsage(ctx, q, format)
	if err != nil {
		return ExportResult{}, classifyErr(err)
	}
	res := ExportResult{Format: format, Bytes: len(data)}
	if a.ctx == nil {
		return res, nil
	}
	name := fmt.Sprintf("tamumux-usage-%s-%s.%s", strings.ReplaceAll(q.Range, "/", "-"), time.Now().Format("20060102-150405"), format)
	path, err := wailsruntime.SaveFileDialog(a.ctx, wailsruntime.SaveDialogOptions{
		Title:           "Export sanitized usage",
		DefaultFilename: name,
		Filters:         []wailsruntime.FileFilter{{DisplayName: strings.ToUpper(format) + " files", Pattern: "*." + format}},
	})
	if err != nil {
		return res, err
	}
	if path == "" {
		return res, nil
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return res, fmt.Errorf("write export: %w", err)
	}
	res.Saved = true
	res.Path = path
	return res, nil
}

// ================= Connections =================

func (a *App) ListIntegrations() ([]api.IntegrationStatus, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListIntegrations(ctx)
	return out, classifyErr(err)
}

func (a *App) VerifyIntegration(id string) (api.IntegrationStatus, error) {
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	out, err := a.client.VerifyIntegration(ctx, id)
	return out, classifyErr(err)
}

// InstallIntegration configures (or repairs) a client. Use DryRun to preview the diff.
func (a *App) InstallIntegration(id string, req ipc.IntegrationActionRequest) (ipc.IntegrationActionResult, error) {
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	out, err := a.client.InstallIntegration(ctx, id, req)
	out.Diff = api.RedactSecrets(out.Diff)
	return out, classifyErr(err)
}

// RemoveIntegration removes only TamuMux-owned entries from the client config.
func (a *App) RemoveIntegration(id string, req ipc.IntegrationActionRequest) (ipc.IntegrationActionResult, error) {
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	out, err := a.client.RemoveIntegration(ctx, id, req)
	out.Diff = api.RedactSecrets(out.Diff)
	return out, classifyErr(err)
}

// ================= Activity & updates =================

func (a *App) ListAuditEvents(limit int, search string) ([]api.AuditEvent, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListAuditEvents(ctx, limit, search)
	return out, classifyErr(err)
}

func (a *App) ListRequests(limit int) ([]api.RequestRecord, error) {
	ctx, cancel := a.call(defaultCallTimeout)
	defer cancel()
	out, err := a.client.ListRequests(ctx, limit)
	return out, classifyErr(err)
}

func (a *App) CheckUpdate() (api.UpdateCheckResult, error) {
	ctx, cancel := a.call(time.Minute)
	defer cancel()
	out, err := a.client.CheckUpdate(ctx)
	return out, classifyErr(err)
}

func (a *App) ApplyUpdate(req ipc.UpdateApplyRequest) (ipc.UpdateActionResult, error) {
	ctx, cancel := a.call(10 * time.Minute)
	defer cancel()
	req.DesktopPID = os.Getpid()
	out, err := a.client.ApplyUpdate(ctx, req)
	a.quitForUpdate(out)
	return out, classifyErr(err)
}

func (a *App) RollbackUpdate(req ipc.UpdateRollbackRequest) (ipc.UpdateActionResult, error) {
	if !req.ConfirmDataLoss {
		return ipc.UpdateActionResult{}, errors.New("rollback requires explicit data-loss confirmation")
	}
	ctx, cancel := a.call(10 * time.Minute)
	defer cancel()
	req.DesktopPID = os.Getpid()
	out, err := a.client.RollbackUpdate(ctx, req)
	a.quitForUpdate(out)
	return out, classifyErr(err)
}

func (a *App) quitForUpdate(result ipc.UpdateActionResult) {
	if result.OK && result.RestartPending && result.ReopenDesktop && a.ctx != nil {
		// Give the webview time to receive the response before releasing the GUI executable.
		time.AfterFunc(750*time.Millisecond, func() { wailsruntime.Quit(a.ctx) })
	}
}
