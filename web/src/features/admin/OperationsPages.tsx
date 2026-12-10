import React, { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import {
  Archive,
  Clock,
  FileText,
  Globe,
  Mail,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Save,
  ScrollText,
  ShieldAlert,
  Square,
  Trash2,
  Webhook,
  X,
} from 'lucide-react';
import { api, ApiError, type ScheduledTaskRecord } from '../../api/client';
import { useConfirm } from '../../components/ConfirmDialog';

// --- Планировщик задач (Tasks) ---

export function TasksPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: types = [] } = useQuery({
    queryKey: ['task-types'],
    queryFn: ({ signal }) => api.listTaskTypes(signal),
  });
  const { data: tasks = [] } = useQuery({
    queryKey: ['tasks'],
    queryFn: ({ signal }) => api.listTasks(signal),
    refetchInterval: 5000,
  });

  const [editingTask, setEditingTask] = useState<ScheduledTaskRecord | null>(null);
  const [name, setName] = useState('');
  const [type, setType] = useState('blobstore.compact');
  const [enabled, setEnabled] = useState(true);
  const [schedType, setSchedType] = useState('manual');
  const [schedExpr, setSchedExpr] = useState('');
  const [propertiesText, setPropertiesText] = useState('');
  const [selectedTaskId, setSelectedTaskId] = useState<string | null>(null);
  const [err, setErr] = useState('');

  const resetForm = () => {
    setEditingTask(null);
    setName('');
    setType('blobstore.compact');
    setEnabled(true);
    setSchedType('manual');
    setSchedExpr('');
    setPropertiesText('');
    setErr('');
  };

  const startEdit = (t: ScheduledTaskRecord) => {
    setEditingTask(t);
    setName(t.name);
    setType(t.type);
    setEnabled(t.enabled);
    setSchedType(t.schedule_type || 'manual');
    setSchedExpr(t.schedule_expr || '');
    setPropertiesText(t.properties && Object.keys(t.properties).length > 0 ? JSON.stringify(t.properties, null, 2) : '');
    setErr('');
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const { data: execs = [] } = useQuery({
    queryKey: ['task-execs', selectedTaskId],
    queryFn: ({ signal }) => api.listTaskExecutions(selectedTaskId!, signal),
    enabled: Boolean(selectedTaskId),
    refetchInterval: 3000,
  });
  const { data: logData } = useQuery({
    queryKey: ['task-logs', selectedTaskId],
    queryFn: ({ signal }) => api.getTaskLogs(selectedTaskId!, signal),
    enabled: Boolean(selectedTaskId),
    refetchInterval: 3000,
  });

  const saveMut = useMutation({
    mutationFn: () => {
      let properties: Record<string, unknown> = {};
      if (propertiesText.trim()) {
        let parsed: unknown;
        try {
          parsed = JSON.parse(propertiesText);
        } catch {
          throw new Error('Параметры (JSON) должны быть корректным JSON-объектом, например {"blobstore": "default"}');
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error('Параметры (JSON) должны быть JSON-объектом {...}');
        }
        properties = parsed as Record<string, unknown>;
      }
      const payload = {
        name: name.trim(),
        type,
        enabled,
        schedule_type: schedType,
        schedule_expr: schedType === 'manual' ? '' : schedExpr.trim(),
        properties,
      };
      if (editingTask) {
        return api.updateTask(editingTask.id, payload);
      }
      return api.createTask(payload);
    },
    onSuccess: () => {
      resetForm();
      qc.invalidateQueries({ queryKey: ['tasks'] });
    },
    onError: (e) => {
      if (e instanceof ApiError) {
        setErr(e.message);
      } else if (e instanceof Error) {
        setErr(e.message);
      } else {
        setErr(editingTask ? 'Ошибка сохранения задачи' : 'Ошибка создания задачи');
      }
    },
  });
  const runMut = useMutation({
    mutationFn: api.runTask,
    onSuccess: (_, id) => { setSelectedTaskId(id); qc.invalidateQueries({ queryKey: ['tasks'] }); },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка запуска'),
  });
  const stopMut = useMutation({
    mutationFn: api.stopTask,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['tasks'] }),
  });
  const delMut = useMutation({
    mutationFn: api.deleteTask,
    onSuccess: (_, id) => {
      if (editingTask?.id === id) resetForm();
      if (selectedTaskId === id) setSelectedTaskId(null);
      qc.invalidateQueries({ queryKey: ['tasks'] });
    },
  });

  return (
    <div className="max-w-7xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <Clock className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>Планировщик задач (Tasks)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Фоновые задачи обслуживания (Compact BlobStore, Cleanup Policies, Rebuild Index, OCI GC) с Cron-расписанием, PostgreSQL advisory locks и live-логами.
        </p>
      </div>

      <form onSubmit={(e) => { e.preventDefault(); setErr(''); saveMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold">
            {editingTask ? `Редактирование задачи: ${editingTask.name}` : 'Новая задача'}
          </h2>
          {editingTask && (
            <button type="button" onClick={resetForm} className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-[var(--ar-border)] text-xs text-[var(--ar-text-muted)] hover:bg-[var(--ar-hover)] cursor-pointer">
              <X className="w-3.5 h-3.5" /> Отмена
            </button>
          )}
        </div>
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
          <input required value={name} onChange={(e) => setName(e.target.value)} placeholder="Название задачи *" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <select value={type} onChange={(e) => setType(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            {types.map((t) => <option key={t.type} value={t.type}>{t.display_name}</option>)}
          </select>
          <select value={schedType} onChange={(e) => setSchedType(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="manual">Вручную (manual)</option>
            <option value="interval">Интервал (interval, напр. 1h)</option>
            <option value="cron">Cron (напр. 0 3 * * *)</option>
          </select>
          <input value={schedExpr} onChange={(e) => setSchedExpr(e.target.value)} disabled={schedType === 'manual'} placeholder={schedType === 'cron' ? '0 3 * * *' : '30m'} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono disabled:opacity-50" />
        </div>
        <div className="grid grid-cols-1 md:grid-cols-4 gap-3 items-start">
          <label className="inline-flex items-center gap-2 text-sm cursor-pointer pt-1">
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} className="rounded" />
            <span>Задача включена</span>
          </label>
          <div className="md:col-span-3">
            <textarea
              rows={2}
              value={propertiesText}
              onChange={(e) => setPropertiesText(e.target.value)}
              placeholder='Дополнительные параметры JSON (опционально, напр.: {"blobstore": "default", "older_than_days": 0})'
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs font-mono"
            />
          </div>
        </div>
        <div className="flex items-center gap-2">
          <button type="submit" disabled={saveMut.isPending} className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer disabled:opacity-50">
            {editingTask ? <Pencil className="w-4 h-4" /> : <Plus className="w-4 h-4" />}
            <span>{editingTask ? 'Сохранить изменения' : 'Создать задачу'}</span>
          </button>
          {editingTask && (
            <button type="button" onClick={resetForm} className="px-4 py-2 rounded-lg border border-[var(--ar-border)] text-sm cursor-pointer">
              Отменить
            </button>
          )}
        </div>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Задача</th>
              <th className="px-4 py-3">Тип</th>
              <th className="px-4 py-3">Расписание</th>
              <th className="px-4 py-3">Статус</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {tasks.map((t) => (
              <tr key={t.id} className="hover:bg-[var(--ar-hover)]/40">
                <td className="px-4 py-3 font-semibold">
                  <button type="button" onClick={() => setSelectedTaskId(t.id)} className="hover:underline cursor-pointer">{t.name}</button>
                  {!t.enabled && <span className="ml-2 text-xs font-normal text-[var(--ar-text-muted)]">(отключена)</span>}
                </td>
                <td className="px-4 py-3 font-mono text-xs">{t.type}</td>
                <td className="px-4 py-3 font-mono text-xs">{t.schedule_type}{t.schedule_expr ? `: ${t.schedule_expr}` : ''}</td>
                <td className="px-4 py-3 text-xs">
                  {t.running ? <span className="text-[var(--ar-primary)] font-semibold">● Выполняется</span> : (t.last_status || (t.enabled ? 'Ожидает' : 'Отключена'))}
                </td>
                <td className="px-4 py-3 text-right space-x-1">
                  {t.running ? (
                    <button type="button" onClick={() => stopMut.mutate(t.id)} title="Остановить" className="p-1.5 text-[var(--ar-warning)] cursor-pointer"><Square className="w-4 h-4" /></button>
                  ) : (
                    <button type="button" onClick={() => runMut.mutate(t.id)} title="Запустить сейчас" className="p-1.5 text-[var(--ar-success)] cursor-pointer"><Play className="w-4 h-4" /></button>
                  )}
                  <button type="button" onClick={() => startEdit(t)} title="Редактировать" className="p-1.5 text-[var(--ar-primary)] cursor-pointer"><Pencil className="w-4 h-4" /></button>
                  <button type="button" onClick={() => setSelectedTaskId(t.id)} title="Лог и история" className="p-1.5 text-[var(--ar-primary)] cursor-pointer"><FileText className="w-4 h-4" /></button>
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await confirmAction({
                        title: 'Удаление задачи',
                        message: `Удалить задачу планировщика «${t.name}»?`,
                      });
                      if (ok) delMut.mutate(t.id);
                    }}
                    title="Удалить"
                    className="p-1.5 text-[var(--ar-danger)] cursor-pointer"
                  >
                    <Trash2 className="w-4 h-4" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {selectedTaskId && (
        <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
          <h2 className="text-sm font-semibold">История и лог последнего запуска</h2>
          <div className="space-y-1 text-xs">
            {execs.slice(0, 5).map((e) => (
              <div key={e.id} className="font-mono">
                [{new Date(e.started_at).toLocaleString('ru-RU')}] <strong>{e.status}</strong> — {e.message}
              </div>
            ))}
          </div>
          <pre className="p-3 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)] text-xs font-mono max-h-64 overflow-y-auto whitespace-pre-wrap">
            {logData?.log || 'Лог пока пуст.'}
          </pre>
        </div>
      )}
    </div>
  );
}

// --- SSL TrustStore ---

function sslSourceLabel(sourceType?: string): string {
  switch (sourceType) {
    case 'network_import':
      return 'Импорт по сети';
    case 'repository_check':
      return 'Проверка репозитория';
    default:
      return 'PEM вручную';
  }
}

export function SSLCertificatesPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: certs = [] } = useQuery({
    queryKey: ['ssl-certs'],
    queryFn: ({ signal }) => api.listSSLCerts(signal),
  });
  const [hostPort, setHostPort] = useState('');
  const [note, setNote] = useState('');
  const [pem, setPem] = useState('');
  const [err, setErr] = useState('');
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingNote, setEditingNote] = useState('');
  const [viewingPemId, setViewingPemId] = useState<string | null>(null);

  const addMut = useMutation({
    mutationFn: () =>
      api.addSSLCert(
        hostPort.trim()
          ? {
              host_port: hostPort.trim(),
              source_type: 'network_import',
              note: note.trim() || undefined,
            }
          : {
              pem,
              source_type: 'manual_pem',
              note: note.trim() || undefined,
            }
      ),
    onSuccess: () => {
      setHostPort('');
      setNote('');
      setPem('');
      setErr('');
      qc.invalidateQueries({ queryKey: ['ssl-certs'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка импорта сертификата'),
  });
  const noteMut = useMutation({
    mutationFn: ({ id, nextNote }: { id: string; nextNote: string }) => api.updateSSLCertNote(id, nextNote),
    onSuccess: () => {
      setEditingId(null);
      setEditingNote('');
      qc.invalidateQueries({ queryKey: ['ssl-certs'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка обновления примечания'),
  });
  const delMut = useMutation({
    mutationFn: api.deleteSSLCert,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['ssl-certs'] }),
  });

  const viewingCert = certs.find((c) => c.id === viewingPemId);

  return (
    <div className="max-w-7xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <ShieldAlert className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>SSL TrustStore (Доверенные сертификаты)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Пользовательские корневые и корпоративные TLS-сертификаты для исходящих соединений (Proxy, Mirroring, Webhooks, SMTP).
        </p>
      </div>
      <form onSubmit={(e) => { e.preventDefault(); setErr(''); addMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input
            value={hostPort}
            onChange={(e) => setHostPort(e.target.value)}
            placeholder="Импорт по сети: host:443 или https://registry.npmjs.org (опционально)"
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono"
          />
          <input
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="Примечание / назначение (напр.: Корпоративный прокси Sub-CA)"
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
        </div>
        <textarea rows={4} value={pem} onChange={(e) => setPem(e.target.value)} placeholder="Или вставьте PEM (поддерживается цепочка из нескольких сертификатов): -----BEGIN CERTIFICATE-----" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs font-mono" />
        <button type="submit" disabled={addMut.isPending} className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60">
          <Plus className="w-4 h-4" /> Добавить сертификат
        </button>
      </form>
      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Сертификат и роль</th>
              <th className="px-4 py-3">Источник и примечание</th>
              <th className="px-4 py-3">SHA-256</th>
              <th className="px-4 py-3">Действителен до</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {certs.map((c) => {
              const role = c.role || (c.is_ca ? 'CA' : 'Leaf');
              const sans = c.dns_names ?? [];
              const isEditing = editingId === c.id;
              return (
                <tr key={c.id} className="align-top hover:bg-[var(--ar-hover)]/30">
                  <td className="px-4 py-3 text-xs space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span
                        className={`px-1.5 py-0.5 rounded text-[10px] font-bold uppercase ${
                          c.is_ca
                            ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)]'
                            : 'bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] border border-[var(--ar-border)]'
                        }`}
                      >
                        {role}
                      </span>
                      <span className="font-semibold break-all">{c.subject}</span>
                    </div>
                    <div className="text-[var(--ar-text-muted)] break-all">Издатель: {c.issuer}</div>
                    {sans.length > 0 && (
                      <div className="flex flex-wrap gap-1 pt-0.5">
                        {sans.slice(0, 3).map((d) => (
                          <span key={d} className="px-1.5 py-0.5 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)] font-mono text-[10px]">
                            {d}
                          </span>
                        ))}
                        {sans.length > 3 && (
                          <span className="text-[10px] text-[var(--ar-text-muted)]" title={sans.join(', ')}>
                            +{sans.length - 3}
                          </span>
                        )}
                      </div>
                    )}
                  </td>
                  <td className="px-4 py-3 text-xs space-y-1 min-w-[230px]">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="px-1.5 py-0.5 rounded border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-[10px] font-medium">
                        {sslSourceLabel(c.source_type)}
                      </span>
                      {c.created_by && (
                        <span className="text-[11px] text-[var(--ar-text-muted)]">({c.created_by})</span>
                      )}
                    </div>
                    {c.source_target && (
                      <div className="font-mono text-[11px] text-[var(--ar-primary)] break-all">
                        {c.source_target}
                      </div>
                    )}
                    {isEditing ? (
                      <div className="flex items-center gap-1 pt-1">
                        <input
                          value={editingNote}
                          onChange={(e) => setEditingNote(e.target.value)}
                          placeholder="Примечание..."
                          className="flex-1 px-2 py-1 rounded border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs"
                        />
                        <button
                          type="button"
                          onClick={() => noteMut.mutate({ id: c.id, nextNote: editingNote })}
                          title="Сохранить примечание"
                          className="p-1 text-[var(--ar-success)] cursor-pointer"
                        >
                          <Save className="w-3.5 h-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => setEditingId(null)}
                          title="Отмена"
                          className="p-1 text-[var(--ar-text-muted)] cursor-pointer"
                        >
                          <X className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    ) : (
                      <div className="flex items-center gap-1.5 text-[var(--ar-text-muted)]">
                        <span>{c.note || '—'}</span>
                        <button
                          type="button"
                          onClick={() => {
                            setEditingId(c.id);
                            setEditingNote(c.note || '');
                          }}
                          title="Редактировать примечание"
                          className="p-0.5 text-[var(--ar-primary)] cursor-pointer"
                        >
                          <Pencil className="w-3 h-3" />
                        </button>
                      </div>
                    )}
                  </td>
                  <td className="px-4 py-3 font-mono text-xs whitespace-nowrap" title={c.fingerprint_sha256}>
                    {c.fingerprint_sha256.slice(0, 16)}…
                  </td>
                  <td className="px-4 py-3 text-xs whitespace-nowrap">
                    {c.not_after ? new Date(c.not_after).toLocaleDateString('ru-RU') : '—'}
                  </td>
                  <td className="px-4 py-3 text-right whitespace-nowrap space-x-1">
                    <button
                      type="button"
                      onClick={() => setViewingPemId(viewingPemId === c.id ? null : c.id)}
                      title="Показать PEM"
                      className="p-1.5 text-[var(--ar-primary)] cursor-pointer"
                    >
                      <FileText className="w-4 h-4" />
                    </button>
                    <button
                      type="button"
                      onClick={async () => {
                        const ok = await confirmAction({
                          title: 'Удаление SSL-сертификата',
                          message: `Удалить сертификат «${c.subject}» из TrustStore?`,
                        });
                        if (ok) delMut.mutate(c.id);
                      }}
                      title="Удалить сертификат"
                      className="p-1.5 text-[var(--ar-danger)] cursor-pointer"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {viewingCert && (
        <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-2">
          <div className="flex items-center justify-between text-xs font-semibold">
            <span>PEM сертификата: {viewingCert.subject}</span>
            <button type="button" onClick={() => setViewingPemId(null)} className="text-[var(--ar-text-muted)] cursor-pointer">
              Закрыть
            </button>
          </div>
          <pre className="p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs font-mono overflow-x-auto">
            {viewingCert.pem}
          </pre>
        </div>
      )}
    </div>
  );
}

// --- Outbound HTTP Proxy, SMTP, Webhooks ---

export function HTTPProxyPage() {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: ['http-proxy'],
    queryFn: ({ signal }) => api.getHTTPProxy(signal),
  });
  const [enabled, setEnabled] = useState(false);
  const [httpProxy, setHttpProxy] = useState('');
  const [httpsProxy, setHttpsProxy] = useState('');
  const [nonProxy, setNonProxy] = useState('');
  const [allowCIDRs, setAllowCIDRs] = useState('');
  const [timeoutSec, setTimeoutSec] = useState('60');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const syncedRef = useRef(false);

  useEffect(() => {
    if (data && !syncedRef.current) {
      syncedRef.current = true;
      setEnabled(data.enabled);
      setHttpProxy(data.http_proxy_url ?? '');
      setHttpsProxy(data.https_proxy_url ?? '');
      setNonProxy((data.non_proxy_hosts ?? []).join(', '));
      setAllowCIDRs((data.allow_private_cidrs ?? []).join('\n'));
      setTimeoutSec(String(data.timeout_sec ?? 60));
    }
  }, [data]);

  const saveMut = useMutation({
    mutationFn: () => api.saveHTTPProxy({
      enabled,
      http_proxy_url: httpProxy,
      https_proxy_url: httpsProxy,
      non_proxy_hosts: nonProxy.split(/[,\n]/).map((s) => s.trim()).filter(Boolean),
      allow_private_cidrs: allowCIDRs.split(/[,\n]/).map((s) => s.trim()).filter(Boolean),
      timeout_sec: Number(timeoutSec) || 60,
    }),
    onSuccess: (saved) => {
      setErr('');
      setMsg('Настройки исходящих HTTP-соединений и Anti-SSRF whitelist сохранены и применены без перезапуска.');
      qc.setQueryData(['http-proxy'], saved);
    },
    onError: (e) => {
      setMsg('');
      setErr(e instanceof ApiError ? e.message : 'Ошибка сохранения настроек');
    },
  });

  const staticCIDRs = data?.config_allow_private_cidrs ?? [];
  const envHttp = data?.env_http_proxy ?? '';
  const envHttps = data?.env_https_proxy ?? '';
  const envNoProxy = data?.env_no_proxy ?? '';
  const hasEnvProxy = Boolean(envHttp || envHttps || envNoProxy);

  const applyEnvProxy = () => {
    setEnabled(true);
    if (envHttp) setHttpProxy(envHttp);
    if (envHttps) {
      setHttpsProxy(envHttps);
    } else if (envHttp) {
      setHttpsProxy((prev) => prev || envHttp);
    }
    if (envNoProxy) setNonProxy(envNoProxy);
  };

  return (
    <div className="max-w-3xl space-y-5">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2"><Globe className="w-5 h-5 text-[var(--ar-primary)]" /><span>Исходящий HTTP/HTTPS Прокси и Anti-SSRF</span></h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Настройка корпоративного исходящего прокси и белого списка приватных IP/CIDR для проксирования, зеркалирования и импорта SSL-сертификатов.
        </p>
      </div>

      <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] space-y-2 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-semibold text-sm">Системный прокси из окружения процесса (ENV)</span>
          {hasEnvProxy && (
            <button
              type="button"
              onClick={applyEnvProxy}
              className="px-2.5 py-1 rounded-md border border-[var(--ar-primary)] text-[var(--ar-primary)] bg-[var(--ar-surface)] font-semibold cursor-pointer hover:bg-[var(--ar-primary-soft)]"
            >
              Подставить в поля ниже
            </button>
          )}
        </div>
        {hasEnvProxy ? (
          <div className="grid grid-cols-1 gap-1 font-mono text-[var(--ar-text)]">
            <div>HTTP_PROXY: {envHttp || '—'}</div>
            <div>HTTPS_PROXY: {envHttps || '—'}</div>
            <div>NO_PROXY: {envNoProxy || '—'}</div>
          </div>
        ) : (
          <p className="text-[var(--ar-text-muted)]">
            В окружении процесса системные переменные <code>HTTP_PROXY</code> / <code>HTTPS_PROXY</code> не обнаружены
            (при запуске через <code>systemd</code> их можно задать в <code>/opt/artifact-registry/env</code> или настроить вручную ниже).
          </p>
        )}
      </div>

      <form onSubmit={(e) => { e.preventDefault(); setMsg(''); setErr(''); saveMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        {msg && <div className="p-2.5 rounded border border-[var(--ar-success)] text-[var(--ar-success)] text-sm">{msg}</div>}
        {err && <div className="p-2.5 rounded border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <label className="inline-flex items-start gap-2 text-sm cursor-pointer">
          <input type="checkbox" className="mt-1" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          <span>
            Переопределить исходящий корпоративный прокси вручную{' '}
            <span className="block text-xs text-[var(--ar-text-muted)]">
              Если выключено — автоматически используются системные переменные окружения процесса (если заданы), либо прямое подключение.
            </span>
          </span>
        </label>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input value={httpProxy} onChange={(e) => setHttpProxy(e.target.value)} placeholder="http://proxy.corp:3128" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input value={httpsProxy} onChange={(e) => setHttpsProxy(e.target.value)} placeholder="http://proxy.corp:3128" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <input value={nonProxy} onChange={(e) => setNonProxy(e.target.value)} placeholder="nonProxyHosts через запятую (localhost, *.corp.local)" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        <div className="space-y-1.5 pt-2 border-t border-[var(--ar-border)]">
          <label className="block text-sm font-medium">
            Разрешённые приватные IP / CIDR-подсети (Anti-SSRF whitelist)
          </label>
          <p className="text-xs text-[var(--ar-text-muted)]">
            Укажите внутренние IP или CIDR через запятую или с новой строки (например, <code>10.227.5.52/32</code>, <code>10.0.0.0/8</code>, <code>192.168.0.0/16</code>). Адреса облачных метаданных (<code>169.254.169.254</code>) заблокированы безусловно.
          </p>
          <textarea
            rows={3}
            value={allowCIDRs}
            onChange={(e) => setAllowCIDRs(e.target.value)}
            placeholder={'10.227.5.52/32\n10.0.0.0/8'}
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono"
          />
          {staticCIDRs.length > 0 && (
            <div className="text-xs text-[var(--ar-text-muted)]">
              Дополнительно задано в <code>config.yaml</code> (<code>outbound.allow_private_cidrs</code>):{' '}
              <span className="font-mono">{staticCIDRs.join(', ')}</span>
            </div>
          )}
        </div>
        <div>
          <label className="block text-xs text-[var(--ar-text-muted)] mb-1">Таймаут исходящего HTTP-запроса (сек)</label>
          <input type="number" value={timeoutSec} onChange={(e) => setTimeoutSec(e.target.value)} placeholder="Таймаут (сек)" className="w-40 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <div><button type="submit" disabled={saveMut.isPending} className="px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60">Сохранить</button></div>
      </form>
    </div>
  );
}

export function EmailSMTPPage() {
  const { data } = useQuery({
    queryKey: ['smtp'],
    queryFn: ({ signal }) => api.getSMTP(signal),
  });
  const [host, setHost] = useState('');
  const [port, setPort] = useState('587');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [from, setFrom] = useState('artifact-registry@localhost');
  const [tlsMode, setTlsMode] = useState('starttls');
  const [testTo, setTestTo] = useState('');
  const [msg, setMsg] = useState('');
  const syncedRef = useRef(false);

  useEffect(() => {
    if (data && !syncedRef.current) {
      syncedRef.current = true;
      setHost(data.host || '');
      setPort(String(data.port || 587));
      setUsername(data.username || '');
      setFrom(data.from_address || '');
      setTlsMode(data.tls_mode || 'starttls');
    }
  }, [data]);

  const saveMut = useMutation({
    mutationFn: () => api.saveSMTP({ enabled: Boolean(host), host, port: Number(port) || 587, username, password: password || undefined, from_address: from, tls_mode: tlsMode }),
    onSuccess: () => { setPassword(''); setMsg('Настройки SMTP сохранены.'); },
  });
  const testMut = useMutation({
    mutationFn: () => api.testSMTP(testTo),
    onSuccess: () => setMsg('Тестовое письмо отправлено!'),
    onError: (e) => setMsg('Ошибка SMTP: ' + (e instanceof ApiError ? e.message : '')),
  });

  return (
    <div className="max-w-3xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2"><Mail className="w-5 h-5 text-[var(--ar-primary)]" /><span>Почта (SMTP)</span></h1>
      <form onSubmit={(e) => { e.preventDefault(); saveMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        {msg && <div className="p-2.5 rounded border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm">{msg}</div>}
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
          <input value={host} onChange={(e) => setHost(e.target.value)} placeholder="SMTP Host" className="md:col-span-2 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input type="number" value={port} onChange={(e) => setPort(e.target.value)} placeholder="Port" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input value={username} onChange={(e) => setUsername(e.target.value)} placeholder="Логин" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="Пароль (AES-256-GCM)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <select value={tlsMode} onChange={(e) => setTlsMode(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="starttls">STARTTLS</option><option value="tls">Implicit TLS</option><option value="none">Без TLS</option>
          </select>
        </div>
        <input value={from} onChange={(e) => setFrom(e.target.value)} placeholder="From Address" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        <div className="flex flex-wrap gap-2">
          <button type="submit" className="px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">Сохранить SMTP</button>
          <input value={testTo} onChange={(e) => setTestTo(e.target.value)} placeholder="admin@example.com" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <button type="button" onClick={() => testMut.mutate()} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm cursor-pointer">Отправить тест</button>
        </div>
      </form>
    </div>
  );
}

export function WebhooksPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: hooks = [] } = useQuery({
    queryKey: ['webhooks'],
    queryFn: ({ signal }) => api.listWebhooks(signal),
  });
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [secret, setSecret] = useState('');
  const [events, setEvents] = useState('asset.stored, repository.*');

  const createMut = useMutation({
    mutationFn: () => api.createWebhook({ name, url, secret: secret || undefined, events: events.split(',').map((s) => s.trim()).filter(Boolean), enabled: true }),
    onSuccess: () => { setName(''); setUrl(''); setSecret(''); qc.invalidateQueries({ queryKey: ['webhooks'] }); },
  });
  const delMut = useMutation({
    mutationFn: api.deleteWebhook,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['webhooks'] }),
  });

  return (
    <div className="max-w-5xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2"><Webhook className="w-5 h-5 text-[var(--ar-primary)]" /><span>Вебхуки (HMAC-SHA256)</span></h1>
      <form onSubmit={(e) => { e.preventDefault(); createMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input required value={name} onChange={(e) => setName(e.target.value)} placeholder="Имя вебхука *" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input required type="url" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://ci.corp/hooks/artifact-registry *" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input value={events} onChange={(e) => setEvents(e.target.value)} placeholder="События (asset.stored, repository.*, *)" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono" />
          <input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder="Секрет подписи X-ArtifactRegistry-Signature-256" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer"><Plus className="w-4 h-4" /> Добавить вебхук</button>
      </form>
      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr><th className="px-4 py-3">Имя</th><th className="px-4 py-3">URL</th><th className="px-4 py-3">События</th><th className="px-4 py-3 text-right">Удалить</th></tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {hooks.map((h) => (
              <tr key={h.id}>
                <td className="px-4 py-3 font-semibold">{h.name}</td>
                <td className="px-4 py-3 font-mono text-xs">{h.url}</td>
                <td className="px-4 py-3 font-mono text-xs">{h.events.join(', ')}</td>
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await confirmAction({
                        title: 'Удаление вебхука',
                        message: `Удалить вебхук «${h.name}» (${h.url})?`,
                      });
                      if (ok) delMut.mutate(h.id);
                    }}
                    className="p-1.5 text-[var(--ar-danger)] cursor-pointer"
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

// --- Журналы системы: Системный журнал (Live Logs) + Журнал аудита + Support ZIP ---

export function SupportLogsPage() {
  const qc = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = searchParams.get('tab') === 'audit' ? 'audit' : 'system';

  const { data: lvl } = useQuery({
    queryKey: ['log-level'],
    queryFn: ({ signal }) => api.getLogLevel(signal),
  });
  const {
    data: sysLogs = [],
    refetch: refetchSys,
  } = useQuery({
    queryKey: ['sys-logs'],
    queryFn: ({ signal }) => api.getLogs(200, signal),
    refetchInterval: activeTab === 'system' ? 4000 : false,
  });
  const setLvlMut = useMutation({
    mutationFn: api.setLogLevel,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['log-level'] }),
  });

  const [domain, setDomain] = useState('');
  const [actor, setActor] = useState('');
  const {
    data: auditLogs = [],
    refetch: refetchAudit,
  } = useQuery({
    queryKey: ['audit-logs', domain, actor],
    queryFn: ({ signal }) => api.listAuditLogs({ domain, actor, limit: '200' }, signal),
    enabled: activeTab === 'audit',
  });

  return (
    <div className="max-w-7xl space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <Archive className="w-5 h-5 text-[var(--ar-primary)]" />
            <span>Журналы системы</span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">
            Системный журнал (динамическое управление уровнем <code>slog</code>), журнал аудита и выгрузка журналов и
            диагностики в ZIP-архив.
          </p>
        </div>

        <a
          href="/api/v1/system/support-zip"
          className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold no-underline"
        >
          <Archive className="w-4 h-4" />
          <span>Выгрузить журналы в ZIP</span>
        </a>
      </div>

      {/* Вкладки журналов */}
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--ar-border)] pb-3">
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setSearchParams({ tab: 'system' })}
            className={`inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg text-sm font-medium cursor-pointer border ${
              activeTab === 'system'
                ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] border-[var(--ar-primary)] font-semibold'
                : 'bg-[var(--ar-surface)] text-[var(--ar-text)] border-[var(--ar-border)] hover:bg-[var(--ar-hover)]'
            }`}
          >
            <FileText className="w-4 h-4" />
            <span>Системный журнал (Live Logs)</span>
          </button>
          <button
            type="button"
            onClick={() => setSearchParams({ tab: 'audit' })}
            className={`inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg text-sm font-medium cursor-pointer border ${
              activeTab === 'audit'
                ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] border-[var(--ar-primary)] font-semibold'
                : 'bg-[var(--ar-surface)] text-[var(--ar-text)] border-[var(--ar-border)] hover:bg-[var(--ar-hover)]'
            }`}
          >
            <ScrollText className="w-4 h-4" />
            <span>Журнал аудита (Audit Log)</span>
          </button>
        </div>

        {activeTab === 'system' ? (
          <div className="flex items-center gap-2">
            <select
              value={lvl?.level ?? 'info'}
              onChange={(e) => setLvlMut.mutate(e.target.value)}
              className="px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm font-mono"
            >
              <option value="debug">slog: DEBUG</option>
              <option value="info">slog: INFO</option>
              <option value="warn">slog: WARN</option>
              <option value="error">slog: ERROR</option>
            </select>
            <button
              type="button"
              onClick={() => refetchSys()}
              title="Обновить системный журнал"
              className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] cursor-pointer"
            >
              <RefreshCw className="w-4 h-4" />
            </button>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <input
              value={domain}
              onChange={(e) => setDomain(e.target.value)}
              placeholder="Домен (security, repository...)"
              className="px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
            />
            <input
              value={actor}
              onChange={(e) => setActor(e.target.value)}
              placeholder="Пользователь"
              className="px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
            />
            <button
              type="button"
              onClick={() => refetchAudit()}
              title="Обновить журнал аудита"
              className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] cursor-pointer"
            >
              <RefreshCw className="w-4 h-4" />
            </button>
          </div>
        )}
      </div>

      {activeTab === 'system' ? (
        <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)]">
          <pre className="text-xs font-mono max-h-[65vh] overflow-y-auto whitespace-pre-wrap space-y-1">
            {sysLogs.map((l, idx) => {
              const lvlColor =
                l.level === 'ERROR'
                  ? 'text-[var(--ar-danger)]'
                  : l.level === 'WARN'
                    ? 'text-[var(--ar-warning)]'
                    : '';
              return (
                <div key={idx} className={lvlColor}>
                  <span className="text-[var(--ar-text-muted)]">{new Date(l.time).toLocaleTimeString('ru-RU')}</span>{' '}
                  <span className="font-semibold">[{l.level}]</span> {l.message}{' '}
                  {l.attrs && Object.keys(l.attrs).length > 0 ? JSON.stringify(l.attrs) : ''}
                </div>
              );
            })}
          </pre>
        </div>
      ) : (
        <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] max-h-[65vh] overflow-auto">
          <table className="w-full text-xs text-left border-collapse">
            <thead className="bg-[var(--ar-surface-alt)] uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)] sticky top-0 z-10">
              <tr>
                <th className="px-4 py-3 whitespace-nowrap">Дата / Время</th>
                <th className="px-4 py-3 whitespace-nowrap">Пользователь</th>
                <th className="px-4 py-3 whitespace-nowrap">IP</th>
                <th className="px-4 py-3 whitespace-nowrap">Действие</th>
                <th className="px-4 py-3">Объект действия</th>
                <th className="px-4 py-3 whitespace-nowrap">Статус</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--ar-border)]">
              {auditLogs.map((l) => (
                <tr key={l.id} className="hover:bg-[var(--ar-hover)]/30">
                  <td className="px-4 py-2.5 font-mono whitespace-nowrap">
                    {new Date(l.occurred_at).toLocaleString('ru-RU')}
                  </td>
                  <td className="px-4 py-2.5 font-semibold whitespace-nowrap">{l.actor_username}</td>
                  <td className="px-4 py-2.5 font-mono whitespace-nowrap text-[var(--ar-text-muted)]">
                    {l.actor_ip || '—'}
                  </td>
                  <td className="px-4 py-2.5 font-mono whitespace-nowrap">
                    {l.domain}:{l.action}
                  </td>
                  <td className="px-4 py-2.5 font-mono break-all">{l.target}</td>
                  <td className="px-4 py-2.5 whitespace-nowrap">
                    <span
                      className={
                        l.outcome === 'success'
                          ? 'text-[var(--ar-success)] font-semibold'
                          : 'text-[var(--ar-danger)] font-semibold'
                      }
                    >
                      {l.outcome}
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
