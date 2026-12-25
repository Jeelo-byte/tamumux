package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
	"github.com/jeelo-byte/tamumux/internal/store"
)

func TestLocalGroupKeysScopeInferenceAndDiscovery(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	f.policy.ExperimentalMultiAccountPool = true
	f.policy.ActiveOwnerID = "group-b"
	f.owners = []api.Owner{
		{ID: store.DefaultOwnerID, LocalKeyVaultRef: localKeyRef},
		{ID: "group-b", LocalKeyVaultRef: "group_b_key"},
	}
	const groupKey = "local-group-b-canary"
	if err := f.v.Set("group_b_key", groupKey); err != nil {
		t.Fatal(err)
	}

	groupB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+keyB {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/openai/models" {
			io.WriteString(w, `{"object":"list","data":[{"id":"claude-opus-5-5"},{"id":"meta-models/Muse-Glimmer-30B"}]}`)
			return
		}
		io.WriteString(w, `{"id":"chat-group-b","object":"chat.completion","model":"mock-commercial","choices":[{"index":0,"message":{"role":"assistant","content":"Group B"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(groupB.Close)
	f.accounts = append(f.accounts, api.Account{ID: "account-b", OwnerID: "group-b", BudgetBucketID: "account-b", ProviderType: api.ProviderTAMU, BaseURL: groupB.URL, UpstreamPrefix: "/openai", Enabled: true})
	f.buckets["account-b"] = api.BudgetBucket{ID: "account-b", OwnerID: "group-b", BucketKey: api.BucketCommercialCloud}
	f.creds[1].AccountID, f.creds[1].CommercialBucketID, f.creds[1].HostedBucketID = "account-b", "account-b", "hosted-b"

	for _, tc := range []struct {
		name, owner, token, alias string
	}{
		{"default group", store.DefaultOwnerID, local, "alias-a"},
		{"group B", "group-b", groupKey, "alias-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tc.token) }
			if w := f.do("POST", chatPath, prompt, auth); w.Code != 200 {
				t.Fatalf("inference returned %d %s", w.Code, w.Body.String())
			}
			if _, _, alias := f.LastRoute(); alias != tc.alias || f.records[len(f.records)-1].OwnerID != tc.owner {
				t.Fatalf("routed to %q, recorded owner %q", alias, f.records[len(f.records)-1].OwnerID)
			}
			w := f.do("GET", "/v1/models", "", auth)
			var list struct{ Data []api.ModelInfo }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
				t.Fatalf("model discovery returned %d %s", w.Code, w.Body.String())
			}
			models := map[string]api.BucketKey{}
			for _, m := range list.Data {
				models[m.ID] = m.BucketKey
			}
			if tc.owner == store.DefaultOwnerID {
				if models["mock-commercial"] != api.BucketCommercialCloud || models["claude-opus-5-5"] != "" {
					t.Fatalf("default group models: %v", models)
				}
			} else if len(models) != 2 || models["claude-opus-5-5"] != api.BucketCommercialCloud || models["meta-models/Muse-Glimmer-30B"] != api.BucketTAMUSHosted {
				t.Fatalf("group B models: %v", models)
			}
		})
	}
	for _, headers := range []struct{ auth, key string }{
		{"Bearer incorrect", ""},
		{"Bearer " + local, groupKey},
	} {
		w := f.do("POST", chatPath, prompt, func(r *http.Request) {
			r.Header.Set("Authorization", headers.auth)
			if headers.key != "" {
				r.Header.Set("X-Api-Key", headers.key)
			}
		})
		if w.Code != 401 {
			t.Fatalf("expected authentication failure, got %d", w.Code)
		}
	}
}

func TestPooledUpstreamErrorsFailOverWithinGroup(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := setup(t, mocktamu.Options{})
			f.policy.ExperimentalMultiAccountPool = true
			f.policy.MaxAttempts = 1
			var attempts atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				switch r.Header.Get("Authorization") {
				case "Bearer " + keyA:
					w.WriteHeader(status)
				case "Bearer " + keyB:
					io.WriteString(w, `{"id":"chat-retry","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"second key"},"finish_reason":"stop"}]}`)
				default:
					w.WriteHeader(http.StatusUnauthorized)
				}
			}))
			t.Cleanup(up.Close)
			f.accounts[0].BaseURL = up.URL
			w := f.do("POST", chatPath, prompt)
			if w.Code != 200 || !strings.Contains(w.Body.String(), "second key") || attempts.Load() != 2 {
				t.Fatalf("failover returned %d %s after %d upstream attempts", w.Code, w.Body.String(), attempts.Load())
			}
			if len(f.outcomes) != 2 || f.outcomes[0].Status != api.AttemptUncertain || f.outcomes[0].HTTPStatus != status || f.outcomes[1].Status != api.AttemptCompleted || f.cooldown["a"].IsZero() {
				t.Fatalf("unexpected outcomes or cooldown: %+v %v", f.outcomes, f.cooldown)
			}
		})
	}
}
