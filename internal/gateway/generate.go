package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/router"
)

type input struct {
	Model         string
	Stream        bool
	Tools         []json.RawMessage
	Previous      string `json:"previous_response_id"`
	MaxOutput     int64  `json:"max_output_tokens"`
	MaxCompletion int64  `json:"max_completion_tokens"`
	MaxTokens     int64  `json:"max_tokens"`
	Choices       int64  `json:"n"`
	Messages      []struct{ Role string }
	fields        map[string]json.RawMessage
}

func parseInput(body []byte) (input, error) {
	var f input
	invalid := errors.New("invalid request")
	if json.Unmarshal(body, &f) != nil || !validID.MatchString(f.Model) || (f.Previous != "" && !validID.MatchString(f.Previous)) || api.RedactSecrets(f.Model) != f.Model {
		return f, invalid
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if _, err := d.Token(); err != nil {
		return f, invalid
	}
	f.fields = map[string]json.RawMessage{}
	for d.More() {
		field, err := d.Token()
		name, ok := field.(string)
		if err != nil || !ok || f.fields[name] != nil {
			return f, invalid
		}
		switch strings.ToLower(name) {
		case "model", "stream", "tools", "previous_response_id", "messages", "max_output_tokens", "max_completion_tokens", "max_tokens", "n":
			if name != strings.ToLower(name) {
				return f, invalid
			}
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return f, invalid
		}
		f.fields[name] = raw
	}
	return f, nil
}

// outputLimit bounds the output of one choice, or is 0 when the client set no limit
// that this endpoint honours.
func (f input) outputLimit(responses bool) int64 {
	if responses {
		return max(0, f.MaxOutput)
	}
	return max(0, f.MaxCompletion, f.MaxTokens)
}
func (f input) stateless() bool {
	if f.Previous != "" || f.fields["conversation"] != nil || f.fields["thread_id"] != nil {
		return false
	}
	for _, m := range f.Messages {
		if m.Role == "assistant" || m.Role == "tool" || m.Role == "function" {
			return false
		}
	}
	if v := f.fields["input"]; len(v) > 0 && v[0] == '[' {
		var items []struct{ Role, Type string }
		if json.Unmarshal(v, &items) != nil {
			return false
		}
		for _, item := range items {
			if item.Role == "assistant" || (item.Type != "" && item.Type != "message" && item.Type != "input_text") {
				return false
			}
		}
	}
	return true
}
func (f input) body(raw []byte, model string, responses bool) []byte {
	needUsage := !responses && f.Stream && f.fields["stream_options"] == nil
	if f.Model == model && !needUsage {
		return raw
	}
	fields := maps.Clone(f.fields)
	if f.Model != model {
		fields["model"], _ = json.Marshal(model)
	}
	if needUsage {
		fields["stream_options"] = json.RawMessage(`{"include_usage":true}`)
	}
	b, _ := json.Marshal(fields)
	return b
}

func (s *Server) generate(w http.ResponseWriter, r *http.Request, id, client, groupID string) {
	raw, err := readLimited(r.Body, maxBody)
	if err != nil {
		writeProblem(w, r, 413, "body_too_large", "Request exceeds the input limit or could not be read.")
		return
	}
	anthropic := messagesPath(r)
	if anthropic {
		raw, err = anthropicToChat(raw)
		if err != nil {
			msg := "Supply a JSON object with a valid model and request fields."
			var bad anthropicBadRequestError
			if errors.As(err, &bad) {
				msg = bad.msg
			}
			writeProblem(w, r, 400, "invalid_request", msg)
			return
		}
	}
	form, err := parseInput(raw)
	responses := r.URL.Path == "/v1/responses"
	if err != nil || (!responses && form.Previous != "") {
		writeProblem(w, r, 400, "invalid_request", "Supply a JSON object with a valid model and request fields.")
		return
	}
	policy, err := s.opts.Store.GetRoutingPolicy()
	if err != nil || s.opts.Router == nil {
		noRoute.write(w, anthropic)
		return
	}
	var pinAccount, pinCred, pinModel string
	if form.Previous != "" {
		var ok bool
		pinAccount, pinCred, pinModel, ok, err = s.opts.Store.GetSessionPin(form.Previous)
		if err != nil || !ok {
			writeProblem(w, r, 400, "unknown_previous_response", "Unknown previous response. Start a new conversation.")
			return
		}
	}
	targetOwnerID := groupID
	if targetOwnerID == "" {
		targetOwnerID = policy.ActiveOwnerID
	}
	poolAcrossOwners := groupID == "" && policy.ExperimentalMultiAccountPool
	now := s.opts.Now()
	record := api.RequestRecord{ID: id, LocalRequestID: id, ClientName: client, Endpoint: r.URL.Path, RequestedModel: form.Model, OwnerID: targetOwnerID, CreatedAt: now, Status: "pending"}
	if err := s.opts.Store.CreateRequest(record); err != nil {
		writeProblem(w, r, 503, "ledger_unavailable", "Unable to record this request. Check local storage.")
		return
	}
	defer func() {
		finished := s.opts.Now()
		record.CompletedAt = &finished
		record.LatencyMs = finished.Sub(now).Milliseconds()
		if record.Status == "pending" {
			record.Status = string(api.AttemptRejected)
		}
		_ = s.opts.Store.CompleteRequest(record)
	}()
	in, partial := s.opts.Accounting.Estimate(raw, responses)
	q := RouteRequest{RequestID: id, LocalRequestID: id, ClientName: client, OwnerID: targetOwnerID, Endpoint: r.URL.Path, Model: form.Model, Stream: form.Stream, NeedsTools: len(form.Tools) > 0, PreviousResponseID: form.Previous,
		InputTokens: in, MaxOutputTokens: form.outputLimit(responses), Choices: form.Choices,
		AllowFallback:        policy.FallbackConsent && policy.FallbackModel != "" && form.stateless(),
		ExcludeCredentialIDs: map[string]bool{}, ExcludeBucketIDs: map[string]bool{}, ExcludeAccountIDs: map[string]bool{}}
	attempts := policy.MaxAttempts
	if attempts <= 0 {
		attempts = 3
	}
	if policy.ExperimentalMultiAccountPool {
		attempts = max(attempts, 8)
	}
	last := noRoute
	for n := 1; n <= min(attempts, 16); n++ {
		if r.Context().Err() != nil {
			record.Status = string(api.AttemptCancelled)
			return
		}
		q.AttemptNumber = n
		res, _, err := s.opts.Router.SelectAndReserve(r.Context(), q)
		if err != nil || res == nil {
			var routeErr *router.RouteError
			if n == 1 && errors.As(err, &routeErr) {
				switch routeErr.Code {
				case router.CodeBucketThrottled, router.CodeCredentialCooldown, router.CodeBucketExhausted:
					last = failure{429, routeErr.Code, "This route is temporarily unavailable. Check the cooldown or budget reset in TamuMux.", ""}
					if routeErr.RetryAt != nil {
						last.retryAfter = deltaSeconds(s.opts.Now(), *routeErr.RetryAt)
					}
				case router.CodeSessionModel, router.CodeSessionPinned, router.CodeSessionUnknown:
					last = failure{409, routeErr.Code, "This continuation requires its original key, account and model.", ""}
				case router.CodeUnsupportedResponses, router.CodeUnsupportedStreaming, router.CodeUnsupportedTools, router.CodeModelNotAllowed:
					last = failure{400, routeErr.Code, "This model or request option is unavailable. Check enabled model capabilities.", ""}
				}
			}
			break
		}
		record.SelectedModel, record.RouteReason, record.FallbackUsed = res.ResolvedModel, res.RouteReason, res.FallbackUsed
		started := time.Now()
		out := AttemptOutcome{Status: api.AttemptRejected, CostProvenance: api.CostUnknown, TokenProvenance: api.TokenUnknown}
		var retry, abort bool
		s.mu.RLock()
		until := s.throttle[res.Bucket.ID]
		s.mu.RUnlock()
		switch {
		case (!poolAcrossOwners && res.Account.OwnerID != targetOwnerID) || !validID.MatchString(res.ResolvedModel) || q.ExcludeCredentialIDs[res.Credential.ID] || q.ExcludeBucketIDs[res.Bucket.ID]:
			last = noRoute
		case form.Previous != "" && (res.Account.ID != pinAccount || res.Credential.ID != pinCred || res.ResolvedModel != pinModel):
			last = failure{409, "session_mismatch", "This continuation requires its original key, account and model.", ""}
		case res.FallbackUsed && (!q.AllowFallback || (policy.FallbackAccountID != "" && res.Account.ID != policy.FallbackAccountID) || !res.Account.FallbackEligible || res.ResolvedModel != policy.FallbackModel || res.Bucket.BucketKey != api.BucketTAMUSHosted):
			last = noRoute
		case until.After(s.opts.Now()):
			last = failure{429, "rate_limited", "Temporary upstream rate limit. Wait for Retry-After.", deltaSeconds(s.opts.Now(), until)}
		case !s.supports(r.Context(), res, q):
			last = failure{400, "unsupported_capability", "This model does not advertise the requested capability. Refresh models or select another model.", ""}
		default:
			s.mu.Lock()
			s.reason, s.model, s.alias = res.RouteReason, res.ResolvedModel, res.Credential.Alias
			s.mu.Unlock()
			w.Header().Set("X-TamuMux-Actual-Model", res.ResolvedModel)
			w.Header().Set("X-TamuMux-Route-Reason", api.RedactSecrets(res.RouteReason))
			last, retry, abort = s.dispatch(w, r, res, form.body(raw, res.ResolvedModel, responses), responses, form.Stream, in, partial, &out, anthropic, policy.ExperimentalMultiAccountPool)
		}
		if policy.ExperimentalMultiAccountPool && retry && last.code == uncertain.code && out.Status == api.AttemptUncertain {
			_ = s.opts.Router.MarkCredentialCooldown(res.Credential.ID, s.opts.Now().Add(15*time.Second), "upstream_error")
		}
		if last.code != "" {
			out.ReasonCode = last.code
		}
		out.LatencyMs = time.Since(started).Milliseconds()
		record.Status = string(out.Status)
		settled := s.finish(r.Context(), id, res, out)
		if abort {
			// Force an observable truncated transport instead of a clean EOF. Never
			// append synthetic SSE events to a provider stream.
			if r.Context().Value(http.ServerContextKey) != nil {
				panic(http.ErrAbortHandler)
			}
			return
		}
		if last.code == "" {
			return
		}
		if policy.ExperimentalMultiAccountPool {
			switch last.code {
			case "rate_limited", "daily_quota_exhausted", "invalid_upstream_key":
				q.ExcludeCredentialIDs[res.Credential.ID] = true
				q.ExcludeBucketIDs[res.Bucket.ID] = true
				retry = true
			case uncertain.code:
				q.ExcludeCredentialIDs[res.Credential.ID] = true
			}
		}
		if !settled || !retry || form.Previous != "" {
			break
		}
		if policy.ExperimentalMultiAccountPool {
			continue
		}
		switch last.code {
		case "invalid_upstream_key":
			q.ExcludeCredentialIDs[res.Credential.ID] = true
		case "daily_quota_exhausted":
			if !q.AllowFallback || res.Bucket.BucketKey != api.BucketCommercialCloud || res.FallbackUsed {
				last.write(w, anthropic)
				return
			}
			q.ExcludeBucketIDs[res.Bucket.ID] = true
		}
	}
	last.write(w, anthropic)
}

// streamWriter tracks whether the response was committed while preserving
// ResponseController access to the underlying writer.
type streamWriter struct {
	http.ResponseWriter
	committed bool
}

func (w *streamWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *streamWriter) WriteHeader(status int) {
	w.committed = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *streamWriter) Write(p []byte) (int, error) {
	w.committed = true
	return w.ResponseWriter.Write(p)
}

func (s *Server) dispatch(w http.ResponseWriter, r *http.Request, res *Reservation, body []byte, responses, stream bool, in int64, partial bool, out *AttemptOutcome, anthropic, pooling bool) (failure, bool, bool) {
	path := "/chat/completions"
	if responses {
		path = "/responses"
	}
	resp, err := s.call(r.Context(), res.Account, res.Credential, path, body)
	if err != nil {
		out.Status = api.AttemptUncertain
		if r.Context().Err() != nil {
			out.Status = api.AttemptCancelled
		}
		return uncertain, pooling && out.Status == api.AttemptUncertain, false
	}
	defer resp.Body.Close()
	out.HTTPStatus = resp.StatusCode
	if resp.StatusCode != 200 {
		f, retry := s.reject(res, resp)
		if resp.StatusCode >= 500 || resp.StatusCode < 400 || resp.StatusCode == 408 {
			out.Status = api.AttemptUncertain
		}
		return f, retry || (pooling && resp.StatusCode >= 500), false
	}
	s.mu.Lock()
	delete(s.failures, res.Bucket.ID)
	s.mu.Unlock()
	obs := &sseObserver{responses: responses}
	var abort bool
	var data []byte
	if stream {
		if media, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";"); !strings.EqualFold(strings.TrimSpace(media), "text/event-stream") {
			out.Status = api.AttemptUncertain
			return uncertain, false, false
		}
		writer := &streamWriter{ResponseWriter: w}
		if anthropic {
			out.Status, abort = s.relayMessages(r.Context(), writer, resp.Body, obs, res.ResolvedModel, in)
		} else {
			out.Status, abort = s.relay(r.Context(), writer, resp.Body, obs)
		}
		if pooling && out.Status == api.AttemptUncertain && !writer.committed {
			return uncertain, true, false
		}
	} else {
		data, err = readLimited(resp.Body, maxBody)
		if err != nil || !obs.nonStream(data) {
			out.Status = api.AttemptUncertain
			if r.Context().Err() != nil {
				out.Status = api.AttemptCancelled
			}
			return uncertain, pooling && err != nil && !errors.Is(err, errBodyTooLarge) && out.Status == api.AttemptUncertain, false
		}
		out.Status = api.AttemptCompleted
	}
	obs.tokens(out, in, partial)
	if out.Status != api.AttemptCompleted {
		out.ReasonCode = "stream_interrupted"
		if out.Status == api.AttemptCancelled {
			out.ReasonCode = "client_cancelled"
		}
		return failure{}, false, abort
	}
	out.ReasonCode = "completed"
	if out.TokenProvenance != api.TokenPartial {
		price, _ := s.opts.Store.FindEffectivePriceForBucket(res.ResolvedModel, res.Bucket.BucketKey, res.StartedAt)
		if price == nil {
			price = accounting.LookupDefaultPrice(res.ResolvedModel, res.Bucket.BucketKey)
		}
		out.CostMicroUSD, out.CostProvenance = s.opts.Accounting.ComputeCost(out.InputTokens, out.OutputTokens, out.CachedTokens, out.ReasoningTokens, price)
		out.CacheSavingsMicroUSD = accounting.ComputeCacheSavings(out.InputTokens, out.CachedTokens, price)
	}
	if responses {
		if !validID.MatchString(obs.id) || accounting.ContainsSecret(obs.id) || s.opts.Router.PinSession(obs.id, res.Account.ID, res.Credential.ID, res.ResolvedModel) != nil {
			out.ReasonCode = "session_pin_failed"
		}
	}
	if !stream {
		payload := data
		if anthropic {
			translated, err := chatToAnthropic(data, res.ResolvedModel, out)
			if err != nil {
				out.Status = api.AttemptUncertain
				out.ReasonCode = "upstream_interrupted"
				return uncertain, false, false
			}
			payload = translated
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err = w.Write(payload); err != nil {
			out.ReasonCode = "client_disconnected"
		}
	}
	return failure{}, false, false
}

func (s *Server) finish(ctx context.Context, id string, res *Reservation, out AttemptOutcome) bool {
	// The upstream may have charged a disconnected client. Settlement must
	// outlive cancellation of the client request.
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := s.opts.Router.Settle(settleCtx, res, out)
	if err != nil && settleCtx.Err() == nil {
		// Settlement is idempotent by attempt ID. Never re-dispatch inference.
		err = s.opts.Router.Settle(settleCtx, res, out)
	}
	level := "info"
	if out.Status != api.AttemptCompleted {
		level = "warn"
	}
	if err != nil {
		level = "error"
		out.ReasonCode = "settlement_failed"
	}
	ev := api.AuditEvent{Timestamp: s.opts.Now(), Level: level, Category: "inference", LocalRequestID: id, AttemptID: res.AttemptID, CredentialAlias: api.RedactSecrets(res.Credential.Alias), Model: api.RedactSecrets(res.ResolvedModel), HTTPStatus: out.HTTPStatus, LatencyMs: out.LatencyMs, ReasonCode: out.ReasonCode, MessageRedacted: string(out.Status)}
	_ = s.opts.Store.AppendAudit(ev)
	if s.opts.Events != nil {
		s.opts.Events.Publish("inference.attempt", out.ReasonCode, ev)
	}
	return err == nil
}
