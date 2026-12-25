package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/store"
	"github.com/jeelo-byte/tamumux/internal/version"
)

const (
	maxBody     = 16 << 20
	localKeyRef = "local_bearer_key"
)

type Server struct {
	opts                 Options
	client               *http.Client
	idle, ttl            time.Duration
	mu                   sync.RWMutex
	clients              map[string]time.Time
	reason, model, alias string
	models               []api.ModelInfo
	modelScope           modelScope
	refreshed            time.Time
	refresh              chan struct{}
	throttle             map[string]time.Time
	failures             map[string]int
}

// Listen accepts only a port so configuration cannot widen the bind address.
// Port zero requests an ephemeral loopback port for integration tests.
func Listen(port int) (net.Listener, error) {
	if port < 0 || port > 65535 {
		return nil, errors.New("invalid inference port, choose a port from 1 through 65535")
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("cannot bind 127.0.0.1:%d. Stop the process using this port or change the inference port in Settings: %w", port, err)
	}
	return l, nil
}

func seconds(v, def int) time.Duration {
	if v <= 0 {
		v = def
	}
	return time.Duration(v) * time.Second
}

func New(opts Options) *Server {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Accounting == nil {
		opts.Accounting = AccountingFuncs{}
	}
	if opts.LocalKeyRef == "" {
		opts.LocalKeyRef = localKeyRef
	}
	if opts.Settings.InferencePort == 0 {
		opts.Settings.InferencePort = config.DefaultInferencePort
	}
	opts.Settings.AllowedOrigins = slices.Clone(opts.Settings.AllowedOrigins)
	c, d := opts.Settings, config.DefaultSettings()
	connect := seconds(c.ConnectTimeoutSeconds, d.ConnectTimeoutSeconds)
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: connect, ResponseHeaderTimeout: seconds(c.TTFBTimeoutSeconds, d.TTFBTimeoutSeconds),
		IdleConnTimeout: 90 * time.Second, MaxIdleConns: 64, MaxIdleConnsPerHost: 8, DisableCompression: true,
	}
	return &Server{opts: opts, client: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("upstream redirect refused") }},
		idle: seconds(c.IdleTimeoutSeconds, d.IdleTimeoutSeconds), ttl: seconds(c.ModelsCacheTTLSeconds, d.ModelsCacheTTLSeconds),
		clients: map[string]time.Time{}, throttle: map[string]time.Time{}, failures: map[string]int{}, refresh: make(chan struct{}, 1)}
}
func (s *Server) Close() {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client != nil {
		client.CloseIdleConnections()
	}
}

// UpdateSettings replaces the live gateway snapshot so allowed origins,
// inference port, and timeouts take effect without restarting the process.
func (s *Server) UpdateSettings(next config.Settings) {
	if next.InferencePort <= 0 {
		next.InferencePort = config.DefaultInferencePort
	}
	next.AllowedOrigins = slices.Clone(next.AllowedOrigins)
	def := config.DefaultSettings()
	connect := seconds(next.ConnectTimeoutSeconds, def.ConnectTimeoutSeconds)
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: connect, ResponseHeaderTimeout: seconds(next.TTFBTimeoutSeconds, def.TTFBTimeoutSeconds),
		IdleConnTimeout: 90 * time.Second, MaxIdleConns: 64, MaxIdleConnsPerHost: 8, DisableCompression: true,
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("upstream redirect refused") }}
	idle := seconds(next.IdleTimeoutSeconds, def.IdleTimeoutSeconds)
	ttl := seconds(next.ModelsCacheTTLSeconds, def.ModelsCacheTTLSeconds)

	s.mu.Lock()
	old := s.client
	s.opts.Settings = next
	s.client = client
	s.idle = idle
	s.ttl = ttl
	s.mu.Unlock()
	if old != nil {
		old.CloseIdleConnections()
	}
}
func (s *Server) ConfirmedClients() map[string]time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]time.Time{}
	for k, v := range s.clients {
		out[k] = v
	}
	return out
}
func (s *Server) LastRoute() (reason, model, alias string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.reason, s.model, s.alias
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, status int, code, msg string) {
	kind := "invalid_request_error"
	switch {
	case status == 401:
		kind = "authentication_error"
	case status == 429:
		kind = "rate_limit_error"
	case status >= 500:
		kind = "server_error"
	}
	respond(w, status, api.OpenAIErrorResponse{Error: api.OpenAIError{Message: msg, Type: kind, Code: code}})
}

func messagesPath(r *http.Request) bool {
	p := r.URL.EscapedPath()
	return p == "/v1/messages" || p == "/v1/messages/count_tokens"
}

func anthropicProblem(w http.ResponseWriter, status int, msg string) {
	kind := "invalid_request_error"
	switch {
	case status == 401:
		kind = "authentication_error"
	case status == 403:
		kind = "permission_error"
	case status == 404:
		kind = "not_found_error"
	case status == 413:
		kind = "request_too_large"
	case status == 429:
		kind = "rate_limit_error"
	case status == 503:
		kind = "overloaded_error"
	case status >= 500:
		kind = "api_error"
	}
	respond(w, status, map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": msg}})
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if messagesPath(r) {
		anthropicProblem(w, status, msg)
		return
	}
	problem(w, status, code, msg)
}

func (s *Server) allowed(r *http.Request) bool {
	s.mu.RLock()
	port := ":" + strconv.Itoa(s.opts.Settings.InferencePort)
	origins := s.opts.Settings.AllowedOrigins
	s.mu.RUnlock()
	if r.Host != "127.0.0.1"+port && r.Host != "localhost"+port && r.Host != "[::1]"+port {
		return false
	}
	if r.URL.IsAbs() || len(r.Header.Values("Origin")) > 1 {
		return false
	}
	origin := r.Header.Get("Origin")
	return origin == "" || (origin != "*" && origin != "null" && !strings.ContainsAny(origin, " ,\t") && slices.Contains(origins, origin))
}
func (s *Server) authenticate(r *http.Request) (groupID string, ok bool) {
	if s.opts.Vault == nil {
		return "", false
	}
	auths, keys := r.Header.Values("Authorization"), r.Header.Values("X-Api-Key")
	if len(auths) > 1 || len(keys) > 1 || (len(auths) == 0 && len(keys) == 0) {
		return "", false
	}
	var authHash, keyHash [sha256.Size]byte
	if len(auths) == 1 {
		authHash = sha256.Sum256([]byte(auths[0]))
	}
	if len(keys) == 1 {
		keyHash = sha256.Sum256([]byte(keys[0]))
	}
	matches := func(ref string) bool {
		key, err := s.opts.Vault.Get(ref)
		if err != nil || key == "" {
			return false
		}
		match := 1
		if len(auths) == 1 {
			want := sha256.Sum256([]byte("Bearer " + key))
			match &= subtle.ConstantTimeCompare(want[:], authHash[:])
		}
		if len(keys) == 1 {
			want := sha256.Sum256([]byte(key))
			match &= subtle.ConstantTimeCompare(want[:], keyHash[:])
		}
		return match == 1
	}
	if matches(s.opts.LocalKeyRef) {
		groupID = store.DefaultOwnerID
	}
	if lister, ok := s.opts.Store.(ownerLister); ok {
		owners, _ := lister.ListOwners()
		for _, owner := range owners {
			if owner.ID == "" || owner.LocalKeyVaultRef == "" || (owner.ID == store.DefaultOwnerID && owner.LocalKeyVaultRef == s.opts.LocalKeyRef) {
				continue
			}
			if matches(owner.LocalKeyVaultRef) {
				if groupID != "" && groupID != owner.ID {
					return "", false
				}
				groupID = owner.ID
			}
		}
	}
	return groupID, groupID != ""
}

// Only canonical client labels are retained. User-supplied header values can
// contain arbitrary identifiers, API keys or request text.
func identify(r *http.Request) string {
	for _, v := range []string{r.Header.Get("X-TamuMux-Client"), r.Header.Get("X-Title"), r.UserAgent()} {
		v = strings.ToLower(v)
		if strings.Contains(v, "tamumux") {
			return ""
		}
		for _, name := range []string{"opencode", "continue", "cline", "cursor", "aider", "codex", "openai-python", "openai-node", "claude-code", "kilo-code", "roo-code", "anthropic", "claude", "zed", "curl", "generic"} {
			if strings.Contains(v, name) {
				return name
			}
		}
	}
	return ""
}
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !s.allowed(r) {
		writeProblem(w, r, 403, "forbidden", "Use the configured loopback URL and an allowed origin.")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
	}
	if r.Method == http.MethodOptions {
		const allowHeaders = "Authorization, Content-Type, X-Api-Key, Anthropic-Version, Anthropic-Beta, X-TamuMux-Client, X-Title"
		switch r.URL.EscapedPath() {
		case "/healthz":
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.WriteHeader(http.StatusNoContent)
			return
		case "/v1/models":
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", allowHeaders)
			w.WriteHeader(http.StatusNoContent)
			return
		case "/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1/messages/count_tokens":
			w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", allowHeaders)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	switch r.Method + " " + r.URL.EscapedPath() {
	case "GET /healthz":
		respond(w, 200, map[string]string{"status": "ok", "service": "tamumux", "version": version.Version})
		return
	case "GET /v1/models", "POST /v1/chat/completions", "POST /v1/responses", "POST /v1/messages", "POST /v1/messages/count_tokens":
	default:
		writeProblem(w, r, 404, "not_found", "Unknown inference endpoint.")
		return
	}
	groupID, ok := s.authenticate(r)
	if !ok {
		writeProblem(w, r, 401, "invalid_local_key", "Supply the current TamuMux local bearer key.")
		return
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		writeProblem(w, r, 500, "request_id", "Unable to create request.")
		return
	}
	rid := hex.EncodeToString(id)
	w.Header().Set("X-TamuMux-Request-ID", rid)
	client := identify(r)
	if client != "" {
		s.mu.Lock()
		s.clients[client] = s.opts.Now()
		s.mu.Unlock()
	}
	if r.URL.EscapedPath() == "/v1/messages/count_tokens" {
		s.countTokens(w, r)
		return
	}
	if s.opts.Store == nil {
		writeProblem(w, r, 503, "unavailable", "Inference storage is unavailable.")
		return
	}
	if r.Method == "GET" {
		s.serveModels(w, r, groupID)
		return
	}
	s.generate(w, r, rid, client, groupID)
}

// A timer belongs to exactly one outstanding read. Backpressure from a slow
// downstream write must not consume the next upstream idle window.
type idleReader struct {
	io.ReadCloser
	timeout time.Duration
	cancel  context.CancelFunc
}

func (rd *idleReader) Read(p []byte) (int, error) {
	t := time.AfterFunc(rd.timeout, rd.cancel)
	n, err := rd.ReadCloser.Read(p)
	if !t.Stop() && err == nil {
		err = context.DeadlineExceeded
	}
	return n, err
}
func (rd *idleReader) Close() error { rd.cancel(); return rd.ReadCloser.Close() }

func upstreamURL(a api.Account, path string) (string, error) {
	u, err := url.Parse(a.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"))) {
		return "", errors.New("upstream requires an HTTPS origin or loopback address")
	}
	prefix := strings.Trim(a.UpstreamPrefix, "/")
	if prefix == "" && a.ProviderType != api.ProviderOpenAICompatible {
		prefix = "openai"
	}
	if strings.ContainsAny(prefix, "?#\\%") || strings.Contains(prefix, "..") {
		return "", errors.New("invalid upstream prefix")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if prefix != "" && !strings.HasSuffix(u.Path, "/"+prefix) {
		u.Path += "/" + prefix
	}
	u.Path += path
	u.RawPath = ""
	if path == "/chat/completions" && a.ProviderType != api.ProviderOpenAICompatible {
		u.RawQuery = "bypass_system_prompt=false"
	}
	return u.String(), nil
}

func (s *Server) call(ctx context.Context, a api.Account, c api.Credential, path string, body []byte) (*http.Response, error) {
	dest, err := upstreamURL(a, path)
	if err != nil {
		return nil, err
	}
	if c.AccountID != a.ID || c.VaultRef == "" || c.VaultRef == s.opts.LocalKeyRef || s.opts.Vault == nil {
		return nil, errors.New("invalid credential reference")
	}
	key, err := s.opts.Vault.Get(c.VaultRef)
	if err != nil || strings.TrimSpace(key) == "" {
		return nil, errors.New("upstream key unavailable")
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, method, dest, bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, errors.New("invalid upstream URL")
	}
	req.GetBody = nil // forbid implicit POST replays
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept-Encoding", "identity")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Include a blocked request upload in the time-to-first-byte budget.
	s.mu.RLock()
	client := s.client
	idle := s.idle
	s.mu.RUnlock()
	tr := client.Transport.(*http.Transport)
	t := time.AfterFunc(tr.ResponseHeaderTimeout+tr.TLSHandshakeTimeout, cancel)
	resp, err := client.Do(req)
	t.Stop()
	if err != nil {
		cancel()
		return nil, errors.New("upstream transport failed")
	}
	resp.Body = &idleReader{resp.Body, idle, cancel}
	return resp, nil
}

var errBodyTooLarge = errors.New("body too large")

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(data)) > limit {
		return nil, errBodyTooLarge
	}
	return data, err
}
