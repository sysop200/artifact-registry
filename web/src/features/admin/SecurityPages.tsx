import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Lock, Plus, Shield, ShieldCheck, Trash2, UserCheck, Users, FileCode2 } from 'lucide-react';
import { api, ApiError } from '../../api/client';

export function UsersPage() {
  const qc = useQueryClient();
  const { data: users = [] } = useQuery({ queryKey: ['users'], queryFn: api.listUsers });
  const { data: roles = [] } = useQuery({ queryKey: ['roles'], queryFn: api.listRoles });

  const [username, setUsername] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [selectedRoles, setSelectedRoles] = useState<string[]>(['developer']);
  const [err, setErr] = useState('');

  const createMut = useMutation({
    mutationFn: () => api.createUser({ username, email, password, roles: selectedRoles }),
    onSuccess: () => {
      setUsername('');
      setEmail('');
      setPassword('');
      setErr('');
      qc.invalidateQueries({ queryKey: ['users'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка создания пользователя'),
  });

  const delMut = useMutation({
    mutationFn: api.deleteUser,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['users'] }),
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка удаления'),
  });

  const toggleRole = (name: string) =>
    setSelectedRoles((prev) => (prev.includes(name) ? prev.filter((r) => r !== name) : [...prev, name]));

  return (
    <div className="max-w-6xl space-y-6">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <Users className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Локальные пользователи</span>
      </h1>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          setErr('');
          createMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4"
      >
        <h2 className="text-sm font-semibold">Создать пользователя</h2>
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
          <input
            required
            placeholder="Логин *"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
          <input
            type="email"
            placeholder="Email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
          <input
            type="password"
            required
            minLength={8}
            placeholder="Пароль (мин. 8 симв.) *"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
        </div>
        <div className="flex flex-wrap gap-2 items-center text-xs">
          <span className="font-medium text-[var(--ar-text-muted)]">Роли:</span>
          {roles.map((r) => (
            <label
              key={r.id}
              className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] cursor-pointer"
            >
              <input
                type="checkbox"
                checked={selectedRoles.includes(r.name)}
                onChange={() => toggleRole(r.name)}
              />
              <span>{r.name}</span>
            </label>
          ))}
        </div>
        <button
          type="submit"
          className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer"
        >
          <Plus className="w-4 h-4" />
          <span>Создать</span>
        </button>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Логин</th>
              <th className="px-4 py-3">Email</th>
              <th className="px-4 py-3">Статус</th>
              <th className="px-4 py-3">Роли</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {users.map((u) => (
              <tr key={u.id}>
                <td className="px-4 py-3 font-semibold">{u.username}</td>
                <td className="px-4 py-3 text-[var(--ar-text-muted)]">{u.email || '—'}</td>
                <td className="px-4 py-3">
                  <span className="px-2 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] text-xs">
                    {u.status}
                  </span>
                </td>
                <td className="px-4 py-3 text-xs font-mono">{u.roles.join(', ') || '—'}</td>
                <td className="px-4 py-3 text-right">
                  {u.username !== 'admin' && (
                    <button
                      type="button"
                      onClick={() => delMut.mutate(u.username)}
                      className="p-1.5 rounded text-[var(--ar-danger)] hover:bg-red-100 dark:hover:bg-red-950 cursor-pointer"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function RolesPage() {
  const qc = useQueryClient();
  const { data: roles = [] } = useQuery({ queryKey: ['roles'], queryFn: api.listRoles });
  const { data: privs = [] } = useQuery({ queryKey: ['privileges'], queryFn: api.listPrivileges });

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [selectedPrivs, setSelectedPrivs] = useState<string[]>([]);
  const [selectedRoles, setSelectedRoles] = useState<string[]>([]);
  const [err, setErr] = useState('');

  const createMut = useMutation({
    mutationFn: () => api.createRole({ name, description, privileges: selectedPrivs, roles: selectedRoles }),
    onSuccess: () => {
      setName('');
      setDescription('');
      setSelectedPrivs([]);
      setSelectedRoles([]);
      setErr('');
      qc.invalidateQueries({ queryKey: ['roles'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка создания роли'),
  });

  const delMut = useMutation({
    mutationFn: api.deleteRole,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['roles'] }),
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка удаления роли'),
  });

  const toggle = (arr: string[], setArr: React.Dispatch<React.SetStateAction<string[]>>, val: string) =>
    setArr(arr.includes(val) ? arr.filter((x) => x !== val) : [...arr, val]);

  return (
    <div className="max-w-6xl space-y-6">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <ShieldCheck className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Роли RBAC</span>
      </h1>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          setErr('');
          createMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4"
      >
        <h2 className="text-sm font-semibold">Создать роль</h2>
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input
            required
            placeholder="Имя роли *"
            value={name}
            onChange={(e) => setName(e.target.value)}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
          <input
            placeholder="Описание"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
        </div>
        <div className="space-y-2">
          <div className="text-xs font-medium text-[var(--ar-text-muted)]">Привилегии:</div>
          <div className="flex flex-wrap gap-2 text-xs">
            {privs.map((p) => (
              <label key={p.id} className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] cursor-pointer">
                <input type="checkbox" checked={selectedPrivs.includes(p.name)} onChange={() => toggle(selectedPrivs, setSelectedPrivs, p.name)} />
                <span className="font-mono">{p.name}</span>
              </label>
            ))}
          </div>
        </div>
        <div className="space-y-2">
          <div className="text-xs font-medium text-[var(--ar-text-muted)]">Наследуемые роли:</div>
          <div className="flex flex-wrap gap-2 text-xs">
            {roles.map((r) => (
              <label key={r.id} className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] cursor-pointer">
                <input type="checkbox" checked={selectedRoles.includes(r.name)} onChange={() => toggle(selectedRoles, setSelectedRoles, r.name)} />
                <span>{r.name}</span>
              </label>
            ))}
          </div>
        </div>
        <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
          <Plus className="w-4 h-4" />
          <span>Создать роль</span>
        </button>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Роль</th>
              <th className="px-4 py-3">Описание</th>
              <th className="px-4 py-3">Привилегии / Вложенные роли</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {roles.map((r) => (
              <tr key={r.id}>
                <td className="px-4 py-3 font-semibold">{r.name}</td>
                <td className="px-4 py-3 text-[var(--ar-text-muted)]">{r.description}</td>
                <td className="px-4 py-3 text-xs font-mono">
                  {[...r.privileges, ...r.roles.map((x) => `@${x}`)].join(', ') || '—'}
                </td>
                <td className="px-4 py-3 text-right">
                  {!r.read_only && (
                    <button type="button" onClick={() => delMut.mutate(r.name)} className="p-1.5 rounded text-[var(--ar-danger)] cursor-pointer">
                      <Trash2 className="w-4 h-4" />
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function PrivilegesPage() {
  const qc = useQueryClient();
  const { data: privs = [] } = useQuery({ queryKey: ['privileges'], queryFn: api.listPrivileges });

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [type, setType] = useState('repository-view');
  const [format, setFormat] = useState('*');
  const [repository, setRepository] = useState('*');
  const [actions, setActions] = useState('browse,read');
  const [pattern, setPattern] = useState('ar:*');
  const [err, setErr] = useState('');

  const createMut = useMutation({
    mutationFn: () => {
      const properties: Record<string, string> =
        type === 'wildcard'
          ? { pattern }
          : type === 'application'
          ? { domain: format, actions }
          : { format, repository, actions };
      return api.createPrivilege({ name, description, type, properties });
    },
    onSuccess: () => {
      setName('');
      setDescription('');
      setErr('');
      qc.invalidateQueries({ queryKey: ['privileges'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка создания привилегии'),
  });

  const delMut = useMutation({
    mutationFn: api.deletePrivilege,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['privileges'] }),
  });

  return (
    <div className="max-w-6xl space-y-6">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <Shield className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Привилегии RBAC</span>
      </h1>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          setErr('');
          createMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4"
      >
        <h2 className="text-sm font-semibold">Создать привилегию</h2>
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
          <input required placeholder="Имя привилегии *" value={name} onChange={(e) => setName(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <select value={type} onChange={(e) => setType(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="repository-view">repository-view</option>
            <option value="repository-admin">repository-admin</option>
            <option value="application">application</option>
            <option value="wildcard">wildcard</option>
            <option value="repository-content-selector">repository-content-selector</option>
          </select>
          <input placeholder="Описание" value={description} onChange={(e) => setDescription(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        {type === 'wildcard' ? (
          <input value={pattern} onChange={(e) => setPattern(e.target.value)} placeholder="Паттерн (напр. ar:repository-view:apt:*:read)" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono" />
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <input value={format} onChange={(e) => setFormat(e.target.value)} placeholder={type === 'application' ? 'Домен (users, blobstores...)' : 'Формат (*, apt, rpm, oci...)'} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
            {type !== 'application' && (
              <input value={repository} onChange={(e) => setRepository(e.target.value)} placeholder="Репозиторий (* или имя)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
            )}
            <input value={actions} onChange={(e) => setActions(e.target.value)} placeholder="Действия (browse,read,add,edit,delete,*)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          </div>
        )}
        <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
          <Plus className="w-4 h-4" />
          <span>Создать привилегию</span>
        </button>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Имя</th>
              <th className="px-4 py-3">Тип</th>
              <th className="px-4 py-3">Параметры</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {privs.map((p) => (
              <tr key={p.id}>
                <td className="px-4 py-3 font-mono font-semibold text-xs">{p.name}</td>
                <td className="px-4 py-3 text-xs">{p.type}</td>
                <td className="px-4 py-3 text-xs font-mono text-[var(--ar-text-muted)]">{JSON.stringify(p.properties)}</td>
                <td className="px-4 py-3 text-right">
                  {!p.read_only && (
                    <button type="button" onClick={() => delMut.mutate(p.name)} className="p-1.5 rounded text-[var(--ar-danger)] cursor-pointer">
                      <Trash2 className="w-4 h-4" />
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function AnonymousPage() {
  const qc = useQueryClient();
  const { data } = useQuery({ queryKey: ['anonymous'], queryFn: api.getAnonymous });
  const [saved, setSaved] = useState(false);

  const mut = useMutation({
    mutationFn: api.setAnonymous,
    onSuccess: () => {
      setSaved(true);
      qc.invalidateQueries({ queryKey: ['anonymous'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
  });

  if (!data) return <div className="text-sm text-[var(--ar-text-muted)]">Загрузка...</div>;

  return (
    <div className="max-w-2xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <UserCheck className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Анонимный доступ</span>
      </h1>
      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        <label className="flex items-center gap-3 cursor-pointer">
          <input
            type="checkbox"
            checked={data.enabled}
            onChange={(e) => {
              setSaved(false);
              mut.mutate({ ...data, enabled: e.target.checked });
            }}
          />
          <span className="text-sm font-medium">Разрешить анонимным пользователям чтение и поиск</span>
        </label>
        {saved && <div className="text-xs text-[var(--ar-success)] font-medium">Настройки сохранены.</div>}
      </div>
    </div>
  );
}

export function ReadOnlyPage() {
  const qc = useQueryClient();
  const { data } = useQuery({ queryKey: ['read-only'], queryFn: api.getReadOnly });
  const [reason, setReason] = useState('Плановое резервное копирование');

  const mut = useMutation({
    mutationFn: (frozen: boolean) => api.setReadOnly(frozen, reason),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['read-only'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
  });

  const frozen = data?.frozen ?? false;

  return (
    <div className="max-w-2xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <Lock className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Режим Read-Only (Freeze)</span>
      </h1>
      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        <p className="text-sm text-[var(--ar-text-muted)]">
          Текущий статус:{' '}
          <strong className={frozen ? 'text-[var(--ar-warning)]' : 'text-[var(--ar-success)]'}>
            {frozen ? 'ЗАБЛОКИРОВАНО (только чтение)' : 'Штатный режим (чтение и запись)'}
          </strong>
        </p>
        <input
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          placeholder="Причина блокировки"
          className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
        />
        <button
          type="button"
          onClick={() => mut.mutate(!frozen)}
          className={`px-4 py-2 rounded-lg text-white text-sm font-semibold cursor-pointer ${
            frozen ? 'bg-[var(--ar-success)]' : 'bg-[var(--ar-warning)]'
          }`}
        >
          {frozen ? 'Снять блокировку Read-Only' : 'Включить режим Read-Only (Freeze)'}
        </button>
      </div>
    </div>
  );
}

export function ApiDocsPage() {
  return (
    <div className="max-w-4xl space-y-4">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <FileCode2 className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Документация REST API (OpenAPI 3.1)</span>
      </h1>
      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3 text-sm">
        <p className="text-[var(--ar-text-muted)]">
          Спецификация OpenAPI 3.1 генерируется автоматически из Go-контрактов (Huma v2).
        </p>
        <div className="flex flex-wrap gap-3">
          <a
            href="/api/docs"
            target="_blank"
            rel="noreferrer"
            className="px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white font-semibold no-underline"
          >
            Открыть интерактивный UI (/api/docs) ↗
          </a>
          <a
            href="/api/openapi.json"
            target="_blank"
            rel="noreferrer"
            className="px-4 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-[var(--ar-text)] font-medium no-underline"
          >
            Скачать openapi.json ↗
          </a>
        </div>
      </div>
    </div>
  );
}
