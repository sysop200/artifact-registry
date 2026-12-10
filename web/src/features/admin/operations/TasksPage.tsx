import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Clock, FileText, Pencil, Play, Plus, Square, Trash2, X } from 'lucide-react';
import { api, ApiError, type ScheduledTaskRecord } from '../../../api/client';
import { useConfirm } from '../../../components/ConfirmDialog';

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
