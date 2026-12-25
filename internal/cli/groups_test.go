package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

type groupFixture struct {
	mu       sync.Mutex
	groups   []api.PoolGroupSummary
	localKey map[string]string
	limits   map[string]ipc.GroupLimitsUpdate
	secrets  []string
	active   map[string]string
}

func newGroupFixture() *groupFixture {
	return &groupFixture{
		groups: []api.PoolGroupSummary{
			sampleGroup("default", "Default", false, "", []api.KeyPoolStatus{
				sampleGroupKey("cred_default", "tamu-primary", true),
			}, 2_000_000, 20_000_000, 8_000_000, 100_000_000, "tmx_local_••••aaaa"),
			sampleGroup("own_lab", "Lab", false, "cred_lab", []api.KeyPoolStatus{
				sampleGroupKey("cred_lab", "lab-primary", true),
				sampleGroupKey("cred_dup1", "dup-alias", false),
				sampleGroupKey("cred_dup2", "dup-alias", false),
			}, 1_000_000, 20_000_000, 4_000_000, 100_000_000, "tmx_local_••••bbbb"),
		},
		localKey: map[string]string{
			"default": "tmx_local_default_secret_canary",
			"own_lab": "tmx_local_lab_secret_canary",
		},
		limits: map[string]ipc.GroupLimitsUpdate{},
		active: map[string]string{"own_lab": "cred_lab", "default": "cred_default"},
	}
}

func sampleGroup(id, name string, pooling bool, active string, keys []api.KeyPoolStatus, commSpent, commLimit, hostSpent, hostLimit int64, masked string) api.PoolGroupSummary {
	return api.PoolGroupSummary{
		Owner:              api.Owner{ID: id, Name: name, Kind: api.OwnerIndividual, ActiveCredentialID: active},
		LocalKeyMasked:     masked,
		HasLocalKey:        true,
		PoolingEnabled:     pooling,
		ActiveCredentialID: active,
		Keys:               keys,
		Commercial:         api.GlobalBucketPoolSummary{BucketKey: api.BucketCommercialCloud, ObservedSpendMicroUSD: commSpent, DailyLimitMicroUSD: commLimit},
		Hosted:             api.GlobalBucketPoolSummary{BucketKey: api.BucketTAMUSHosted, ObservedSpendMicroUSD: hostSpent, DailyLimitMicroUSD: hostLimit},
	}
}

func sampleGroupKey(id, alias string, active bool) api.KeyPoolStatus {
	return api.KeyPoolStatus{Credential: api.Credential{ID: id, Alias: alias, HasSecret: true}, IsActive: active}
}

func (g *groupFixture) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/groups", func(w http.ResponseWriter, _ *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		_ = json.NewEncoder(w).Encode(g.groups)
	})
	mux.HandleFunc("POST /control/v1/groups", func(w http.ResponseWriter, r *http.Request) {
		var owner api.Owner
		if err := json.NewDecoder(r.Body).Decode(&owner); err != nil || strings.TrimSpace(owner.Name) == "" {
			http.Error(w, `{"error":"invalid group"}`, http.StatusBadRequest)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if owner.ID == "" {
			if owner.Kind == "" {
				owner.Kind = api.OwnerIndividual
			}
			owner.ID = "own_new"
			summary := sampleGroup(owner.ID, owner.Name, false, "", nil, 0, 20_000_000, 0, 100_000_000, "tmx_local_••••cccc")
			g.groups = append(g.groups, summary)
			g.localKey[owner.ID] = "tmx_local_new_secret_canary"
			_ = json.NewEncoder(w).Encode(summary)
			return
		}
		for i, group := range g.groups {
			if group.Owner.ID != owner.ID {
				continue
			}
			group.Owner.Name = owner.Name
			if owner.Kind != "" {
				group.Owner.Kind = owner.Kind
			}
			g.groups[i] = group
			_ = json.NewEncoder(w).Encode(group)
			return
		}
		http.Error(w, `{"error":"group not found"}`, http.StatusNotFound)
	})
	mux.HandleFunc("GET /control/v1/owners", func(w http.ResponseWriter, _ *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		owners := make([]api.Owner, 0, len(g.groups))
		for _, group := range g.groups {
			owners = append(owners, group.Owner)
		}
		_ = json.NewEncoder(w).Encode(owners)
	})
	mux.HandleFunc("DELETE /control/v1/groups/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "default" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"the default group cannot be deleted"}`)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		next := g.groups[:0]
		found := false
		for _, group := range g.groups {
			if group.Owner.ID == id {
				found = true
				continue
			}
			next = append(next, group)
		}
		if !found {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"group not found"}`)
			return
		}
		g.groups = next
		fmt.Fprint(w, `{"ok":true}`)
	})
	mux.HandleFunc("POST /control/v1/groups/{id}/local-key/reveal", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Confirm bool `json:"confirm"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.Confirm {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"explicit confirmation required"}`)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		key, ok := g.localKey[r.PathValue("id")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"group not found"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"local_key": key})
	})
	mux.HandleFunc("POST /control/v1/groups/{id}/local-key/rotate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Confirm bool `json:"confirm"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.Confirm {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"explicit confirmation required"}`)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		id := r.PathValue("id")
		if _, ok := g.localKey[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"group not found"}`)
			return
		}
		rotated := "tmx_local_rotated_secret_canary"
		g.localKey[id] = rotated
		_ = json.NewEncoder(w).Encode(map[string]string{"local_key": rotated})
	})
	mux.HandleFunc("PUT /control/v1/groups/{id}/active-key", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CredentialID string `json:"credential_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CredentialID == "" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid active key"}`)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		id := r.PathValue("id")
		found := false
		for i, group := range g.groups {
			if group.Owner.ID != id {
				continue
			}
			ok := false
			for _, key := range group.Keys {
				if key.Credential.ID == req.CredentialID {
					ok = true
					break
				}
			}
			if !ok {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"credential does not belong to group"}`)
				return
			}
			group.ActiveCredentialID = req.CredentialID
			group.Owner.ActiveCredentialID = req.CredentialID
			for j := range group.Keys {
				group.Keys[j].IsActive = group.Keys[j].Credential.ID == req.CredentialID
			}
			g.groups[i] = group
			g.active[id] = req.CredentialID
			found = true
			break
		}
		if !found {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"group not found"}`)
			return
		}
		fmt.Fprint(w, `{"ok":true}`)
	})
	mux.HandleFunc("POST /control/v1/groups/{id}/keys", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.AddGroupKeyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Secret == "" || req.Alias == "" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid group key"}`)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		id := r.PathValue("id")
		found := false
		for i, group := range g.groups {
			if group.Owner.ID != id {
				continue
			}
			cred := api.Credential{ID: "cred_added", Alias: req.Alias, VaultRef: "vault-pointer", HasSecret: true,
				CommercialBucketID: "bkt_comm_added", HostedBucketID: "bkt_host_added"}
			group.Keys = append(group.Keys, sampleGroupKey(cred.ID, cred.Alias, false))
			g.groups[i] = group
			g.secrets = append(g.secrets, req.Secret)
			found = true
			result := ipc.AddGroupKeyResult{
				Credential: cred,
				Commercial: api.BudgetBucket{ID: "bkt_comm_added", DailyLimitMicroUSD: 20_000_000},
				Hosted:     api.BudgetBucket{ID: "bkt_host_added", DailyLimitMicroUSD: 100_000_000},
			}
			if req.TestAfter {
				result.Test = &ipc.TestCredentialResult{OK: true, HTTPStatus: 200, LatencyMs: 17, ModelsCount: 9}
			}
			_ = json.NewEncoder(w).Encode(result)
			return
		}
		if !found {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"group not found"}`)
		}
	})
	mux.HandleFunc("PUT /control/v1/groups/{id}/limits", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.GroupLimitsUpdate
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid limits"}`)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		id := r.PathValue("id")
		for i, group := range g.groups {
			if group.Owner.ID != id {
				continue
			}
			if req.CommercialDailyLimitMicroUSD != nil {
				group.Commercial.DailyLimitMicroUSD = *req.CommercialDailyLimitMicroUSD
			}
			if req.HostedDailyLimitMicroUSD != nil {
				group.Hosted.DailyLimitMicroUSD = *req.HostedDailyLimitMicroUSD
			}
			g.groups[i] = group
			g.limits[id] = req
			fmt.Fprint(w, `{"ok":true}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"group not found"}`)
	})
	return mux
}

func TestGroupsHelpAndValidation(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	code, out, stderr := invoke(t, "", "groups", "--help")
	if code != api.ExitOK || stderr != "" || !strings.Contains(out, "add-key") || !strings.Contains(out, "rotate-key") {
		t.Fatalf("groups help: %d %q %q", code, out, stderr)
	}
	code, out, stderr = invoke(t, "", "--help")
	if code != api.ExitOK || !strings.Contains(out, "groups") {
		t.Fatalf("root help omits groups: %d %q %q", code, out, stderr)
	}
	const canary = "synthetic-group-argv-secret"
	code, out, stderr = invoke(t, "", "groups", "add-key", "own_lab", "lab-primary", "--key", canary)
	if code != api.ExitUsage || !strings.Contains(stderr, "--key-stdin") || strings.Contains(out+stderr, canary) {
		t.Fatalf("groups add-key argv secret: %d %q %q", code, out, stderr)
	}
	for _, args := range [][]string{
		{"groups"}, {"groups", "remove", "own_lab"}, {"groups", "rotate-key", "own_lab"},
		{"groups", "remove", "default", "--yes"}, {"groups", "limits", "own_lab"},
		{"groups", "limits", "own_lab", "--warn", "101"}, {"groups", "limits", "own_lab", "--hard-cap", "maybe"},
		{"groups", "add-key", "own_lab", "lab-primary"},
	} {
		if code, out, errOut := invoke(t, "", args...); code != api.ExitUsage {
			t.Errorf("%v: code=%d out=%q err=%q", args, code, out, errOut)
		}
	}
}

func TestGroupsCLI(t *testing.T) {
	fx := newGroupFixture()
	testControl(t, fx.handler())

	code, out, errOut := invoke(t, "", "groups", "list")
	if code != api.ExitOK || errOut != "" ||
		!strings.Contains(out, "default  Default  [ACTIVE:tamu-primary]  1 keys") ||
		!strings.Contains(out, "own_lab  Lab  [ACTIVE:lab-primary]  3 keys") ||
		!strings.Contains(out, "Commercial $2.00/$20.00") ||
		!strings.Contains(out, "Hosted $8.00/$100.00") ||
		!strings.Contains(out, "LocalKey tmx_local_••••aaaa") ||
		strings.Contains(out, "tmx_local_default_secret_canary") {
		t.Fatalf("groups list: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = invoke(t, "", "groups", "list", "--json")
	isJSONResult(t, code, out, errOut)
	var listed []api.PoolGroupSummary
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 2 || listed[1].Owner.ID != "own_lab" {
		t.Fatalf("groups list json: %q %v", out, err)
	}

	code, out, errOut = invoke(t, "", "groups", "add", "Research")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Group added: Research (own_new)") ||
		!strings.Contains(out, "tmx_local_••••cccc") || strings.Contains(out, "tmx_local_new_secret_canary") {
		t.Fatalf("groups add: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = invoke(t, "", "groups", "rename", "own_lab", "Lab Renamed")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Group renamed: Lab Renamed (own_lab)") {
		t.Fatalf("groups rename: code=%d out=%q err=%q", code, out, errOut)
	}

	const secret = "sk-group-add-key-canary-555"
	code, out, errOut = invoke(t, secret+"\n", "groups", "add-key", "own_new", "research-primary", "--key-stdin", "--test")
	if code != api.ExitOK || errOut != "" ||
		!strings.Contains(out, "cred_added") ||
		!strings.Contains(out, "bkt_comm_added") ||
		!strings.Contains(out, "$20.00") ||
		!strings.Contains(out, "bkt_host_added") ||
		!strings.Contains(out, "$100.00") ||
		!strings.Contains(out, "9 models, 17 ms") ||
		strings.Contains(out+errOut, secret) || strings.Contains(out, "vault-pointer") {
		t.Fatalf("groups add-key: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = invoke(t, secret+"\n", "groups", "add-key", "own_new", "research-json", "--key-stdin", "--json")
	isJSONResult(t, code, out, errOut)
	if strings.Contains(out+errOut, secret) || strings.Contains(out, "vault-pointer") {
		t.Fatal("group key material leaked")
	}
	fx.mu.Lock()
	if len(fx.secrets) == 0 || fx.secrets[0] != secret {
		t.Fatalf("upstream secret not delivered over IPC: %#v", fx.secrets)
	}
	fx.mu.Unlock()

	code, out, errOut = invoke(t, "", "groups", "set-active", "own_lab", "lab-primary")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "cred_lab") {
		t.Fatalf("groups set-active alias: code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, errOut = invoke(t, "", "groups", "set-active", "own_lab", "dup-alias")
	if code != api.ExitUsage || !strings.Contains(errOut, "cred_dup1") || !strings.Contains(errOut, "cred_dup2") {
		t.Fatalf("groups set-active ambiguous alias: code=%d err=%q", code, errOut)
	}

	code, out, errOut = invoke(t, "", "groups", "local-key", "own_lab")
	if code != api.ExitOK || strings.TrimSpace(out) != "tmx_local_lab_secret_canary" ||
		!strings.Contains(errOut, "Warning: the next output contains the local bearer key for group own_lab. Keep it private.") ||
		strings.Contains(errOut, "tmx_local_lab_secret_canary") {
		t.Fatalf("groups local-key: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = invoke(t, "", "groups", "local-key", "own_lab", "--json")
	if code != api.ExitOK || !strings.Contains(out, `"group_id"`) || !strings.Contains(out, `"local_key"`) ||
		!strings.Contains(out, "tmx_local_lab_secret_canary") || !strings.Contains(errOut, "Warning:") {
		t.Fatalf("groups local-key json: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = invoke(t, "", "groups", "rotate-key", "own_lab", "--yes")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Group local bearer key rotated") ||
		strings.Contains(out, "tmx_local_rotated_secret_canary") {
		t.Fatalf("groups rotate-key: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = invoke(t, "", "groups", "limits", "own_lab", "--commercial", "12.5", "--hosted", "80", "--warn", "70", "--hard-cap", "true")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Group limits updated: own_lab") {
		t.Fatalf("groups limits: code=%d out=%q err=%q", code, out, errOut)
	}
	fx.mu.Lock()
	got := fx.limits["own_lab"]
	fx.mu.Unlock()
	if got.CommercialDailyLimitMicroUSD == nil || *got.CommercialDailyLimitMicroUSD != 12_500_000 ||
		got.HostedDailyLimitMicroUSD == nil || *got.HostedDailyLimitMicroUSD != 80_000_000 ||
		got.WarnThresholdPct == nil || *got.WarnThresholdPct != 70 ||
		got.HardCapEnabled == nil || !*got.HardCapEnabled {
		t.Fatalf("limits payload: %+v", got)
	}

	code, out, errOut = invoke(t, "", "groups", "remove", "own_new", "--yes")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Local group removed") {
		t.Fatalf("groups remove: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestGroupsListAutoPooling(t *testing.T) {
	fx := newGroupFixture()
	fx.groups[0].PoolingEnabled = true
	testControl(t, fx.handler())
	code, out, errOut := invoke(t, "", "groups", "list")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "[AUTO-POOLING]") {
		t.Fatalf("auto pooling list: code=%d out=%q err=%q", code, out, errOut)
	}
}
