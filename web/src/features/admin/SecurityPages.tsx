import React, { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Database, Lock, Pencil, Plus, Save, Search, Shield, ShieldCheck, Trash2, UserCheck, Users, X } from 'lucide-react';
import { api, ApiError, type PrivilegeRecord } from '../../api/client';
import { useConfirm } from '../../components/ConfirmDialog';

function formatPrivilegeActions(raw?: string): string {
  const val = (raw ?? '*').trim();
  if (!val || val === '*') return 'все действия';
  const labels: Record<string, string> = {
    browse: 'просмотр дерева',
    read: 'чтение/скачивание',
    add: 'добавление/загрузка',
    create: 'создание',
    edit: 'редактирование',
    update: 'изменение',
    delete: 'удаление',
    '*': 'все действия',
  };
  return val
    .split(',')
    .map((s) => labels[s.trim()] ?? s.trim())
    .join(', ');
}

function describePrivilege(p: PrivilegeRecord): string {
  if (p.description && p.description.trim()) {
    return p.description.trim();
  }
  const props = p.properties || {};
  switch (p.type) {
    case 'wildcard':
      return `Права по маске ${props.pattern || 'ar:*'}`;
    case 'application':
      return `Раздел «${props.domain || '*'}»: ${formatPrivilegeActions(props.actions)}`;
    case 'repository-view': {
      const repo = props.repository && props.repository !== '*' ? `репозиторий «${props.repository}»` : 'все репозитории';
      const fmt = props.format && props.format !== '*' ? ` (${props.format})` : '';
      return `Доступ к контенту — ${repo}${fmt}: ${formatPrivilegeActions(props.actions)}`;
    }
    case 'repository-admin': {
      const repo = props.repository && props.repository !== '*' ? `репозиторий «${props.repository}»` : 'все репозитории';
      const fmt = props.format && props.format !== '*' ? ` (${props.format})` : '';
      return `Администрирование — ${repo}${fmt}: ${formatPrivilegeActions(props.actions)}`;
    }
    case 'repository-content-selector':
      return `Селектор «${props.contentSelector || '*'}» (${props.repository || '*'}): ${formatPrivilegeActions(props.actions)}`;
    default:
      return 'Пользовательская привилегия RBAC';
  }
}

function privilegeScopeHint(p: PrivilegeRecord): string {
  const props = p.properties || {};
  switch (p.type) {
    case 'wildcard':
      return props.pattern || 'ar:*';
    case 'application':
      return `ar:${props.domain || '*'}:${props.actions || '*'}`;
    case 'repository-view':
      return `ar:repository-view:${props.format || '*'}:${props.repository || '*'}:${props.actions || '*'}`;
    case 'repository-admin':
      return `ar:repository-admin:${props.format || '*'}:${props.repository || '*'}:${props.actions || '*'}`;
    case 'repository-content-selector':
      return `ar:selector:${props.contentSelector || '*'}:${props.repository || '*'}:${props.actions || '*'}`;
    default:
      return p.type;
  }
}

export function UsersPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: users = [] } = useQuery({
    queryKey: ['users'],
    queryFn: ({ signal }) => api.listUsers(signal),
  });
  const { data: roles = [] } = useQuery({
    queryKey: ['roles'],
    queryFn: ({ signal }) => api.listRoles(signal),
  });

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
                      onClick={async () => {
                        const ok = await confirmAction({
                          title: 'Удаление пользователя',
                          message: `Удалить пользователя «${u.username}»?`,
                        });
                        if (ok) delMut.mutate(u.username);
                      }}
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
  const confirmAction = useConfirm();
  const { data: roles = [] } = useQuery({
    queryKey: ['roles'],
    queryFn: ({ signal }) => api.listRoles(signal),
  });
  const { data: privs = [] } = useQuery({
    queryKey: ['privileges'],
    queryFn: ({ signal }) => api.listPrivileges(signal),
  });

  const [editingName, setEditingName] = useState<string | null>(null);
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [selectedPrivs, setSelectedPrivs] = useState<string[]>([]);
  const [selectedRoles, setSelectedRoles] = useState<string[]>([]);
  const [privFilter, setPrivFilter] = useState('');
  const [err, setErr] = useState('');

  const privByName = new Map(privs.map((p) => [p.name, p]));
  const filteredPrivs = privs.filter((p) => {
    const q = privFilter.trim().toLowerCase();
    if (!q) return true;
    return (
      p.name.toLowerCase().includes(q) ||
      describePrivilege(p).toLowerCase().includes(q) ||
      privilegeScopeHint(p).toLowerCase().includes(q)
    );
  });
  const inheritableRoles = roles.filter((r) => r.name !== editingName);

  const resetForm = () => {
    setEditingName(null);
    setName('');
    setDescription('');
    setSelectedPrivs([]);
    setSelectedRoles([]);
    setErr('');
  };

  const saveMut = useMutation({
    mutationFn: () =>
      editingName
        ? api.updateRole(editingName, { description, privileges: selectedPrivs, roles: selectedRoles })
        : api.createRole({ name, description, privileges: selectedPrivs, roles: selectedRoles }),
    onSuccess: () => {
      resetForm();
      qc.invalidateQueries({ queryKey: ['roles'] });
      qc.invalidateQueries({ queryKey: ['anonymous-repos'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка сохранения роли'),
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
          saveMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4"
      >
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold">
            {editingName ? `Редактировать роль «${editingName}»` : 'Создать роль'}
          </h2>
          {editingName && (
            <button
              type="button"
              onClick={resetForm}
              className="inline-flex items-center gap-1 text-xs text-[var(--ar-text-muted)] hover:text-[var(--ar-text)] cursor-pointer"
            >
              <X className="w-3.5 h-3.5" /> Отмена
            </button>
          )}
        </div>
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input
            required
            disabled={Boolean(editingName)}
            placeholder="Имя роли *"
            value={name}
            onChange={(e) => setName(e.target.value)}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
          />
          <input
            placeholder="Описание"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
        </div>
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="text-xs font-medium text-[var(--ar-text-muted)]">
              Привилегии (выбрано: <span className="font-semibold text-[var(--ar-text)]">{selectedPrivs.length}</span> из {privs.length}):
            </div>
            <div className="relative w-full sm:w-64">
              <Search className="w-3.5 h-3.5 absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--ar-text-muted)]" />
              <input
                type="search"
                value={privFilter}
                onChange={(e) => setPrivFilter(e.target.value)}
                placeholder="Поиск привилегий..."
                className="w-full pl-8 pr-2.5 py-1 rounded-md border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs"
              />
            </div>
          </div>
          <div className="rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] max-h-64 overflow-y-auto">
            <table className="w-full text-xs text-left border-collapse">
              <thead className="bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] uppercase border-b border-[var(--ar-border)] sticky top-0 z-10">
                <tr>
                  <th className="px-3 py-2 w-2/5">Привилегия</th>
                  <th className="px-3 py-2">Назначение (что даёт при выборе)</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--ar-border)]">
                {filteredPrivs.length === 0 ? (
                  <tr>
                    <td colSpan={2} className="px-3 py-4 text-center text-[var(--ar-text-muted)]">
                      Ничего не найдено по запросу «{privFilter}»
                    </td>
                  </tr>
                ) : (
                  filteredPrivs.map((p) => {
                    const checked = selectedPrivs.includes(p.name);
                    return (
                      <tr
                        key={p.id}
                        onClick={() => toggle(selectedPrivs, setSelectedPrivs, p.name)}
                        className={`cursor-pointer transition-colors ${
                          checked ? 'bg-[var(--ar-primary-soft)]/50' : 'hover:bg-[var(--ar-hover)]/50'
                        }`}
                      >
                        <td className="px-3 py-2 align-top">
                          <label
                            className="flex items-start gap-2 cursor-pointer"
                            onClick={(e) => e.stopPropagation()}
                          >
                            <input
                              type="checkbox"
                              className="mt-0.5 shrink-0"
                              checked={checked}
                              onChange={() => toggle(selectedPrivs, setSelectedPrivs, p.name)}
                            />
                            <div className="min-w-0">
                              <div className="font-mono font-semibold text-[var(--ar-text)] break-all">
                                {p.name}
                              </div>
                              <div className="font-mono text-[11px] text-[var(--ar-text-muted)] break-all">
                                {privilegeScopeHint(p)}
                              </div>
                            </div>
                          </label>
                        </td>
                        <td className="px-3 py-2 align-top text-[var(--ar-text)]">
                          {describePrivilege(p)}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </div>

        <div className="space-y-2">
          <div className="text-xs font-medium text-[var(--ar-text-muted)]">
            Наследуемые роли (выбрано: <span className="font-semibold text-[var(--ar-text)]">{selectedRoles.length}</span>):
          </div>
          <div className="rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] max-h-44 overflow-y-auto">
            <table className="w-full text-xs text-left border-collapse">
              <thead className="bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] uppercase border-b border-[var(--ar-border)] sticky top-0 z-10">
                <tr>
                  <th className="px-3 py-2 w-1/3">Роль</th>
                  <th className="px-3 py-2">Назначение</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--ar-border)]">
                {inheritableRoles.map((r) => {
                  const checked = selectedRoles.includes(r.name);
                  return (
                    <tr
                      key={r.id}
                      onClick={() => toggle(selectedRoles, setSelectedRoles, r.name)}
                      className={`cursor-pointer transition-colors ${
                        checked ? 'bg-[var(--ar-primary-soft)]/50' : 'hover:bg-[var(--ar-hover)]/50'
                      }`}
                    >
                      <td className="px-3 py-2 align-top">
                        <label
                          className="flex items-center gap-2 cursor-pointer"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <input
                            type="checkbox"
                            checked={checked}
                            onChange={() => toggle(selectedRoles, setSelectedRoles, r.name)}
                          />
                          <span className="font-semibold text-[var(--ar-text)]">{r.name}</span>
                        </label>
                      </td>
                      <td className="px-3 py-2 align-top text-[var(--ar-text-muted)]">
                        {r.description || 'Пользовательская роль'}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>

        <button type="submit" disabled={saveMut.isPending} className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60">
          {editingName ? <Save className="w-4 h-4" /> : <Plus className="w-4 h-4" />}
          <span>{editingName ? 'Сохранить изменения' : 'Создать роль'}</span>
        </button>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] max-h-[460px] overflow-auto">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)] sticky top-0 z-10">
            <tr>
              <th className="px-4 py-3">Роль</th>
              <th className="px-4 py-3">Назначение</th>
              <th className="px-4 py-3">Привилегии / Вложенные роли</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {roles.map((r) => (
              <tr key={r.id} className="hover:bg-[var(--ar-hover)]/30">
                <td className="px-4 py-3 font-semibold align-top whitespace-nowrap">{r.name}</td>
                <td className="px-4 py-3 text-[var(--ar-text-muted)] align-top">{r.description || '—'}</td>
                <td className="px-4 py-3 align-top">
                  {r.privileges.length === 0 && r.roles.length === 0 ? (
                    <span className="text-xs text-[var(--ar-text-muted)]">—</span>
                  ) : (
                    <div className="flex flex-wrap gap-1.5">
                      {r.privileges.map((pn) => {
                        const meta = privByName.get(pn);
                        return (
                          <span
                            key={pn}
                            title={meta ? describePrivilege(meta) : pn}
                            className="inline-flex items-center px-2 py-0.5 rounded bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] font-mono text-[11px]"
                          >
                            {pn}
                          </span>
                        );
                      })}
                      {r.roles.map((rn) => (
                        <span
                          key={rn}
                          title={`Наследует права роли «${rn}»`}
                          className="inline-flex items-center px-2 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] font-mono text-[11px] font-semibold"
                        >
                          @{rn}
                        </span>
                      ))}
                    </div>
                  )}
                </td>
                <td className="px-4 py-3 text-right align-top whitespace-nowrap">
                  <div className="inline-flex items-center gap-1">
                    {!r.read_only && (
                      <button
                        type="button"
                        title="Редактировать роль"
                        onClick={() => {
                          setEditingName(r.name);
                          setName(r.name);
                          setDescription(r.description);
                          setSelectedPrivs(r.privileges);
                          setSelectedRoles(r.roles);
                          setErr('');
                          window.scrollTo({ top: 0, behavior: 'smooth' });
                        }}
                        className="p-1.5 rounded text-[var(--ar-primary)] hover:bg-[var(--ar-hover)] cursor-pointer"
                      >
                        <Pencil className="w-4 h-4" />
                      </button>
                    )}
                    {!r.read_only && r.name !== 'anonymous' && (
                      <button
                        type="button"
                        title="Удалить роль"
                        onClick={async () => {
                          const ok = await confirmAction({
                            title: 'Удаление роли',
                            message: `Удалить роль «${r.name}»?`,
                          });
                          if (ok) delMut.mutate(r.name);
                        }}
                        className="p-1.5 rounded text-[var(--ar-danger)] hover:bg-red-100 dark:hover:bg-red-950 cursor-pointer"
                      >
                        <Trash2 className="w-4 h-4" />
                      </button>
                    )}
                  </div>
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
  const confirmAction = useConfirm();
  const { data: privs = [] } = useQuery({
    queryKey: ['privileges'],
    queryFn: ({ signal }) => api.listPrivileges(signal),
  });

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [type, setType] = useState('repository-view');
  const [domain, setDomain] = useState('*');
  const [format, setFormat] = useState('*');
  const [repository, setRepository] = useState('*');
  const [actions, setActions] = useState('browse,read');
  const [pattern, setPattern] = useState('ar:*');
  const [err, setErr] = useState('');

  const createMut = useMutation({
    mutationFn: () => {
      const cleanDomain = domain.trim() || '*';
      const properties: Record<string, string> =
        type === 'wildcard'
          ? { pattern }
          : type === 'application'
          ? { domain: cleanDomain, actions }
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
        ) : type === 'application' ? (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <input value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="Домен (*, settings, users, blobstores, tasks...)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
            <input value={actions} onChange={(e) => setActions(e.target.value)} placeholder="Действия (read,add,edit,delete,*)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          </div>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <input value={format} onChange={(e) => setFormat(e.target.value)} placeholder="Формат (*, apt, rpm, oci...)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
            <input value={repository} onChange={(e) => setRepository(e.target.value)} placeholder="Репозиторий (* или имя)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
            <input value={actions} onChange={(e) => setActions(e.target.value)} placeholder="Действия (browse,read,add,edit,delete,*)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          </div>
        )}
        <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
          <Plus className="w-4 h-4" />
          <span>Создать привилегию</span>
        </button>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] max-h-[460px] overflow-auto">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)] sticky top-0 z-10">
            <tr>
              <th className="px-4 py-3">Привилегия</th>
              <th className="px-4 py-3">Назначение</th>
              <th className="px-4 py-3">Тип / Маска</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {privs.map((p) => (
              <tr key={p.id} className="hover:bg-[var(--ar-hover)]/30">
                <td className="px-4 py-3 font-mono font-semibold text-xs whitespace-nowrap">{p.name}</td>
                <td className="px-4 py-3 text-xs text-[var(--ar-text)]">{describePrivilege(p)}</td>
                <td className="px-4 py-3 text-xs font-mono text-[var(--ar-text-muted)]">
                  <div>{p.type}</div>
                  <div className="text-[11px]">{privilegeScopeHint(p)}</div>
                </td>
                <td className="px-4 py-3 text-right">
                  {!p.read_only && (
                    <button
                      type="button"
                      onClick={async () => {
                        const ok = await confirmAction({
                          title: 'Удаление привилегии',
                          message: `Удалить привилегию «${p.name}»?`,
                        });
                        if (ok) delMut.mutate(p.name);
                      }}
                      className="p-1.5 rounded text-[var(--ar-danger)] cursor-pointer"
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

export function AnonymousPage() {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: ['anonymous'],
    queryFn: ({ signal }) => api.getAnonymous(signal),
  });
  const { data: repos = [] } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });
  const { data: anonRepos } = useQuery({
    queryKey: ['anonymous-repos'],
    queryFn: ({ signal }) => api.getAnonymousRepositories(signal),
  });

  const [selectedRepos, setSelectedRepos] = useState<string[]>([]);
  const [saved, setSaved] = useState(false);
  const [reposSavedMsg, setReposSavedMsg] = useState('');
  const [err, setErr] = useState('');

  useEffect(() => {
    if (anonRepos?.repositories) {
      setSelectedRepos(anonRepos.repositories);
    }
  }, [anonRepos]);

  const mut = useMutation({
    mutationFn: api.setAnonymous,
    onSuccess: () => {
      setSaved(true);
      setErr('');
      qc.invalidateQueries({ queryKey: ['anonymous'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка сохранения настроек'),
  });

  const reposMut = useMutation({
    mutationFn: async () => {
      await api.setAnonymousRepositories(selectedRepos);
      let autoEnabled = false;
      if (selectedRepos.length > 0 && data && !data.enabled) {
        await api.setAnonymous({ ...data, enabled: true });
        autoEnabled = true;
      }
      return { autoEnabled };
    },
    onSuccess: ({ autoEnabled }) => {
      setReposSavedMsg(
        autoEnabled
          ? 'Привилегии роли anonymous обновлены и глобальный анонимный доступ включён.'
          : 'Привилегии роли anonymous обновлены.'
      );
      setErr('');
      qc.invalidateQueries({ queryKey: ['anonymous'] });
      qc.invalidateQueries({ queryKey: ['anonymous-repos'] });
      qc.invalidateQueries({ queryKey: ['roles'] });
      qc.invalidateQueries({ queryKey: ['privileges'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка сохранения прав на репозитории'),
  });

  const toggleRepo = (name: string) => {
    setReposSavedMsg('');
    setSelectedRepos((prev) => (prev.includes(name) ? prev.filter((x) => x !== name) : [...prev, name]));
  };

  if (!data) return <div className="text-sm text-[var(--ar-text-muted)]">Загрузка...</div>;

  return (
    <div className="max-w-3xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <UserCheck className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Анонимный доступ</span>
      </h1>

      {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}

      {!data.enabled && (
        <div className="p-3.5 rounded-xl border border-[var(--ar-warning)] bg-[var(--ar-surface)] text-xs space-y-1">
          <div className="font-semibold text-[var(--ar-warning)]">
            Глобальный анонимный доступ сейчас выключен
          </div>
          <p className="text-[var(--ar-text-muted)]">
            При обращении к серверу без учётных данных будет запрашиваться пароль, даже если ниже отмечены репозитории.
            Включите переключатель ниже или отметьте нужные репозитории и нажмите «Сохранить права доступа» — глобальный доступ включится автоматически.
          </p>
        </div>
      )}

      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        <label className="flex items-center gap-3 cursor-pointer">
          <input
            type="checkbox"
            checked={data.enabled}
            onChange={(e) => {
              setSaved(false);
              setReposSavedMsg('');
              mut.mutate({ ...data, enabled: e.target.checked });
            }}
          />
          <span className="text-sm font-medium">
            Включить анонимный доступ (только просмотр и скачивание из разрешённых ниже репозиториев)
          </span>
        </label>
        <p className="text-xs text-[var(--ar-text-muted)]">
          Анонимные пользователи никогда не могут создавать, изменять или удалять репозитории, загружать пакеты или обращаться к разделам администрирования.
        </p>
        {saved && <div className="text-xs text-[var(--ar-success)] font-medium">Настройки сохранены.</div>}
      </div>

      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold flex items-center gap-2">
              <Database className="w-4 h-4 text-[var(--ar-primary)]" />
              <span>Репозитории с привилегией анонимного просмотра</span>
            </h2>
            <p className="text-xs text-[var(--ar-text-muted)] mt-0.5">
              Отметьте созданные репозитории, к которым разрешён анонимный доступ (<code className="font-mono">browse, read</code>). Неотмеченные репозитории скрыты от неавторизованных пользователей.
            </p>
          </div>
          {repos.length > 0 && (
            <div className="flex items-center gap-2 text-xs">
              <button
                type="button"
                onClick={() => {
                  setReposSavedMsg('');
                  setSelectedRepos(repos.map((r) => r.name));
                }}
                className="px-2.5 py-1 rounded-md border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                Выбрать все
              </button>
              <button
                type="button"
                onClick={() => {
                  setReposSavedMsg('');
                  setSelectedRepos([]);
                }}
                className="px-2.5 py-1 rounded-md border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                Снять все
              </button>
            </div>
          )}
        </div>

        {repos.length === 0 ? (
          <div className="text-xs text-[var(--ar-text-muted)] py-2">
            Пока не создано ни одного репозитория.
          </div>
        ) : (
          <div className="space-y-2">
            {repos.map((r) => (
              <label
                key={r.id}
                className="flex items-center justify-between gap-3 p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                <div className="flex items-center gap-3">
                  <input
                    type="checkbox"
                    checked={selectedRepos.includes(r.name)}
                    onChange={() => toggleRepo(r.name)}
                  />
                  <div>
                    <div className="text-sm font-semibold">{r.name}</div>
                    <div className="text-xs font-mono text-[var(--ar-text-muted)]">
                      {r.format} · {r.type} · {r.online ? 'Online' : 'Offline'}
                    </div>
                  </div>
                </div>
                <span
                  className={`text-xs px-2 py-0.5 rounded-full border ${
                    selectedRepos.includes(r.name)
                      ? 'border-[var(--ar-success)] text-[var(--ar-success)] bg-[var(--ar-surface)]'
                      : 'border-[var(--ar-border)] text-[var(--ar-text-muted)] bg-[var(--ar-bg)]'
                  }`}
                >
                  {selectedRepos.includes(r.name) ? 'Просмотр разрешён' : 'Только авторизованным'}
                </span>
              </label>
            ))}
          </div>
        )}

        <div className="flex items-center gap-3">
          <button
            type="button"
            disabled={reposMut.isPending}
            onClick={() => reposMut.mutate()}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60"
          >
            <Save className="w-4 h-4" />
            <span>{reposMut.isPending ? 'Сохранение...' : 'Сохранить права доступа'}</span>
          </button>
          {reposSavedMsg && (
            <span className="text-xs text-[var(--ar-success)] font-medium">
              {reposSavedMsg}
            </span>
          )}
        </div>
      </div>
    </div>
  );
}

export function ReadOnlyPage() {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: ['read-only'],
    queryFn: ({ signal }) => api.getReadOnly(signal),
  });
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
        <span>Режим обслуживания системы</span>
      </h1>
      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        <p className="text-sm text-[var(--ar-text-muted)]">
          Текущий статус:{' '}
          <strong className={frozen ? 'text-[var(--ar-warning)]' : 'text-[var(--ar-success)]'}>
            {frozen ? 'ВКЛЮЧЁН (только чтение, запись заблокирована)' : 'Штатный режим (чтение и запись)'}
          </strong>
        </p>
        <input
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          placeholder="Причина перевода в режим обслуживания"
          className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
        />
        <button
          type="button"
          onClick={() => mut.mutate(!frozen)}
          className={`px-4 py-2 rounded-lg text-white text-sm font-semibold cursor-pointer ${
            frozen ? 'bg-[var(--ar-success)]' : 'bg-[var(--ar-warning)]'
          }`}
        >
          {frozen ? 'Отключить режим обслуживания' : 'Включить режим обслуживания системы'}
        </button>
      </div>
    </div>
  );
}
