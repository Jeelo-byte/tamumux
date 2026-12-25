package ipc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
)

// Client communicates with the shared background tamumuxd service strictly over authenticated user-only IPC.
type Client struct {
	paths      config.Paths
	httpClient *http.Client
}

func NewClient(paths config.Paths) *Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return DialControl(ctx, paths.ControlSocket)
		},
		DisableCompression: false,
	}
	return &Client{
		paths: paths,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   30 * time.Second,
		},
	}
}

func (c *Client) Paths() config.Paths { return c.paths }

// Ping checks whether tamumuxd is currently reachable over IPC.
func (c *Client) Ping(ctx context.Context) error {
	var out map[string]interface{}
	return c.doJSON(ctx, http.MethodGet, "/control/v1/ping", nil, &out)
}

// EnsureRunning pings tamumuxd and starts it detached on demand if not running.
func (c *Client) EnsureRunning(ctx context.Context) error {
	if err := c.Ping(ctx); err == nil {
		return nil
	}
	bin, err := FindDaemonBinary()
	if err != nil {
		return fmt.Errorf("tamumuxd not running and binary not found: %w", err)
	}
	args := []string{"--profile", c.paths.Profile}
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "TAMUMUX_PROFILE="+c.paths.Profile)
	if home := os.Getenv("TAMUMUX_HOME"); home != "" {
		cmd.Env = append(cmd.Env, "TAMUMUX_HOME="+home)
	}
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start tamumuxd: %w", err)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if err := c.Ping(ctx); err == nil {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("timed out waiting for tamumuxd control IPC to become ready")
}

// FindDaemonBinary locates tamumuxd next to the current executable or in PATH.
func FindDaemonBinary() (string, error) {
	name := "tamumuxd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if envBin := strings.TrimSpace(os.Getenv("TAMUMUXD_BIN")); envBin != "" {
		if _, err := os.Stat(envBin); err == nil {
			return envBin, nil
		}
	}
	if exe, err := os.Executable(); err == nil {
		candidates := []string{exe}
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != exe {
			candidates = append(candidates, resolved)
		}
		for _, binPath := range candidates {
			dir := filepath.Dir(binPath)
			candidate := filepath.Join(dir, name)
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
			// macOS .app bundle helper path: Contents/Helpers/tamumuxd
			alt := filepath.Join(dir, "..", "Helpers", name)
			if _, err := os.Stat(alt); err == nil {
				return alt, nil
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("%s not found alongside executable or in PATH", name)
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody interface{}, respOut interface{}) error {
	token, err := ReadControlToken(c.paths)
	if err != nil {
		return fmt.Errorf("read control token (is tamumuxd running?): %w", err)
	}
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://tamumux.ipc"+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set(ControlTokenHeader, token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := c.httpClient
	if strings.HasPrefix(path, "/control/v1/update/") {
		client = &http.Client{Transport: client.Transport, Timeout: 10 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errObj struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errObj)
		if errObj.Error != "" {
			return fmt.Errorf("control API (%d): %s", resp.StatusCode, errObj.Error)
		}
		return fmt.Errorf("control API (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if respOut != nil && len(raw) > 0 {
		return json.Unmarshal(raw, respOut)
	}
	return nil
}

// --- Typed Control API Methods ---

func (c *Client) Status(ctx context.Context) (api.ServiceStatus, error) {
	var out api.ServiceStatus
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/status", nil, &out)
}

func (c *Client) Shutdown(ctx context.Context, drain bool) error {
	return c.doJSON(ctx, http.MethodPost, "/control/v1/service/shutdown", map[string]bool{"drain": drain}, nil)
}

func (c *Client) GetSettings(ctx context.Context) (config.Settings, error) {
	var out config.Settings
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/settings", nil, &out)
}

func (c *Client) UpdateSettings(ctx context.Context, s config.Settings) (config.Settings, error) {
	var out config.Settings
	return out, c.doJSON(ctx, http.MethodPut, "/control/v1/settings", s, &out)
}

func (c *Client) LocalKey(ctx context.Context) (string, error) {
	var out struct {
		LocalKey string `json:"local_key"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/control/v1/local-key/reveal", map[string]bool{"confirm": true}, &out)
	return out.LocalKey, err
}

func (c *Client) RotateLocalKey(ctx context.Context) (string, error) {
	var out struct {
		LocalKey string `json:"local_key"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/control/v1/local-key/rotate", map[string]bool{"confirm": true}, &out)
	return out.LocalKey, err
}

func (c *Client) ListOwners(ctx context.Context) ([]api.Owner, error) {
	var out []api.Owner
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/owners", nil, &out)
}

func (c *Client) CreateOwner(ctx context.Context, owner api.Owner) (api.Owner, error) {
	var out api.Owner
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/owners", owner, &out)
}

type AddGroupKeyRequest struct {
	Alias     string `json:"alias"`
	Secret    string `json:"secret"`
	TestAfter bool   `json:"test_after,omitempty"`
}

type AddGroupKeyResult struct {
	Credential api.Credential        `json:"credential"`
	Commercial api.BudgetBucket      `json:"commercial"`
	Hosted     api.BudgetBucket      `json:"hosted"`
	Test       *TestCredentialResult `json:"test,omitempty"`
}

type GroupLimitsUpdate struct {
	CommercialDailyLimitMicroUSD *int64 `json:"commercial_daily_limit_microusd,omitempty"`
	HostedDailyLimitMicroUSD     *int64 `json:"hosted_daily_limit_microusd,omitempty"`
	WarnThresholdPct             *int   `json:"warn_threshold_pct,omitempty"`
	HardCapEnabled               *bool  `json:"hard_cap_enabled,omitempty"`
}

func (c *Client) ListGroups(ctx context.Context) ([]api.PoolGroupSummary, error) {
	var out []api.PoolGroupSummary
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/groups", nil, &out)
}

func (c *Client) SaveGroup(ctx context.Context, owner api.Owner) (api.PoolGroupSummary, error) {
	var out api.PoolGroupSummary
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/groups", owner, &out)
}

func (c *Client) DeleteGroup(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/control/v1/groups/"+url.PathEscape(id), nil, nil)
}

func (c *Client) GroupLocalKey(ctx context.Context, groupID string) (string, error) {
	var out struct {
		LocalKey string `json:"local_key"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/control/v1/groups/"+url.PathEscape(groupID)+"/local-key/reveal", map[string]bool{"confirm": true}, &out)
	return out.LocalKey, err
}

func (c *Client) RotateGroupLocalKey(ctx context.Context, groupID string) (string, error) {
	var out struct {
		LocalKey string `json:"local_key"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/control/v1/groups/"+url.PathEscape(groupID)+"/local-key/rotate", map[string]bool{"confirm": true}, &out)
	return out.LocalKey, err
}

func (c *Client) SetGroupActiveKey(ctx context.Context, groupID, credID string) error {
	return c.doJSON(ctx, http.MethodPut, "/control/v1/groups/"+url.PathEscape(groupID)+"/active-key", map[string]string{"credential_id": credID}, nil)
}

func (c *Client) AddGroupKey(ctx context.Context, groupID string, req AddGroupKeyRequest) (AddGroupKeyResult, error) {
	var out AddGroupKeyResult
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/groups/"+url.PathEscape(groupID)+"/keys", req, &out)
}

func (c *Client) UpdateGroupLimits(ctx context.Context, groupID string, req GroupLimitsUpdate) error {
	return c.doJSON(ctx, http.MethodPut, "/control/v1/groups/"+url.PathEscape(groupID)+"/limits", req, nil)
}

func (c *Client) ListBuckets(ctx context.Context) ([]api.BucketStatus, error) {
	var out []api.BucketStatus
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/buckets", nil, &out)
}

func (c *Client) UpsertBucket(ctx context.Context, b api.BudgetBucket) (api.BudgetBucket, error) {
	var out api.BudgetBucket
	return out, c.doJSON(ctx, http.MethodPut, "/control/v1/buckets", b, &out)
}

func (c *Client) ListAccounts(ctx context.Context) ([]api.Account, error) {
	var out []api.Account
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/accounts", nil, &out)
}

func (c *Client) UpsertAccount(ctx context.Context, a api.Account) (api.Account, error) {
	var out api.Account
	return out, c.doJSON(ctx, http.MethodPut, "/control/v1/accounts", a, &out)
}

func (c *Client) DeleteAccount(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/control/v1/accounts/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListCredentials(ctx context.Context) ([]api.Credential, error) {
	var out []api.Credential
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/credentials", nil, &out)
}

type UpsertCredentialRequest struct {
	ID        string `json:"id,omitempty"`
	AccountID string `json:"account_id"`
	Alias     string `json:"alias"`
	Secret    string `json:"secret,omitempty"` // sent over local authenticated IPC only; stored strictly in OS Vault
	Priority  int    `json:"priority"`
	Enabled   bool   `json:"enabled"`
}

func (c *Client) UpsertCredential(ctx context.Context, req UpsertCredentialRequest) (api.Credential, error) {
	var out api.Credential
	return out, c.doJSON(ctx, http.MethodPut, "/control/v1/credentials", req, &out)
}

func (c *Client) DeleteCredential(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/control/v1/credentials/"+url.PathEscape(id), nil, nil)
}

type TestCredentialResult struct {
	OK          bool     `json:"ok"`
	HTTPStatus  int      `json:"http_status"`
	LatencyMs   int64    `json:"latency_ms"`
	ModelsCount int      `json:"models_count"`
	SampleIDs   []string `json:"sample_ids,omitempty"`
	Error       string   `json:"error,omitempty"`
}

func (c *Client) TestCredential(ctx context.Context, id string) (TestCredentialResult, error) {
	var out TestCredentialResult
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/credentials/"+url.PathEscape(id)+"/test", nil, &out)
}

func (c *Client) GetRoutingPolicy(ctx context.Context) (api.RoutingPolicy, error) {
	var out api.RoutingPolicy
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/routing/policy", nil, &out)
}

func (c *Client) UpdateRoutingPolicy(ctx context.Context, p api.RoutingPolicy) (api.RoutingPolicy, error) {
	var out api.RoutingPolicy
	return out, c.doJSON(ctx, http.MethodPut, "/control/v1/routing/policy", p, &out)
}

func (c *Client) SimulateRoute(ctx context.Context, req api.SimulateRouteRequest) (api.SimulateRouteResponse, error) {
	var out api.SimulateRouteResponse
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/routing/simulate", req, &out)
}

func (c *Client) ListModels(ctx context.Context, refresh bool) ([]api.ModelInfo, error) {
	path := "/control/v1/models"
	if refresh {
		path += "?refresh=true"
	}
	var out []api.ModelInfo
	return out, c.doJSON(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) ListModelPrices(ctx context.Context) ([]api.ModelPrice, error) {
	var out []api.ModelPrice
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/prices", nil, &out)
}

func (c *Client) UpsertModelPrice(ctx context.Context, p api.ModelPrice) (api.ModelPrice, error) {
	var out api.ModelPrice
	return out, c.doJSON(ctx, http.MethodPut, "/control/v1/prices", p, &out)
}

func (c *Client) DeleteModelPrice(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/control/v1/prices?id="+url.QueryEscape(id), nil, nil)
}

func (c *Client) PricingCatalogStatus(ctx context.Context) (api.PricingCatalogStatus, error) {
	var out api.PricingCatalogStatus
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/prices/catalog", nil, &out)
}

func (c *Client) SyncPricingCatalog(ctx context.Context) (api.PricingCatalogStatus, error) {
	var out api.PricingCatalogStatus
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/prices/sync", nil, &out)
}

func (c *Client) RecordSnapshot(ctx context.Context, snap api.BalanceSnapshot) (api.BalanceSnapshot, error) {
	var out api.BalanceSnapshot
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/snapshots", snap, &out)
}

func (c *Client) ListSnapshots(ctx context.Context, bucketID string) ([]api.BalanceSnapshot, error) {
	path := "/control/v1/snapshots"
	if bucketID != "" {
		path += "?bucket_id=" + url.QueryEscape(bucketID)
	}
	var out []api.BalanceSnapshot
	return out, c.doJSON(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) UsageReport(ctx context.Context, q api.UsageQuery) (api.UsageReport, error) {
	var out api.UsageReport
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/usage/report", q, &out)
}

func (c *Client) ExportUsage(ctx context.Context, q api.UsageQuery, format string) ([]byte, error) {
	token, err := ReadControlToken(c.paths)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(map[string]interface{}{"query": q, "format": format})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://tamumux.ipc/control/v1/usage/export", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set(ControlTokenHeader, token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("export failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, nil
}

func (c *Client) ListAuditEvents(ctx context.Context, limit int, search string) ([]api.AuditEvent, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	if search != "" {
		q.Set("q", search)
	}
	var out []api.AuditEvent
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/audit?"+q.Encode(), nil, &out)
}

func (c *Client) ListRequests(ctx context.Context, limit int) ([]api.RequestRecord, error) {
	path := "/control/v1/requests"
	if limit > 0 {
		path += fmt.Sprintf("?limit=%d", limit)
	}
	var out []api.RequestRecord
	return out, c.doJSON(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) Doctor(ctx context.Context) (api.DoctorReport, error) {
	var out api.DoctorReport
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/doctor", nil, &out)
}

func (c *Client) ListIntegrations(ctx context.Context) ([]api.IntegrationStatus, error) {
	var out []api.IntegrationStatus
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/integrations", nil, &out)
}

func (c *Client) VerifyIntegration(ctx context.Context, id string) (api.IntegrationStatus, error) {
	var out api.IntegrationStatus
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/integrations/"+url.PathEscape(id)+"/verify", nil, &out)
}

type IntegrationActionRequest struct {
	ConfigPath     string   `json:"config_path,omitempty"`
	DryRun         bool     `json:"dry_run,omitempty"`
	ModelID        string   `json:"model_id,omitempty"`
	ModelIDs       []string `json:"model_ids,omitempty"`
	SyncServiceEnv bool     `json:"sync_service_env,omitempty"`
	Adopt          bool     `json:"adopt,omitempty"`
}

type IntegrationActionResult struct {
	Status     api.IntegrationStatus `json:"status"`
	Changed    bool                  `json:"changed"`
	BackupPath string                `json:"backup_path,omitempty"`
	Diff       string                `json:"diff,omitempty"`
	Message    string                `json:"message,omitempty"`
}

func (c *Client) InstallIntegration(ctx context.Context, id string, req IntegrationActionRequest) (IntegrationActionResult, error) {
	var out IntegrationActionResult
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/integrations/"+url.PathEscape(id)+"/install", req, &out)
}

func (c *Client) RemoveIntegration(ctx context.Context, id string, req IntegrationActionRequest) (IntegrationActionResult, error) {
	var out IntegrationActionResult
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/integrations/"+url.PathEscape(id)+"/remove", req, &out)
}

func (c *Client) CheckUpdate(ctx context.Context) (api.UpdateCheckResult, error) {
	var out api.UpdateCheckResult
	return out, c.doJSON(ctx, http.MethodGet, "/control/v1/update/check", nil, &out)
}

type UpdateApplyRequest struct {
	DesktopPID int    `json:"desktop_pid,omitempty"`
	Version    string `json:"version,omitempty"`
	Force      bool   `json:"force,omitempty"`
}

type UpdateActionResult struct {
	ReopenDesktop  bool   `json:"reopen_desktop,omitempty"`
	OK             bool   `json:"ok"`
	Version        string `json:"version,omitempty"`
	BackupDir      string `json:"backup_dir,omitempty"`
	RestartPending bool   `json:"restart_pending,omitempty"`
	Warning        string `json:"warning,omitempty"`
	Message        string `json:"message,omitempty"`
}

func (c *Client) ApplyUpdate(ctx context.Context, req UpdateApplyRequest) (UpdateActionResult, error) {
	var out UpdateActionResult
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/update/apply", req, &out)
}

type UpdateRollbackRequest struct {
	DesktopPID      int    `json:"desktop_pid,omitempty"`
	BackupDir       string `json:"backup_dir,omitempty"`
	ConfirmDataLoss bool   `json:"confirm_data_loss"`
}

func (c *Client) RollbackUpdate(ctx context.Context, req UpdateRollbackRequest) (UpdateActionResult, error) {
	var out UpdateActionResult
	return out, c.doJSON(ctx, http.MethodPost, "/control/v1/update/rollback", req, &out)
}

// SubscribeEvents streams live ControlEvents from tamumuxd over authenticated IPC SSE.
func (c *Client) SubscribeEvents(ctx context.Context, onEvent func(api.ControlEvent)) error {
	token, err := ReadControlToken(c.paths)
	if err != nil {
		return err
	}
	streamClient := &http.Client{
		Transport: c.httpClient.Transport,
		Timeout:   0, // long-lived SSE stream
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://tamumux.ipc/control/v1/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set(ControlTokenHeader, token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("control SSE failed: status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "" {
				continue
			}
			var ev api.ControlEvent
			if err := json.Unmarshal([]byte(payload), &ev); err == nil {
				onEvent(ev)
			}
		}
	}
	return scanner.Err()
}
