import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Plus, Shield, Trash2 } from 'lucide-react';
import { api, ApiError } from '../../../api/client';
import { useConfirm } from '../../../components/ConfirmDialog';
import { describePrivilege, privilegeScopeHint } from './privilegeHelpers';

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
