package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
	"github.com/jeelo-byte/tamumux/internal/store"
	"github.com/jeelo-byte/tamumux/internal/vault"
)

func TestDaemonVerticalSliceLiveSyncAndPrivacy(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	t.Setenv("TAMUMUX_VAULT", "file")

	mock := mocktamu.NewServer(mocktamu.Options{})
	defer mock.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, err := StartDaemon(ctx, DaemonOptions{
		Profile:       "e2e-slice",
		EphemeralPort: true,
	})
	if err != nil {
		// If port 0 isn't overridden because PortOverride==0 uses default 4000, use an ephemeral free port.
		t.Fatalf("StartDaemon: %v", err)
	}
	defer func() { _ = d.Shutdown(context.Background(), true) }()

	// Verify single-instance lock rejects duplicate daemon on same profile.
	if _, err := StartDaemon(ctx, DaemonOptions{Profile: "e2e-slice"}); !errors.Is(err, ipc.ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning for second daemon, got %v", err)
	}

	// Simulate GUI, CLI, and TUI all connecting over authenticated user IPC.
	guiClient := ipc.NewClient(d.Paths())
	cliClient := ipc.NewClient(d.Paths())
	tuiClient := ipc.NewClient(d.Paths())

	// TUI subscribes to live IPC SSE events.
	evCh := make(chan api.ControlEvent, 32)
	sseCtx, sseCancel := context.WithCancel(ctx)
	defer sseCancel()
	go func() {
		_ = tuiClient.SubscribeEvents(sseCtx, func(ev api.ControlEvent) {
			select {
			case evCh <- ev:
			default:
			}
		})
	}()
	time.Sleep(150 * time.Millisecond)

	// GUI creates account + upstream credential (with canary secret).
	canarySecret := "sk-tamu-canary-secret-445566"
	acc, err := guiClient.UpsertAccount(ctx, api.Account{
		ID:                "acc_mock_comm",
		OwnerID:           store.DefaultOwnerID,
		BudgetBucketID:    store.DefaultCommercialBucketID,
		ProviderType:      api.ProviderTAMU,
		Name:              "Mock Commercial",
		BaseURL:           mock.URL(),
		UpstreamPrefix:    "/openai",
		Enabled:           true,
		Priority:          1,
		Weight:            10,
		MaxConcurrency:    4,
		AllowedModels:     []string{"protected.gpt-4.1", "mock-commercial"},
		SupportsResponses: true,
		SupportsTools:     true,
		SupportsStreaming: true,
	})
	if err != nil {
		t.Fatalf("GUI UpsertAccount: %v", err)
	}
	cred, err := guiClient.UpsertCredential(ctx, ipc.UpsertCredentialRequest{
		ID:        "k_primary",
		AccountID: acc.ID,
		Alias:     "primary-personal",
		Secret:    canarySecret,
		Priority:  1,
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("GUI UpsertCredential: %v", err)
	}
	if !cred.HasSecret {
		t.Fatalf("expected HasSecret=true")
	}

	// CLI edits commercial bucket cap ($18.00 + warn 75%).
	buckets, err := cliClient.ListBuckets(ctx)
	if err != nil {
		t.Fatalf("CLI ListBuckets: %v", err)
	}
	var commBucket api.BudgetBucket
	for _, bs := range buckets {
		if bs.Bucket.ID == store.DefaultCommercialBucketID {
			commBucket = bs.Bucket
		}
	}
	commBucket.DailyLimitMicroUSD = 18_000_000
	commBucket.WarnThresholdPct = 75
	if _, err := cliClient.UpsertBucket(ctx, commBucket); err != nil {
		t.Fatalf("CLI UpsertBucket: %v", err)
	}

	// Verify TUI observes live SSE updates and identical state immediately without restart!
	seenTypes := map[string]bool{}
	deadline := time.After(2 * time.Second)
	for !(seenTypes["account"] && seenTypes["credential"] && seenTypes["bucket"]) {
		select {
		case ev := <-evCh:
			seenTypes[ev.Type] = true
		case <-deadline:
			t.Fatalf("TUI missed live SSE events, saw=%v", seenTypes)
		}
	}
	tuiBuckets, err := tuiClient.ListBuckets(ctx)
	if err != nil {
		t.Fatalf("TUI ListBuckets: %v", err)
	}
	foundLimit := int64(0)
	for _, bs := range tuiBuckets {
		if bs.Bucket.ID == store.DefaultCommercialBucketID {
			foundLimit = bs.Bucket.DailyLimitMicroUSD
		}
	}
	if foundLimit != 18_000_000 {
		t.Fatalf("TUI expected synced limit 18000000, got %d", foundLimit)
	}

	// Asking for prices before listing models should discover catalog rates.
	prices, err := cliClient.ListModelPrices(ctx)
	if err != nil || len(prices) != 1 || prices[0].ModelID != "protected.gpt-4.1" || prices[0].InputMicroUSDPerMTok != 2_000_000 {
		t.Fatalf("cold-cache prices: %+v, %v", prices, err)
	}

	// Configure a price for protected.gpt-4.1 ($1/MTok in, $2/MTok out) and record a $14.00 snapshot.
	if _, err := cliClient.UpsertModelPrice(ctx, api.ModelPrice{
		ModelID:               "protected.gpt-4.1",
		BucketKey:             api.BucketCommercialCloud,
		InputMicroUSDPerMTok:  1_000_000,
		OutputMicroUSDPerMTok: 2_000_000,
		SourceLabel:           "user-entered",
	}); err != nil {
		t.Fatalf("UpsertModelPrice: %v", err)
	}
	if _, err := cliClient.RecordSnapshot(ctx, api.BalanceSnapshot{
		BucketID:                  store.DefaultCommercialBucketID,
		ReportedRemainingMicroUSD: 14_000_000,
		CapturedAt:                time.Now().UTC().Add(-1 * time.Second),
		Provenance:                api.SnapshotManual,
	}); err != nil {
		t.Fatalf("RecordSnapshot: %v", err)
	}

	// Test credential via /openai/models discovery.
	testRes, err := cliClient.TestCredential(ctx, cred.ID)
	if err != nil || !testRes.OK || testRes.ModelsCount == 0 {
		t.Fatalf("TestCredential failed: res=%+v err=%v", testRes, err)
	}

	// Get stable local bearer key and send a real streaming chat completion with canary prompt.
	localKey, err := cliClient.LocalKey(ctx)
	if err != nil {
		t.Fatalf("LocalKey: %v", err)
	}
	canaryPrompt := "CANARY_PROMPT_TOP_SECRET_9911"
	body := `{"model":"protected.gpt-4.1","stream":true,"messages":[{"role":"user","content":"` + canaryPrompt + `"}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+d.InferenceAddr()+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+localKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "opencode/2.6.7")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/chat/completions: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(raw))
	}
	var streamed strings.Builder
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		streamed.WriteString(sc.Text())
		streamed.WriteByte('\n')
	}
	if !strings.Contains(streamed.String(), "[DONE]") {
		t.Fatalf("expected SSE [DONE] marker in stream")
	}

	// Verify usage record persisted & confirmed client recorded.
	rep, err := cliClient.UsageReport(ctx, api.UsageQuery{Range: "today"})
	if err != nil {
		t.Fatalf("UsageReport: %v", err)
	}
	if rep.TotalRequests < 1 || rep.TotalAttempts < 1 {
		t.Fatalf("expected persisted usage record, got reqs=%d attempts=%d", rep.TotalRequests, rep.TotalAttempts)
	}
	status, err := cliClient.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if _, seen := status.ConfirmedClientSeen["opencode"]; !seen {
		t.Fatalf("expected opencode confirmed client traffic, got %v", status.ConfirmedClientSeen)
	}

	// PRIVACY CANARY CHECK: ensure neither canarySecret, localKey, nor canaryPrompt appear in SQLite, audit, exports, or doctor!
	csvExport, err := cliClient.ExportUsage(ctx, api.UsageQuery{Range: "today"}, "csv")
	if err != nil {
		t.Fatalf("ExportUsage CSV: %v", err)
	}
	jsonExport, err := cliClient.ExportUsage(ctx, api.UsageQuery{Range: "today"}, "json")
	if err != nil {
		t.Fatalf("ExportUsage JSON: %v", err)
	}
	audits, err := cliClient.ListAuditEvents(ctx, 200, "")
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	auditJSON, _ := json.Marshal(audits)
	doc, err := cliClient.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	docJSON, _ := json.Marshal(doc)
	dbBytes, _ := os.ReadFile(d.Paths().DatabaseFile)
	walBytes, _ := os.ReadFile(d.Paths().DatabaseFile + "-wal")

	canaries := []string{canarySecret, localKey, canaryPrompt}
	artifacts := map[string][]byte{
		"csv_export":  csvExport,
		"json_export": jsonExport,
		"audit_json":  auditJSON,
		"doctor_json": docJSON,
		"sqlite_db":   dbBytes,
		"sqlite_wal":  walBytes,
	}
	for name, data := range artifacts {
		for _, c := range canaries {
			if bytes.Contains(data, []byte(c)) {
				t.Fatalf("PRIVACY VIOLATION: canary %q leaked into %s!", c, name)
			}
		}
	}

	// Ensure local vault DOES hold local key cleanly.
	v, err := vault.Open(d.Paths())
	if err != nil || !v.Has(localKeyVaultRef) {
		t.Fatalf("expected local key in vault")
	}
}
