package widgets

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/jeelo-byte/tamumux/internal/api"
)

func TestFormatSummaryAndTokens(t *testing.T) {
	if got := FormatTokens(950); got != "950" {
		t.Fatalf("got %q, want 950", got)
	}
	if got := FormatTokens(12_450); got != "12.4k" {
		t.Fatalf("got %q, want 12.4k", got)
	}
	if got := FormatTokens(1_850_000); got != "1.9M" {
		t.Fatalf("got %q, want 1.9M", got)
	}

	rem := int64(13_400_000)
	frac := 0.67
	st := api.ServiceStatus{
		Running:           true,
		Profile:           "default",
		AccountsCount:     2,
		CredentialsCount:  3,
		TodayRequests:     14,
		TodayInputTokens:  8400,
		TodayOutputTokens: 4000,
		TodayTotalTokens:  12400,
		TodayCostMicroUSD: 600_000,
		Buckets: []api.BucketStatus{
			{
				Bucket: api.BudgetBucket{
					ID:                 "commercial_cloud",
					BucketKey:          api.BucketCommercialCloud,
					Name:               "Commercial Cloud",
					DailyLimitMicroUSD: 20_000_000,
				},
				LocalSpendWindowMicroUSD:   6_600_000,
				ProjectedRemainingMicroUSD: &rem,
				RemainingFraction:          &frac,
				SecondsUntilReset:          3*3600 + 20*60,
			},
		},
		AccountSummaries: []api.AccountUsageSummary{
			{
				AccountID:              "acc_1",
				AccountName:            "TAMU Commercial",
				Enabled:                true,
				KeysTotal:              2,
				KeysHealthy:            2,
				TotalTokensToday:       12400,
				KnownCostTodayMicroUSD: 600_000,
			},
		},
	}

	sum := FormatSummary(st)
	if sum.Title != "TMX $13.40 left" {
		t.Fatalf("Title = %q, want TMX $13.40 left", sum.Title)
	}
	if !sum.HasProgress || sum.Progress < 0.32 || sum.Progress > 0.34 {
		t.Fatalf("Progress = %v (has=%v), want ~0.33", sum.Progress, sum.HasProgress)
	}
	if !strings.Contains(sum.Subtitle, "12.4k tok today") || !strings.Contains(sum.Subtitle, "resets 3h 20m") {
		t.Fatalf("unexpected subtitle: %q", sum.Subtitle)
	}
	if len(sum.Lines) < 4 {
		t.Fatalf("expected detailed lines, got %v", sum.Lines)
	}
}

func TestAtollClientLifecycle(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var mu sync.Mutex
	var methods []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			var req rpcRequest
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()
			var result interface{}
			switch req.Method {
			case "atoll.checkAuthorization":
				result = map[string]bool{"authorized": false}
			case "atoll.requestAuthorization":
				result = map[string]bool{"authorized": true}
			case "atoll.presentLiveActivity", "atoll.updateLiveActivity", "atoll.dismissLiveActivity":
				result = map[string]bool{"ok": true}
			default:
				result = map[string]bool{"ok": true}
			}
			raw, _ := json.Marshal(result)
			_ = conn.WriteJSON(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: raw})
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	client := NewAtollClient(wsURL, "com.tamumux.test")
	ctx := context.Background()

	st := api.ServiceStatus{
		Running:          true,
		Profile:          "default",
		TodayRequests:    5,
		TodayTotalTokens: 3200,
	}
	if err := client.Sync(ctx, st); err != nil {
		t.Fatalf("first Sync failed: %v", err)
	}
	st.TodayTotalTokens = 6400
	if err := client.Sync(ctx, st); err != nil {
		t.Fatalf("second Sync failed: %v", err)
	}
	if err := client.Dismiss(ctx); err != nil {
		t.Fatalf("Dismiss failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"atoll.checkAuthorization",
		"atoll.requestAuthorization",
		"atoll.presentLiveActivity",
		"atoll.updateLiveActivity",
		"atoll.dismissLiveActivity",
	}
	if len(methods) != len(want) {
		t.Fatalf("methods = %v, want %v", methods, want)
	}
	for i := range want {
		if methods[i] != want[i] {
			t.Fatalf("methods[%d] = %q, want %q", i, methods[i], want[i])
		}
	}
}
