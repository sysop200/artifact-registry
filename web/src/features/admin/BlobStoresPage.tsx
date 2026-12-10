import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, HardDrive, Pencil, Plus, Save, Trash2 } from 'lucide-react';
import { api, ApiError, type BlobStoreRecord, type SoftQuotaConfig } from '../../api/client';
import { useConfirm } from '../../components/ConfirmDialog';

function formatBytes(b = 0): string {
  if (b < 1024) return `${b} Б`;
  const units = ['КБ', 'МБ', 'ГБ', 'ТБ'];
  let val = b / 1024;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val.toFixed(1)} ${units[idx]}`;
}

function quotaTypeLabel(type?: string): string {
  if (type === 'spaceUsedQuota') return 'Макс. занято';
  if (type === 'spaceRemainingQuota') return 'Мин. свободно';
  return '';
}

export function BlobStoresPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: stores = [], isLoading, error } = useQuery({
    queryKey: ['blobstores'],
    queryFn: ({ signal }) => api.listBlobStores(signal),
  });

  const [editingStore, setEditingStore] = useState<BlobStoreRecord | null>(null);
  const [name, setName] = useState('');
  const [path, setPath] = useState('');
  const [quotaType, setQuotaType] = useState('');
  const [quotaMB, setQuotaMB] = useState('');
  const [formErr, setFormErr] = useState('');

  const resetForm = () => {
    setEditingStore(null);
    setName('');
    setPath('');
    setQuotaType('');
    setQuotaMB('');
    setFormErr('');
  };

  const startEdit = (store: BlobStoreRecord) => {
    setEditingStore(store);
    setName(store.name);
    setPath(store.path ?? '');
    setQuotaType(store.soft_quota?.type ?? '');
    const mb = store.soft_quota?.limit ? Math.round(store.soft_quota.limit / (1024 * 1024)) : 0;
    setQuotaMB(mb > 0 ? String(mb) : '');
    setFormErr('');
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const buildQuotaPayload = (): SoftQuotaConfig => {
    if (!quotaType) return {};
    const mb = Number(quotaMB);
    if (!Number.isFinite(mb) || mb <= 0) {
      throw new Error('Укажите положительный лимит квоты в МБ');
    }
    return { type: quotaType, limit: Math.round(mb * 1024 * 1024) };
  };

  const saveMut = useMutation({
    mutationFn: () => {
      const soft_quota = buildQuotaPayload();
      if (editingStore) {
        return api.updateBlobStore(editingStore.name, { soft_quota });
      }
      return api.createBlobStore({
        name,
        path: path || undefined,
        soft_quota,
      });
    },
    onSuccess: () => {
      resetForm();
      qc.invalidateQueries({ queryKey: ['blobstores'] });
    },
    onError: (e) =>
      setFormErr(
        e instanceof ApiError
          ? e.message
          : (e as Error).message || (editingStore ? 'Ошибка обновления квоты' : 'Ошибка создания хранилища')
      ),
  });

  const deleteMut = useMutation({
    mutationFn: (storeName: string) => api.deleteBlobStore(storeName),
    onSuccess: (_data, deletedName) => {
      if (editingStore?.name === deletedName) {
        resetForm();
      }
      qc.invalidateQueries({ queryKey: ['blobstores'] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка удаления'),
  });

  return (
    <div className="max-w-6xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <HardDrive className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>Хранилища бинарных данных (BlobStore)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          В версии v1 поддерживаются локальные файловые хранилища с атомарной записью, soft-delete и квотами (S3 запланирован в v2).
        </p>
      </div>

      {/* Форма создания / редактирования квоты */}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          setFormErr('');
          saveMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4"
      >
        <h2 className="text-sm font-semibold">
          {editingStore ? `Редактировать квоту хранилища: ${editingStore.name}` : 'Создать файловое хранилище'}
        </h2>
        {formErr && (
          <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">
            {formErr}
          </div>
        )}
        <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
          <div>
            <label className="block text-xs font-medium mb-1">Название *</label>
            <input
              required
              disabled={Boolean(editingStore)}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="например: docker-local"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
            />
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Путь на диске (опционально)</label>
            <input
              disabled={Boolean(editingStore)}
              value={path}
              onChange={(e) => setPath(e.target.value)}
              placeholder="./data/blobs/<name>"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
            />
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Мягкая квота</label>
            <select
              value={quotaType}
              onChange={(e) => {
                const next = e.target.value;
                setQuotaType(next);
                if (!next) setQuotaMB('');
              }}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            >
              <option value="">Без квоты</option>
              <option value="spaceUsedQuota">Макс. занято (spaceUsedQuota)</option>
              <option value="spaceRemainingQuota">Мин. свободно (spaceRemainingQuota)</option>
            </select>
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Лимит (МБ)</label>
            <input
              type="number"
              min={1}
              required={Boolean(quotaType)}
              disabled={!quotaType}
              value={quotaMB}
              onChange={(e) => setQuotaMB(e.target.value)}
              placeholder="10240"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-50"
            />
          </div>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="submit"
            disabled={saveMut.isPending}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60"
          >
            {editingStore ? <Save className="w-4 h-4" /> : <Plus className="w-4 h-4" />}
            <span>{editingStore ? 'Сохранить квоту' : 'Создать хранилище'}</span>
          </button>
          {editingStore && (
            <button
              type="button"
              onClick={resetForm}
              className="px-4 py-2 rounded-lg border border-[var(--ar-border)] text-sm cursor-pointer"
            >
              Отменить
            </button>
          )}
        </div>
      </form>

      {/* Таблица хранилищ */}
      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        {isLoading ? (
          <div className="p-6 text-sm text-[var(--ar-text-muted)]">Загрузка хранилищ...</div>
        ) : error ? (
          <div className="p-6 text-sm text-[var(--ar-danger)]">Не удалось загрузить список BlobStore</div>
        ) : (
          <table className="w-full text-sm text-left border-collapse">
            <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
              <tr>
                <th className="px-4 py-3">Название</th>
                <th className="px-4 py-3">Тип</th>
                <th className="px-4 py-3">Путь</th>
                <th className="px-4 py-3">Блобов</th>
                <th className="px-4 py-3">Занято / Свободно</th>
                <th className="px-4 py-3">Квота</th>
                <th className="px-4 py-3 text-right">Действия</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--ar-border)]">
              {stores.map((s) => (
                <tr key={s.id} className="hover:bg-[var(--ar-hover)]/40">
                  <td className="px-4 py-3 font-semibold">{s.name}</td>
                  <td className="px-4 py-3">
                    <span className="px-2 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] text-xs font-mono">
                      {s.type}
                    </span>
                  </td>
                  <td className="px-4 py-3 font-mono text-xs text-[var(--ar-text-muted)]">{s.path}</td>
                  <td className="px-4 py-3">{s.metrics?.blob_count ?? 0}</td>
                  <td className="px-4 py-3 text-xs">
                    {formatBytes(s.metrics?.total_size_bytes)} / {formatBytes(s.metrics?.available_bytes)}
                  </td>
                  <td className="px-4 py-3 text-xs">
                    {s.quota_status?.is_violation ? (
                      <span
                        className="inline-flex items-center gap-1 text-[var(--ar-warning)] font-semibold"
                        title={s.quota_status.message}
                      >
                        <AlertTriangle className="w-3.5 h-3.5" />
                        Превышена ({quotaTypeLabel(s.soft_quota?.type)}: {formatBytes(s.soft_quota?.limit)})
                      </span>
                    ) : s.soft_quota?.type ? (
                      <span>
                        {quotaTypeLabel(s.soft_quota.type)}: {formatBytes(s.soft_quota.limit)}
                      </span>
                    ) : (
                      <span className="text-[var(--ar-text-muted)]">—</span>
                    )}
                  </td>
                  <td className="px-4 py-3 text-right space-x-1">
                    <button
                      type="button"
                      onClick={() => startEdit(s)}
                      className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-primary)] cursor-pointer"
                      title="Изменить квоту"
                    >
                      <Pencil className="w-4 h-4" />
                    </button>
                    <button
                      type="button"
                      onClick={async () => {
                        const ok = await confirmAction({
                          title: 'Удаление BlobStore',
                          message: `Удалить хранилище «${s.name}» (${s.path})?`,
                        });
                        if (ok) deleteMut.mutate(s.name);
                      }}
                      className="p-1.5 rounded hover:bg-red-100 dark:hover:bg-red-950 text-[var(--ar-danger)] cursor-pointer"
                      title="Удалить хранилище"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}
