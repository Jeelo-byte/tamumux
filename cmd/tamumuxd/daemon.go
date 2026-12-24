package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/autostart"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/gateway"
	"github.com/jeelo-byte/tamumux/internal/integrations"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/router"
	"github.com/jeelo-byte/tamumux/internal/store"
	"github.com/jeelo-byte/tamumux/internal/updater"
	"github.com/jeelo-byte/tamumux/internal/vault"
	"github.com/jeelo-byte/tamumux/internal/version"
)

const localKeyVaultRef = "local_bearer_key"

// Daemon owns the shared single-instance background service: SQLite ledger,
// OS vault, dynamic router, loopback inference listener, and user-only control IPC.
type Daemon struct {
	paths        config.Paths
	mu           sync.RWMutex
	settings     config.Settings
	store        *store.Store
	vault        vault.Store
	router       *router.Engine
	gateway      *gateway.Server
	integrations *integrations.Manager
	updater      *updater.Updater
	updating     atomic.Bool
	bus          *ipc.EventBus

	lock         *ipc.InstanceLock
	controlLn    net.Listener
	controlSrv   *http.Server
	inferenceLn  net.Listener
	inferenceSrv *http.Server
	helperPath        string
	installDir        string
	pricingHTTPClient *http.Client
	pricingSyncMu     sync.Mutex
	ephemeral         bool
	startedAt         time.Time
	shutdownOnce sync.Once
	shutdownCh   chan struct{}
}

type DaemonOptions struct {
	Profile           string
	PortOverride      int
	EphemeralPort     bool
	VaultOverride     vault.Store
	UpdatePublicKey    string
	UpdateManifestURL  string
	PricingCatalogHTTP *http.Client
}

func StartDaemon(ctx context.Context, opts DaemonOptions) (*Daemon, error) {
	paths, err := config.ResolvePaths(opts.Profile)
	if err != nil {
		return nil, fmt.Errorf("resolve paths: %w", err)
	}
	if err := paths.EnsureDirs(); err != nil {
		return nil, fmt.Errorf("ensure dirs: %w", err)
	}
	lock, err := ipc.AcquireInstanceLock(paths.LockFile)
	if err != nil {
		return nil, err
	}
	cleanupLock := true
	defer func() {
		if cleanupLock {
			_ = lock.Release()
		}
	}()

	settings, err := config.LoadSettings(paths)
	if err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}
	if opts.PortOverride > 0 {
		settings.InferencePort = opts.PortOverride
	}
	if err := config.SaveSettings(paths, settings); err != nil {
		return nil, fmt.Errorf("save initial settings: %w", err)
	}

	v := opts.VaultOverride
	if v == nil {
		v, err = vault.Open(paths)
		if err != nil {
			return nil, fmt.Errorf("open vault: %w", err)
		}
	}

	// Ensure a persistent, high-entropy local bearer key exists in the OS vault.
	// Only generate a new key on confirmed absence (vault.ErrNotFound); never rotate on transient vault errors.
	if _, err := v.Get(localKeyVaultRef); err != nil {
		if !errors.Is(err, vault.ErrNotFound) {
			return nil, fmt.Errorf("read local key from vault: %w", err)
		}
		key, genErr := vault.GenerateLocalBearerKey()
		if genErr != nil {
			return nil, fmt.Errorf("generate local key: %w", genErr)
		}
		if setErr := v.Set(localKeyVaultRef, key); setErr != nil {
			return nil, fmt.Errorf("store local key in vault: %w", setErr)
		}
	}

	st, err := store.Open(paths.DatabaseFile)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	cleanupStore := true
	defer func() {
		if cleanupStore {
			_ = st.Close()
		}
	}()

	// Recover any attempts left dangling from an unclean crash without double-charging.
	_, _ = st.RecoverInterrupted()
	// Price completed attempts that settled before a rate was known (e.g.
	// before the built-in catalog) so historical spend does not stay $0/unknown.
	if n, err := st.BackfillUnknownCosts(); err != nil {
		_ = st.AppendAudit(api.AuditEvent{
			Level: "warn", Category: "accounting", ReasonCode: "cost_backfill_failed",
			MessageRedacted: "Could not estimate missing historical costs. The next startup will retry.",
		})
	} else if n > 0 {
		_ = st.AppendAudit(api.AuditEvent{
			Level: "info", Category: "accounting", ReasonCode: "cost_backfill",
			MessageRedacted: fmt.Sprintf("Estimated previously unknown costs for %d completed attempts.", n),
		})
	}

	bus := ipc.NewEventBus()
	eng := router.New(st, time.Now)

	listenPort := settings.InferencePort
	if opts.EphemeralPort {
		listenPort = 0
	}
	// Bind loopback-only inference listener with actionable collision diagnostics.
	infLn, err := gateway.Listen(listenPort)
	if err != nil {
		return nil, err
	}
	cleanupInf := true
	defer func() {
		if cleanupInf {
			_ = infLn.Close()
		}
	}()

	gwSettings := settings
	if tcp, ok := infLn.Addr().(*net.TCPAddr); ok && tcp.Port > 0 {
		gwSettings.InferencePort = tcp.Port
	}

	gw := gateway.New(gateway.Options{
		Settings:    gwSettings,
		Store:       st,
		Router:      eng,
		Vault:       v,
		LocalKeyRef: localKeyVaultRef,
		Events:      bus,
		Accounting: gateway.AccountingFuncs{
			Chat:      accounting.EstimateChatPayloadTokens,
			Responses: accounting.EstimateResponsesPayloadTokens,
			Cost:      accounting.ComputeCost,
			Window:    accounting.WindowBounds,
		},
	})

	// Generate per-daemon control token and open strictly user-only IPC listener.
	controlToken, err := ipc.GenerateAndWriteControlToken(paths)
	if err != nil {
		return nil, fmt.Errorf("generate control token: %w", err)
	}
	ctrlLn, err := ipc.ListenControl(paths.ControlSocket)
	if err != nil {
		return nil, fmt.Errorf("listen control IPC: %w", err)
	}

	helperName := "tamumux-updater"
	if runtime.GOOS == "windows" {
		helperName += ".exe"
	}
	helperPath := ""
	installDir := ""
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		installDir = filepath.Dir(exe)
		cand := filepath.Join(installDir, helperName)
		if _, statErr := os.Stat(cand); statErr == nil {
			helperPath = cand
		}
	}

	updateRepo := settings.UpdateRepo
	if updateRepo == "" {
		updateRepo = version.UpdateRepo
	}
	parentPID := 0
	if helperPath != "" {
		parentPID = os.Getpid()
	}
	restartCmd, healthCmd := daemonLifecycleCommands(paths.Profile, installDir, helperPath, gwSettings.InferencePort)
	upd, err := updater.New(updater.Options{
		Paths:          paths,
		UpdateRepo:     updateRepo,
		PublicKeyHex:   opts.UpdatePublicKey,
		ManifestURL:    opts.UpdateManifestURL,
		InstallDir:     installDir,
		HelperPath:     helperPath,
		ParentPID:      parentPID,
		RestartCmd:     restartCmd,
		HealthCheckCmd: healthCmd,
		Drain:          eng.Drain,
		Resume:         eng.Resume,
	})
	if err != nil {
		_ = ctrlLn.Close()
		return nil, fmt.Errorf("init updater: %w", err)
	}

	d := &Daemon{
		paths:        paths,
		settings:     settings,
		store:        st,
		vault:        v,
		router:       eng,
		gateway:      gw,
		integrations: integrations.NewManager(paths),
		updater:      upd,
		bus:          bus,
		lock:         lock,
		controlLn:    ctrlLn,
		inferenceLn:  infLn,
		helperPath:        helperPath,
		installDir:        installDir,
		pricingHTTPClient: opts.PricingCatalogHTTP,
		ephemeral:         opts.EphemeralPort,
		startedAt:         time.Now().UTC(),
		shutdownCh:        make(chan struct{}),
	}

	d.inferenceSrv = &http.Server{
		Handler:           gw.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	d.controlSrv = &http.Server{
		Handler:           ipc.RequireControlAuth(controlToken, d.controlMux()),
		ReadHeaderTimeout: 15 * time.Second,
	}

	cleanupLock = false
	cleanupStore = false
	cleanupInf = false

	go func() {
		if err := d.inferenceSrv.Serve(d.inferenceLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = d.store.AppendAudit(api.AuditEvent{
				Level:           "error",
				Category:        "gateway",
				ReasonCode:      "inference_serve_error",
				MessageRedacted: api.RedactSecrets(err.Error()),
			})
		}
	}()

	go func() {
		if err := d.controlSrv.Serve(d.controlLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = d.store.AppendAudit(api.AuditEvent{
				Level:           "error",
				Category:        "control",
				ReasonCode:      "control_serve_error",
				MessageRedacted: api.RedactSecrets(err.Error()),
			})
		}
	}()

	// Periodic bounded audit retention pruning and online pricing catalog refresh.
	go d.retentionLoop()
	if !d.ephemeral {
		go d.autoSyncPricingCatalog()
	}

	_ = d.store.AppendAudit(api.AuditEvent{
		Level:           "info",
		Category:        "service",
		ReasonCode:      "daemon_started",
		MessageRedacted: fmt.Sprintf("tamumuxd started on 127.0.0.1:%d (profile=%s, vault=%s)", settings.InferencePort, paths.Profile, v.BackendName()),
	})
	d.bus.Publish("status", "tamumuxd started", nil)

	go func() {
		<-ctx.Done()
		_ = d.Shutdown(context.Background(), true)
	}()

	return d, nil
}

func (d *Daemon) retentionLoop() {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-d.shutdownCh:
			return
		case <-ticker.C:
			d.mu.RLock()
			days, maxRows := d.settings.LogRetentionDays, d.settings.LogMaxRows
			d.mu.RUnlock()
			_, _ = d.store.PruneAudit(days, maxRows)
			_, _ = d.store.PruneSessionPins(time.Now().Add(-sessionPinRetention(days)))
			if !d.ephemeral {
				d.maybeAutoSyncPricingCatalog()
			}
		}
	}
}

func (d *Daemon) pricingCatalogURL() string {
	d.mu.RLock()
	raw := strings.TrimSpace(d.settings.PricingCatalogURL)
	d.mu.RUnlock()
	if raw == "" {
		return accounting.DefaultPricingCatalogURL
	}
	return raw
}

func (d *Daemon) autoSyncPricingCatalog() {
	select {
	case <-d.shutdownCh:
		return
	case <-time.After(3 * time.Second):
	}
	d.maybeAutoSyncPricingCatalog()
}

func (d *Daemon) maybeAutoSyncPricingCatalog() {
	rawURL := d.pricingCatalogURL()
	if strings.EqualFold(rawURL, "disabled") {
		return
	}
	st, err := d.store.GetCatalogStatus(rawURL)
	if err == nil && st.LastSyncedAt != nil && time.Since(*st.LastSyncedAt) < 24*time.Hour {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go func() {
		select {
		case <-d.shutdownCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	_, _ = d.SyncPricingCatalog(ctx)
}

// SyncPricingCatalog fetches the live online pricing JSON feed, saves it to the
// local SQLite catalog_prices table without altering user overrides, and returns
// the updated catalog status.
func (d *Daemon) SyncPricingCatalog(ctx context.Context) (api.PricingCatalogStatus, error) {
	d.pricingSyncMu.Lock()
	defer d.pricingSyncMu.Unlock()
	rawURL := d.pricingCatalogURL()
	if strings.EqualFold(rawURL, "disabled") {
		st, err := d.store.GetCatalogStatus(accounting.DefaultPricingCatalogURL)
		if err != nil {
			return st, err
		}
		st.SourceURL = "disabled"
		return st, nil
	}
	prev, err := d.store.GetCatalogStatus(rawURL)
	if err != nil {
		return prev, err
	}
	etag := prev.ETag
	if prev.SourceURL != rawURL || prev.SyncedCount == 0 {
		etag = ""
	}
	now := time.Now().UTC()
	doc, nextETag, err := accounting.FetchRemoteCatalog(ctx, d.pricingHTTPClient, rawURL, etag)
	if errors.Is(err, accounting.ErrCatalogNotModified) {
		if nextETag == "" {
			nextETag = etag
		}
		_ = d.store.RecordCatalogSyncMeta(api.PricingCatalogStatus{
			SourceURL:        rawURL,
			ETag:             nextETag,
			CatalogUpdatedAt: prev.CatalogUpdatedAt,
			LastSyncedAt:     &now,
			LastError:        "",
		})
		return d.store.GetCatalogStatus(rawURL)
	}
	if err != nil {
		_ = d.store.RecordCatalogSyncMeta(api.PricingCatalogStatus{
			SourceURL:        rawURL,
			ETag:             etag,
			CatalogUpdatedAt: prev.CatalogUpdatedAt,
			LastSyncedAt:     prev.LastSyncedAt,
			LastError:        api.RedactSecrets(err.Error()),
		})
		st, _ := d.store.GetCatalogStatus(rawURL)
		return st, err
	}
	prices := accounting.CatalogPrices(doc, accounting.OnlineCatalogPriceSourceLabel, now)
	meta := api.PricingCatalogStatus{
		SourceURL:        rawURL,
		ETag:             nextETag,
		CatalogUpdatedAt: doc.UpdatedAt,
		LastSyncedAt:     &now,
		LastError:        "",
	}
	if err := d.store.ReplaceCatalogPrices(prices, meta); err != nil {
		return prev, err
	}
	_, _ = d.store.BackfillUnknownCosts()
	d.bus.Publish("price", fmt.Sprintf("synced %d online model prices", len(prices)), nil)
	return d.store.GetCatalogStatus(rawURL)
}

func (d *Daemon) Wait() {
	<-d.shutdownCh
}

func (d *Daemon) Paths() config.Paths { return d.paths }

func (d *Daemon) InferenceAddr() string {
	d.mu.RLock()
	ln := d.inferenceLn
	d.mu.RUnlock()
	if ln == nil {
		return ""
	}
	return ln.Addr().String()
}

func (d *Daemon) InferencePort() int {
	d.mu.RLock()
	ln := d.inferenceLn
	fallback := d.settings.InferencePort
	d.mu.RUnlock()
	if ln != nil {
		if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
			return tcp.Port
		}
	}
	return fallback
}

func (d *Daemon) Shutdown(ctx context.Context, drain bool) error {
	var firstErr error
	d.shutdownOnce.Do(func() {
		defer close(d.shutdownCh)
		if drain {
			drainCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			_ = d.router.Drain(drainCtx)
			cancel()
		}
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		d.mu.RLock()
		inferenceSrv := d.inferenceSrv
		d.mu.RUnlock()
		if inferenceSrv != nil {
			_ = inferenceSrv.Shutdown(shutCtx)
		}
		if d.controlSrv != nil {
			_ = d.controlSrv.Shutdown(shutCtx)
		}
		if d.gateway != nil {
			d.gateway.Close()
		}
		if d.store != nil {
			_ = d.store.AppendAudit(api.AuditEvent{
				Level:           "info",
				Category:        "service",
				ReasonCode:      "daemon_stopped",
				MessageRedacted: "tamumuxd stopped cleanly",
			})
			if err := d.store.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if runtime.GOOS != "windows" {
			_ = os.Remove(d.paths.ControlSocket)
		}
		if d.lock != nil {
			_ = d.lock.Release()
		}
	})
	return firstErr
}

func (d *Daemon) buildStatus(ctx context.Context) api.ServiceStatus {
	port := d.InferencePort()
	buckets, _ := d.router.BucketStatuses(ctx)
	accounts, _ := d.store.ListAccounts()
	creds, _ := d.store.ListCredentials()
	policy, _ := d.store.GetRoutingPolicy()
	models, stale := d.gateway.CachedModels()
	lastReason, lastModel, lastAlias := d.gateway.LastRoute()
	today, _ := d.store.QueryUsage(api.UsageQuery{Range: "today", OwnerID: policy.ActiveOwnerID}, time.Now().UTC())

	bucketByID := make(map[string]api.BucketStatus, len(buckets))
	for _, b := range buckets {
		bucketByID[b.Bucket.ID] = b
	}
	usageByAccount := make(map[string]api.UsageBreakdownRow, len(today.ByAccount))
	for _, row := range today.ByAccount {
		usageByAccount[row.Key] = row
	}
	keysTotal := map[string]int{}
	keysHealthy := map[string]int{}
	for _, c := range creds {
		keysTotal[c.AccountID]++
		if c.Enabled && c.HasSecret && c.State == api.CredStateActive {
			keysHealthy[c.AccountID]++
		}
	}
	summaries := make([]api.AccountUsageSummary, 0, len(accounts))
	for _, acc := range accounts {
		bs := bucketByID[acc.BudgetBucketID]
		ur := usageByAccount[acc.ID]
		summaries = append(summaries, api.AccountUsageSummary{
			AccountID:                  acc.ID,
			AccountName:                acc.Name,
			BucketID:                   acc.BudgetBucketID,
			BucketName:                 bs.Bucket.Name,
			BucketKey:                  bs.Bucket.BucketKey,
			Enabled:                    acc.Enabled,
			KeysTotal:                  keysTotal[acc.ID],
			KeysHealthy:                keysHealthy[acc.ID],
			RequestsToday:              ur.Requests,
			InputTokensToday:           ur.InputTokens,
			OutputTokensToday:          ur.OutputTokens,
			TotalTokensToday:           ur.InputTokens + ur.OutputTokens,
			KnownCostTodayMicroUSD:     ur.KnownCostMicroUSD,
			UnknownCostTodayCount:      ur.UnknownCostCount,
			DailyLimitMicroUSD:         bs.Bucket.DailyLimitMicroUSD,
			ProjectedRemainingMicroUSD: bs.ProjectedRemainingMicroUSD,
			RemainingFraction:          bs.RemainingFraction,
			ResetAt:                    bs.ResetAt,
			SecondsUntilReset:          bs.SecondsUntilReset,
			WarningTriggered:           bs.WarningTriggered,
			HardStopped:                bs.HardStopped,
		})
	}

	return api.ServiceStatus{
		Running:             true,
		PID:                 os.Getpid(),
		StartedAt:           d.startedAt,
		UptimeSeconds:       int64(time.Since(d.startedAt).Seconds()),
		Version:             version.Version,
		Profile:             d.paths.Profile,
		InferenceURL:        fmt.Sprintf("http://127.0.0.1:%d/v1", port),
		AnthropicURL:        fmt.Sprintf("http://127.0.0.1:%d", port),
		InferencePort:       port,
		ControlEndpoint:     d.paths.ControlSocket,
		VaultBackend:        d.vault.BackendName(),
		ActiveInFlight:      d.router.ActiveInFlight(),
		LastRouteReason:     lastReason,
		LastRouteModel:      lastModel,
		LastRouteAlias:      lastAlias,
		ModelsCachedCount:   len(models),
		ModelsStale:         stale,
		Buckets:             buckets,
		AccountsCount:       len(accounts),
		CredentialsCount:    len(creds),
		ActiveOwnerID:       policy.ActiveOwnerID,
		ActiveStrategy:      policy.DefaultStrategy,
		FallbackConsent:     policy.FallbackConsent,
		ConfirmedClientSeen: d.gateway.ConfirmedClients(),
		TodayRequests:             today.TotalRequests,
		TodayInputTokens:          today.InputTokens,
		TodayOutputTokens:         today.OutputTokens,
		TodayCachedTokens:         today.CachedTokens,
		TodayTotalTokens:          today.InputTokens + today.OutputTokens,
		TodayCostMicroUSD:         today.KnownCostMicroUSD,
		TodayCacheSavingsMicroUSD: today.CacheSavingsMicroUSD,
		AccountSummaries:          summaries,
	}
}

func (d *Daemon) applyAutostart(enabled bool) error {
	dryDir := os.Getenv("TAMUMUX_AUTOSTART_DRYRUN")
	if dryDir == "" && d.paths.Profile != config.DefaultProfile {
		// Never mutate real OS login items for non-default test profiles.
		dryDir = filepath.Join(d.paths.RootDir, "autostart-preview")
	}
	return autostart.SetEnabled(autostart.Options{
		Profile:   d.paths.Profile,
		DryRunDir: dryDir,
	}, enabled)
}

func newCredentialID() string {
	return "cred_" + uuid.NewString()[:8]
}

func sessionPinRetention(logRetentionDays int) time.Duration {
	days := logRetentionDays
	if days < 7 {
		days = 7
	}
	return time.Duration(days) * 24 * time.Hour
}

func daemonLifecycleCommands(profile, installDir, helperPath string, inferencePort int) (restart, health []string) {
	if exe, err := os.Executable(); err == nil {
		restart = []string{exe, "--profile", profile}
	}
	cliName := "tamumux"
	if runtime.GOOS == "windows" {
		cliName += ".exe"
	}
	if installDir != "" {
		cand := filepath.Join(installDir, cliName)
		if _, err := os.Stat(cand); err == nil {
			return restart, []string{cand, "--profile", profile, "status", "--json"}
		}
	}
	if p, err := exec.LookPath(cliName); err == nil {
		return restart, []string{p, "--profile", profile, "status", "--json"}
	}
	if helperPath != "" && inferencePort > 0 {
		return restart, []string{helperPath, "--health-check", "--health-url", fmt.Sprintf("http://127.0.0.1:%d/healthz", inferencePort)}
	}
	return restart, nil
}

func (d *Daemon) refreshUpdaterLifecycle() {
	if d.updater == nil {
		return
	}
	restart, health := daemonLifecycleCommands(d.paths.Profile, d.installDir, d.helperPath, d.InferencePort())
	d.updater.SetLifecycleCommands(restart, health)
}

func (d *Daemon) activateInference(ln net.Listener) {
	srv := &http.Server{
		Handler:           d.gateway.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	d.mu.Lock()
	oldSrv := d.inferenceSrv
	d.inferenceLn = ln
	d.inferenceSrv = srv
	d.mu.Unlock()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = d.store.AppendAudit(api.AuditEvent{
				Level:           "error",
				Category:        "gateway",
				ReasonCode:      "inference_serve_error",
				MessageRedacted: api.RedactSecrets(err.Error()),
			})
		}
	}()
	if oldSrv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = oldSrv.Shutdown(shutCtx)
		cancel()
	}
}

func (d *Daemon) scheduleRestart() {
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = d.Shutdown(context.Background(), true)
	}()
}
