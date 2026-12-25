package gateway

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

// failure contains only locally authored text. Raw upstream errors (notably
// FastAPI detail[].input) must never reach the client or the ledger.
type failure struct {
	status     int
	code, msg  string
	retryAfter string
}

func (f failure) send(w http.ResponseWriter) {
	f.write(w, false)
}
func (f failure) write(w http.ResponseWriter, anthropic bool) {
	if f.retryAfter != "" {
		w.Header().Set("Retry-After", f.retryAfter)
	}
	if anthropic {
		anthropicProblem(w, f.status, f.msg)
		return
	}
	problem(w, f.status, f.code, f.msg)
}

var noRoute = failure{503, "no_eligible_route", "No eligible route. Check model support, enabled keys, cooldowns and budget limits.", ""}
var uncertain = failure{502, "upstream_interrupted", "The upstream request was interrupted. Generation may have started. Check activity before retrying.", ""}

type wireError struct {
	Code, Message, Type string
	Bucket              api.BucketKey
	ResetAt             time.Time `json:"reset_at"`
}

func parseError(resp *http.Response) wireError {
	var envelope struct {
		Error  wireError
		Detail json.RawMessage
	}
	b, err := readLimited(resp.Body, 64<<10)
	if err != nil {
		return wireError{}
	}
	// One oddly typed field, such as a numeric code, must not hide the evidence in
	// the others.
	var mistyped *json.UnmarshalTypeError
	if err = json.Unmarshal(b, &envelope); err == nil || errors.As(err, &mistyped) {
		e := envelope.Error
		if e.Message == "" {
			_ = json.Unmarshal(envelope.Detail, &e.Message)
		}
		return e
	}
	return wireError{}
}

// evidence recognises one persistent condition in upstream error text. Acting on
// it takes a key or a whole day's budget out of use, so anything negated,
// conditional or contradictory counts as no evidence.
type evidence struct {
	claim *regexp.Regexp // the condition stated about its subject, in one clause
	state *regexp.Regexp // the bare condition, to notice denials of it
}

var (
	quotaEvidence = evidence{
		claim: regexp.MustCompile(`\bdaily (?:[^ ]+ ){0,4}(?:allowance|quota|budget)(?: [^ ]+){0,4} (?:exhausted|exceeded|used up)\b|` +
			`\b(?:exhausted|exceeded|used up) (?:[^ ]+ ){0,3}daily (?:[^ ]+ ){0,3}(?:allowance|quota|budget)\b`),
		state: regexp.MustCompile(`\b(?:exhausted|exceeded|used up)\b`),
	}
	keyEvidence = evidence{
		claim: regexp.MustCompile(`\b(?:invalid|incorrect|revoked|expired) (?:(?:or|invalid|incorrect|revoked|expired|provided|upstream|openai|tamu|api|access|bearer|auth|authentication) ){0,4}(?:x-)?(?:api-?)?(?:key|token)\b|` +
			`\b(?:key|token)(?: (?:you|provided|supplied|is|was|has|been|already|either|now)){0,5} (?:invalid|incorrect|revoked|expired)\b`),
		state: regexp.MustCompile(`\b(?:invalid|incorrect|revoked|expired)\b`),
	}

	clauseEnd = regexp.MustCompile(`[.!?]+(?:\s|$)|[;,:()\n]+`)
	notValid  = regexp.MustCompile(`\b(?:not|no longer) (?:an? )?valid\b`)
	negation  = regexp.MustCompile(`\b(?:not|never|no|none|neither|nor|without|cannot|far from|(?:is|was|has|have|does|did|are)nt|[a-z]+n't)\b`)
	hedge     = regexp.MustCompile(`\b(?:if|when|whenever|once|unless|until|before|whether|may|might|could|would|will|nearly|almost|about to|close to|avoid|ensure|make sure|check|verify|rate limit|resets?|remaining)\b`)
	// scoped marks a key that is only unusable for something in particular.
	scoped = regexp.MustCompile(`^ (?:for|in|on|with|to)\b`)
	denied = regexp.MustCompile(`\b(?:exhausted|exceeded|used up|invalid|incorrect|revoked|expired|key|token)["']?\s*[:=]\s*["']?(?:false|no)\b`)
)

// find reports whether the text affirms the condition, and whether it denies it.
func (v evidence) find(text string) (affirmed, contradicted bool) {
	text = strings.NewReplacer("\u2019", "'", "_", " ").Replace(strings.ToLower(text))
	contradicted = denied.MatchString(text)
	for _, clause := range clauseEnd.Split(text, -1) {
		clause = strings.Join(strings.Fields(clause), " ")
		clause = strings.ReplaceAll(clause, "isn't valid", "is not valid")
		clause = notValid.ReplaceAllString(clause, "invalid")
		if at := v.state.FindAllStringIndex(clause, -1); at != nil && negation.MatchString(clause[:at[len(at)-1][0]]) {
			contradicted = true
		}
		if at := v.claim.FindStringIndex(clause); at != nil && !negation.MatchString(clause[:at[1]]) &&
			!hedge.MatchString(clause[:at[1]]) && !scoped.MatchString(clause[at[1]:]) {
			affirmed = true
		}
	}
	return affirmed && !contradicted, contradicted
}

// invalid reports confirmed evidence that the key itself is invalid or revoked.
// A bare 401 or 403 is not enough.
func (e wireError) invalid(status int) bool {
	if status != 401 && status != 403 {
		return false
	}
	if strings.Contains(strings.ToLower(e.Type), "policy") || strings.Contains(strings.ToLower(e.Type), "permission") {
		return false
	}
	affirmed, contradicted := keyEvidence.find(e.Message)
	switch strings.ToLower(e.Code) {
	case "invalid_api_key", "invalid_key", "api_key_revoked", "expired_api_key":
		return !contradicted
	case "policy_denied", "content_policy_violation", "insufficient_permissions":
		return false
	}
	msg := strings.ToLower(e.Message)
	if strings.Contains(msg, "policy") || strings.Contains(msg, "permission") {
		return false
	}
	return affirmed
}

// daily reports confirmed evidence that this bucket's allowance is spent until its
// reset, as opposed to a temporary rate limit.
func (e wireError) daily(key api.BucketKey) bool {
	if key != api.BucketCommercialCloud && key != api.BucketTAMUSHosted {
		return false
	}
	if e.Bucket != "" && e.Bucket != key {
		return false
	}
	msg := strings.ToLower(e.Message)
	if (key == api.BucketCommercialCloud && (strings.Contains(msg, "tamus_hosted") || strings.Contains(msg, "tamus hosted"))) ||
		(key == api.BucketTAMUSHosted && (strings.Contains(msg, "commercial_cloud") || strings.Contains(msg, "commercial cloud"))) {
		return false
	}
	affirmed, contradicted := quotaEvidence.find(e.Message)
	switch e.Code {
	case "daily_quota_exhausted", "daily_quota_exceeded", "daily_budget_exhausted":
		return !contradicted
	}
	return affirmed && strings.Contains(msg, "reset")
}

func retryAt(now time.Time, value string, n int) (time.Time, string) {
	if secs, err := strconv.ParseUint(value, 10, 32); err == nil {
		return now.Add(time.Duration(secs) * time.Second), strconv.FormatUint(secs, 10)
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at, at.UTC().Format(http.TimeFormat)
	}
	bound := 1 << min(n, 6)
	delay := time.Duration(bound)*time.Second + time.Duration(rand.Int64N(int64(time.Second)))
	return now.Add(delay), strconv.Itoa(bound + 1)
}
func deltaSeconds(now, until time.Time) string {
	return strconv.FormatInt(max(0, int64((until.Sub(now)+time.Second-1)/time.Second)), 10)
}
func (s *Server) limit(res *Reservation, value string) failure {
	now := s.opts.Now()
	bucket := res.Bucket.ID
	s.mu.Lock()
	until, h := retryAt(now, value, s.failures[bucket])
	s.failures[bucket] = min(6, s.failures[bucket]+1)
	if old := s.throttle[bucket]; old.After(until) {
		until = old
		h = deltaSeconds(now, old)
	}
	s.throttle[bucket] = until
	s.mu.Unlock()
	// The router applies this persisted rate-limit reason to all sibling
	// credentials on the bucket. Keep their individual health intact.
	if until.After(now) {
		_ = s.opts.Router.MarkCredentialCooldown(res.Credential.ID, until, "rate_limited")
	}
	return failure{429, "rate_limited", "Temporary upstream rate limit. Wait for Retry-After before trying again.", h}
}

func (s *Server) reject(res *Reservation, resp *http.Response) (failure, bool) {
	status := resp.StatusCode
	if status >= 500 {
		return uncertain, false
	}
	e := parseError(resp)
	switch {
	case e.invalid(status):
		err := s.opts.Router.MarkCredentialInvalid(res.Credential.ID, "invalid_api_key")
		return failure{503, "invalid_upstream_key", "The selected upstream key is invalid. Replace or enable another key.", ""}, err == nil
	case status == 429 && e.daily(res.Bucket.BucketKey):
		now := s.opts.Now()
		reset := e.ResetAt
		if !reset.After(now) || reset.After(now.Add(25*time.Hour)) {
			reset = s.opts.Accounting.ResetAt(res.Bucket, now)
		}
		err := s.opts.Router.MarkBucketExhausted(res.Bucket.ID, reset)
		return failure{429, "daily_quota_exhausted", "Daily upstream allowance exhausted. Wait for the budget reset.", deltaSeconds(now, reset)}, err == nil
	case status == 429:
		return s.limit(res, resp.Header.Get("Retry-After")), false
	case status == 403 || status == 401 || e.Code == "content_policy_violation" || e.Code == "policy_denied":
		return failure{status, "policy_denied", "The upstream policy denied this request. Check model permissions and content restrictions.", ""}, false
	case status == 422:
		return failure{422, "validation_error", "The upstream rejected the request format. Check the model and input fields.", ""}, false
	case status >= 400 && status < 500:
		return failure{status, "upstream_rejected", "The upstream rejected this request. Check the model and request options.", ""}, false
	default:
		return uncertain, false
	}
}
