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

export interface FormatInfo {
  name: string;
  display_name: string;
  supported_types: string[];
  supports_gpg: boolean;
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

function getCSRFCookie(): string {
  const match = document.cookie.match(/(?:^|;\s*)AR_CSRF=([^;]*)/);
  return match ? decodeURIComponent(match[1]) : '';
}

export class ApiError extends Error {
  status: number;
  detail?: string;
  constructor(status: number, message: string, detail?: string) {
    super(message);
    this.status = status;
    this.detail = detail;
  }
}

async function request<T>(url: string, init: RequestInit = {}): Promise<T> {
  const method = (init.method ?? 'GET').toUpperCase();
  const headers = new Headers(init.headers);
  if (init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method)) {
    const csrf = getCSRFCookie();
    if (csrf) {
      headers.set('X-CSRF-Token', csrf);
    }
  }

  const res = await fetch(url, {
    ...init,
    method,
    headers,
    credentials: 'same-origin',
  });

  if (res.status === 204) {
    return undefined as T;
  }

  const text = await res.text();
  let json: Record<string, unknown> | undefined;
  try {
    json = text ? JSON.parse(text) : undefined;
  } catch {
    // plain text error
  }

  if (!res.ok) {
    const msg =
      (json?.detail as string) ||
      (json?.title as string) ||
      text ||
      `Ошибка HTTP ${res.status}`;
    throw new ApiError(res.status, msg, json?.detail as string | undefined);
  }

  return json as T;
}

export function hasPermission(user: Principal | undefined, required: string): boolean {
  if (!user) return false;
  return user.permissions.some((granted) => {
    if (granted === '*' || granted === 'ar:*') return true;
    const gParts = granted.split(':');
    const rParts = required.split(':');
    for (let i = 0; i < rParts.length; i++) {
      if (i >= gParts.length) return gParts[gParts.length - 1] === '*';
      if (gParts[i] === '*') continue;
      const subs = gParts[i].split(',').map((s) => s.trim());
      if (!subs.includes(rParts[i]) && !subs.includes('*')) return false;
    }
    return true;
  });
}

export function canUploadAny(user: Principal | undefined): boolean {
  if (!user || user.anonymous) return false;
  return user.permissions.some((granted) => {
    if (granted === '*' || granted === 'ar:*') return true;
    const parts = granted.split(':');
    if (parts.length === 5 && parts[0] === 'ar' && parts[1] === 'repository-view') {
      const actions = parts[4].split(',').map((s) => s.trim());
      return actions.includes('*') || actions.includes('add');
    }
    return false;
  });
}

export function hasAnyRepoAdmin(user: Principal | undefined): boolean {
  if (!user || user.anonymous) return false;
  return user.permissions.some((granted) => {
    if (granted === '*' || granted === 'ar:*') return true;
    return granted.startsWith('ar:repository-admin:');
  });
}

export function canAccessAdmin(me: MeResponse | undefined): boolean {
  if (!me?.authenticated || !me.user || me.user.anonymous) return false;
  return (
    hasAnyRepoAdmin(me.user) ||
    hasPermission(me.user, 'ar:blobstores:read') ||
    hasPermission(me.user, 'ar:users:read') ||
    hasPermission(me.user, 'ar:roles:read') ||
    hasPermission(me.user, 'ar:privileges:read') ||
    hasPermission(me.user, 'ar:settings:read')
  );
}

export const api = {
  me: (signal?: AbortSignal) => request<MeResponse>('/api/v1/auth/me', { signal }),
  login: (username: string, password: string) =>
    request<{ user: Principal; csrf_token: string; onboarding_required: boolean }>(
      '/api/v1/auth/login',
      { method: 'POST', body: JSON.stringify({ username, password }) }
    ),
  logout: () => request<{ ok: boolean }>('/api/v1/auth/logout', { method: 'POST' }),
  changePassword: (current_password: string, new_password: string) =>
    request<{ ok: boolean }>('/api/v1/auth/change-password', {
      method: 'POST',
      body: JSON.stringify({ current_password, new_password }),
    }),
  completeOnboarding: (new_password: string, allow_anonymous: boolean) =>
    request<{ ok: boolean }>('/api/v1/auth/onboarding/complete', {
      method: 'POST',
      body: JSON.stringify({ new_password, allow_anonymous }),
    }),

  listBlobStores: (signal?: AbortSignal) => request<BlobStoreRecord[]>('/api/v1/blobstores', { signal }),
  createBlobStore: (payload: { name: string; path?: string; soft_quota?: SoftQuotaConfig }) =>
    request<BlobStoreRecord>('/api/v1/blobstores', {
      method: 'POST',
      body: JSON.stringify({ type: 'file', ...payload }),
    }),
  updateBlobStore: (name: string, payload: { soft_quota: SoftQuotaConfig }) =>
    request<BlobStoreRecord>(`/api/v1/blobstores/${encodeURIComponent(name)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteBlobStore: (name: string) =>
    request<void>(`/api/v1/blobstores/${encodeURIComponent(name)}`, { method: 'DELETE' }),

  listUsers: (signal?: AbortSignal) => request<UserRecord[]>('/api/v1/security/users', { signal }),
  createUser: (payload: {
    username: string;
    first_name?: string;
    last_name?: string;
    email?: string;
    password: string;
    roles: string[];
  }) =>
    request<UserRecord>('/api/v1/security/users', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteUser: (username: string) =>
    request<void>(`/api/v1/security/users/${encodeURIComponent(username)}`, { method: 'DELETE' }),

  listRoles: (signal?: AbortSignal) => request<RoleRecord[]>('/api/v1/security/roles', { signal }),
  createRole: (payload: {
    name: string;
    description?: string;
    privileges: string[];
    roles: string[];
  }) =>
    request<RoleRecord>('/api/v1/security/roles', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateRole: (
    name: string,
    payload: {
      description?: string;
      privileges: string[];
      roles: string[];
    }
  ) =>
    request<RoleRecord>(`/api/v1/security/roles/${encodeURIComponent(name)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteRole: (name: string) =>
    request<void>(`/api/v1/security/roles/${encodeURIComponent(name)}`, { method: 'DELETE' }),

  listPrivileges: (signal?: AbortSignal) => request<PrivilegeRecord[]>('/api/v1/security/privileges', { signal }),
  createPrivilege: (payload: {
    name: string;
    description?: string;
    type: string;
    properties: Record<string, string>;
  }) =>
    request<PrivilegeRecord>('/api/v1/security/privileges', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deletePrivilege: (name: string) =>
    request<void>(`/api/v1/security/privileges/${encodeURIComponent(name)}`, {
      method: 'DELETE',
    }),

  listTokens: (signal?: AbortSignal) => request<APITokenRecord[]>('/api/v1/security/tokens', { signal }),
  createToken: (payload: { name: string; expires_in_days?: number }) =>
    request<{ token: APITokenRecord; plain_token: string }>('/api/v1/security/tokens', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteToken: (id: string) =>
    request<void>(`/api/v1/security/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  getAnonymous: (signal?: AbortSignal) => request<AnonymousSettings>('/api/v1/security/anonymous', { signal }),
  setAnonymous: (payload: AnonymousSettings) =>
    request<AnonymousSettings>('/api/v1/security/anonymous', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  getAnonymousRepositories: (signal?: AbortSignal) =>
    request<{ repositories: string[] }>('/api/v1/security/anonymous/repositories', { signal }),
  setAnonymousRepositories: (repositories: string[]) =>
    request<{ repositories: string[] }>('/api/v1/security/anonymous/repositories', {
      method: 'PUT',
      body: JSON.stringify({ repositories }),
    }),

  getReadOnly: (signal?: AbortSignal) => request<{ frozen: boolean }>('/api/v1/system/read-only', { signal }),
  setReadOnly: (frozen: boolean, reason: string) =>
    request<{ frozen: boolean }>('/api/v1/system/read-only', {
      method: 'PUT',
      body: JSON.stringify({ frozen, reason }),
    }),
  getSystemInfo: () => request<Record<string, unknown>>('/api/v1/system/info'),

  // Repositories, Browse, Search, Upload (Фаза 2)
  listFormats: () => request<FormatInfo[]>('/api/v1/formats'),
  listRepositories: (signal?: AbortSignal) => request<RepositoryRecord[]>('/api/v1/repositories', { signal }),
  getRepository: (name: string, signal?: AbortSignal) =>
    request<{ repository: RepositoryRecord; snippets: Snippet[] }>(
      `/api/v1/repositories/${encodeURIComponent(name)}`,
      { signal }
    ),
  createRepository: (payload: {
    name: string;
    format: string;
    type: 'hosted' | 'proxy' | 'mirroring';
    online?: boolean;
    blob_store_name: string;
    routing_rule_id?: string;
    config: RepositoryConfig;
    proxy_password?: string;
    mirror_password?: string;
    gpg_private_key?: string;
    gpg_passphrase?: string;
  }) =>
    request<RepositoryRecord>('/api/v1/repositories', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateRepository: (
    name: string,
    payload: {
      online?: boolean;
      routing_rule_id?: string;
      clear_routing_rule?: boolean;
      config: RepositoryConfig;
      proxy_password?: string;
      mirror_password?: string;
      gpg_private_key?: string;
      gpg_passphrase?: string;
    }
  ) =>
    request<RepositoryRecord>(`/api/v1/repositories/${encodeURIComponent(name)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteRepository: (name: string) =>
    request<void>(`/api/v1/repositories/${encodeURIComponent(name)}`, { method: 'DELETE' }),
  invalidateCache: (name: string) =>
    request<RepositoryRecord>(`/api/v1/repositories/${encodeURIComponent(name)}/invalidate-cache`, {
      method: 'POST',
    }),
  rebuildIndex: (name: string) =>
    request<{ ok: boolean }>(`/api/v1/repositories/${encodeURIComponent(name)}/rebuild-index`, {
      method: 'POST',
    }),
  mirrorDryRun: (name: string) =>
    request<MirrorDryRunResult>(`/api/v1/repositories/${encodeURIComponent(name)}/mirror/dry-run`, {
      method: 'POST',
    }),
  mirrorSync: (name: string) =>
    request<MirrorSyncRun>(`/api/v1/repositories/${encodeURIComponent(name)}/mirror/sync`, {
      method: 'POST',
    }),
  mirrorStop: (name: string) =>
    request<{ stopped: boolean }>(`/api/v1/repositories/${encodeURIComponent(name)}/mirror/stop`, {
      method: 'POST',
    }),
  mirrorRuns: (name: string, limit = 20, signal?: AbortSignal) =>
    request<MirrorSyncRun[]>(`/api/v1/repositories/${encodeURIComponent(name)}/mirror/runs?limit=${limit}`, { signal }),
  browseRepository: (name: string, path = '', signal?: AbortSignal) => {
    const qs = path ? `?path=${encodeURIComponent(path)}` : '';
    return request<BrowseNode[]>(`/api/v1/repositories/${encodeURIComponent(name)}/browse${qs}`, { signal });
  },
  getAsset: (id: string, signal?: AbortSignal) =>
    request<{ asset: AssetRecord; snippets: Snippet[] }>(`/api/v1/assets/${encodeURIComponent(id)}`, { signal }),
  deleteAsset: (id: string) =>
    request<void>(`/api/v1/assets/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  deleteComponent: (id: string) =>
    request<void>(`/api/v1/components/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  uploadComponent: (
    repository: string,
    file: File,
    opts?: { directory?: string; path?: string }
  ) => {
    const fd = new FormData();
    fd.append('repository', repository);
    fd.append('file', file);
    if (opts?.directory) fd.append('directory', opts.directory);
    if (opts?.path) fd.append('path', opts.path);
    return request<AssetRecord>(`/api/v1/components?repository=${encodeURIComponent(repository)}`, {
      method: 'POST',
      body: fd,
    });
  },
  searchComponents: (params: Record<string, string>, signal?: AbortSignal) => {
    const qs = new URLSearchParams();
    Object.entries(params).forEach(([k, v]) => {
      if (v) qs.set(k, v);
    });
    return request<ComponentSearchResult>(`/api/v1/search?${qs.toString()}`, { signal });
  },
  searchAssets: (params: Record<string, string>, signal?: AbortSignal) => {
    const qs = new URLSearchParams();
    Object.entries(params).forEach(([k, v]) => {
      if (v) qs.set(k, v);
    });
    return request<AssetSearchResult>(`/api/v1/search/assets?${qs.toString()}`, { signal });
  },

  // Фаза 4: Policies, Scheduler, Operations
  listSelectors: (signal?: AbortSignal) => request<ContentSelectorRecord[]>('/api/v1/content-selectors', { signal }),
  createSelector: (payload: { name: string; description?: string; expression: string }) =>
    request<ContentSelectorRecord>('/api/v1/content-selectors', { method: 'POST', body: JSON.stringify(payload) }),
  deleteSelector: (name: string) =>
    request<void>(`/api/v1/content-selectors/${encodeURIComponent(name)}`, { method: 'DELETE' }),
  previewSelector: (payload: { expression: string; repository?: string }) =>
    request<{ compiled_sql: string; total_count: number; items: Array<{ asset_id: string; repository_name: string; format: string; path: string; component_name?: string; version?: string; blob_size: number }> }>(
      '/api/v1/content-selectors/preview',
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  listRoutingRules: (signal?: AbortSignal) => request<RoutingRuleRecord[]>('/api/v1/routing-rules', { signal }),
  createRoutingRule: (payload: { name: string; description?: string; mode: 'ALLOW' | 'BLOCK'; matchers: string[] }) =>
    request<RoutingRuleRecord>('/api/v1/routing-rules', { method: 'POST', body: JSON.stringify(payload) }),
  deleteRoutingRule: (name: string) =>
    request<void>(`/api/v1/routing-rules/${encodeURIComponent(name)}`, { method: 'DELETE' }),
  previewRoutingRule: (payload: { mode: 'ALLOW' | 'BLOCK'; matchers: string[]; path: string }) =>
    request<{ allowed: boolean; matched_pattern?: string }>('/api/v1/routing-rules/preview', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  listCleanupPolicies: (signal?: AbortSignal) => request<CleanupPolicyRecord[]>('/api/v1/cleanup-policies', { signal }),
  createCleanupPolicy: (payload: { name: string; notes?: string; format: string; criteria: CleanupCriteria; repositories: string[] }) =>
    request<CleanupPolicyRecord>('/api/v1/cleanup-policies', { method: 'POST', body: JSON.stringify(payload) }),
  deleteCleanupPolicy: (name: string) =>
    request<void>(`/api/v1/cleanup-policies/${encodeURIComponent(name)}`, { method: 'DELETE' }),
  previewCleanup: (payload: { repository: string; criteria: CleanupCriteria }) =>
    request<{ total_assets: number; reclaimable_bytes: number; items: Array<{ asset_id: string; path: string; component_name?: string; version?: string; blob_size: number; reason: string }> }>(
      '/api/v1/cleanup-policies/preview',
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  downloadCleanupCSV: async (payload: { repository: string; criteria: CleanupCriteria }) => {
    const csrf = getCSRFCookie();
    const res = await fetch('/api/v1/cleanup-policies/dry-run', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        ...(csrf ? { 'X-CSRF-Token': csrf } : {}),
      },
      credentials: 'same-origin',
      body: JSON.stringify(payload),
    });
    if (!res.ok) throw new ApiError(res.status, await res.text());
    return res.blob();
  },

  listTaskTypes: (signal?: AbortSignal) => request<TaskTypeInfo[]>('/api/v1/tasks/types', { signal }),
  listTasks: (signal?: AbortSignal) => request<ScheduledTaskRecord[]>('/api/v1/tasks', { signal }),
  createTask: (payload: { name: string; type: string; enabled: boolean; schedule_type: string; schedule_expr?: string; properties?: Record<string, unknown> }) =>
    request<ScheduledTaskRecord>('/api/v1/tasks', { method: 'POST', body: JSON.stringify(payload) }),
  updateTask: (id: string, payload: { name: string; type?: string; enabled: boolean; schedule_type: string; schedule_expr?: string; properties?: Record<string, unknown> }) =>
    request<ScheduledTaskRecord>(`/api/v1/tasks/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(payload) }),
  deleteTask: (id: string) => request<void>(`/api/v1/tasks/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  runTask: (id: string) => request<TaskExecutionRecord>(`/api/v1/tasks/${encodeURIComponent(id)}/run`, { method: 'POST' }),
  stopTask: (id: string) => request<{ stopped: boolean }>(`/api/v1/tasks/${encodeURIComponent(id)}/stop`, { method: 'POST' }),
  listTaskExecutions: (id: string, signal?: AbortSignal) =>
    request<TaskExecutionRecord[]>(`/api/v1/tasks/${encodeURIComponent(id)}/executions`, { signal }),
  getTaskLogs: (id: string, signal?: AbortSignal) =>
    request<{ log: string }>(`/api/v1/tasks/${encodeURIComponent(id)}/logs`, { signal }),

  listSSLCerts: (signal?: AbortSignal) => request<SSLCertificateRecord[]>('/api/v1/security/ssl-certificates', { signal }),
  addSSLCert: (payload: {
    pem?: string;
    host_port?: string;
    source_type?: string;
    source_target?: string;
    note?: string;
  }) =>
    request<SSLCertificateRecord>('/api/v1/security/ssl-certificates', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateSSLCertNote: (id: string, note: string) =>
    request<SSLCertificateRecord>(`/api/v1/security/ssl-certificates/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify({ note }),
    }),
  checkTLS: (url: string) =>
    request<TLSCheckResult>('/api/v1/security/ssl-certificates/check', {
      method: 'POST',
      body: JSON.stringify({ url }),
    }),
  deleteSSLCert: (id: string) => request<void>(`/api/v1/security/ssl-certificates/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listAuditLogs: (params?: { domain?: string; actor?: string; limit?: string }, signal?: AbortSignal) => {
    const qs = new URLSearchParams();
    if (params?.domain) qs.set('domain', params.domain);
    if (params?.actor) qs.set('actor', params.actor);
    if (params?.limit) qs.set('limit', params.limit);
    return request<AuditLogRecord[]>(`/api/v1/security/audit?${qs.toString()}`, { signal });
  },

  getHTTPProxy: (signal?: AbortSignal) => request<HTTPProxySettings>('/api/v1/system/http', { signal }),
  saveHTTPProxy: (payload: HTTPProxySettings) =>
    request<HTTPProxySettings>('/api/v1/system/http', { method: 'PUT', body: JSON.stringify(payload) }),

  getSMTP: (signal?: AbortSignal) => request<SMTPSettings>('/api/v1/system/email', { signal }),
  saveSMTP: (payload: SMTPSettings & { password?: string }) =>
    request<SMTPSettings>('/api/v1/system/email', { method: 'PUT', body: JSON.stringify(payload) }),
  testSMTP: (to: string) =>
    request<{ ok: boolean }>('/api/v1/system/email/test', { method: 'POST', body: JSON.stringify({ to }) }),

  listWebhooks: (signal?: AbortSignal) => request<WebhookRecord[]>('/api/v1/system/webhooks', { signal }),
  createWebhook: (payload: { name: string; url: string; secret?: string; events: string[]; enabled: boolean }) =>
    request<WebhookRecord>('/api/v1/system/webhooks', { method: 'POST', body: JSON.stringify(payload) }),
  deleteWebhook: (id: string) => request<void>(`/api/v1/system/webhooks/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  getLogLevel: (signal?: AbortSignal) => request<{ level: string }>('/api/v1/system/logging', { signal }),
  setLogLevel: (level: string) =>
    request<{ level: string }>('/api/v1/system/logging', { method: 'PUT', body: JSON.stringify({ level }) }),
  getLogs: (limit = 200, signal?: AbortSignal) => request<SystemLogEntry[]>(`/api/v1/system/logs?limit=${limit}`, { signal }),
};
