import React, { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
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
  ScrollText,
  ShieldAlert,
  Square,
  Trash2,
  Webhook,
  X,
} from 'lucide-react';
import { api, ApiError, type ScheduledTaskRecord } from '../../api/client';

// --- Планировщик задач (Tasks) ---

export function TasksPage() {
  const qc = useQueryClient();
  const { data: types = [] } = useQuery({ queryKey: ['task-types'], queryFn: api.listTaskTypes });
  const { data: tasks = [] } = useQuery({ queryKey: ['tasks'], queryFn: api.listTasks, refetchInterval: 5000 });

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
    queryFn: () => api.listTaskExecutions(selectedTaskId!),
    enabled: Boolean(selectedTaskId),
    refetchInterval: 3000,
  });
  const { data: logData } = useQuery({
    queryKey: ['task-logs', selectedTaskId],
    queryFn: () => api.getTaskLogs(selectedTaskId!),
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
                  <button type="button" onClick={() => delMut.mutate(t.id)} title="Удалить" className="p-1.5 text-[var(--ar-danger)] cursor-pointer"><Trash2 className="w-4 h-4" /></button>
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

export function SSLCertificatesPage() {
  const qc = useQueryClient();
  const { data: certs = [] } = useQuery({ queryKey: ['ssl-certs'], queryFn: api.listSSLCerts });
  const [hostPort, setHostPort] = useState('');
  const [pem, setPem] = useState('');
  const [err, setErr] = useState('');

  const addMut = useMutation({
    mutationFn: () => api.addSSLCert(hostPort.trim() ? { host_port: hostPort.trim() } : { pem }),
    onSuccess: () => { setHostPort(''); setPem(''); setErr(''); qc.invalidateQueries({ queryKey: ['ssl-certs'] }); },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка импорта сертификата'),
  });
  const delMut = useMutation({
    mutationFn: api.deleteSSLCert,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['ssl-certs'] }),
  });

  return (
    <div className="max-w-6xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <ShieldAlert className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>SSL TrustStore (Доверенные сертификаты)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Пользовательские корневые и корпоративные TLS-сертификаты для исходящих соединений (Proxy, Webhooks, SMTP).
        </p>
      </div>
      <form onSubmit={(e) => { e.preventDefault(); setErr(''); addMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <input value={hostPort} onChange={(e) => setHostPort(e.target.value)} placeholder="Импорт по сети: host:443 (опционально)" className="w-full md:w-1/2 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono" />
        <textarea rows={4} value={pem} onChange={(e) => setPem(e.target.value)} placeholder="Или вставьте PEM: -----BEGIN CERTIFICATE-----" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs font-mono" />
        <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
          <Plus className="w-4 h-4" /> Добавить сертификат
        </button>
      </form>
      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr><th className="px-4 py-3">Subject</th><th className="px-4 py-3">Issuer</th><th className="px-4 py-3">SHA-256</th><th className="px-4 py-3">Действителен до</th><th className="px-4 py-3 text-right">Удалить</th></tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {certs.map((c) => (
              <tr key={c.id}>
                <td className="px-4 py-3 text-xs font-semibold">{c.subject}</td>
                <td className="px-4 py-3 text-xs text-[var(--ar-text-muted)]">{c.issuer}</td>
                <td className="px-4 py-3 font-mono text-xs">{c.fingerprint_sha256.slice(0, 20)}…</td>
                <td className="px-4 py-3 text-xs">{c.not_after ? new Date(c.not_after).toLocaleDateString('ru-RU') : '—'}</td>
                <td className="px-4 py-3 text-right"><button type="button" onClick={() => delMut.mutate(c.id)} className="p-1.5 text-[var(--ar-danger)] cursor-pointer"><Trash2 className="w-4 h-4" /></button></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- Журнал аудита ---

export function AuditLogPage() {
  const [domain, setDomain] = useState('');
  const [actor, setActor] = useState('');
  const { data: logs = [], refetch } = useQuery({
    queryKey: ['audit-logs', domain, actor],
    queryFn: () => api.listAuditLogs({ domain, actor, limit: '150' }),
  });

  return (
    <div className="max-w-7xl space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <ScrollText className="w-5 h-5 text-[var(--ar-primary)]" />
            <span>Журнал аудита (Audit Log)</span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">Фиксация административных операций, изменений RBAC, загрузок и удалений.</p>
        </div>
        <div className="flex items-center gap-2">
          <input value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="Домен (security, repository...)" className="px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm" />
          <input value={actor} onChange={(e) => setActor(e.target.value)} placeholder="Пользователь" className="px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm" />
          <button type="button" onClick={() => refetch()} className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] cursor-pointer"><RefreshCw className="w-4 h-4" /></button>
        </div>
      </div>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] max-h-[600px] overflow-auto">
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
            {logs.map((l) => (
              <tr key={l.id} className="hover:bg-[var(--ar-hover)]/30">
                <td className="px-4 py-2.5 font-mono whitespace-nowrap">{new Date(l.occurred_at).toLocaleString('ru-RU')}</td>
                <td className="px-4 py-2.5 font-semibold whitespace-nowrap">{l.actor_username}</td>
                <td className="px-4 py-2.5 font-mono whitespace-nowrap text-[var(--ar-text-muted)]">{l.actor_ip || '—'}</td>
                <td className="px-4 py-2.5 font-mono whitespace-nowrap">{l.domain}:{l.action}</td>
                <td className="px-4 py-2.5 font-mono break-all">{l.target}</td>
                <td className="px-4 py-2.5 whitespace-nowrap">
                  <span className={l.outcome === 'success' ? 'text-[var(--ar-success)] font-semibold' : 'text-[var(--ar-danger)] font-semibold'}>
                    {l.outcome}
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- Outbound HTTP Proxy, SMTP, Webhooks ---

export function HTTPProxyPage() {
  const qc = useQueryClient();
  const { data } = useQuery({ queryKey: ['http-proxy'], queryFn: api.getHTTPProxy });
  const [enabled, setEnabled] = useState(false);
  const [httpProxy, setHttpProxy] = useState('');
  const [httpsProxy, setHttpsProxy] = useState('');
  const [nonProxy, setNonProxy] = useState('');
  const [allowCIDRs, setAllowCIDRs] = useState('');
  const [timeoutSec, setTimeoutSec] = useState('60');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  useEffect(() => {
    if (data) {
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

  return (
    <div className="max-w-3xl space-y-5">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2"><Globe className="w-5 h-5 text-[var(--ar-primary)]" /><span>Исходящий HTTP/HTTPS Прокси и Anti-SSRF</span></h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Настройка корпоративного исходящего прокси и белого списка приватных IP/CIDR для каскадного проксирования и зеркалирования внутренних серверов.
        </p>
      </div>
      <form onSubmit={(e) => { e.preventDefault(); setMsg(''); setErr(''); saveMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        {msg && <div className="p-2.5 rounded border border-[var(--ar-success)] text-[var(--ar-success)] text-sm">{msg}</div>}
        {err && <div className="p-2.5 rounded border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          <span>Использовать корпоративный исходящий прокси</span>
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
  const { data } = useQuery({ queryKey: ['smtp'], queryFn: api.getSMTP });
  const [host, setHost] = useState('');
  const [port, setPort] = useState('587');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [from, setFrom] = useState('artifact-registry@localhost');
  const [tlsMode, setTlsMode] = useState('starttls');
  const [testTo, setTestTo] = useState('');
  const [msg, setMsg] = useState('');

  useEffect(() => {
    if (data) {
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
  const { data: hooks = [] } = useQuery({ queryKey: ['webhooks'], queryFn: api.listWebhooks });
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
                <td className="px-4 py-3 text-right"><button type="button" onClick={() => delMut.mutate(h.id)} className="p-1.5 text-[var(--ar-danger)] cursor-pointer"><Trash2 className="w-4 h-4" /></button></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- Поддержка: Live Logs + Support ZIP ---

export function SupportLogsPage() {
  const qc = useQueryClient();
  const { data: lvl } = useQuery({ queryKey: ['log-level'], queryFn: api.getLogLevel });
  const { data: logs = [], refetch } = useQuery({ queryKey: ['sys-logs'], queryFn: () => api.getLogs(200), refetchInterval: 4000 });
  const setLvlMut = useMutation({
    mutationFn: api.setLogLevel,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['log-level'] }),
  });

  return (
    <div className="max-w-7xl space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <Archive className="w-5 h-5 text-[var(--ar-primary)]" />
            <span>Диагностика, Логи и Support ZIP</span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">
            Динамическая смена уровня <code>slog</code>, просмотр логов и выгрузка санитизированного архива Support ZIP.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <select value={lvl?.level ?? 'info'} onChange={(e) => setLvlMut.mutate(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm font-mono">
            <option value="debug">slog: DEBUG</option>
            <option value="info">slog: INFO</option>
            <option value="warn">slog: WARN</option>
            <option value="error">slog: ERROR</option>
          </select>
          <button type="button" onClick={() => refetch()} className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] cursor-pointer"><RefreshCw className="w-4 h-4" /></button>
          <a href="/api/v1/system/support-zip" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold no-underline">
            <Archive className="w-4 h-4" /> Скачать Support ZIP
          </a>
        </div>
      </div>

      <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)]">
        <pre className="text-xs font-mono max-h-[65vh] overflow-y-auto whitespace-pre-wrap space-y-1">
          {logs.map((l, idx) => {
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
    </div>
  );
}
