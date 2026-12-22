// Package mocktamu implements the four TAMU endpoints needed by offline demos.
// Use synthetic keys only. No request text or credentials appear in History.
package mocktamu

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

const Canary = "FASTAPI_PRIVATE_INPUT_CANARY"
const FaultHeader = "X-Mock-Fault"

type Options struct {
	Models     []api.ModelInfo
	Faults     string // comma-separated modes, overridden by key, then by request header
	KeyFaults  map[string]string
	ChunkDelay time.Duration
	RetryAfter time.Duration
	ResetAt    time.Time
}

type Request struct {
	Method, Path, Model                      string
	KeyNumber                                int // server-local opaque ordinal
	Stream, Tools, Continuation, BypassFalse bool
}
type identity struct {
	key   int
	model string
}
type Server struct {
	test                           *httptest.Server
	opts                           Options
	mu                             sync.Mutex
	faults                         map[[32]byte]string
	keys                           map[[32]byte]int
	pins                           map[string]identity
	history                        []Request
	active, peak, count, cancelled int
}

func DefaultModels() []api.ModelInfo {
	var models []api.ModelInfo
	for _, id := range []string{"protected.gpt-4.1", "tamus.llama-3.3-70b", "mock-commercial", "mock-hosted", "mock-chat-only"} {
		hosted := id == "mock-hosted" || id == "tamus.llama-3.3-70b"
		bucket := api.BucketCommercialCloud
		if hosted {
			bucket = api.BucketTAMUSHosted
		}
		models = append(models, api.ModelInfo{ID: id, Object: "model", OwnedBy: "mocktamu", BucketKey: bucket, SupportsChat: true, SupportsResponses: !hosted && id != "mock-chat-only", SupportsStreaming: id != "mock-chat-only", SupportsTools: id != "mock-chat-only"})
	}
	return models
}

// NewHandler creates a server without binding a socket.
func NewHandler(opts Options) *Server {
	if opts.Models == nil {
		opts.Models = DefaultModels()
	}
	if opts.RetryAfter <= 0 {
		opts.RetryAfter = 3 * time.Second
	}
	s := &Server{faults: make(map[[32]byte]string), keys: make(map[[32]byte]int), pins: make(map[string]identity)}
	for k, v := range opts.KeyFaults {
		s.SetFault(k, v)
	}
	opts.KeyFaults = nil
	s.opts = opts
	return s
}
func NewServer(opts Options) *Server {
	s := NewHandler(opts)
	s.test = httptest.NewServer(s)
	return s
}
func (s *Server) URL() string {
	if s.test == nil {
		return ""
	}
	return s.test.URL
}
func (s *Server) Close() {
	if s.test != nil {
		s.test.CloseClientConnections()
		s.test.Close()
	}
}
func (s *Server) SetFault(key, modes string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[sha256.Sum256([]byte(key))] = modes
}
func (s *Server) History() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.history)
}
func (s *Server) Count() int         { s.mu.Lock(); defer s.mu.Unlock(); return s.count }
func (s *Server) Active() int        { s.mu.Lock(); defer s.mu.Unlock(); return s.active }
func (s *Server) MaxConcurrent() int { s.mu.Lock(); defer s.mu.Unlock(); return s.peak }
func (s *Server) Cancelled() int     { s.mu.Lock(); defer s.mu.Unlock(); return s.cancelled }

type obj = map[string]any
type form struct {
	Model    string
	Stream   bool
	Previous string `json:"previous_response_id"`
	Messages []struct{ Role string }
	Tools    []struct {
		Function struct{ Name string }
		Name     string
	}
	Input      json.RawMessage
	ToolChoice any `json:"tool_choice"`
}

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, code, msg string) {
	send(w, status, obj{"error": obj{"message": msg, "code": code, "type": code}})
}
func validation(w http.ResponseWriter) {
	send(w, 422, obj{"detail": []obj{{"loc": []string{"body", "input"}, "msg": "validation failed", "type": "value_error", "input": Canary}}})
}

type modes map[string]bool

func (s *Server) inject(w http.ResponseWriter, m modes) bool {
	switch {
	case m["invalid"], m["401"]:
		fail(w, 401, "invalid_api_key", "Invalid API key")
	case m["invalid403"]:
		fail(w, 403, "invalid_api_key", "Invalid API key")
	case m["policy400"], m["400"]:
		fail(w, 400, "content_policy_violation", "Policy denied")
	case m["policy"], m["policy403"], m["403"]:
		fail(w, 403, "policy_denied", "Policy denied")
	case m["validation"], m["422"]:
		validation(w)
	case m["429"], m["rate"], m["rate-date"], m["rate-bare"]:
		if m["rate-date"] {
			w.Header().Set("Retry-After", time.Now().Add(s.opts.RetryAfter).UTC().Format(http.TimeFormat))
		} else if !m["rate-bare"] {
			w.Header().Set("Retry-After", fmt.Sprint(int64(s.opts.RetryAfter/time.Second)))
		}
		fail(w, 429, "rate_limit_exceeded", "Temporary fair-use rate limit")
	case m["quota-commercial"], m["quota-hosted"], m["commercial_cloud"], m["tamus_hosted"]:
		bucket := api.BucketCommercialCloud
		if m["quota-hosted"] || m["tamus_hosted"] {
			bucket = api.BucketTAMUSHosted
		}
		e := obj{"code": "daily_quota_exhausted", "bucket": bucket, "message": fmt.Sprintf("Daily %s quota exhausted. Resets at midnight Central.", bucket)}
		if !s.opts.ResetAt.IsZero() {
			e["reset_at"] = s.opts.ResetAt.UTC().Format(time.RFC3339)
		}
		send(w, 429, obj{"error": e})
	case m["500"]:
		fail(w, 500, "upstream_error", "Internal error")
	default:
		return false
	}
	return true
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	switch r.Method + " " + path {
	case "GET /openai/models", "GET /api/v1/chats/stats/usage", "POST /openai/chat/completions", "POST /openai/responses":
	default:
		fail(w, 404, "not_found", "Unknown route")
		return
	}
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || strings.TrimSpace(key) == "" {
		fail(w, 401, "invalid_api_key", "Missing API key")
		return
	}
	hash := sha256.Sum256([]byte(key))
	var f form
	if r.Method == "POST" {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
		if d.Decode(&f) != nil || f.Model == "" || d.Decode(&struct{}{}) != io.EOF {
			validation(w)
			return
		}
	}
	s.mu.Lock()
	if s.keys[hash] == 0 {
		s.keys[hash] = len(s.keys) + 1
	}
	n := s.keys[hash]
	flags, ok := s.faults[hash]
	if !ok {
		flags = s.opts.Faults
	}
	if override := r.Header.Get(FaultHeader); override != "" {
		flags = override
	}
	s.active++
	s.peak = max(s.peak, s.active)
	s.count++
	id := s.count
	var model api.ModelInfo
	for _, candidate := range s.opts.Models {
		if candidate.ID == f.Model {
			model = candidate
			break
		}
	}
	if len(s.history) >= 4096 {
		s.history = slices.Delete(s.history, 0, 1024)
	}
	s.history = append(s.history, Request{r.Method, path, model.ID, n, f.Stream, len(f.Tools) > 0, f.Previous != "", r.URL.Query().Get("bypass_system_prompt") == "false"})
	pin := s.pins[f.Previous]
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.active--
		if r.Context().Err() != nil {
			s.cancelled++
		}
	}()
	m := modes{}
	for _, v := range strings.Split(flags, ",") {
		m[strings.TrimSpace(v)] = true
	}
	if s.inject(w, m) {
		return
	}
	switch path {
	case "/openai/models":
		send(w, 200, obj{"object": "list", "data": s.opts.Models})
	case "/api/v1/chats/stats/usage":
		send(w, 200, obj{"items": []obj{{"id": "mock-chat"}}, "total": 42})
	default:
		if model.ID == "" {
			fail(w, 404, "model_not_found", "Unknown model")
			return
		}
		if (path == "/openai/chat/completions" && !model.SupportsChat) || (f.Stream && !model.SupportsStreaming) || (len(f.Tools) > 0 && !model.SupportsTools) {
			fail(w, 400, "unsupported", "Unsupported capability")
			return
		}
		if path == "/openai/responses" {
			if !model.SupportsResponses {
				fail(w, 400, "unsupported", "Responses unavailable")
				return
			}
			if len(f.Input) > 0 && !strings.ContainsRune("[\"n", rune(f.Input[0])) {
				validation(w)
				return
			}
			who := identity{n, f.Model}
			if f.Previous != "" && pin != who {
				fail(w, 400, "invalid_previous_response_id", "Unknown response for key and model")
				return
			}
			rid := fmt.Sprintf("resp_%d", id)
			s.mu.Lock()
			s.pins[rid] = who
			s.mu.Unlock()
			s.responses(w, r, f, rid, m)
		} else {
			s.chat(w, r, f, fmt.Sprintf("chatcmpl-%d", id), m)
		}
	}
}
