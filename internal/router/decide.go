package router

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
)

// Exclusion reason codes, in the order they are preferred when summarising why
// nothing qualified (most actionable first).
const (
	CodeBucketExhausted      = "bucket_exhausted"
	CodeHardCap              = "hard_cap_reached"
	CodeModelCap             = "model_cap_reached"
	CodeBucketThrottled      = "bucket_throttled"
	CodeCredentialCooldown   = "credential_cooldown"
	CodeConcurrency          = "concurrency_full"
	CodeModelConcurrency     = "model_concurrency_full"
	CodeBudgetReserved       = "budget_reserved"
	CodeUnknownBlocked       = "unknown_balance_blocked"
	CodeUnknownCostHardCap   = "unknown_cost_hard_cap"
	CodeSessionModel         = "session_model_mismatch"
	CodeSessionUnknown       = "session_unknown"
	CodeCredentialInvalid    = "credential_invalid"
	CodeMissingSecret        = "missing_secret"
	CodeCredentialDisabled   = "credential_disabled"
	CodeNoCredentials        = "no_credentials"
	CodeUnsupportedStreaming = "streaming_unsupported"
	CodeUnsupportedTools     = "tools_unsupported"
	CodeUnsupportedResponses = "responses_unsupported"
	CodeUnsupportedEndpoint  = "endpoint_unsupported"
	CodeApprovalRequired     = "tamu_pool_requires_approval"
	CodeNotFallbackEligible  = "not_fallback_eligible"
	CodeFallbackOnly         = "fallback_only"
	CodeModelAccount         = "model_account_not_allowed"
	CodeModelListedElsewhere = "model_listed_elsewhere"
	CodeSessionPinned        = "session_pinned_elsewhere"
	CodeExcluded             = "excluded_by_request"
	CodeAccountDisabled      = "account_disabled"
	CodeModelNotAllowed      = "model_not_allowed"
	CodeNotActiveKey         = "not_active_key"
	CodeBucketMismatch       = "bucket_mismatch"
	CodeOwnerScope           = "owner_scope"
	CodeModelRequired        = "model_required"
	CodeNoAccounts           = "no_accounts"
)

const (
	notActiveKeyMessage   = "another key is set as active in this group; enable experimental pooling to route across all keys"
	bucketMismatchMessage = "model belongs to a different budget bucket"
)

var codeMessages = []struct{ code, text string }{
	{CodeBucketExhausted, "the daily budget is exhausted until its reset"},
	{CodeHardCap, "a hard budget cap you set has been reached"},
	{CodeModelCap, "the hard daily cap for this model has been reached"},
	{CodeBucketThrottled, "the upstream is rate limiting this budget"},
	{CodeCredentialCooldown, "the key is cooling down after an upstream error"},
	{CodeConcurrency, "all upstream slots are busy"},
	{CodeModelConcurrency, "all slots for this model are busy"},
	{CodeBudgetReserved, "the remaining hard cap is reserved by running requests"},
	{CodeUnknownBlocked, "the balance or price is unknown and your policy blocks unknown balances"},
	{CodeUnknownCostHardCap, "this model has no price, so the hard cap cannot be enforced"},
	{CodeSessionModel, "the continued response belongs to a different model"},
	{CodeSessionUnknown, "previous_response_id is not known here, so its upstream identity cannot be determined"},
	{CodeCredentialInvalid, "the upstream rejected the key; replace or re-test it"},
	{CodeMissingSecret, "the key has no stored secret"},
	{CodeCredentialDisabled, "the key is disabled"},
	{CodeNoCredentials, "the account has no key"},
	{CodeUnsupportedStreaming, "streaming is not enabled for the account"},
	{CodeUnsupportedTools, "tool calls are not enabled for the account"},
	{CodeUnsupportedResponses, "the Responses API is not enabled for the account"},
	{CodeUnsupportedEndpoint, "the endpoint is not supported"},
	{CodeApprovalRequired, "pooled TAMU use requires a documented institutional approval"},
	{CodeNotFallbackEligible, "the fallback account is not marked fallback eligible"},
	{CodeFallbackOnly, "the account is reserved for fallback"},
	{CodeModelAccount, "the model's limits do not allow this account"},
	{CodeModelListedElsewhere, "another account lists this model explicitly"},
	{CodeSessionPinned, "the conversation is pinned to an identity that is unavailable"},
	{CodeExcluded, "every remaining route was already tried"},
	{CodeAccountDisabled, "the account is disabled"},
	{CodeModelNotAllowed, "no account allows this model"},
	{CodeNotActiveKey, notActiveKeyMessage},
	{CodeBucketMismatch, bucketMismatchMessage},
	{CodeOwnerScope, "accounts belong to a different owner"},
}

const (
	scoreFloor = 0.001
	// starvationLimit is how many consecutive picks may pass over an eligible
	// bucket. Without it, a bucket whose costs are unknown would never catch up,
	// because the winner's balance never visibly drops.
	starvationLimit = 16
	maxWRRStates    = 4096

	// defaultOutputReserve is the output assumed under a hard cap when the client
	// sets no limit.
	defaultOutputReserve = 32_768
	// maxEstimate (over $1 billion) keeps sums of reservations from overflowing.
	maxEstimate = 1 << 50
)

type ledger struct {
	status api.BucketStatus // without live reservations
	left   int64            // headroom for hard caps
}

// routingState is a consistent view of configuration and settled spend for one
// scheduling pass. Live reservations always come from Engine.active.
type routingState struct {
	e         *Engine
	now       time.Time
	policy    api.RoutingPolicy
	owners    map[string]api.Owner
	accounts  []api.Account
	creds     map[string][]api.Credential
	buckets   map[string]api.BudgetBucket
	throttled map[string]time.Time // bucket ID to end of throttling

	userPrices, syncedCatalog []api.ModelPrice
	ledgers                   map[string]*ledger
	prices                    map[string]*api.ModelPrice // nil means looked up and unpriced
	modelSpend                map[string]int64
}

func (e *Engine) loadLocked() (*routingState, error) {
	rs := &routingState{
		e: e, now: e.now(), owners: map[string]api.Owner{}, creds: map[string][]api.Credential{},
		buckets: map[string]api.BudgetBucket{}, throttled: map[string]time.Time{},
		ledgers: map[string]*ledger{}, prices: map[string]*api.ModelPrice{}, modelSpend: map[string]int64{},
	}
	rs.userPrices, _ = e.st.ListModelPrices()
	rs.syncedCatalog, _ = e.st.ListCatalogPrices()
	var err error
	if rs.policy, err = e.st.GetRoutingPolicy(); err != nil {
		return nil, fmt.Errorf("load routing policy: %w", err)
	}
	owners, err := e.st.ListOwners()
	if err != nil {
		return nil, fmt.Errorf("load owners: %w", err)
	}
	for _, o := range owners {
		rs.owners[o.ID] = o
	}
	buckets, err := e.st.ListBuckets()
	if err != nil {
		return nil, fmt.Errorf("load buckets: %w", err)
	}
	for _, b := range buckets {
		rs.buckets[b.ID] = b
	}
	if rs.accounts, err = e.st.ListAccounts(); err != nil {
		return nil, fmt.Errorf("load accounts: %w", err)
	}
	creds, err := e.st.ListCredentials()
	if err != nil {
		return nil, fmt.Errorf("load credentials: %w", err)
	}
	for _, c := range creds {
		rs.creds[c.AccountID] = append(rs.creds[c.AccountID], c)
	}
	for _, a := range rs.accounts {
		for _, c := range rs.creds[a.ID] {
			if c.State != api.CredStateCooldown || c.CooldownUntil == nil || !c.CooldownUntil.After(rs.now) || !isThrottle(c.LastErrorCode) {
				continue
			}
			ids := []string{c.CommercialBucketID, c.HostedBucketID}
			if c.CommercialBucketID == "" && c.HostedBucketID == "" {
				ids = []string{a.BudgetBucketID}
			}
			for _, id := range ids {
				if id != "" && c.CooldownUntil.After(rs.throttled[id]) {
					rs.throttled[id] = *c.CooldownUntil
				}
			}
		}
	}
	return rs, nil
}

func (rs *routingState) classifyModel(model string) api.BucketKey {
	return accounting.ClassifyModelBucket(model, rs.userPrices, rs.syncedCatalog)
}

func (rs *routingState) credentialBucket(a api.Account, c api.Credential, key api.BucketKey) (api.BudgetBucket, bool) {
	if c.CommercialBucketID != "" || c.HostedBucketID != "" {
		id := a.BudgetBucketID
		switch key {
		case api.BucketCommercialCloud:
			id = c.CommercialBucketID
		case api.BucketTAMUSHosted:
			id = c.HostedBucketID
		default:
			if _, ok := rs.buckets[id]; !ok {
				id = c.CommercialBucketID
			}
		}
		b, ok := rs.buckets[id]
		return b, ok
	}
	b, ok := rs.buckets[a.BudgetBucketID]
	if isTAMU(a) && ((key == api.BucketCommercialCloud && b.BucketKey == api.BucketTAMUSHosted) ||
		(key == api.BucketTAMUSHosted && b.BucketKey == api.BucketCommercialCloud)) {
		return b, false
	}
	return b, ok
}

func (rs *routingState) conservative() bool {
	return rs.policy.UnknownBalancePolicy != api.UnknownPolicyAllowWithWarn && rs.policy.UnknownBalancePolicy != api.UnknownPolicyBlock
}

func (rs *routingState) ledger(b api.BudgetBucket) (*ledger, error) {
	if l := rs.ledgers[b.ID]; l != nil {
		return l, nil
	}
	st, err := rs.e.st.BucketStatus(b, 0, 0, rs.now)
	if err != nil {
		return nil, err
	}
	l := &ledger{status: st, left: b.DailyLimitMicroUSD - st.LocalSpendWindowMicroUSD}
	since := st.WindowStart.Add(-time.Nanosecond)
	if st.ProjectedRemainingMicroUSD != nil {
		l.left, since = *st.ProjectedRemainingMicroUSD, st.LatestSnapshot.CapturedAt
	}
	if st.HasUnknownCosts && rs.conservative() {
		held, err := rs.e.st.SumUnknownReserved(b.ID, since, st.ResetAt)
		if err != nil {
			return nil, err
		}
		l.left -= held
	}
	rs.ledgers[b.ID] = l
	return l, nil
}

func (rs *routingState) price(model string, key api.BucketKey) (*api.ModelPrice, error) {
	k := string(key) + "\x00" + model
	if p, ok := rs.prices[k]; ok {
		return p, nil
	}
	p, err := rs.e.st.FindEffectivePriceForBucket(model, key, rs.now)
	if err != nil {
		return nil, err
	}
	if p == nil {
		p = accounting.LookupDefaultPrice(model, key)
	}
	rs.prices[k] = p
	return p, nil
}

// estimate prices a request for one candidate. priced is false when its cost
// cannot be known. Under a hard cap a missing output limit is assumed to be
// defaultOutputReserve rather than nothing.
func (rs *routingState) estimate(req RouteRequest, model string, key api.BucketKey, hard bool) (est int64, priced bool, err error) {
	est = min(max(0, req.EstimatedMicroUSD), maxEstimate)
	in, out := max(0, req.InputTokens), max(0, req.MaxOutputTokens)
	if est > 0 && in == 0 && out == 0 {
		return est, true, nil
	}
	p, err := rs.price(model, key)
	if err != nil || p == nil {
		return est, false, err
	}
	if out == 0 && hard {
		out = defaultOutputReserve
	}
	out = min(out, 1<<40) * min(max(1, req.Choices), 1<<20)
	reasoning := int64(0)
	if p.ReasoningMicroUSDPerMTok != nil && *p.ReasoningMicroUSDPerMTok > p.OutputMicroUSDPerMTok {
		reasoning = out // any of the output may be billed at the higher rate
	}
	cost, _ := accounting.ComputeCost(in, out, 0, reasoning, p)
	if cost == nil { // too large to represent
		return maxEstimate, true, nil
	}
	return min(max(est, *cost), maxEstimate), true, nil
}

func (rs *routingState) spendOnModel(ownerID, model string, st api.BucketStatus) (int64, error) {
	k := fmt.Sprintf("%s\x00%s\x00%d", ownerID, model, st.WindowStart.UnixNano())
	if v, ok := rs.modelSpend[k]; ok {
		return v, nil
	}
	v, err := rs.e.st.SumModelSpend(ownerID, model, st.WindowStart, st.ResetAt)
	if err == nil {
		rs.modelSpend[k] = v
	}
	return v, err
}

type candidate struct {
	account  api.Account
	cred     api.Credential
	bucket   api.BudgetBucket
	model    string
	estimate int64 // reserved while the attempt runs
	warnings []string
}

// group is one budget bucket with every key able to spend from it.
type group struct {
	bucketID  string
	cands     []candidate
	weight    int // highest account weight; more keys or accounts never add up
	priority  int // best (lowest) account priority
	capacity  int // highest account concurrency
	fraction  float64
	known     *float64 // adjusted fraction, only when backed by a snapshot
	inFlight  int
	score     float64
	protected bool // near its limit, so the starvation guard leaves it alone
}

type evaluation struct {
	groups       []*group
	exclusions   []api.CandidateExclusion
	busy         bool // something only lacks capacity
	budget       bool // something is out of budget
	cooling      bool // something is throttled or cooling down
	matchedCreds int  // keys on accounts that serve this model
	retryAt      *time.Time
}

func (ev *evaluation) exclude(a api.Account, c *api.Credential, code, detail string) {
	x := api.CandidateExclusion{AccountID: a.ID, AccountName: a.Name, BucketID: a.BudgetBucketID, ReasonCode: code, Detail: detail}
	if c != nil {
		x.CredentialID, x.CredentialAlias = c.ID, c.Alias
	}
	ev.exclusions = append(ev.exclusions, x)
	switch code {
	case CodeConcurrency, CodeModelConcurrency, CodeBudgetReserved:
		ev.busy = true
	case CodeBucketExhausted, CodeHardCap, CodeModelCap:
		ev.budget = true
	case CodeBucketThrottled, CodeCredentialCooldown:
		ev.cooling = true
	}
}

func (ev *evaluation) retry(at time.Time) {
	if ev.retryAt == nil || at.Before(*ev.retryAt) {
		ev.retryAt = &at
	}
}

type pin struct{ accountID, credID, model string }

type decision struct {
	pick    *candidate
	picked  *group
	groups  []*group
	wrrKey  string
	busy    bool
	code    string
	retryAt *time.Time
	sim     api.SimulateRouteResponse
}

// decide runs the whole pipeline without side effects.
func (e *Engine) decide(rs *routingState, req RouteRequest) (*decision, error) {
	explicitOwner := req.OwnerID
	if req.OwnerID == "" {
		req.OwnerID = rs.policy.ActiveOwnerID
	}
	poolAll := rs.policy.ExperimentalMultiAccountPool && explicitOwner == ""
	d := &decision{}
	var pinned *pin
	unknownPin := false
	if req.PreviousResponseID != "" {
		acct, cred, model, ok, err := e.st.GetSessionPin(req.PreviousResponseID)
		if err != nil {
			return d, fmt.Errorf("load session pin: %w", err)
		}
		if ok {
			pinned = &pin{acct, cred, model}
			if req.Model == "" {
				req.Model = model
			}
		}
		unknownPin = !ok
	}
	if req.Model == "" {
		d.code = CodeModelRequired
		d.sim.Reason, d.sim.ErrorMessage = CodeModelRequired, "A model is required."
		return d, nil
	}

	ev, err := e.evaluate(rs, req, pinned, "", false, poolAll)
	if err != nil {
		return d, err
	}
	d.sim.Exclusions = ev.exclusions
	if unknownPin && ev.matchedCreds > 1 {
		return d.reject(ev, CodeSessionUnknown, req.Model, ""), nil
	}

	note := ""
	if len(ev.groups) == 0 && ev.budget && !ev.busy && !ev.cooling {
		switch {
		case req.PreviousResponseID != "":
			note = " Continuations never move to a fallback."
		case !rs.policy.FallbackConsent || rs.policy.FallbackModel == "":
			note = " No fallback is enabled."
		case !req.AllowFallback:
			note = " Fallback is not available for this request."
		default:
			freq := req
			freq.Model = rs.policy.FallbackModel
			fb, err := e.evaluate(rs, freq, nil, rs.policy.FallbackAccountID, true, false)
			if err != nil {
				return d, err
			}
			d.sim.Exclusions = append(d.sim.Exclusions, fb.exclusions...)
			if len(fb.groups) > 0 || fb.busy {
				ev.groups, ev.busy = fb.groups, fb.busy
				req.Model = freq.Model
				d.sim.FallbackUsed = true
			} else {
				note = " The configured fallback is unavailable too."
			}
		}
	}
	if len(ev.groups) == 0 {
		d.busy = ev.busy
		return d.reject(ev, "", req.Model, note), nil
	}

	d.groups = ev.groups
	wrrOwner := req.OwnerID
	if poolAll {
		wrrOwner = "*"
	}
	d.wrrKey = wrrOwner + "\x00" + req.Model + "\x00"
	reason := e.choose(rs, d)
	d.pick = e.chooseCandidate(d.picked)
	if d.sim.FallbackUsed {
		reason = fmt.Sprintf("fallback: primary budget exhausted, using the configured fallback model %s", d.pick.model)
	} else if pinned != nil {
		reason = "session: pinned to the upstream identity that owns the previous response"
	}
	d.sim.Reason = reason
	warnings := d.pick.warnings
	if unknownPin {
		warnings = append(slices.Clone(warnings), "previous_response_id was not issued through this gateway; using the only matching key")
	}
	d.sim.WarningMessage = strings.Join(warnings, "; ")
	for _, g := range d.groups {
		for i := range g.cands {
			c := &g.cands[i]
			s := api.RouteCandidateScore{
				BucketID: g.bucketID, AccountID: c.account.ID, AccountName: c.account.Name, CredentialID: c.cred.ID,
				CredentialAlias: c.cred.Alias, ResolvedModel: c.model, Score: g.score, RemainingFrac: g.known,
				ActiveInFlight: g.inFlight, Weight: g.weight, Priority: c.account.Priority,
			}
			d.sim.Candidates = append(d.sim.Candidates, s)
			if c == d.pick {
				d.sim.Selected = &s
			}
		}
	}
	sort.SliceStable(d.sim.Candidates, func(i, j int) bool { return d.sim.Candidates[i].Score > d.sim.Candidates[j].Score })
	return d, nil
}

func (d *decision) reject(ev *evaluation, code, model, note string) *decision {
	if code == "" {
		code = CodeNoAccounts
		text := "no upstream account is configured"
		for _, m := range codeMessages {
			if slices.ContainsFunc(d.sim.Exclusions, func(x api.CandidateExclusion) bool { return x.ReasonCode == m.code }) {
				code, text = m.code, m.text
				break
			}
		}
		d.sim.ErrorMessage = fmt.Sprintf("No eligible route for model %q: %s.", model, text)
	} else {
		for _, m := range codeMessages {
			if m.code == code {
				d.sim.ErrorMessage = fmt.Sprintf("No eligible route for model %q: %s.", model, m.text)
			}
		}
	}
	if ev.retryAt != nil {
		d.sim.ErrorMessage += " Next change at " + ev.retryAt.Format(time.RFC3339) + "."
	}
	d.sim.ErrorMessage += note
	d.code, d.sim.Reason, d.retryAt = code, code, ev.retryAt
	return d
}

// evaluate filters every account and key. A non-empty target restricts it to the
// configured fallback account.
func (e *Engine) evaluate(rs *routingState, req RouteRequest, pinned *pin, target string, fallback, poolAll bool) (*evaluation, error) {
	ev := &evaluation{}
	groups := map[string]*group{}
	listed := false
	for _, a := range rs.accounts {
		if (poolAll || a.OwnerID == req.OwnerID) && isTAMU(a) {
			if _, explicit, ok := resolveModel(a, req.Model); ok && explicit {
				listed = true
			}
		}
	}
	for _, a := range rs.accounts {
		if target != "" && a.ID != target {
			continue
		}
		if err := e.evaluateAccount(rs, ev, groups, a, req, pinned, fallback, listed, poolAll); err != nil {
			return nil, err
		}
	}
	for _, g := range groups {
		ev.groups = append(ev.groups, g)
	}
	sort.Slice(ev.groups, func(i, j int) bool { return ev.groups[i].bucketID < ev.groups[j].bucketID })
	return ev, nil
}

func (e *Engine) evaluateAccount(rs *routingState, ev *evaluation, groups map[string]*group, a api.Account, req RouteRequest, pinned *pin, fallback, listed, poolAll bool) error {
	// 1. Owner scope. One request only ever sees one owner's accounts unless
	// opt-in experimental multi-account pooling is enabled.
	if !poolAll && a.OwnerID != req.OwnerID {
		ev.exclude(a, nil, CodeOwnerScope, "belongs to another owner")
		return nil
	}
	if !rs.policy.ExperimentalMultiAccountPool && isTAMU(a) && rs.owners[a.OwnerID].Kind != api.OwnerIndividual && rs.owners[a.OwnerID].InstitutionalApprovalRef == "" {
		ev.exclude(a, nil, CodeApprovalRequired, "TAMU access is individual; pooling needs an institutional approval reference")
		return nil
	}
	if !a.Enabled {
		ev.exclude(a, nil, CodeAccountDisabled, "account is disabled")
		return nil
	}

	// 2. Model and capabilities.
	model, explicit, ok := resolveModel(a, req.Model)
	switch {
	case !ok:
		ev.exclude(a, nil, CodeModelNotAllowed, fmt.Sprintf("%q is neither an allowed model nor an approved alias", req.Model))
		return nil
	case !explicit && !fallback && a.ID == rs.policy.FallbackAccountID && model != rs.policy.FallbackModel:
		ev.exclude(a, nil, CodeFallbackOnly, "account only serves the configured fallback")
		return nil
	case !explicit && !fallback && listed && isTAMU(a):
		ev.exclude(a, nil, CodeModelListedElsewhere, "another account lists this model explicitly")
		return nil
	case fallback && !a.FallbackEligible:
		ev.exclude(a, nil, CodeNotFallbackEligible, "account is not marked fallback eligible")
		return nil
	}
	if code := missingCapability(a, req); code != "" {
		ev.exclude(a, nil, code, "account does not advertise a required capability")
		return nil
	}
	if pinned != nil {
		if a.ID != pinned.accountID {
			ev.exclude(a, nil, CodeSessionPinned, "conversation is pinned to another account")
			return nil
		}
		if pinned.model != "" && model != pinned.model {
			ev.exclude(a, nil, CodeSessionModel, fmt.Sprintf("conversation is pinned to model %q", pinned.model))
			return nil
		}
	}
	caps := modelCaps(rs.policy, req.Model, model)
	for _, c := range caps {
		if len(c.AllowedAccountIDs) > 0 && !slices.Contains(c.AllowedAccountIDs, a.ID) {
			ev.exclude(a, nil, CodeModelAccount, "model limits do not allow this account")
			return nil
		}
	}

	// 3. Resolve and check the budget attached to each eligible key.
	creds := rs.creds[a.ID]
	if len(creds) == 0 {
		ev.exclude(a, nil, CodeNoCredentials, "account has no keys")
	}
	key := rs.classifyModel(model)
	active := rs.owners[a.OwnerID].ActiveCredentialID
	limit := maxConcurrency(a)
	for _, c := range creds {
		if pinned != nil && c.ID != pinned.credID {
			ev.exclude(a, &c, CodeSessionPinned, "conversation is pinned to another key")
			continue
		}
		if pinned == nil && !rs.policy.ExperimentalMultiAccountPool && active != "" && c.ID != active {
			ev.exclude(a, &c, CodeNotActiveKey, notActiveKeyMessage)
			continue
		}
		b, ok := rs.credentialBucket(a, c, key)
		budgetAccount := a
		budgetAccount.BudgetBucketID = b.ID
		if !ok || (fallback && (b.BucketKey != api.BucketTAMUSHosted ||
			(rs.policy.FallbackAccountID == "" && key != api.BucketTAMUSHosted))) {
			ev.exclude(budgetAccount, &c, CodeBucketMismatch, bucketMismatchMessage)
			continue
		}
		ev.matchedCreds++
		switch {
		case b.ExhaustedUntil != nil && b.ExhaustedUntil.After(rs.now):
			ev.exclude(budgetAccount, &c, CodeBucketExhausted, "upstream reported exhaustion until "+b.ExhaustedUntil.Format(time.RFC3339))
			ev.retry(*b.ExhaustedUntil)
		case rs.throttled[b.ID].After(rs.now):
			until := rs.throttled[b.ID]
			ev.exclude(budgetAccount, &c, CodeBucketThrottled, "rate limited until "+until.Format(time.RFC3339)+"; other keys on this budget wait too")
			ev.retry(until)
		case req.ExcludeAccountIDs[a.ID]:
			ev.exclude(budgetAccount, &c, CodeExcluded, "already tried for this request")
		case !c.Enabled || c.State == api.CredStateDisabled:
			ev.exclude(budgetAccount, &c, CodeCredentialDisabled, "key is disabled")
		case !c.HasSecret:
			ev.exclude(budgetAccount, &c, CodeMissingSecret, "no secret stored in the vault")
		case c.State == api.CredStateInvalid:
			ev.exclude(budgetAccount, &c, CodeCredentialInvalid, "upstream rejected this key")
		case c.State == api.CredStateCooldown && (c.CooldownUntil == nil || c.CooldownUntil.After(rs.now)):
			ev.exclude(budgetAccount, &c, CodeCredentialCooldown, "cooling down after "+c.LastErrorCode)
			if c.CooldownUntil != nil {
				ev.retry(*c.CooldownUntil)
			}
		default:
			est, warnings, blocked, err := e.checkBudget(rs, ev, budgetAccount, c, b, model, caps, req)
			if err != nil {
				return err
			}
			if blocked {
				continue
			}
			if req.ExcludeBucketIDs[b.ID] || req.ExcludeCredentialIDs[c.ID] {
				ev.exclude(budgetAccount, &c, CodeExcluded, "already tried for this request")
				continue
			}
			if n := e.usage(func(x *activeAttempt) bool { return x.accountID == a.ID }).inFlight; n >= limit {
				ev.exclude(budgetAccount, &c, CodeConcurrency, fmt.Sprintf("%d of %d slots in use", n, limit))
				continue
			}
			if n := e.usage(func(x *activeAttempt) bool { return x.ownerID == a.OwnerID && x.model == model }).inFlight; slices.ContainsFunc(caps, func(cap api.PerModelCap) bool {
				return cap.MaxConcurrency > 0 && n >= cap.MaxConcurrency
			}) {
				ev.exclude(budgetAccount, &c, CodeModelConcurrency, fmt.Sprintf("%d slots for this model in use", n))
				continue
			}
			g := groups[b.ID]
			if g == nil {
				g = &group{bucketID: b.ID, priority: a.Priority}
				if err := e.fillBalance(rs, g, b); err != nil {
					return err
				}
				groups[b.ID] = g
			}
			g.weight, g.capacity, g.priority = max(g.weight, a.Weight, 1), max(g.capacity, limit), min(g.priority, a.Priority)
			g.cands = append(g.cands, candidate{account: a, cred: c, bucket: b, model: model, estimate: est, warnings: warnings})
		}
	}
	return nil
}

// checkBudget estimates the cost of this candidate and applies opt-in hard caps
// and the unknown balance policy. Estimated limits otherwise only warn.
func (e *Engine) checkBudget(rs *routingState, ev *evaluation, a api.Account, cred api.Credential, b api.BudgetBucket, model string, caps []api.PerModelCap, req RouteRequest) (est int64, warnings []string, blocked bool, err error) {
	l, err := rs.ledger(b)
	if err != nil {
		return 0, nil, false, err
	}
	st := l.status
	if rs.policy.ExperimentalMultiAccountPool && b.DailyLimitMicroUSD > 0 && l.left <= 0 {
		ev.exclude(a, &cred, CodeBucketExhausted, "daily limit reached for this key")
		ev.retry(st.ResetAt)
		return 0, nil, true, nil
	}
	hard := b.HardCapEnabled
	for _, c := range caps {
		hard = hard || (c.HardCapEnabled && c.DailyCapMicroUSD != nil)
	}
	est, priced, err := rs.estimate(req, model, b.BucketKey, hard)
	if err != nil {
		return 0, nil, false, err
	}
	unknownBalance := st.ProjectedRemainingMicroUSD == nil || st.HasUnknownCosts

	if rs.policy.UnknownBalancePolicy == api.UnknownPolicyBlock && (unknownBalance || !priced) {
		ev.exclude(a, &cred, CodeUnknownBlocked, "record a balance snapshot and a price for this model, or relax the unknown balance policy")
		return 0, nil, true, nil
	}
	if hard && !priced && rs.conservative() {
		ev.exclude(a, &cred, CodeUnknownCostHardCap, "add a price for this model or relax the unknown balance policy")
		return 0, nil, true, nil
	}

	if b.HardCapEnabled {
		held := e.usage(func(x *activeAttempt) bool { return x.bucketID == b.ID }).reserved
		if code := capCode(l.left, held, est, CodeHardCap); code != "" {
			ev.exclude(a, &cred, code, fmt.Sprintf("%s left, %s reserved, %s needed", api.FormatMicroUSD(l.left), api.FormatMicroUSD(held), api.FormatMicroUSD(est)))
			if code == CodeHardCap {
				ev.retry(st.ResetAt)
			}
			return 0, nil, true, nil
		}
	}
	for _, c := range caps {
		if c.DailyCapMicroUSD == nil {
			continue
		}
		spent, err := rs.spendOnModel(a.OwnerID, model, st)
		if err != nil {
			return 0, nil, false, err
		}
		left := *c.DailyCapMicroUSD - spent
		held := e.usage(func(x *activeAttempt) bool { return x.ownerID == a.OwnerID && x.model == model }).reserved
		code := capCode(left, held, est, CodeModelCap)
		switch {
		case code == "":
		case c.HardCapEnabled:
			ev.exclude(a, &cred, code, fmt.Sprintf("%s of the %s model cap left", api.FormatMicroUSD(left), api.FormatMicroUSD(*c.DailyCapMicroUSD)))
			if code == CodeModelCap {
				ev.retry(st.ResetAt)
			}
			return 0, nil, true, nil
		default:
			warnings = append(warnings, "the daily cap for this model has been reached (warning only)")
		}
	}

	if st.WarningTriggered {
		warnings = append(warnings, fmt.Sprintf("budget %q is at or past its alert threshold", b.Name))
	}
	if st.ProjectedRemainingMicroUSD == nil {
		warnings = append(warnings, fmt.Sprintf("no balance snapshot for %q today; remaining balance is unknown", b.Name))
	} else if st.HasUnknownCosts {
		warnings = append(warnings, fmt.Sprintf("some recent costs on %q are unknown", b.Name))
	}
	if !priced {
		warnings = append(warnings, "no price is set for this model, so its cost will be unknown")
	}
	return est, warnings, false, nil
}

// capCode tells a spent cap from one that is only held by running requests.
func capCode(left, held, need int64, spentCode string) string {
	switch {
	case left <= 0 || need > left:
		return spentCode
	case held > 0 && (left-held <= 0 || need > left-held):
		return CodeBudgetReserved
	}
	return ""
}

// fillBalance computes the remaining share adjusted for live reservations. An
// unknown balance is ranked by local observations, halved when conservative, and
// never reported as known.
func (e *Engine) fillBalance(rs *routingState, g *group, b api.BudgetBucket) error {
	l, err := rs.ledger(b)
	if err != nil {
		return err
	}
	u := e.usage(func(x *activeAttempt) bool { return x.bucketID == b.ID })
	g.inFlight = u.inFlight
	g.fraction = 0.5
	if b.DailyLimitMicroUSD > 0 {
		g.fraction = min(1, max(scoreFloor, float64(l.left-u.reserved)/float64(b.DailyLimitMicroUSD)))
	}
	if l.status.RemainingFraction != nil {
		f := g.fraction
		g.known = &f
	} else if rs.conservative() {
		g.fraction /= 2
	}
	g.protected = l.status.WarningTriggered
	return nil
}

// choose ranks buckets and returns the reason. Equal scores rotate to the least
// recently used bucket, then by ID, so results are deterministic.
func (e *Engine) choose(rs *routingState, d *decision) string {
	usage := func(g *group) float64 {
		return max(scoreFloor, g.fraction) * float64(g.weight) / (1 + float64(g.inFlight)/float64(max(1, g.capacity)))
	}
	better := func(a, b *group) bool {
		if diff := a.score - b.score; diff > 1e-9 || diff < -1e-9 {
			return diff > 0
		}
		if pa, pb := e.lastPicked[a.bucketID], e.lastPicked[b.bucketID]; pa != pb {
			return pa < pb
		}
		return a.bucketID < b.bucketID
	}
	best := func(gs []*group) *group {
		w := gs[0]
		for _, g := range gs[1:] {
			if better(g, w) {
				w = g
			}
		}
		return w
	}

	switch rs.policy.DefaultStrategy {
	case api.StrategyPriority:
		top := d.groups[0].priority
		for _, g := range d.groups {
			g.score = usage(g)
			top = min(top, g.priority)
		}
		var first []*group
		for _, g := range d.groups {
			if g.priority == top {
				first = append(first, g)
			}
		}
		d.picked = best(first)
		return fmt.Sprintf("priority: best available priority %d", top)

	case api.StrategyWeightedRoundRobin:
		for _, g := range d.groups {
			g.score = e.wrr[d.wrrKey+g.bucketID] + float64(g.weight)
		}
		d.picked = best(d.groups)
		return fmt.Sprintf("weighted_round_robin: turn of a budget with weight %d", d.picked.weight)
	}

	var starved *group
	for _, g := range d.groups {
		g.score = usage(g)
		if n := e.skipped[g.bucketID]; n >= starvationLimit && !g.protected && (starved == nil || n > e.skipped[starved.bucketID]) {
			starved = g
		}
	}
	d.picked = best(d.groups)
	if starved != nil && starved != d.picked {
		d.picked = starved
		return "usage_aware: fairness turn for a budget that kept being passed over"
	}
	if d.picked.known != nil {
		return fmt.Sprintf("usage_aware: best adjusted remaining share (%.0f%%)", *d.picked.known*100)
	}
	return "usage_aware: best locally observed share; balance unknown"
}

// chooseCandidate picks the account, then the key, inside the chosen bucket.
func (e *Engine) chooseCandidate(g *group) *candidate {
	load := func(c *candidate) float64 {
		n := e.usage(func(x *activeAttempt) bool { return x.accountID == c.account.ID }).inFlight
		return float64(n) / float64(maxConcurrency(c.account))
	}
	keyLoad := func(c *candidate) int {
		return e.usage(func(x *activeAttempt) bool { return x.credentialID == c.cred.ID }).inFlight
	}
	less := func(a, b *candidate) bool {
		if a.account.ID != b.account.ID {
			if a.account.Priority != b.account.Priority {
				return a.account.Priority < b.account.Priority
			}
			if la, lb := load(a), load(b); la != lb {
				return la < lb
			}
			if pa, pb := e.lastPicked[a.account.ID], e.lastPicked[b.account.ID]; pa != pb {
				return pa < pb
			}
			return a.account.ID < b.account.ID
		}
		if a.cred.Priority != b.cred.Priority {
			return a.cred.Priority < b.cred.Priority
		}
		if la, lb := keyLoad(a), keyLoad(b); la != lb {
			return la < lb
		}
		if pa, pb := e.lastPicked[a.cred.ID], e.lastPicked[b.cred.ID]; pa != pb {
			return pa < pb
		}
		return a.cred.ID < b.cred.ID
	}
	best := &g.cands[0]
	for i := range g.cands[1:] {
		if c := &g.cands[i+1]; less(c, best) {
			best = c
		}
	}
	return best
}

// recordPick advances rotation and fairness state after a real reservation.
func (e *Engine) recordPick(d *decision) {
	e.seq++
	for _, id := range []string{d.pick.bucket.ID, d.pick.account.ID, d.pick.cred.ID} {
		e.lastPicked[id] = e.seq
	}
	if len(e.wrr) > maxWRRStates {
		clear(e.wrr)
	}
	total := 0
	for _, g := range d.groups {
		total += g.weight
		e.skipped[g.bucketID]++
		e.wrr[d.wrrKey+g.bucketID] += float64(g.weight)
	}
	e.skipped[d.picked.bucketID] = 0
	e.wrr[d.wrrKey+d.picked.bucketID] -= float64(total)
}

// resolveModel maps an exact model or approved alias. explicit is false when the
// account has no allowlist and merely passes the name through.
func resolveModel(a api.Account, requested string) (model string, explicit, ok bool) {
	model = requested
	target, aliased := a.ModelAliases[requested]
	if aliased = aliased && target != ""; aliased {
		model = target
	}
	if len(a.AllowedModels) == 0 {
		return model, aliased, true
	}
	ok = slices.Contains(a.AllowedModels, model) || slices.Contains(a.AllowedModels, requested)
	return model, ok, ok
}

func missingCapability(a api.Account, req RouteRequest) string {
	switch strings.TrimPrefix(strings.TrimPrefix(req.Endpoint, "/"), "v1/") {
	case "", "chat", "chat/completions", "messages":
	case "responses":
		if !a.SupportsResponses {
			return CodeUnsupportedResponses
		}
	default:
		return CodeUnsupportedEndpoint
	}
	if req.Stream && !a.SupportsStreaming {
		return CodeUnsupportedStreaming
	}
	if req.NeedsTools && !a.SupportsTools {
		return CodeUnsupportedTools
	}
	return ""
}

// modelCaps returns the limits configured under the requested or resolved name.
func modelCaps(p api.RoutingPolicy, requested, resolved string) []api.PerModelCap {
	var out []api.PerModelCap
	for key, c := range p.PerModelCaps {
		if key == requested || key == resolved || (c.ModelID != "" && (c.ModelID == requested || c.ModelID == resolved)) {
			out = append(out, c)
		}
	}
	return out
}

func maxConcurrency(a api.Account) int {
	if a.MaxConcurrency > 0 {
		return a.MaxConcurrency
	}
	return DefaultMaxConcurrency
}

// isTAMU also recognises TAMU hosts filed under another provider type, so
// relabelling an account cannot bypass individual-use isolation.
func isTAMU(a api.Account) bool {
	if a.ProviderType == api.ProviderTAMU {
		return true
	}
	u, err := url.Parse(a.BaseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, d := range []string{"tamu.ai", "tamus.ai", "tamu.edu", "tamus.edu"} {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}
