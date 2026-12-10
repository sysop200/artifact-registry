import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Pencil, Plus, Save, Search, ShieldCheck, Trash2, X } from 'lucide-react';
import { api, ApiError } from '../../../api/client';
import { useConfirm } from '../../../components/ConfirmDialog';
import { describePrivilege, privilegeScopeHint } from './privilegeHelpers';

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
