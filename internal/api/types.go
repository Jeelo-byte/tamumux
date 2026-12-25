package api

import (
	"fmt"
	"strings"
	"time"
)

// Standard CLI exit codes for scriptable automation.
const (
	ExitOK          = 0
	ExitError       = 1
	ExitUsage       = 2
	ExitDaemonDown  = 3
	ExitAuthVault   = 4
	ExitRouteFailed = 5
	ExitUpdateError = 6
)

// ProviderType identifies the upstream provider semantics.
type ProviderType string

const (
	ProviderTAMU             ProviderType = "tamu"
	ProviderOpenAICompatible ProviderType = "openai_compatible"
	ProviderMock             ProviderType = "mock"
)

// OwnerKind separates individual TAMU owners from explicitly pooled org providers.
type OwnerKind string

const (
	OwnerIndividual OwnerKind = "individual"
	OwnerOrgPool    OwnerKind = "org_pool"
)

// BucketKey identifies shared budget ledgers.
type BucketKey string

const (
	BucketCommercialCloud BucketKey = "commercial_cloud"
	BucketTAMUSHosted     BucketKey = "tamus_hosted"
	BucketCustom          BucketKey = "custom"
	BucketUnknown         BucketKey = "unknown"
)

// CredentialState tracks per-key health separately from shared budgets.
type CredentialState string

const (
	CredStateActive   CredentialState = "active"
	CredStateDisabled CredentialState = "disabled"
	CredStateInvalid  CredentialState = "invalid"
	CredStateCooldown CredentialState = "cooldown"
)

// RoutingStrategy defines eligible bucket selection policy.
type RoutingStrategy string

const (
	StrategyUsageAware         RoutingStrategy = "usage_aware"
	StrategyPriority           RoutingStrategy = "priority"
	StrategyWeightedRoundRobin RoutingStrategy = "weighted_round_robin"
)

// UnknownBalancePolicy defines behavior when a bucket has unknown balance or price.
type UnknownBalancePolicy string

const (
	UnknownPolicyConservative  UnknownBalancePolicy = "conservative"
	UnknownPolicyAllowWithWarn UnknownBalancePolicy = "allow_with_warning"
	UnknownPolicyBlock         UnknownBalancePolicy = "block"
)

// AttemptStatus distinguishes lifecycle outcomes cleanly.
type AttemptStatus string

const (
	AttemptReserved  AttemptStatus = "reserved"
	AttemptCompleted AttemptStatus = "completed"
	AttemptRejected  AttemptStatus = "rejected"
	AttemptCancelled AttemptStatus = "cancelled"
	AttemptUncertain AttemptStatus = "uncertain"
	AttemptFailed    AttemptStatus = "failed"
)

// TokenProvenance follows the TAMU_REFERENCE.md evidence hierarchy.
type TokenProvenance string

const (
	TokenMeasured  TokenProvenance = "measured"
	TokenEstimated TokenProvenance = "estimated"
	TokenPartial   TokenProvenance = "partial"
	TokenUnknown   TokenProvenance = "unknown"
)

// CostProvenance distinguishes priced estimates from unknown costs (never free!).
type CostProvenance string

const (
	CostEstimatedLocal CostProvenance = "estimated_local_cost"
	CostUnknown        CostProvenance = "unknown"
)

// SnapshotProvenance labels balance evidence honestly.
type SnapshotProvenance string

const (
	SnapshotTAMUReported SnapshotProvenance = "tamu_reported"
	SnapshotManual       SnapshotProvenance = "manual_snapshot"
)

type Owner struct {
	ID                       string    `json:"id"`
	Name                     string    `json:"name"`
	Kind                     OwnerKind `json:"kind"`
	InstitutionalApprovalRef string    `json:"institutional_approval_ref,omitempty"`
	Notes                    string    `json:"notes,omitempty"`
	CreatedAt                time.Time `json:"created_at"`
	LocalKeyVaultRef         string    `json:"local_key_vault_ref,omitempty"`
	ActiveCredentialID       string    `json:"active_credential_id,omitempty"`
}

type BudgetBucket struct {
	ID                    string       `json:"id"`
	OwnerID               string       `json:"owner_id"`
	ProviderType          ProviderType `json:"provider_type"`
	BucketKey             BucketKey    `json:"bucket_key"`
	Name                  string       `json:"name"`
	DailyLimitMicroUSD    int64        `json:"daily_limit_microusd"`
	ResetTimezone         string       `json:"reset_timezone"`
	ResetHour             int          `json:"reset_hour"`
	ResetMinute           int          `json:"reset_minute"`
	ExhaustedUntil        *time.Time   `json:"exhausted_until,omitempty"`
	ServerResetOverrideAt *time.Time   `json:"server_reset_override_at,omitempty"`
	HardCapEnabled        bool         `json:"hard_cap_enabled"`
	WarnThresholdPct      int          `json:"warn_threshold_pct"`
	SoftCapMicroUSD       *int64       `json:"soft_cap_microusd,omitempty"`
	CreatedAt             time.Time    `json:"created_at"`
	UpdatedAt             time.Time    `json:"updated_at"`
}

type Account struct {
	ID                string            `json:"id"`
	OwnerID           string            `json:"owner_id"`
	BudgetBucketID    string            `json:"budget_bucket_id"`
	ProviderType      ProviderType      `json:"provider_type"`
	Name              string            `json:"name"`
	BaseURL           string            `json:"base_url"`
	UpstreamPrefix    string            `json:"upstream_prefix"`
	Enabled           bool              `json:"enabled"`
	Priority          int               `json:"priority"`
	Weight            int               `json:"weight"`
	MaxConcurrency    int               `json:"max_concurrency"`
	AllowedModels     []string          `json:"allowed_models,omitempty"`
	ModelAliases      map[string]string `json:"model_aliases,omitempty"`
	SupportsResponses bool              `json:"supports_responses"`
	SupportsTools     bool              `json:"supports_tools"`
	SupportsStreaming bool              `json:"supports_streaming"`
	FallbackEligible  bool              `json:"fallback_eligible"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

// Credential metadata only. Secret material lives strictly in OS Vault.
type Credential struct {
	ID                 string          `json:"id"`
	AccountID          string          `json:"account_id"`
	Alias              string          `json:"alias"`
	VaultRef           string          `json:"vault_ref"`
	HasSecret          bool            `json:"has_secret"`
	Priority           int             `json:"priority"`
	Enabled            bool            `json:"enabled"`
	State              CredentialState `json:"state"`
	CooldownUntil      *time.Time      `json:"cooldown_until,omitempty"`
	LastErrorCode      string          `json:"last_error_code,omitempty"`
	LastTestedAt       *time.Time      `json:"last_tested_at,omitempty"`
	LastUsedAt         *time.Time      `json:"last_used_at,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
	CommercialBucketID string          `json:"commercial_bucket_id,omitempty"`
	HostedBucketID     string          `json:"hosted_bucket_id,omitempty"`
}

type PerModelCap struct {
	ModelID           string   `json:"model_id"`
	DailyCapMicroUSD  *int64   `json:"daily_cap_microusd,omitempty"`
	MaxConcurrency    int      `json:"max_concurrency,omitempty"`
	HardCapEnabled    bool     `json:"hard_cap_enabled"`
	AllowedAccountIDs []string `json:"allowed_account_ids,omitempty"`
}

type RoutingPolicy struct {
	ID                           string                 `json:"id"`
	ActiveOwnerID                string                 `json:"active_owner_id"`
	DefaultStrategy              RoutingStrategy        `json:"default_strategy"`
	UnknownBalancePolicy         UnknownBalancePolicy   `json:"unknown_balance_policy"`
	FallbackConsent              bool                   `json:"fallback_consent"`
	FallbackAccountID            string                 `json:"fallback_account_id,omitempty"`
	FallbackModel                string                 `json:"fallback_model,omitempty"`
	MaxAttempts                  int                    `json:"max_attempts"`
	QueueSize                    int                    `json:"queue_size"`
	QueueTimeoutMs               int                    `json:"queue_timeout_ms"`
	ExperimentalMultiAccountPool bool                   `json:"experimental_multi_account_pool,omitempty"`
	PerModelCaps                 map[string]PerModelCap `json:"per_model_caps,omitempty"`
	UpdatedAt                    time.Time              `json:"updated_at"`
}

type ModelPrice struct {
	ID                             string    `json:"id"`
	ModelID                        string    `json:"model_id"`
	BucketKey                      BucketKey `json:"bucket_key"`
	EffectiveFrom                  time.Time `json:"effective_from"`
	InputMicroUSDPerMTok           int64     `json:"input_microusd_per_mtok"`
	OutputMicroUSDPerMTok          int64     `json:"output_microusd_per_mtok"`
	CachedInputMicroUSDPerMTok     *int64    `json:"cached_input_microusd_per_mtok,omitempty"`
	ReasoningMicroUSDPerMTok       *int64    `json:"reasoning_microusd_per_mtok,omitempty"`
	LongContextThresholdTokens     *int64    `json:"long_context_threshold_tokens,omitempty"`
	LongInputMicroUSDPerMTok       *int64    `json:"long_input_microusd_per_mtok,omitempty"`
	LongOutputMicroUSDPerMTok      *int64    `json:"long_output_microusd_per_mtok,omitempty"`
	LongCachedInputMicroUSDPerMTok *int64    `json:"long_cached_input_microusd_per_mtok,omitempty"`
	SourceLabel                    string    `json:"source_label"`
	UpdatedAt                      time.Time `json:"updated_at"`
}

type PricingCatalogStatus struct {
	SourceURL        string     `json:"source_url"`
	LastSyncedAt     *time.Time `json:"last_synced_at,omitempty"`
	CatalogUpdatedAt string     `json:"catalog_updated_at,omitempty"`
	ETag             string     `json:"etag,omitempty"`
	SyncedCount      int        `json:"synced_count"`
	EmbeddedCount    int        `json:"embedded_count"`
	LastError        string     `json:"last_error,omitempty"`
}

type BalanceSnapshot struct {
	ID                        string             `json:"id"`
	BucketID                  string             `json:"bucket_id"`
	ReportedRemainingMicroUSD int64              `json:"reported_remaining_microusd"`
	CapturedAt                time.Time          `json:"captured_at"`
	Provenance                SnapshotProvenance `json:"provenance"`
	Note                      string             `json:"note,omitempty"`
	CreatedAt                 time.Time          `json:"created_at"`
}

type BucketStatus struct {
	Bucket                          BudgetBucket     `json:"bucket"`
	WindowStart                     time.Time        `json:"window_start"`
	ResetAt                         time.Time        `json:"reset_at"`
	SecondsUntilReset               int64            `json:"seconds_until_reset"`
	LatestSnapshot                  *BalanceSnapshot `json:"latest_snapshot,omitempty"`
	SnapshotAgeSeconds              *int64           `json:"snapshot_age_seconds,omitempty"`
	LocalSpendWindowMicroUSD        int64            `json:"local_spend_window_microusd"`
	LocalSpendSinceSnapshotMicroUSD int64            `json:"local_spend_since_snapshot_microusd"`
	ActiveReservedMicroUSD          int64            `json:"active_reserved_microusd"`
	ProjectedRemainingMicroUSD      *int64           `json:"projected_remaining_microusd,omitempty"`
	RemainingFraction               *float64         `json:"remaining_fraction,omitempty"`
	HasUnknownCosts                 bool             `json:"has_unknown_costs"`
	CoverageLabel                   string           `json:"coverage_label"`
	EvidenceLabel                   string           `json:"evidence_label"`
	WarningTriggered                bool             `json:"warning_triggered"`
	HardStopped                     bool             `json:"hard_stopped"`
	ActiveInFlight                  int              `json:"active_in_flight"`
}

// ModelInfo is one discovered gateway model. DisplayName mirrors the
// Anthropic models-list field Claude Code's gateway discovery reads for
// picker labels; it is the model ID itself.
type ModelInfo struct {
	ID                string    `json:"id"`
	DisplayName       string    `json:"display_name,omitempty"`
	Object            string    `json:"object"`
	Created           int64     `json:"created,omitempty"`
	OwnedBy           string    `json:"owned_by,omitempty"`
	BucketKey         BucketKey `json:"bucket_key"`
	AccountIDs        []string  `json:"account_ids,omitempty"`
	SupportsChat      bool      `json:"supports_chat"`
	SupportsResponses bool      `json:"supports_responses"`
	SupportsStreaming bool      `json:"supports_streaming"`
	SupportsTools     bool      `json:"supports_tools"`
	HasKnownPrice     bool      `json:"has_known_price"`
	Stale             bool      `json:"stale"`
	DiscoveredAt      time.Time `json:"discovered_at"`
}

type RequestRecord struct {
	ID             string     `json:"id"`
	LocalRequestID string     `json:"local_request_id"`
	ClientName     string     `json:"client_name,omitempty"`
	Endpoint       string     `json:"endpoint"`
	RequestedModel string     `json:"requested_model"`
	SelectedModel  string     `json:"selected_model,omitempty"`
	OwnerID        string     `json:"owner_id"`
	Status         string     `json:"status"`
	RouteReason    string     `json:"route_reason,omitempty"`
	FallbackUsed   bool       `json:"fallback_used"`
	LatencyMs      int64      `json:"latency_ms"`
	CreatedAt      time.Time  `json:"created_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

type AttemptRecord struct {
	ID                   string          `json:"id"`
	RequestID            string          `json:"request_id"`
	LocalRequestID       string          `json:"local_request_id"`
	AttemptNumber        int             `json:"attempt_number"`
	AccountID            string          `json:"account_id"`
	AccountName          string          `json:"account_name,omitempty"`
	CredentialID         string          `json:"credential_id"`
	CredentialAlias      string          `json:"credential_alias"`
	BucketID             string          `json:"bucket_id"`
	BucketKey            BucketKey       `json:"bucket_key"`
	ClientName           string          `json:"client_name,omitempty"`
	UpstreamModel        string          `json:"upstream_model"`
	Status               AttemptStatus   `json:"status"`
	HTTPStatus           int             `json:"http_status"`
	ReasonCode           string          `json:"reason_code,omitempty"`
	StartedAt            time.Time       `json:"started_at"`
	FinishedAt           *time.Time      `json:"finished_at,omitempty"`
	LatencyMs            int64           `json:"latency_ms"`
	InputTokens          int64           `json:"input_tokens"`
	OutputTokens         int64           `json:"output_tokens"`
	CachedTokens         int64           `json:"cached_tokens"`
	ReasoningTokens      int64           `json:"reasoning_tokens"`
	TokenProvenance      TokenProvenance `json:"token_provenance"`
	CostMicroUSD         *int64          `json:"cost_microusd,omitempty"`
	CacheSavingsMicroUSD int64           `json:"cache_savings_microusd"`
	CostProvenance       CostProvenance  `json:"cost_provenance"`
	ReservedMicroUSD     int64           `json:"reserved_microusd"`
	Finalized            bool            `json:"finalized"`
}

type AuditEvent struct {
	ID              int64     `json:"id"`
	Timestamp       time.Time `json:"timestamp"`
	Level           string    `json:"level"`
	Category        string    `json:"category"`
	LocalRequestID  string    `json:"local_request_id,omitempty"`
	AttemptID       string    `json:"attempt_id,omitempty"`
	CredentialAlias string    `json:"credential_alias,omitempty"`
	Model           string    `json:"model,omitempty"`
	HTTPStatus      int       `json:"http_status,omitempty"`
	LatencyMs       int64     `json:"latency_ms,omitempty"`
	ReasonCode      string    `json:"reason_code,omitempty"`
	MessageRedacted string    `json:"message_redacted"`
}

type CandidateExclusion struct {
	AccountID       string `json:"account_id"`
	AccountName     string `json:"account_name"`
	CredentialID    string `json:"credential_id,omitempty"`
	CredentialAlias string `json:"credential_alias,omitempty"`
	BucketID        string `json:"bucket_id,omitempty"`
	ReasonCode      string `json:"reason_code"`
	Detail          string `json:"detail"`
}

type RouteCandidateScore struct {
	BucketID        string   `json:"bucket_id"`
	AccountID       string   `json:"account_id"`
	AccountName     string   `json:"account_name"`
	CredentialID    string   `json:"credential_id"`
	CredentialAlias string   `json:"credential_alias"`
	ResolvedModel   string   `json:"resolved_model"`
	Score           float64  `json:"score"`
	RemainingFrac   *float64 `json:"remaining_fraction,omitempty"`
	ActiveInFlight  int      `json:"active_in_flight"`
	Weight          int      `json:"weight"`
	Priority        int      `json:"priority"`
}

type SimulateRouteRequest struct {
	OwnerID            string `json:"owner_id,omitempty"`
	Model              string `json:"model"`
	Endpoint           string `json:"endpoint"`
	Stream             bool   `json:"stream"`
	NeedsTools         bool   `json:"needs_tools"`
	PreviousResponseID string `json:"previous_response_id,omitempty"`
	EstimatedMicroUSD  int64  `json:"estimated_microusd,omitempty"`
}

type SimulateRouteResponse struct {
	Selected       *RouteCandidateScore  `json:"selected,omitempty"`
	Candidates     []RouteCandidateScore `json:"candidates,omitempty"`
	Exclusions     []CandidateExclusion  `json:"exclusions,omitempty"`
	FallbackUsed   bool                  `json:"fallback_used"`
	Reason         string                `json:"reason"`
	WarningMessage string                `json:"warning_message,omitempty"`
	ErrorMessage   string                `json:"error_message,omitempty"`
}

type UsageQuery struct {
	Range      string     `json:"range"` // today, month, 30d, custom
	From       *time.Time `json:"from,omitempty"`
	To         *time.Time `json:"to,omitempty"`
	GroupBy    string     `json:"group_by,omitempty"` // account, alias, model, bucket, client
	OwnerID    string     `json:"owner_id,omitempty"`
	BucketID   string     `json:"bucket_id,omitempty"`
	Model      string     `json:"model,omitempty"`
	ClientName string     `json:"client_name,omitempty"`
}

type UsageBreakdownRow struct {
	Key                  string `json:"key"`
	Label                string `json:"label"`
	Requests             int64  `json:"requests"`
	Attempts             int64  `json:"attempts"`
	Failures             int64  `json:"failures"`
	InputTokens          int64  `json:"input_tokens"`
	UncachedInputTokens  int64  `json:"uncached_input_tokens"`
	OutputTokens         int64  `json:"output_tokens"`
	CachedTokens         int64  `json:"cached_tokens"`
	ReasoningTokens      int64  `json:"reasoning_tokens"`
	ProcessedTokens      int64  `json:"processed_tokens"`
	KnownCostMicroUSD    int64  `json:"known_cost_microusd"`
	CacheSavingsMicroUSD int64  `json:"cache_savings_microusd"`
	UnknownCostCount     int64  `json:"unknown_cost_count"`
	EstimatedCount       int64  `json:"estimated_count"`
	MeasuredCount        int64  `json:"measured_count"`
	AvgLatencyMs         int64  `json:"avg_latency_ms"`
}

type UsageDailyRow struct {
	Date                 string `json:"date"` // YYYY-MM-DD in reset timezone
	Requests             int64  `json:"requests"`
	Failures             int64  `json:"failures"`
	InputTokens          int64  `json:"input_tokens"`
	OutputTokens         int64  `json:"output_tokens"`
	CachedTokens         int64  `json:"cached_tokens"`
	KnownCostMicroUSD    int64  `json:"known_cost_microusd"`
	CacheSavingsMicroUSD int64  `json:"cache_savings_microusd"`
}

type AccountUsageSummary struct {
	AccountID                  string    `json:"account_id"`
	AccountName                string    `json:"account_name"`
	BucketID                   string    `json:"bucket_id"`
	BucketName                 string    `json:"bucket_name"`
	BucketKey                  BucketKey `json:"bucket_key"`
	Enabled                    bool      `json:"enabled"`
	KeysTotal                  int       `json:"keys_total"`
	KeysHealthy                int       `json:"keys_healthy"`
	RequestsToday              int64     `json:"requests_today"`
	InputTokensToday           int64     `json:"input_tokens_today"`
	OutputTokensToday          int64     `json:"output_tokens_today"`
	TotalTokensToday           int64     `json:"total_tokens_today"`
	KnownCostTodayMicroUSD     int64     `json:"known_cost_today_microusd"`
	UnknownCostTodayCount      int64     `json:"unknown_cost_today_count"`
	DailyLimitMicroUSD         int64     `json:"daily_limit_microusd"`
	ProjectedRemainingMicroUSD *int64    `json:"projected_remaining_microusd,omitempty"`
	RemainingFraction          *float64  `json:"remaining_fraction,omitempty"`
	ResetAt                    time.Time `json:"reset_at"`
	SecondsUntilReset          int64     `json:"seconds_until_reset"`
	WarningTriggered           bool      `json:"warning_triggered"`
	HardStopped                bool      `json:"hard_stopped"`
}

type UsageReport struct {
	Range                string              `json:"range"`
	From                 time.Time           `json:"from"`
	To                   time.Time           `json:"to"`
	TotalRequests        int64               `json:"total_requests"`
	TotalAttempts        int64               `json:"total_attempts"`
	TotalFailures        int64               `json:"total_failures"`
	InputTokens          int64               `json:"input_tokens"`
	UncachedInputTokens  int64               `json:"uncached_input_tokens"`
	OutputTokens         int64               `json:"output_tokens"`
	CachedTokens         int64               `json:"cached_tokens"`
	ReasoningTokens      int64               `json:"reasoning_tokens"`
	ProcessedTokens      int64               `json:"processed_tokens"`
	KnownCostMicroUSD    int64               `json:"known_cost_microusd"`
	CacheSavingsMicroUSD int64               `json:"cache_savings_microusd"`
	UnknownCostCount     int64               `json:"unknown_cost_count"`
	MeasuredCoverage     float64             `json:"measured_coverage_pct"`
	CoverageLabel        string              `json:"coverage_label"`
	Buckets              []BucketStatus      `json:"buckets"`
	ByModel              []UsageBreakdownRow `json:"by_model"`
	ByAlias              []UsageBreakdownRow `json:"by_alias"`
	ByAccount            []UsageBreakdownRow `json:"by_account"`
	ByBucket             []UsageBreakdownRow `json:"by_bucket"`
	ByClient             []UsageBreakdownRow `json:"by_client"`
	ByDay                []UsageDailyRow     `json:"by_day,omitempty"`
}

type KeyPoolStatus struct {
	Credential      Credential    `json:"credential"`
	AccountID       string        `json:"account_id"`
	OwnerID         string        `json:"owner_id"`
	IsActive        bool          `json:"is_active"`
	EffectiveStatus string        `json:"effective_status"` // active, rate_limited, cooldown, limit_reached, invalid, paused
	StatusDetail    string        `json:"status_detail,omitempty"`
	Commercial      *BucketStatus `json:"commercial,omitempty"`
	Hosted          *BucketStatus `json:"hosted,omitempty"`
}

type GlobalBucketPoolSummary struct {
	BucketKey                  BucketKey `json:"bucket_key"`
	Name                       string    `json:"name"`
	DailyLimitMicroUSD         int64     `json:"daily_limit_microusd"`
	ObservedSpendMicroUSD      int64     `json:"observed_spend_microusd"`
	ActiveReservedMicroUSD     int64     `json:"active_reserved_microusd"`
	ProjectedRemainingMicroUSD *int64    `json:"projected_remaining_microusd,omitempty"`
	RemainingFraction          *float64  `json:"remaining_fraction,omitempty"`
	ResetAt                    time.Time `json:"reset_at"`
	SecondsUntilReset          int64     `json:"seconds_until_reset"`
	HasUnknownCosts            bool      `json:"has_unknown_costs"`
	KeysTotal                  int       `json:"keys_total"`
	KeysHealthy                int       `json:"keys_healthy"`
	KeysRateLimited            int       `json:"keys_rate_limited"`
	KeysLimitReached           int       `json:"keys_limit_reached"`
	WarningTriggered           bool      `json:"warning_triggered"`
	HardStopped                bool      `json:"hard_stopped"`
}

type PoolGroupSummary struct {
	Owner                  Owner                   `json:"owner"`
	LocalKeyMasked         string                  `json:"local_key_masked,omitempty"`
	HasLocalKey            bool                    `json:"has_local_key"`
	PoolingEnabled         bool                    `json:"pooling_enabled"`
	ActiveCredentialID     string                  `json:"active_credential_id,omitempty"`
	Keys                   []KeyPoolStatus         `json:"keys"`
	Commercial             GlobalBucketPoolSummary `json:"commercial"`
	Hosted                 GlobalBucketPoolSummary `json:"hosted"`
	RequestsToday          int64                   `json:"requests_today"`
	TotalTokensToday       int64                   `json:"total_tokens_today"`
	KnownCostTodayMicroUSD int64                   `json:"known_cost_today_microusd"`
}

type ServiceStatus struct {
	Running                   bool                     `json:"running"`
	PID                       int                      `json:"pid"`
	StartedAt                 time.Time                `json:"started_at"`
	UptimeSeconds             int64                    `json:"uptime_seconds"`
	Version                   string                   `json:"version"`
	Profile                   string                   `json:"profile"`
	InferenceURL              string                   `json:"inference_url"`
	AnthropicURL              string                   `json:"anthropic_url,omitempty"`
	InferencePort             int                      `json:"inference_port"`
	ControlEndpoint           string                   `json:"control_endpoint"`
	VaultBackend              string                   `json:"vault_backend"`
	ActiveInFlight            int                      `json:"active_in_flight"`
	LastRouteReason           string                   `json:"last_route_reason,omitempty"`
	LastRouteModel            string                   `json:"last_route_model,omitempty"`
	LastRouteAlias            string                   `json:"last_route_alias,omitempty"`
	ModelsCachedCount         int                      `json:"models_cached_count"`
	ModelsStale               bool                     `json:"models_stale"`
	Buckets                   []BucketStatus           `json:"buckets"`
	AccountsCount             int                      `json:"accounts_count"`
	CredentialsCount          int                      `json:"credentials_count"`
	ActiveOwnerID             string                   `json:"active_owner_id"`
	ActiveStrategy            RoutingStrategy          `json:"active_strategy"`
	FallbackConsent           bool                     `json:"fallback_consent"`
	ConfirmedClientSeen       map[string]time.Time     `json:"confirmed_client_seen,omitempty"`
	TodayRequests             int64                    `json:"today_requests"`
	TodayInputTokens          int64                    `json:"today_input_tokens"`
	TodayOutputTokens         int64                    `json:"today_output_tokens"`
	TodayCachedTokens         int64                    `json:"today_cached_tokens"`
	TodayTotalTokens          int64                    `json:"today_total_tokens"`
	TodayCostMicroUSD         int64                    `json:"today_cost_microusd"`
	TodayCacheSavingsMicroUSD int64                    `json:"today_cache_savings_microusd"`
	AccountSummaries          []AccountUsageSummary    `json:"account_summaries,omitempty"`
	GlobalCommercial          *GlobalBucketPoolSummary `json:"global_commercial,omitempty"`
	GlobalHosted              *GlobalBucketPoolSummary `json:"global_hosted,omitempty"`
	Groups                    []PoolGroupSummary       `json:"groups,omitempty"`
}

// ControlEvent is pushed over the control SSE stream to keep GUI, TUI, and CLI live-synced.
type ControlEvent struct {
	Sequence  int64       `json:"sequence"`
	Type      string      `json:"type"` // status, account, credential, policy, bucket, snapshot, request, audit, models, integration, update
	Timestamp time.Time   `json:"timestamp"`
	Summary   string      `json:"summary,omitempty"`
	Payload   interface{} `json:"payload,omitempty"`
}

type IntegrationStatus struct {
	ID                  string     `json:"id"` // opencode, continue, cline, generic, cursor
	Name                string     `json:"name"`
	Detected            bool       `json:"detected"`
	Version             string     `json:"version,omitempty"`
	Supported           bool       `json:"supported"`
	Configured          bool       `json:"configured"`
	ConfigPath          string     `json:"config_path,omitempty"`
	PluginInstalled     bool       `json:"plugin_installed,omitempty"`
	PluginPath          string     `json:"plugin_path,omitempty"`
	SelfTestPassed      bool       `json:"self_test_passed"`
	ClientTrafficSeen   bool       `json:"client_traffic_seen"`
	LastClientTrafficAt *time.Time `json:"last_client_traffic_at,omitempty"`
	SupportsStreaming   bool       `json:"supports_streaming"`
	SupportsTools       bool       `json:"supports_tools"`
	Notes               string     `json:"notes,omitempty"`
	Limitation          string     `json:"limitation,omitempty"`
}

type DoctorCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // pass, warn, fail
	Detail     string `json:"detail"`
	Resolution string `json:"resolution,omitempty"`
}

type DoctorReport struct {
	OK        bool          `json:"ok"`
	CheckedAt time.Time     `json:"checked_at"`
	Checks    []DoctorCheck `json:"checks"`
}

type UpdateCheckResult struct {
	LastFailure       string    `json:"last_failure,omitempty"`
	CurrentVersion    string    `json:"current_version"`
	LatestVersion     string    `json:"latest_version,omitempty"`
	UpdateAvailable   bool      `json:"update_available"`
	TrustConfigured   bool      `json:"trust_configured"`
	RepoConfigured    bool      `json:"repo_configured"`
	PackageManager    string    `json:"package_manager"`
	ManagedExternally bool      `json:"managed_externally"`
	ReleaseNotes      string    `json:"release_notes,omitempty"`
	ArtifactName      string    `json:"artifact_name,omitempty"`
	ArtifactSize      int64     `json:"artifact_size,omitempty"`
	ArtifactSHA256    string    `json:"artifact_sha256,omitempty"`
	CheckedAt         time.Time `json:"checked_at"`
	Diagnostic        string    `json:"diagnostic,omitempty"`
	CanRollback       bool      `json:"can_rollback"`
	RollbackVersion   string    `json:"rollback_version,omitempty"`
}

// OpenAIErrorResponse matches OpenAI client expectations cleanly.
type OpenAIErrorResponse struct {
	Error OpenAIError `json:"error"`
}

type OpenAIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param,omitempty"`
	Code    string `json:"code,omitempty"`
}

// FormatMicroUSD formats integer microdollars ($1.00 = 1_000_000) accurately.
func FormatMicroUSD(micro int64) string {
	sign := ""
	if micro < 0 {
		sign = "-"
		micro = -micro
	}
	dollars := micro / 1_000_000
	rem := micro % 1_000_000
	cents := rem / 10_000
	sub := rem % 10_000
	if sub == 0 {
		return fmt.Sprintf("%s$%d.%02d", sign, dollars, cents)
	}
	return fmt.Sprintf("%s$%d.%04d", sign, dollars, rem/100)
}

// RedactSecrets strips Bearer tokens, sk- keys, tmx_local_ keys, and known canary patterns.
func RedactSecrets(s string, extraSecrets ...string) string {
	out := s
	for _, sec := range extraSecrets {
		if len(sec) >= 4 {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	// Redact common bearer/key token prefixes.
	for _, prefix := range []string{"Bearer ", "bearer ", "sk-", "tmx_local_", "tamu_", "ghp_", "gho_"} {
		idx := 0
		for {
			pos := strings.Index(out[idx:], prefix)
			if pos < 0 {
				break
			}
			start := idx + pos
			end := start + len(prefix)
			for end < len(out) && isTokenChar(out[end]) {
				end++
			}
			if end > start+len(prefix) {
				out = out[:start] + prefix + "[REDACTED]" + out[end:]
				idx = start + len(prefix) + len("[REDACTED]")
			} else {
				idx = end
			}
		}
	}
	return out
}

func isTokenChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '-' || b == '_' || b == '.' || b == ':' || b == '+' || b == '/' || b == '='
}
