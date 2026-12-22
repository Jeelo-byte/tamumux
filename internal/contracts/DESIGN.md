# TamuMux v2 Shared Package Contracts

All tracks compile against `module github.com/jeelo-byte/tamumux` (`go 1.24`).

## Existing Foundation Packages (DO NOT break signatures)
- `internal/version`: `Version`, `Commit`, `BuildDate`, `Channel`, `UpdatePublicKeyHex`, `UpdateRepo`, `PackageManager`, `Get() Info`
- `internal/api`: All domain types (`Owner`, `BudgetBucket`, `Account`, `Credential`, `RoutingPolicy`, `ModelPrice`, `BalanceSnapshot`, `BucketStatus`, `ModelInfo`, `RequestRecord`, `AttemptRecord`, `AuditEvent`, `SimulateRouteRequest`, `SimulateRouteResponse`, `UsageQuery`, `UsageReport`, `ServiceStatus`, `ControlEvent`, `IntegrationStatus`, `DoctorReport`, `UpdateCheckResult`, `OpenAIErrorResponse`, `FormatMicroUSD`, `RedactSecrets`, CLI exit codes).
- `internal/config`: `Settings`, `DefaultSettings()`, `Paths`, `ResolvePaths(profile)`, `LoadSettings(paths)`, `SaveSettings(paths, settings)`.
- `internal/vault`: `Store` interface (`BackendName`, `Set`, `Get`, `Delete`, `Has`), `Open(paths)`, `NewMemoryVault()`, `NewEncryptedFileVault(path)`, `GenerateLocalBearerKey()`, `ErrNotFound`.
- `internal/ipc`: `AcquireInstanceLock`, `ListenControl`, `DialControl`, `GenerateAndWriteControlToken`, `ReadControlToken`, `RequireControlAuth`, `EventBus`, `Client` (full typed IPC client + `EnsureRunning` + `SubscribeEvents`).

## Track B Exports (`internal/store`, `internal/accounting`, `internal/router`)

### `internal/store`
- `Open(dbPath string) (*Store, error)` — pure-Go `modernc.org/sqlite`, WAL mode, busy_timeout=5000, foreign_keys=ON, single-writer mutex `mu sync.Mutex`, auto-creates schema & default individual owner + default TAMU buckets (`commercial_cloud` $20/day, `tamus_hosted` $100/day, `unknown`, `America/Chicago` 00:00) + default `RoutingPolicy`.
- `Close() error`
- `BackupTo(destPath string) error`
- CRUD methods:
  - Owners: `ListOwners`, `GetOwner`, `UpsertOwner`
  - Buckets: `ListBuckets`, `GetBucket`, `UpsertBucket`, `UpdateBucketExhausted`
  - Accounts: `ListAccounts`, `GetAccount`, `UpsertAccount`, `DeleteAccount`
  - Credentials: `ListCredentials`, `GetCredential`, `UpsertCredential`, `DeleteCredential`, `UpdateCredentialHealth`, `TouchCredentialUsed`
  - Policy: `GetRoutingPolicy`, `UpsertRoutingPolicy`
  - Prices: `ListModelPrices`, `UpsertModelPrice`, `FindEffectivePrice(modelID string, at time.Time) (*api.ModelPrice, error)`
  - Snapshots: `RecordSnapshot`, `ListSnapshots(bucketID string)`, `LatestSnapshot(bucketID string, windowStart time.Time)`
  - Requests & Attempts: `CreateRequest`, `CompleteRequest`, `ListRequests(limit int)`, `CreateAttempt`, `FinalizeAttempt(att api.AttemptRecord) error` (idempotent! never double-settle!), `SumWindowSpend(bucketID string, start, end time.Time) (spend int64, unknownCount int64, err error)`, `SumSpendAfter(bucketID string, after, end time.Time) (spend int64, unknownCount int64, err error)`, `QueryUsage(q api.UsageQuery, now time.Time) (api.UsageReport, error)`
  - SessionPins: `SetSessionPin(responseID, accountID, credID, model string) error`, `GetSessionPin(responseID string) (accountID, credID, model string, ok bool, err error)`
  - AuditEvents: `AppendAudit(ev api.AuditEvent) error` (redacts secrets automatically!), `ListAudit(limit int, search string) ([]api.AuditEvent, error)`, `PruneAudit(retentionDays, maxRows int) (int64, error)`

### `internal/accounting`
- Imports `_ "time/tzdata"` so `America/Chicago` DST rules always work on Windows!
- `WindowBounds(now time.Time, tz string, resetHour, resetMinute int, serverOverride *time.Time) (windowStart, resetAt time.Time)`
- `EstimateTokens(text string) int64`
- `EstimateChatPayloadTokens(rawBody []byte) (tokens int64, partial bool)` (counts messages, history, tools, flags media/uncountable as partial; in-memory only!)
- `EstimateResponsesPayloadTokens(rawBody []byte) (tokens int64, partial bool)`
- `ComputeCost(inputTok, outputTok, cachedTok, reasoningTok int64, price *api.ModelPrice) (*int64, api.CostProvenance)` (handles included cached/reasoning without double-billing; nil price -> nil, `CostUnknown`)
- `ComputeBucketStatus(bucket api.BudgetBucket, snap *api.BalanceSnapshot, windowSpend, spendSinceSnap, activeReserved int64, hasUnknown bool, activeInFlight int, now time.Time) api.BucketStatus`
- `ExportUsageCSV(report api.UsageReport) ([]byte, error)` and `ExportUsageJSON(report api.UsageReport) ([]byte, error)` (sanitized, zero prompts/secrets!)

### `internal/router`
- `New(st *store.Store, nowFn func() time.Time) *Engine`
- `RouteRequest`: `OwnerID`, `Model`, `Endpoint`, `Stream`, `NeedsTools`, `PreviousResponseID`, `EstimatedMicroUSD`, `ExcludeAccountIDs`, `ExcludeCredentialIDs`, `ExcludeBucketIDs`, `AllowFallback`
- `Reservation`: `AttemptID`, `Account`, `Credential`, `Bucket`, `ResolvedModel`, `FallbackUsed`, `RouteReason`, `ReservedMicroUSD`, `StartedAt`
- `AttemptOutcome`: `Status`, `HTTPStatus`, `ReasonCode`, `InputTokens`, `OutputTokens`, `CachedTokens`, `ReasoningTokens`, `TokenProvenance`, `CostMicroUSD`, `CostProvenance`, `LatencyMs`
- `SelectAndReserve(ctx context.Context, req RouteRequest) (*Reservation, api.SimulateRouteResponse, error)`
- `Simulate(ctx context.Context, req api.SimulateRouteRequest) (api.SimulateRouteResponse, error)`
- `Settle(ctx context.Context, res *Reservation, out AttemptOutcome) error` (idempotent!)
- `MarkCredentialInvalid`, `MarkCredentialCooldown`, `MarkBucketExhausted`, `PinSession`
- `BucketStatuses(ctx context.Context) ([]api.BucketStatus, error)`
- `ActiveInFlight() int`, `Drain(ctx context.Context) error`

## Track A Exports (`internal/gateway`, `internal/mocktamu`, `cmd/mocktamu`)
- `gateway.New(opts gateway.Options) *gateway.Server`
- `gateway.Server`: `Handler() http.Handler`, `RefreshModels(ctx) ([]api.ModelInfo, error)`, `CachedModels() ([]api.ModelInfo, bool)`, `TestCredential(ctx, credID) (ipc.TestCredentialResult, error)`, `ConfirmedClients() map[string]time.Time`, `LastRoute() (reason, model, alias string)`, `Close()`
- `mocktamu.NewServer(opts mocktamu.Options) *mocktamu.Server` with `URL() string`, `Close()`, fault injection knobs, request counters.
