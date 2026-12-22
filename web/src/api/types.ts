export interface Principal {
  user_id: string;
  username: string;
  first_name: string;
  last_name: string;
  email: string;
  source: string;
  anonymous: boolean;
  must_change_password: boolean;
  roles: string[];
  permissions: string[];
}

export interface LoginResponse {
  user: Principal;
  csrf_token: string;
  onboarding_required: boolean;
}

export interface AnonymousSettings {
  enabled: boolean;
  username: string;
  realm: string;
}

export interface OnboardingStatus {
  required: boolean;
  admin_password_file?: string;
}

export interface MeResponse {
  authenticated: boolean;
  user?: Principal;
  anonymous: AnonymousSettings;
  onboarding: OnboardingStatus;
  frozen: boolean;
  version: string;
}

export interface SoftQuotaConfig {
  type?: string;
  limit?: number;
}

export interface BlobStoreMetrics {
  blob_count: number;
  total_size_bytes: number;
  available_bytes: number;
  upload_bytes: number;
  download_bytes: number;
  updated_at: string;
}

export interface QuotaStatus {
  blob_store_name: string;
  is_violation: boolean;
  message?: string;
  quota_type?: string;
  limit_bytes?: number;
  current_bytes?: number;
}

export interface BlobStoreRecord {
  id: string;
  name: string;
  type: string;
  path?: string;
  soft_quota: SoftQuotaConfig;
  metrics?: BlobStoreMetrics;
  quota_status?: QuotaStatus;
  created_at: string;
  updated_at: string;
}

export interface UserRecord {
  id: string;
  username: string;
  first_name: string;
  last_name: string;
  email: string;
  source: string;
  status: string;
  must_change_password: boolean;
  roles: string[];
  created_at: string;
  updated_at: string;
}

export interface RoleRecord {
  id: string;
  name: string;
  description: string;
  source: string;
  read_only: boolean;
  privileges: string[];
  roles: string[];
}

export interface PrivilegeRecord {
  id: string;
  name: string;
  description: string;
  type: string;
  properties: Record<string, string>;
  read_only: boolean;
}

export interface APITokenRecord {
  id: string;
  name: string;
  token_prefix: string;
  scopes: string[];
  expires_at?: string;
  last_used_at?: string;
  created_at: string;
}

export interface ProxyConfig {
  remote_url: string;
  content_max_age_minutes: number;
  metadata_max_age_minutes: number;
  negative_cache_enabled: boolean;
  negative_cache_ttl_minutes: number;
  auto_block: boolean;
  blocked: boolean;
  auth_type?: string;
  username?: string;
  has_password?: boolean;
}

export interface APTConfig {
  distribution?: string;
  component?: string;
  subpaths?: string[];
  flat?: boolean;
  gpg_public_key?: string;
  gpg_key_fingerprint?: string;
}

export interface RPMConfig {
  repodata_depth?: number;
  subpaths?: string[];
  gpg_sign: boolean;
  gpg_public_key?: string;
  gpg_key_fingerprint?: string;
}

export interface RawConfig {
  content_disposition?: string;
  redirect_index?: boolean;
}

export interface OCIConfig {
  http_port?: number;
  https_port?: number;
  force_basic_auth?: boolean;
  index_type?: string;
}

export interface Maven2Config {
  version_policy?: 'RELEASE' | 'SNAPSHOT' | 'MIXED';
  layout_policy?: 'STRICT' | 'PERMISSIVE';
}

export interface MirroringConfig {
  remote_url: string;
  auth_type?: string;
  username?: string;
  has_password?: boolean;
  signing_mode?: 'upstream_verbatim' | 're_sign';
  prune?: boolean;
  concurrency?: number;
  max_bandwidth_mbps?: number;
  continue_on_error?: boolean;
  verify_upstream_gpg?: boolean;
  upstream_gpg_key?: string;
  architectures?: string[];
  components?: string[];
  exclude_debuginfo?: boolean;
  exclude_source?: boolean;
  include_regex?: string;
  exclude_regex?: string;
  keep_last_n_versions?: number;
}

export interface MirrorDryRunResult {
  repository_name: string;
  format: string;
  signing_mode: string;
  remote_url: string;
  total_upstream_packages: number;
  filtered_out: number;
  matching_packages: number;
  to_download_count: number;
  already_cached_count: number;
  to_prune_count: number;
  to_download_bytes: number;
  available_bytes: number;
  enough_space: boolean;
  warning?: string;
  sample_to_download?: string[];
}

export interface MirrorSyncRun {
  id: string;
  repository_id: string;
  repository_name: string;
  format: string;
  mode: 'sync' | 'dry_run';
  trigger: string;
  triggered_by: string;
  status: 'running' | 'completed' | 'failed' | 'cancelled';
  phase: string;
  total_packages: number;
  to_download: number;
  downloaded: number;
  skipped: number;
  pruned: number;
  failed_count: number;
  total_bytes: number;
  downloaded_bytes: number;
  available_bytes?: number;
  bytes_per_sec?: number;
  active: boolean;
  error_message?: string;
  details?: Record<string, unknown>;
  started_at: string;
  finished_at?: string;
}

export interface RepositoryConfig {
  write_policy?: string;
  strict_content_type_validation: boolean;
  raw?: RawConfig;
  proxy?: ProxyConfig;
  mirroring?: MirroringConfig;
  apt?: APTConfig;
  rpm?: RPMConfig;
  oci?: OCIConfig;
  maven2?: Maven2Config;
}

export interface ProxyStatus {
  auto_blocked: boolean;
  consecutive_errors: number;
  last_error?: string;
  blocked_until?: string;
}

export interface RepositoryRecord {
  id: string;
  name: string;
  format: string;
  type: 'hosted' | 'proxy' | 'mirroring';
  online: boolean;
  blob_store_id: string;
  blob_store_name: string;
  routing_rule_id?: string | null;
  config: RepositoryConfig;
  cache_token: string;
  url: string;
  proxy_status?: ProxyStatus;
  created_at: string;
  updated_at: string;
}

export interface Snippet {
  title: string;
  language: string;
  command: string;
}

export interface BrowseNode {
  id: number;
  parent_id: number;
  display_name: string;
  request_path: string;
  is_leaf: boolean;
  component_id?: string;
  asset_id?: string;
  package_url?: string;
}

export interface Checksums {
  md5: string;
  sha1: string;
  sha256: string;
  sha512: string;
}

export interface AssetRecord {
  id: string;
  repository_id: string;
  repository_name?: string;
  format?: string;
  component_id?: string;
  path: string;
  kind: string;
  blob_size: number;
  content_type?: string;
  checksums?: Checksums;
  attributes: Record<string, unknown>;
  download_url?: string;
  last_downloaded?: string;
  created_at: string;
  updated_at: string;
}

export interface SearchParams {
  q?: string;
  repository?: string;
  format?: string;
  namespace?: string;
  name?: string;
  version?: string;
  md5?: string;
  sha1?: string;
  sha256?: string;
  sha512?: string;
  continuation_token?: string;
}

export interface ComponentSearchItem {
  id: string;
  repository_id: string;
  repository_name: string;
  format: string;
  namespace: string;
  name: string;
  version: string;
  prerelease: boolean;
  attributes: Record<string, unknown>;
  assets: AssetRecord[];
  last_modified: string;
}

export interface ComponentSearchResult {
  items: ComponentSearchItem[];
  continuation_token?: string;
}

export interface AssetSearchResult {
  items: AssetRecord[];
  continuation_token?: string;
}

export interface ContentSelectorRecord {
  id: string;
  name: string;
  description: string;
  expression: string;
  created_at: string;
  updated_at: string;
}

export interface RoutingRuleRecord {
  id: string;
  name: string;
  description: string;
  mode: 'ALLOW' | 'BLOCK';
  matchers: string[];
  created_at: string;
  updated_at: string;
}

export interface CleanupCriteria {
  last_blob_updated_days?: number;
  last_downloaded_days?: number;
  release_type?: string;
  asset_regex?: string;
  retain_last_n?: number;
}

export interface CleanupPolicyRecord {
  id: string;
  name: string;
  notes: string;
  format: string;
  criteria: CleanupCriteria;
  repositories: string[];
  created_at: string;
  updated_at: string;
}

export interface TaskTypeInfo {
  type: string;
  display_name: string;
  description: string;
}

export interface ScheduledTaskRecord {
  id: string;
  name: string;
  type: string;
  enabled: boolean;
  schedule_type: string;
  schedule_expr: string;
  properties: Record<string, unknown>;
  last_run_at?: string;
  last_status: string;
  next_run_at?: string;
  running: boolean;
}

export interface TaskExecutionRecord {
  id: string;
  task_id: string;
  status: string;
  started_at: string;
  finished_at?: string;
  message: string;
}

export interface SSLCertificateRecord {
  id: string;
  fingerprint_sha256: string;
  subject: string;
  issuer: string;
  not_before?: string;
  not_after?: string;
  pem: string;
  source_type?: string;
  source_target?: string;
  note?: string;
  created_by?: string;
  is_ca?: boolean;
  role?: string;
  dns_names?: string[];
  created_at: string;
}

export interface TLSCheckChainCert {
  fingerprint_sha256: string;
  subject: string;
  issuer: string;
  not_before?: string;
  not_after?: string;
  is_ca: boolean;
  role: string;
  dns_names?: string[];
  in_truststore: boolean;
  pem: string;
}

export interface TLSCheckResult {
  url: string;
  host_port: string;
  scheme: string;
  trusted: boolean;
  via_proxy?: string;
  error?: string;
  chain: TLSCheckChainCert[];
}

export interface AuditLogRecord {
  id: number;
  occurred_at: string;
  actor_username: string;
  actor_ip?: string;
  domain: string;
  action: string;
  target: string;
  outcome: string;
  details?: Record<string, unknown>;
}

export interface HTTPProxySettings {
  enabled: boolean;
  http_proxy_url?: string;
  https_proxy_url?: string;
  non_proxy_hosts?: string[];
  timeout_sec?: number;
  allow_private_cidrs?: string[];
  config_allow_private_cidrs?: string[];
  env_http_proxy?: string;
  env_https_proxy?: string;
  env_no_proxy?: string;
}

export interface SMTPSettings {
  enabled: boolean;
  host: string;
  port: number;
  username?: string;
  has_password?: boolean;
  from_address: string;
  subject_prefix?: string;
  tls_mode: string;
}

export interface WebhookRecord {
  id: string;
  name: string;
  url: string;
  has_secret: boolean;
  events: string[];
  enabled: boolean;
  created_at: string;
}

export interface SystemLogEntry {
  time: string;
  level: string;
  message: string;
  attrs?: Record<string, unknown>;
}

export interface UpstreamProbeStep {
  label: string;
  url: string;
  final_url?: string;
  redirects?: string[];
  status_code?: number;
  content_type?: string;
  bytes_read: number;
  duration_ms: number;
  ok: boolean;
  warning?: boolean;
  error?: string;
  detail?: string;
}

export interface UpstreamCheckResult {
  repository: string;
  format: string;
  type: string;
  remote_url: string;
  ok: boolean;
  has_warnings: boolean;
  duration_ms: number;
  checked_at: string;
  summary: string;
  steps: UpstreamProbeStep[];
}
