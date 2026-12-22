package mocktamu

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func call(t *testing.T, s *Server, key, path, body, fault string) (int, http.Header, string) {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequest(method, s.URL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if fault != "" {
		req.Header.Set(FaultHeader, fault)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(b)
}

const chat = `{"model":"mock-commercial","messages":[{"role":"user","content":"private-prompt"}]}`

func TestExactEndpoints(t *testing.T) {
	s := NewServer(Options{})
	defer s.Close()
	for _, tt := range []struct {
		key, path, body string
		status          int
		want            string
	}{
		{"", "/openai/models", "", 401, "invalid_api_key"},
		{"mock", "/openai/verify", chat, 404, "not_found"},
		{"mock", "/openai/models/0", "", 404, "not_found"},
		{"mock", "/openai/models", "", 200, "protected.gpt-4.1"},
		{"mock", "/openai/models", "", 200, "tamus.llama-3.3-70b"},
		{"mock", "/api/v1/chats/stats/usage", "", 200, `"total":42`},
		{"mock", "/openai/chat/completions?bypass_system_prompt=false", chat, 200, "Howdy"},
		{"mock", "/openai/responses", `{"model":"mock-hosted","input":"hi"}`, 400, "unsupported"},
		{"mock", "/openai/responses", `{"model":"mock-commercial","input":123}`, 422, Canary},
	} {
		status, _, b := call(t, s, tt.key, tt.path, tt.body, "")
		if status != tt.status || !strings.Contains(b, tt.want) {
			t.Errorf("%s %d %s", tt.path, status, b)
		}
	}
}
func TestDeterministicFaultsAndRedaction(t *testing.T) {
	s := NewServer(Options{KeyFaults: map[string]string{"sensitive-value": "invalid"}})
	defer s.Close()
	for _, tt := range []struct {
		fault  string
		status int
		want   string
	}{
		{"", 401, "invalid_api_key"}, {"invalid403", 403, "invalid_api_key"}, {"policy400", 400, "content_policy_violation"}, {"policy403", 403, "policy_denied"}, {"rate", 429, "rate_limit_exceeded"}, {"rate-date", 429, "rate_limit_exceeded"}, {"rate-bare", 429, "rate_limit_exceeded"}, {"quota-commercial", 429, "commercial_cloud"}, {"quota-hosted", 429, "tamus_hosted"}, {"validation", 422, Canary},
	} {
		status, h, b := call(t, s, "sensitive-value", "/openai/chat/completions", chat, tt.fault)
		if status != tt.status || !strings.Contains(b, tt.want) {
			t.Errorf("%s %d %s", tt.fault, status, b)
		}
		retry := h.Get("Retry-After")
		if tt.fault == "rate-date" {
			if _, err := http.ParseTime(retry); err != nil {
				t.Fatal(err)
			}
		}
		if tt.fault == "rate" && retry != "3" {
			t.Fatal(retry)
		}
	}
	s.SetFault("sensitive-value", "no-usage")
	_, _, b := call(t, s, "sensitive-value", "/openai/chat/completions", chat, "")
	if strings.Contains(b, "usage") {
		t.Fatal(b)
	}
	h, _ := json.Marshal(s.History())
	if bytes.Contains(h, []byte("sensitive-value")) || bytes.Contains(h, []byte("private-prompt")) || bytes.Contains(h, []byte(Canary)) {
		t.Fatal("private history")
	}
}
func TestResponsesPinAndTermination(t *testing.T) {
	s := NewServer(Options{})
	defer s.Close()
	status, _, b := call(t, s, "first", "/openai/responses", `{"model":"mock-commercial","input":null,"store":true,"stream":true}`, "fragment,split-utf8,multiline")
	if status != 200 || !strings.Contains(b, "response.completed") || !strings.Contains(b, `"input_tokens":17`) || !strings.Contains(b, "🌎") || strings.Contains(b, "[DONE]") {
		t.Fatal(b)
	}
	form := `{"model":"mock-commercial","input":[],"previous_response_id":"resp_1"}`
	for _, tt := range []struct {
		key, body string
		status    int
	}{{"first", form, 200}, {"second", form, 400}, {"first", strings.Replace(form, "mock-commercial", "protected.gpt-4.1", 1), 400}} {
		status, _, _ := call(t, s, tt.key, "/openai/responses", tt.body, "")
		if status != tt.status {
			t.Error("continuation", status)
		}
	}
}
func TestConcurrentStreamsAndToolRoundTrip(t *testing.T) {
	s := NewServer(Options{ChunkDelay: 20 * time.Millisecond})
	defer s.Close()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, _ := http.NewRequest("POST", s.URL()+"/openai/chat/completions", strings.NewReader(`{"model":"mock-commercial","stream":true,"tools":[{"type":"function","function":{"name":"get_weather"}}]}`))
			r.Header.Set("Authorization", "Bearer mock")
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil || bytes.Count(b, []byte(`"arguments"`)) != 2 || !bytes.Contains(b, []byte("[DONE]")) {
				t.Error("tool deltas", err)
			}
		}()
	}
	wg.Wait()
	if s.MaxConcurrent() < 2 || s.Active() != 0 || s.Count() != 4 {
		t.Fatal(s.MaxConcurrent(), s.Active(), s.Count())
	}
	_, _, b := call(t, s, "mock", "/openai/chat/completions", `{"model":"mock-commercial","tools":[{"function":{"name":"get_weather"}}],"messages":[{"role":"tool","content":"sunny"}]}`, "")
	if !strings.Contains(b, `"finish_reason":"stop"`) {
		t.Fatal(b)
	}
}
