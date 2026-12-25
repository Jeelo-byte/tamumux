package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/store"
)

var validID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.@:/+~-]{0,255}$`)
var errInvalidCredential = errors.New("credential rejected by upstream")
var errDiscovery = errors.New("model discovery failed, check the upstream address, prefix and credentials")

type upstreamModel struct {
	ID        string        `json:"id"`
	Object    string        `json:"object"`
	OwnedBy   string        `json:"owned_by"`
	Created   int64         `json:"created"`
	BucketKey api.BucketKey `json:"bucket_key"`
	Chat      *bool         `json:"supports_chat"`
	Responses *bool         `json:"supports_responses"`
	Streaming *bool         `json:"supports_streaming"`
	Tools     *bool         `json:"supports_tools"`
}

func (s *Server) discover(ctx context.Context, a api.Account, c api.Credential) ([]upstreamModel, int, error) {
	resp, err := s.call(ctx, a, c, "/models", nil)
	if err != nil {
		return nil, 0, errDiscovery
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if (resp.StatusCode == 401 || resp.StatusCode == 403) && parseError(resp).invalid(resp.StatusCode) {
			return nil, resp.StatusCode, errInvalidCredential
		}
		return nil, resp.StatusCode, errDiscovery
	}
	body, err := readLimited(resp.Body, 4<<20)
	var list struct {
		Object string
		Data   []upstreamModel
	}
	if err != nil || json.Unmarshal(body, &list) != nil || (list.Object != "" && list.Object != "list") || list.Data == nil {
		return nil, 200, errDiscovery
	}
	seen := map[string]bool{}
	for _, m := range list.Data {
		if !validID.MatchString(m.ID) || accounting.ContainsSecret(m.ID) || seen[m.ID] || (m.Object != "" && m.Object != "model") {
			return nil, 200, errDiscovery
		}
		seen[m.ID] = true
	}
	return list.Data, 200, nil
}

func (s *Server) TestCredential(ctx context.Context, credID string) (ipc.TestCredentialResult, error) {
	var result ipc.TestCredentialResult
	c, err := s.opts.Store.GetCredential(credID)
	if err != nil {
		return result, fmt.Errorf("credential not found: %w", store.ErrNotFound)
	}
	a, err := s.opts.Store.GetAccount(c.AccountID)
	if err != nil {
		return result, fmt.Errorf("account not found: %w", store.ErrNotFound)
	}
	start := time.Now()
	list, status, err := s.discover(ctx, a, c)
	result.HTTPStatus = status
	result.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		result.Error = errDiscovery.Error()
		return result, nil
	}
	result.OK = true
	result.ModelsCount = len(list)
	for _, m := range list[:min(len(list), 5)] {
		result.SampleIDs = append(result.SampleIDs, m.ID)
	}
	return result, nil
}

func enabled(b *bool) bool { return b == nil || *b }
func (s *Server) accountModels(ctx context.Context, a api.Account, creds []api.Credential) ([]api.ModelInfo, error) {
	now := s.opts.Now()
	var found []upstreamModel
	var selected api.Credential
	for _, c := range creds {
		if c.AccountID != a.ID || !c.Enabled || c.State == api.CredStateDisabled || c.State == api.CredStateInvalid || (c.CooldownUntil != nil && c.CooldownUntil.After(now)) {
			continue
		}
		list, _, err := s.discover(ctx, a, c)
		if errors.Is(err, errInvalidCredential) {
			if s.opts.Router != nil {
				_ = s.opts.Router.MarkCredentialInvalid(c.ID, "invalid_api_key")
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		found, selected = list, c
		break
	}
	if found == nil {
		return nil, errDiscovery
	}
	bucket, err := s.opts.Store.GetBucket(a.BudgetBucketID)
	if err != nil {
		return nil, errDiscovery
	}
	var userPrices, syncedCatalog []api.ModelPrice
	if lister, ok := s.opts.Store.(priceLister); ok {
		userPrices, _ = lister.ListModelPrices()
		syncedCatalog, _ = lister.ListCatalogPrices()
	}
	models := make([]api.ModelInfo, 0, len(found))
	for _, m := range found {
		allowed := len(a.AllowedModels) == 0 || slices.Contains(a.AllowedModels, m.ID)
		modelBucket := m.BucketKey
		if modelBucket == "" || modelBucket == api.BucketUnknown {
			modelBucket = accounting.ClassifyModelBucket(m.ID, userPrices, syncedCatalog)
		}
		if modelBucket == "" || modelBucket == api.BucketUnknown {
			modelBucket = bucket.BucketKey
		}
		switch modelBucket {
		case api.BucketCommercialCloud:
			if selected.CommercialBucketID == "" && (selected.HostedBucketID != "" || bucket.BucketKey == api.BucketTAMUSHosted) {
				continue
			}
		case api.BucketTAMUSHosted:
			if selected.HostedBucketID == "" && (selected.CommercialBucketID != "" || bucket.BucketKey == api.BucketCommercialCloud) {
				continue
			}
		}
		price, _ := s.opts.Store.FindEffectivePriceForBucket(m.ID, modelBucket, now)
		if price == nil {
			price = accounting.LookupDefaultPrice(m.ID, modelBucket)
		}
		info := api.ModelInfo{ID: m.ID, DisplayName: m.ID, Object: "model", Created: m.Created, OwnedBy: m.OwnedBy, BucketKey: modelBucket, AccountIDs: []string{a.ID}, SupportsChat: enabled(m.Chat), SupportsResponses: a.SupportsResponses && enabled(m.Responses), SupportsStreaming: a.SupportsStreaming && enabled(m.Streaming), SupportsTools: a.SupportsTools && enabled(m.Tools), DiscoveredAt: now, HasKnownPrice: price != nil}
		if allowed {
			models = append(models, info)
		}
		for alias, target := range a.ModelAliases {
			if target == m.ID && validID.MatchString(alias) && (allowed || slices.Contains(a.AllowedModels, alias)) {
				aliasInfo := info
				aliasInfo.ID = alias
				aliasInfo.DisplayName = alias
				models = append(models, aliasInfo)
			}
		}
	}
	return models, nil
}

type modelScope struct {
	ownerID string
	pooled  bool
}

func modelsScope(policy api.RoutingPolicy, groupID string) modelScope {
	if groupID != "" {
		return modelScope{ownerID: groupID}
	}
	return modelScope{ownerID: policy.ActiveOwnerID, pooled: policy.ExperimentalMultiAccountPool}
}

func (s *Server) RefreshModels(ctx context.Context) ([]api.ModelInfo, error) {
	policy, err := s.opts.Store.GetRoutingPolicy()
	if err != nil {
		return nil, errDiscovery
	}
	models, _, err := s.refreshModels(ctx, true, modelsScope(policy, ""))
	return models, err
}

func (s *Server) refreshModels(ctx context.Context, force bool, scope modelScope) ([]api.ModelInfo, bool, error) {
	select {
	case s.refresh <- struct{}{}:
		defer func() { <-s.refresh }()
	case <-ctx.Done():
		return nil, true, ctx.Err()
	}
	if !force {
		if models, stale := s.cachedModels(scope); !stale {
			return models, stale, nil
		}
	}
	st := s.opts.Store
	accounts, err := st.ListAccounts()
	if err != nil {
		return nil, true, errDiscovery
	}
	creds, err := st.ListCredentials()
	if err != nil {
		return nil, true, errDiscovery
	}
	creds = slices.Clone(creds)
	sort.SliceStable(creds, func(i, j int) bool { return creds[i].Priority < creds[j].Priority })
	all := []api.ModelInfo{}
	success, failed := 0, 0
	for _, a := range accounts {
		if !a.Enabled || (!scope.pooled && a.OwnerID != scope.ownerID) {
			continue
		}
		entries, err := s.accountModels(ctx, a, creds)
		if err != nil {
			failed++
			continue
		}
		success++
		all = append(all, entries...)
	}
	if success == 0 {
		return nil, true, errDiscovery
	}
	s.mu.Lock()
	s.models = all
	s.modelScope = scope
	s.refreshed = s.opts.Now()
	if failed != 0 {
		s.refreshed = time.Time{}
	}
	s.mu.Unlock()
	models, stale := s.cachedModels(scope)
	return models, stale, nil
}

// CachedModels returns a detached snapshot and whether it needs refreshing.
// Keep per-account capabilities separate internally, even for identical IDs.
func (s *Server) CachedModels() ([]api.ModelInfo, bool) {
	policy, err := s.opts.Store.GetRoutingPolicy()
	if err != nil {
		return nil, true
	}
	return s.cachedModels(modelsScope(policy, ""))
}

func (s *Server) cachedModels(scope modelScope) ([]api.ModelInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.modelScope != scope || s.models == nil {
		return nil, true
	}
	stale := s.opts.Now().Sub(s.refreshed) >= s.ttl
	seen := map[string]int{}
	models := make([]api.ModelInfo, 0, len(s.models))
	for _, m := range s.models {
		if i, ok := seen[m.ID]; ok {
			existing := &models[i]
			existing.AccountIDs = append(existing.AccountIDs, m.AccountIDs...)
			existing.SupportsResponses = existing.SupportsResponses || m.SupportsResponses
			existing.SupportsStreaming = existing.SupportsStreaming || m.SupportsStreaming
			existing.SupportsTools = existing.SupportsTools || m.SupportsTools
			existing.SupportsChat = existing.SupportsChat || m.SupportsChat
			if existing.BucketKey != m.BucketKey {
				existing.BucketKey = api.BucketUnknown
			}
			continue
		}
		seen[m.ID] = len(models)
		m.AccountIDs = slices.Clone(m.AccountIDs)
		m.Stale = stale
		models = append(models, m)
	}
	slices.SortFunc(models, func(a, b api.ModelInfo) int { return strings.Compare(a.ID, b.ID) })
	return models, stale
}

func (s *Server) serveModels(w http.ResponseWriter, r *http.Request, groupID string) {
	scope := modelScope{ownerID: groupID}
	models, stale := s.cachedModels(scope)
	if stale {
		fresh, needsRefresh, err := s.refreshModels(r.Context(), false, scope)
		if err == nil {
			models, stale = fresh, needsRefresh
		} else if models == nil {
			problem(w, 502, "models_unavailable", errDiscovery.Error())
			return
		}
	}
	w.Header().Set("X-TamuMux-Models-Stale", strconv.FormatBool(stale))
	// Local account identifiers belong only on the control plane.
	for i := range models {
		models[i].AccountIDs = nil
	}
	respond(w, 200, map[string]any{"object": "list", "data": models, "stale": stale})
}

func (s *Server) supports(ctx context.Context, res *Reservation, req RouteRequest) bool {
	responses := req.Endpoint == "/v1/responses"
	if responses && !res.Account.SupportsResponses {
		return false
	}
	scope := modelScope{ownerID: res.Account.OwnerID}
	s.mu.RLock()
	models := s.models
	if s.modelScope != scope && !s.modelScope.pooled {
		models = nil
	}
	stale := models == nil || s.opts.Now().Sub(s.refreshed) >= s.ttl
	s.mu.RUnlock()
	if responses && stale {
		if _, _, err := s.refreshModels(ctx, false, scope); err != nil {
			return false
		}
		s.mu.RLock()
		if s.modelScope == scope {
			models = s.models
		} else {
			models = nil
		}
		s.mu.RUnlock()
		if models == nil {
			// A concurrent refresh may have replaced this group's cached entries.
			var err error
			models, err = s.accountModels(ctx, res.Account, []api.Credential{res.Credential})
			if err != nil {
				return false
			}
		}
	}
	for _, m := range models {
		if (m.ID == res.ResolvedModel || (!res.FallbackUsed && m.ID == req.Model)) && slices.Contains(m.AccountIDs, res.Account.ID) {
			return (!req.Stream || m.SupportsStreaming) && (!req.NeedsTools || m.SupportsTools) && ((responses && m.SupportsResponses) || (!responses && m.SupportsChat))
		}
	}
	return !responses
}
