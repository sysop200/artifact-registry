import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Plus, Trash2, Users } from 'lucide-react';
import { api, ApiError } from '../../../api/client';
import { useConfirm } from '../../../components/ConfirmDialog';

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
