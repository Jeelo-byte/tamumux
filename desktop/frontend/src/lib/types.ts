// TypeScript mirrors of internal/api, internal/config, internal/ipc and desktop host types.
// Go time.Time values arrive as RFC3339 strings.

export type ISODate = string;

export type ProviderType = "tamu" | "openai_compatible" | "mock";
export type OwnerKind = "individual" | "org_pool";
export type BucketKey = "commercial_cloud" | "tamus_hosted" | "custom" | "unknown";
export type CredentialState = "active" | "disabled" | "invalid" | "cooldown";
export type RoutingStrategy = "usage_aware" | "priority" | "weighted_round_robin";
export type UnknownBalancePolicy = "conservative" | "allow_with_warning" | "block";
export type SnapshotProvenance = "tamu_reported" | "manual_snapshot";

export interface Owner {
  id: string;
  name: string;
  kind: OwnerKind;
  institutional_approval_ref?: string;
  notes?: string;
  local_key_vault_ref?: string;
  active_credential_id?: string;
  created_at?: ISODate;
}

export interface BudgetBucket {
  id: string;
  owner_id: string;
  provider_type: ProviderType;
  bucket_key: BucketKey;
  name: string;
  daily_limit_microusd: number;
  reset_timezone: string;
  reset_hour: number;
  reset_minute: number;
  exhausted_until?: ISODate | null;
  server_reset_override_at?: ISODate | null;
  hard_cap_enabled: boolean;
  warn_threshold_pct: number;
  soft_cap_microusd?: number | null;
  created_at?: ISODate;
  updated_at?: ISODate;
}

export interface Account {
  id: string;
  owner_id: string;
  budget_bucket_id: string;
  provider_type: ProviderType;
  name: string;
  base_url: string;
  upstream_prefix: string;
  enabled: boolean;
  priority: number;
  weight: number;
  max_concurrency: number;
  allowed_models?: string[] | null;
  model_aliases?: Record<string, string> | null;
  supports_responses: boolean;
  supports_tools: boolean;
  supports_streaming: boolean;
  fallback_eligible: boolean;
  created_at?: ISODate;
  updated_at?: ISODate;
}

export interface Credential {
  id: string;
  account_id: string;
  commercial_bucket_id?: string;
  hosted_bucket_id?: string;
  alias: string;
  vault_ref?: string;
  has_secret: boolean;
  priority: number;
  enabled: boolean;
  state: CredentialState;
  cooldown_until?: ISODate | null;
  last_error_code?: string;
  last_tested_at?: ISODate | null;
  last_used_at?: ISODate | null;
  created_at?: ISODate;
  updated_at?: ISODate;
}

export interface KeyPoolStatus {
  credential: Credential;
  account_id: string;
  owner_id: string;
  is_active: boolean;
  effective_status: "active" | "rate_limited" | "cooldown" | "limit_reached" | "invalid" | "paused" | string;
  status_detail?: string;
  commercial?: BucketStatus | null;
  hosted?: BucketStatus | null;
}

export interface GlobalBucketPoolSummary {
  bucket_key: BucketKey;
  name: string;
  daily_limit_microusd: number;
  observed_spend_microusd: number;
  active_reserved_microusd: number;
  projected_remaining_microusd?: number | null;
  remaining_fraction?: number | null;
  reset_at?: ISODate;
  seconds_until_reset?: number;
  has_unknown_costs: boolean;
  keys_total: number;
  keys_healthy: number;
  keys_rate_limited: number;
  keys_limit_reached: number;
  warning_triggered: boolean;
  hard_stopped: boolean;
}

export interface PoolGroupSummary {
  owner: Owner;
  local_key_masked?: string;
  has_local_key: boolean;
  pooling_enabled: boolean;
  active_credential_id?: string;
  keys: KeyPoolStatus[];
  commercial: GlobalBucketPoolSummary;
  hosted: GlobalBucketPoolSummary;
  requests_today: number;
  total_tokens_today: number;
  known_cost_today_microusd: number;
}

export interface AddGroupKeyRequest {
  alias: string;
  secret: string;
  test_after?: boolean;
}

export interface AddGroupKeyResult {
  credential: Credential;
  commercial: BudgetBucket;
  hosted: BudgetBucket;
  test?: TestCredentialResult | null;
}

export interface GroupLimitsUpdate {
  commercial_daily_limit_microusd?: number | null;
  hosted_daily_limit_microusd?: number | null;
  warn_threshold_pct?: number | null;
  hard_cap_enabled?: boolean | null;
}

export interface UpsertCredentialRequest {
  id?: string;
  account_id: string;
  alias: string;
  secret?: string;
  priority: number;
  enabled: boolean;
}

export interface TestCredentialResult {
  ok: boolean;
  http_status: number;
  latency_ms: number;
  models_count: number;
  sample_ids?: string[];
  error?: string;
}

export interface PerModelCap {
  model_id: string;
  daily_cap_microusd?: number | null;
  max_concurrency?: number;
  hard_cap_enabled: boolean;
  allowed_account_ids?: string[] | null;
}

export interface RoutingPolicy {
  id: string;
  active_owner_id: string;
  default_strategy: RoutingStrategy;
  unknown_balance_policy: UnknownBalancePolicy;
  fallback_consent: boolean;
  fallback_account_id?: string;
  fallback_model?: string;
  max_attempts: number;
  queue_size: number;
  queue_timeout_ms: number;
  experimental_multi_account_pool?: boolean;
  per_model_caps?: Record<string, PerModelCap> | null;
  updated_at?: ISODate;
}

export interface ModelPrice {
  id: string;
  model_id: string;
  bucket_key: BucketKey;
  effective_from: ISODate;
  input_microusd_per_mtok: number;
  output_microusd_per_mtok: number;
  cached_input_microusd_per_mtok?: number | null;
  reasoning_microusd_per_mtok?: number | null;
  long_context_threshold_tokens?: number | null;
  long_input_microusd_per_mtok?: number | null;
  long_output_microusd_per_mtok?: number | null;
  long_cached_input_microusd_per_mtok?: number | null;
  source_label: string;
  updated_at?: ISODate;
}

export interface PricingCatalogStatus {
  source_url: string;
  last_synced_at?: ISODate | null;
  catalog_updated_at?: string;
  etag?: string;
  synced_count: number;
  embedded_count: number;
  last_error?: string;
}

export interface BalanceSnapshot {
  id: string;
  bucket_id: string;
  reported_remaining_microusd: number;
  captured_at: ISODate;
  provenance: SnapshotProvenance;
  note?: string;
  created_at?: ISODate;
}

export interface BucketStatus {
  bucket: BudgetBucket;
  window_start: ISODate;
  reset_at: ISODate;
  seconds_until_reset: number;
  latest_snapshot?: BalanceSnapshot | null;
  snapshot_age_seconds?: number | null;
  local_spend_window_microusd: number;
  local_spend_since_snapshot_microusd: number;
  active_reserved_microusd: number;
  projected_remaining_microusd?: number | null;
  remaining_fraction?: number | null;
  has_unknown_costs: boolean;
  coverage_label: string;
  evidence_label: string;
  warning_triggered: boolean;
  hard_stopped: boolean;
  active_in_flight: number;
}

export interface ModelInfo {
  id: string;
  object: string;
  created?: number;
  owned_by?: string;
  bucket_key: BucketKey;
  account_ids?: string[] | null;
  supports_chat: boolean;
  supports_responses: boolean;
  supports_streaming: boolean;
  supports_tools: boolean;
  has_known_price: boolean;
  stale: boolean;
  discovered_at?: ISODate;
}

export interface RequestRecord {
  id: string;
  local_request_id: string;
  client_name?: string;
  endpoint: string;
  requested_model: string;
  selected_model?: string;
  owner_id: string;
  status: string;
  route_reason?: string;
  fallback_used: boolean;
  latency_ms: number;
  created_at: ISODate;
  completed_at?: ISODate | null;
}

export interface AuditEvent {
  id: number;
  timestamp: ISODate;
  level: string;
  category: string;
  local_request_id?: string;
  attempt_id?: string;
  credential_alias?: string;
  model?: string;
  http_status?: number;
  latency_ms?: number;
  reason_code?: string;
  message_redacted: string;
}

export interface CandidateExclusion {
  account_id: string;
  account_name: string;
  credential_id?: string;
  credential_alias?: string;
  bucket_id?: string;
  reason_code: string;
  detail: string;
}

export interface RouteCandidateScore {
  bucket_id: string;
  account_id: string;
  account_name: string;
  credential_id: string;
  credential_alias: string;
  resolved_model: string;
  score: number;
  remaining_fraction?: number | null;
  active_in_flight: number;
  weight: number;
  priority: number;
}

export interface SimulateRouteRequest {
  owner_id?: string;
  model: string;
  endpoint: string;
  stream: boolean;
  needs_tools: boolean;
  previous_response_id?: string;
  estimated_microusd?: number;
}

export interface SimulateRouteResponse {
  selected?: RouteCandidateScore | null;
  candidates?: RouteCandidateScore[] | null;
  exclusions?: CandidateExclusion[] | null;
  fallback_used: boolean;
  reason: string;
  warning_message?: string;
  error_message?: string;
}

export type UsageRange = "today" | "month" | "30d" | "custom";
export type UsageGroup = "model" | "alias" | "account" | "bucket" | "client";

export interface UsageQuery {
  range: UsageRange;
  from?: ISODate;
  to?: ISODate;
  group_by?: UsageGroup;
  owner_id?: string;
  bucket_id?: string;
  model?: string;
  client_name?: string;
}

export interface UsageBreakdownRow {
  key: string;
  label: string;
  requests: number;
  attempts: number;
  failures: number;
  input_tokens: number;
  uncached_input_tokens?: number;
  output_tokens: number;
  cached_tokens: number;
  reasoning_tokens: number;
  processed_tokens?: number;
  known_cost_microusd: number;
  cache_savings_microusd?: number;
  unknown_cost_count: number;
  estimated_count: number;
  measured_count: number;
  avg_latency_ms: number;
}

export interface UsageDailyRow {
  date: string;
  requests: number;
  failures: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens?: number;
  known_cost_microusd: number;
  cache_savings_microusd?: number;
}

export interface AccountUsageSummary {
  account_id: string;
  account_name: string;
  bucket_id: string;
  bucket_name: string;
  bucket_key: BucketKey;
  enabled: boolean;
  keys_total: number;
  keys_healthy: number;
  requests_today: number;
  input_tokens_today: number;
  output_tokens_today: number;
  total_tokens_today: number;
  known_cost_today_microusd: number;
  unknown_cost_today_count: number;
  daily_limit_microusd: number;
  projected_remaining_microusd?: number | null;
  remaining_fraction?: number | null;
  reset_at: ISODate;
  seconds_until_reset: number;
  warning_triggered: boolean;
  hard_stopped: boolean;
}

export interface UsageReport {
  range: string;
  from: ISODate;
  to: ISODate;
  total_requests: number;
  total_attempts: number;
  total_failures: number;
  input_tokens: number;
  uncached_input_tokens?: number;
  output_tokens: number;
  cached_tokens: number;
  reasoning_tokens: number;
  processed_tokens?: number;
  known_cost_microusd: number;
  cache_savings_microusd?: number;
  unknown_cost_count: number;
  measured_coverage_pct: number;
  coverage_label: string;
  buckets?: BucketStatus[] | null;
  by_model?: UsageBreakdownRow[] | null;
  by_alias?: UsageBreakdownRow[] | null;
  by_account?: UsageBreakdownRow[] | null;
  by_bucket?: UsageBreakdownRow[] | null;
  by_client?: UsageBreakdownRow[] | null;
  by_day?: UsageDailyRow[] | null;
}

export interface ServiceStatus {
  running: boolean;
  pid: number;
  started_at: ISODate;
  uptime_seconds: number;
  version: string;
  profile: string;
  inference_url: string;
  anthropic_url?: string;
  inference_port: number;
  control_endpoint: string;
  vault_backend: string;
  active_in_flight: number;
  last_route_reason?: string;
  last_route_model?: string;
  last_route_alias?: string;
  models_cached_count: number;
  models_stale: boolean;
  buckets?: BucketStatus[] | null;
  accounts_count: number;
  credentials_count: number;
  active_owner_id: string;
  active_strategy: RoutingStrategy | "";
  fallback_consent: boolean;
  confirmed_client_seen?: Record<string, ISODate> | null;
  today_requests?: number;
  today_input_tokens?: number;
  today_output_tokens?: number;
  today_cached_tokens?: number;
  today_total_tokens?: number;
  today_cost_microusd?: number;
  today_cache_savings_microusd?: number;
  account_summaries?: AccountUsageSummary[] | null;
  global_commercial?: GlobalBucketPoolSummary | null;
  global_hosted?: GlobalBucketPoolSummary | null;
  groups?: PoolGroupSummary[];
}

export interface ControlEvent {
  sequence: number;
  type: string; // status, account, credential, policy, bucket, snapshot, request, audit, models, integration, update, resync
  timestamp: ISODate;
  summary?: string;
  payload?: unknown;
}

export interface IntegrationStatus {
  id: string;
  name: string;
  detected: boolean;
  version?: string;
  supported: boolean;
  configured: boolean;
  config_path?: string;
  plugin_installed?: boolean;
  plugin_path?: string;
  self_test_passed: boolean;
  client_traffic_seen: boolean;
  last_client_traffic_at?: ISODate | null;
  supports_streaming: boolean;
  supports_tools: boolean;
  notes?: string;
  limitation?: string;
}

export interface IntegrationActionRequest {
  config_path?: string;
  dry_run?: boolean;
  model_id?: string;
  model_ids?: string[];
  sync_service_env?: boolean;
  adopt?: boolean;
}

export interface IntegrationActionResult {
  status: IntegrationStatus;
  changed: boolean;
  backup_path?: string;
  diff?: string;
  message?: string;
}

export interface DoctorCheck {
  name: string;
  status: "pass" | "warn" | "fail" | string;
  detail: string;
  resolution?: string;
}

export interface DoctorReport {
  ok: boolean;
  checked_at: ISODate;
  checks: DoctorCheck[];
}

export interface UpdateCheckResult {
  last_failure?: string;
  current_version: string;
  latest_version?: string;
  update_available: boolean;
  trust_configured: boolean;
  repo_configured: boolean;
  package_manager: string;
  managed_externally: boolean;
  release_notes?: string;
  artifact_name?: string;
  artifact_size?: number;
  artifact_sha256?: string;
  checked_at: ISODate;
  diagnostic?: string;
  can_rollback: boolean;
  rollback_version?: string;
}

export interface UpdateApplyRequest {
  version?: string;
  force?: boolean;
}

export interface UpdateRollbackRequest {
  backup_dir?: string;
  confirm_data_loss: boolean;
}

export interface UpdateActionResult {
  ok: boolean;
  version?: string;
  backup_dir?: string;
  restart_pending?: boolean;
  warning?: string;
  message?: string;
}

export interface Settings {
  inference_port: number;
  allowed_origins?: string[] | null;
  theme: "system" | "dark" | "light" | string;
  log_retention_days: number;
  log_max_rows: number;
  start_at_login: boolean;
  telemetry_enabled: boolean;
  auto_check_updates: boolean;
  update_repo?: string;
  update_channel: string;
  pricing_catalog_url?: string;
  default_reset_timezone: string;
  models_cache_ttl_seconds: number;
  connect_timeout_seconds: number;
  ttfb_timeout_seconds: number;
  idle_timeout_seconds: number;
  menu_bar_enabled?: boolean;
  atoll_widget_enabled?: boolean;
}

export interface VersionInfo {
  version: string;
  commit: string;
  build_date: string;
  channel: string;
  os: string;
  arch: string;
  go_version: string;
  package_manager: string;
  update_repo?: string;
  update_trust_enabled: boolean;
}

export interface ConnectionState {
  connected: boolean;
  error?: string;
  last_event_at?: ISODate;
  profile: string;
  checked_at?: ISODate;
}

export interface DesktopInfo {
  update_failure?: string;
  profile: string;
  root_dir: string;
  control_endpoint: string;
  gui: VersionInfo;
  daemon_binary?: string;
  daemon_binary_error?: string;
}

export interface LocalKeyResult {
  copied: boolean;
  masked: string;
}

export interface ExportResult {
  saved: boolean;
  path?: string;
  bytes: number;
  format: string;
}

export interface Notice {
  level: "info" | "success" | "warning" | "error" | string;
  message: string;
}
