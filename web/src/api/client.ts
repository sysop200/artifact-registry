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
  if (init.body && !headers.has('Content-Type')) {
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

export const api = {
  me: () => request<MeResponse>('/api/v1/auth/me'),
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

  listBlobStores: () => request<BlobStoreRecord[]>('/api/v1/blobstores'),
  createBlobStore: (payload: { name: string; path?: string; soft_quota?: SoftQuotaConfig }) =>
    request<BlobStoreRecord>('/api/v1/blobstores', {
      method: 'POST',
      body: JSON.stringify({ type: 'file', ...payload }),
    }),
  deleteBlobStore: (name: string) =>
    request<void>(`/api/v1/blobstores/${encodeURIComponent(name)}`, { method: 'DELETE' }),

  listUsers: () => request<UserRecord[]>('/api/v1/security/users'),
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

  listRoles: () => request<RoleRecord[]>('/api/v1/security/roles'),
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
  deleteRole: (name: string) =>
    request<void>(`/api/v1/security/roles/${encodeURIComponent(name)}`, { method: 'DELETE' }),

  listPrivileges: () => request<PrivilegeRecord[]>('/api/v1/security/privileges'),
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

  listTokens: () => request<APITokenRecord[]>('/api/v1/security/tokens'),
  createToken: (payload: { name: string; expires_in_days?: number }) =>
    request<{ token: APITokenRecord; plain_token: string }>('/api/v1/security/tokens', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteToken: (id: string) =>
    request<void>(`/api/v1/security/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  getAnonymous: () => request<AnonymousSettings>('/api/v1/security/anonymous'),
  setAnonymous: (payload: AnonymousSettings) =>
    request<AnonymousSettings>('/api/v1/security/anonymous', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  getReadOnly: () => request<{ frozen: boolean }>('/api/v1/system/read-only'),
  setReadOnly: (frozen: boolean, reason: string) =>
    request<{ frozen: boolean }>('/api/v1/system/read-only', {
      method: 'PUT',
      body: JSON.stringify({ frozen, reason }),
    }),
  getSystemInfo: () => request<Record<string, unknown>>('/api/v1/system/info'),
};
