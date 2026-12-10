import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Copy, KeyRound, Plus, Trash2, User } from 'lucide-react';
import { api, ApiError, type MeResponse } from '../../api/client';
import { useConfirm } from '../../components/ConfirmDialog';

export function ProfilePage({ me }: { me: MeResponse }) {
  const [cur, setCur] = useState('');
  const [next, setNext] = useState('');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  const mut = useMutation({
    mutationFn: () => api.changePassword(cur, next),
    onSuccess: () => {
      setCur('');
      setNext('');
      setErr('');
      setMsg('Пароль успешно изменён');
    },
    onError: (e) => {
      setMsg('');
      setErr(e instanceof ApiError ? e.message : 'Ошибка смены пароля');
    },
  });

  return (
    <div className="max-w-3xl space-y-6">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <User className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Профиль пользователя</span>
      </h1>

      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-2 text-sm">
        <div>
          <span className="text-[var(--ar-text-muted)]">Логин:</span> <strong>{me.user?.username}</strong>
        </div>
        <div>
          <span className="text-[var(--ar-text-muted)]">Email:</span> {me.user?.email || '—'}
        </div>
        <div>
          <span className="text-[var(--ar-text-muted)]">Роли:</span>{' '}
          <span className="font-mono">{me.user?.roles.join(', ') || '—'}</span>
        </div>
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          mut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3"
      >
        <h2 className="text-sm font-semibold">Смена пароля</h2>
        {err && <div className="text-sm text-[var(--ar-danger)]">{err}</div>}
        {msg && <div className="text-sm text-[var(--ar-success)]">{msg}</div>}
        <input
          type="password"
          required
          placeholder="Текущий пароль"
          value={cur}
          onChange={(e) => setCur(e.target.value)}
          className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
        />
        <input
          type="password"
          required
          minLength={8}
          placeholder="Новый пароль (мин. 8 символов)"
          value={next}
          onChange={(e) => setNext(e.target.value)}
          className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
        />
        <button type="submit" className="px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
          Обновить пароль
        </button>
      </form>
    </div>
  );
}

export function TokensPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: tokens = [] } = useQuery({
    queryKey: ['tokens'],
    queryFn: ({ signal }) => api.listTokens(signal),
  });
  const [name, setName] = useState('');
  const [days, setDays] = useState('90');
  const [plainToken, setPlainToken] = useState('');

  const createMut = useMutation({
    mutationFn: () => api.createToken({ name, expires_in_days: Number(days) || 0 }),
    onSuccess: (res) => {
      setName('');
      setPlainToken(res.plain_token);
      qc.invalidateQueries({ queryKey: ['tokens'] });
    },
  });

  const delMut = useMutation({
    mutationFn: api.deleteToken,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['tokens'] }),
  });

  return (
    <div className="max-w-4xl space-y-6">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <KeyRound className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Персональные токены доступа (PAT)</span>
      </h1>

      {plainToken && (
        <div className="p-4 rounded-xl border border-[var(--ar-success)] bg-emerald-50 dark:bg-emerald-950/30 space-y-2 text-sm">
          <div className="font-semibold text-[var(--ar-success)]">
            Токен создан! Скопируйте его сейчас — повторно он показан не будет:
          </div>
          <div className="flex items-center gap-2">
            <code className="flex-1 p-2 rounded bg-[var(--ar-surface)] border border-[var(--ar-border)] font-mono text-xs break-all">
              {plainToken}
            </code>
            <button
              type="button"
              onClick={() => navigator.clipboard.writeText(plainToken)}
              className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] cursor-pointer"
              title="Скопировать"
            >
              <Copy className="w-4 h-4" />
            </button>
          </div>
        </div>
      )}

      <form
        onSubmit={(e) => {
          e.preventDefault();
          createMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] flex flex-wrap gap-3 items-end"
      >
        <div className="flex-1 min-w-[200px]">
          <label className="block text-xs font-medium mb-1">Название токена</label>
          <input
            required
            placeholder="например: gitlab-ci-deploy"
            value={name}
            onChange={(e) => setName(e.target.value)}
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
        </div>
        <div className="w-40">
          <label className="block text-xs font-medium mb-1">Срок (дней, 0 = бесср.)</label>
          <input
            type="number"
            min={0}
            value={days}
            onChange={(e) => setDays(e.target.value)}
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
        </div>
        <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
          <Plus className="w-4 h-4" />
          <span>Выпустить токен</span>
        </button>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Название</th>
              <th className="px-4 py-3">Префикс</th>
              <th className="px-4 py-3">Истекает</th>
              <th className="px-4 py-3 text-right">Отзыв</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {tokens.map((t) => (
              <tr key={t.id}>
                <td className="px-4 py-3 font-semibold">{t.name}</td>
                <td className="px-4 py-3 font-mono text-xs">{t.token_prefix}…</td>
                <td className="px-4 py-3 text-xs text-[var(--ar-text-muted)]">
                  {t.expires_at ? new Date(t.expires_at).toLocaleDateString('ru-RU') : 'Бессрочный'}
                </td>
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await confirmAction({
                        title: 'Отзыв токена доступа',
                        message: `Отозвать персональный токен «${t.name}» (${t.token_prefix}…)?`,
                        confirmLabel: 'Отозвать',
                      });
                      if (ok) delMut.mutate(t.id);
                    }}
                    className="p-1.5 rounded text-[var(--ar-danger)] cursor-pointer"
                  >
                    <Trash2 className="w-4 h-4" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
