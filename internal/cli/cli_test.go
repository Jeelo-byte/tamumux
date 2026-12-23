package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func invoke(t *testing.T, input string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, strings.NewReader(input), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRejectSecretsInArgv(t *testing.T) {
	const canary = "synthetic-argv-secret"
	for _, args := range [][]string{
		{"keys", "add", "account", "alias", "--key", canary},
		{"keys", "replace", "id", "--key=" + canary},
		{"--key", canary, "--help"},
		{"keys", "add", "account", "alias", "--", "--key", canary},
	} {
		code, out, errOut := invoke(t, "", args...)
		if code != api.ExitUsage || !strings.Contains(errOut, "--key-stdin") || strings.Contains(out+errOut, canary) {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
	}
}

func TestCLIValidationAndOfflineJSON(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	for _, args := range [][]string{
		{"unknown"}, {"accounts", "priority", "account", "NaN"}, {"keys", "remove", "id"},
		{"keys", "add", "account", "alias"}, {"limits", "snapshot", "bucket", "-1"},
		{"routes", "set", "--strategy=bad"}, {"update", "rollback"}, {"--profile"},
		{"usage", "export", "--range", "custom"}, {"connect", "unknown"},
	} {
		if code, out, errOut := invoke(t, "", args...); code != api.ExitUsage {
			t.Errorf("%v: code=%d out=%q err=%q", args, code, out, errOut)
		}
	}
	code, stdout, stderr := invoke(t, "", "--profile", "sandbox", "status", "--json")
	var status api.ServiceStatus
	if code != api.ExitDaemonDown || json.Unmarshal([]byte(stdout), &status) != nil ||
		status.Running || status.Profile != "sandbox" || status.InferenceURL != "http://127.0.0.1:4000/v1" ||
		!json.Valid([]byte(stderr)) {
		t.Fatalf("offline status: code=%d out=%q err=%q", code, stdout, stderr)
	}
	if code, out, _ := invoke(t, ""); code != api.ExitOK || !strings.Contains(out, "tamumux start") {
		t.Fatalf("bare noninteractive: %d %s", code, out)
	}
	for _, args := range [][]string{{"--version", "--json"}, {"status", "--help", "--json"}, {"version", "--json"}} {
		if code, out, err := invoke(t, "", args...); code != 0 || !json.Valid([]byte(out)) || err != "" {
			t.Fatalf("%v: %d %s %s", args, code, out, err)
		}
	}
}

func TestNewConnectionCommands(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	for _, command := range []string{"connections", "connect", "disconnect"} {
		code, out, stderr := invoke(t, "", command, "--help")
		if code != api.ExitOK || stderr != "" {
			t.Fatalf("%s: %d %s", command, code, stderr)
		}
		for _, id := range []string{"claude-code", "codex", "zed", "aider", "roo-code"} {
			if !strings.Contains(out, id) {
				t.Errorf("%s help omits %s", command, id)
			}
		}
	}
	code, out, stderr := invoke(t, "", "connections", "--json")
	isJSONResult(t, code, out, stderr)
	var list []api.IntegrationStatus
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 10 {
		t.Fatalf("connections list: %q %v", out, err)
	}
	code, out, stderr = invoke(t, "", "connect", "roo-code", "--model", "test-model")
	if code != api.ExitOK || stderr != "" || !strings.Contains(out, "OpenAI Compatible") ||
		!strings.Contains(out, "127.0.0.1:4000/v1") || !strings.Contains(out, "test-model") {
		t.Fatalf("Roo Code setup: %d %s %s", code, out, stderr)
	}
}

func testControl(t *testing.T, handler http.Handler) {
	t.Helper()
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	t.Setenv("TAMUMUX_PROFILE", "cli-test")
	paths, err := config.ResolvePaths("")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ipc.GenerateAndWriteControlToken(paths)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := ipc.ListenControl(paths.ControlSocket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: ipc.RequireControlAuth(token, handler)}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close(); _ = listener.Close() })
}

func isJSONResult(t *testing.T, code int, out, errOut string) {
	t.Helper()
	if code != api.ExitOK || !json.Valid([]byte(out)) || errOut != "" {
		t.Fatalf("expected successful JSON, got code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestSecureStdinAndRedactedCredentialOutputs(t *testing.T) {
	const secret = "test-upstream-canary-321"
	const local = "test-local-canary-123"
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /control/v1/credentials", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.UpsertCredentialRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Secret != secret ||
			req.AccountID != "account" || req.Alias != "alias" || !req.Enabled {
			t.Error("credential was not delivered over authenticated IPC as expected")
			http.Error(w, "bad credential request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.Credential{ID: "test-key", Alias: req.Alias, VaultRef: "vault-pointer", HasSecret: true})
	})
	mux.HandleFunc("GET /control/v1/credentials", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.Credential{{ID: "test-key", Alias: "alias", VaultRef: "vault-pointer", HasSecret: true}})
	})
	mux.HandleFunc("GET /control/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"running":true,"profile":"cli-test","local_key":%q,"upstream_key":%q}`, local, secret)
	})
	mux.HandleFunc("POST /control/v1/local-key/reveal", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"local_key": local})
	})
	testControl(t, mux)
	code, out, errOut := invoke(t, secret+"\r\n", "keys", "add", "account", "alias", "--key-stdin", "--json")
	isJSONResult(t, code, out, errOut)
	if strings.Contains(out+errOut, secret) || strings.Contains(out, "vault-pointer") {
		t.Fatal("key material leaked")
	}
	for _, args := range [][]string{{"status", "--json"}, {"keys", "list", "--json"}} {
		code, out, errOut := invoke(t, "", args...)
		isJSONResult(t, code, out, errOut)
		if strings.Contains(out+errOut, secret) || strings.Contains(out, local) || strings.Contains(out, "vault-pointer") {
			t.Fatalf("%v exposed key material", args)
		}
	}
	code, out, errOut = invoke(t, "", "keys", "local-copy", "--json")
	if code != api.ExitOK || !strings.Contains(out, local) || !strings.Contains(errOut, "Warning:") || strings.Contains(errOut, local) {
		t.Fatalf("local key reveal: %d %q %q", code, out, errOut)
	}
}

func TestExitCodesAndUpdaterEndpoints(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /control/v1/routing/simulate", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"reason":"no_eligible_route"}`)
	})
	mux.HandleFunc("POST /control/v1/credentials/invalid/test", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"ok":false,"http_status":401}`)
	})
	mux.HandleFunc("POST /control/v1/update/apply", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req ipc.UpdateApplyRequest
		if err := json.Unmarshal(body, &req); err != nil || req.Version != "v2.1.0" || !req.Force {
			t.Errorf("wrong apply request: %q", body)
		}
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"error":"update trust unavailable"}`)
	})
	mux.HandleFunc("POST /control/v1/update/rollback", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.UpdateRollbackRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.ConfirmDataLoss || req.BackupDir != "from-fixture" {
			t.Error("wrong rollback request")
		}
		fmt.Fprint(w, `{"ok":true,"restart_pending":true}`)
	})
	testControl(t, mux)
	for _, tc := range []struct {
		code int
		args []string
	}{
		{api.ExitRouteFailed, []string{"routes", "simulate", "unknown", "--json"}},
		{api.ExitAuthVault, []string{"keys", "test", "invalid", "--json"}},
		{api.ExitUpdateError, []string{"update", "apply", "--version-tag=v2.1.0", "--force", "--json"}},
		{api.ExitOK, []string{"update", "rollback", "--backup", "from-fixture", "--confirm-data-loss", "--json"}},
	} {
		if code, out, err := invoke(t, "", tc.args...); code != tc.code {
			t.Errorf("%v: code=%d out=%q err=%q", tc.args, code, out, err)
		}
	}
}

func TestKeysAddPrintsIDAndKeysTestResolvesUniqueAlias(t *testing.T) {
	const secret = "test-alias-secret-canary-777"
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /control/v1/credentials", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.UpsertCredentialRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(api.Credential{ID: "cred_abc12345", AccountID: req.AccountID, Alias: req.Alias, HasSecret: true})
	})
	mux.HandleFunc("GET /control/v1/credentials", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.Credential{
			{ID: "cred_abc12345", AccountID: "acct_1", Alias: "tamu-primary", HasSecret: true},
			{ID: "cred_dup1", AccountID: "acct_1", Alias: "dup-alias", HasSecret: true},
			{ID: "cred_dup2", AccountID: "acct_2", Alias: "dup-alias", HasSecret: true},
		})
	})
	mux.HandleFunc("POST /control/v1/credentials/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id != "cred_abc12345" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"credential not found"}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"http_status":200,"latency_ms":42,"models_count":12}`)
	})
	testControl(t, mux)

	code, out, errOut := invoke(t, secret+"\n", "keys", "add", "acct_1", "tamu-primary", "--key-stdin")
	if code != api.ExitOK || !strings.Contains(out, "Local credential saved: tamu-primary (cred_abc12345)") || strings.Contains(out+errOut, secret) {
		t.Fatalf("keys add human output: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = invoke(t, "", "keys", "test", "tamu-primary")
	if code != api.ExitOK || !strings.Contains(out, "12 models, 42 ms") {
		t.Fatalf("keys test unique alias: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = invoke(t, "", "keys", "test", "dup-alias")
	if code != api.ExitUsage || !strings.Contains(errOut, "cred_dup1") || !strings.Contains(errOut, "cred_dup2") {
		t.Fatalf("keys test ambiguous alias: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestExperimentalPoolAndOwnersCLI(t *testing.T) {
	policy := api.RoutingPolicy{
		ID:                   "default",
		ActiveOwnerID:        "default",
		DefaultStrategy:      api.StrategyUsageAware,
		UnknownBalancePolicy: api.UnknownPolicyConservative,
		MaxAttempts:          3,
		QueueSize:            64,
		QueueTimeoutMs:       10_000,
	}
	owners := []api.Owner{{ID: "default", Name: "Default", Kind: api.OwnerIndividual}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/routing/policy", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(policy)
	})
	mux.HandleFunc("PUT /control/v1/routing/policy", func(w http.ResponseWriter, r *http.Request) {
		var next api.RoutingPolicy
		if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
			http.Error(w, "bad policy", http.StatusBadRequest)
			return
		}
		policy = next
		_ = json.NewEncoder(w).Encode(policy)
	})
	mux.HandleFunc("GET /control/v1/owners", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(owners)
	})
	mux.HandleFunc("POST /control/v1/owners", func(w http.ResponseWriter, r *http.Request) {
		var o api.Owner
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			http.Error(w, "bad owner", http.StatusBadRequest)
			return
		}
		o.ID = "own_2"
		owners = append(owners, o)
		_ = json.NewEncoder(w).Encode(o)
	})
	testControl(t, mux)

	// Enable experimental pool.
	code, out, errOut := invoke(t, "", "routes", "set", "--experimental-pool=true")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "WARNING") || !strings.Contains(out, "TAMU policies") || !policy.ExperimentalMultiAccountPool {
		t.Fatalf("routes set --experimental-pool=true: code=%d out=%q err=%q policy=%+v", code, out, errOut, policy)
	}

	// Human-readable routes show displays enabled state.
	code, out, errOut = invoke(t, "", "routes", "show")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Experimental multi-account pool: ENABLED") {
		t.Fatalf("routes show enabled: code=%d out=%q err=%q", code, out, errOut)
	}

	// Disable experimental pool with --json.
	code, out, errOut = invoke(t, "", "routes", "set", "--experimental-pool=false", "--json")
	isJSONResult(t, code, out, errOut)
	if policy.ExperimentalMultiAccountPool {
		t.Fatalf("expected experimental pool disabled: %+v", policy)
	}

	code, out, errOut = invoke(t, "", "routes", "show")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Experimental multi-account pool: disabled") {
		t.Fatalf("routes show disabled: code=%d out=%q err=%q", code, out, errOut)
	}

	// Owners add and list.
	code, out, errOut = invoke(t, "", "owners", "add", "Second Owner")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "Owner added: Second Owner (own_2)") {
		t.Fatalf("owners add: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = invoke(t, "", "owners", "list")
	if code != api.ExitOK || errOut != "" || !strings.Contains(out, "own_2") || !strings.Contains(out, "Second Owner") {
		t.Fatalf("owners list: code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, _ = invoke(t, "", "owners", "add", "Bad Kind", "--kind", "invalid")
	if code != api.ExitUsage {
		t.Fatalf("expected ExitUsage for invalid owner kind, got %d", code)
	}
}
