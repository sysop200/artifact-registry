import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, HardDrive, Plus, Trash2 } from 'lucide-react';
import { api, ApiError } from '../../api/client';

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

export function BlobStoresPage() {
  const qc = useQueryClient();
  const { data: stores = [], isLoading, error } = useQuery({
    queryKey: ['blobstores'],
    queryFn: api.listBlobStores,
  });

  const [name, setName] = useState('');
  const [path, setPath] = useState('');
  const [quotaType, setQuotaType] = useState('');
  const [quotaMB, setQuotaMB] = useState('');
  const [formErr, setFormErr] = useState('');

  const createMut = useMutation({
    mutationFn: () =>
      api.createBlobStore({
        name,
        path: path || undefined,
        soft_quota: quotaType
          ? { type: quotaType, limit: Math.max(0, Number(quotaMB) || 0) * 1024 * 1024 }
          : {},
      }),
    onSuccess: () => {
      setName('');
      setPath('');
      setQuotaType('');
      setQuotaMB('');
      setFormErr('');
      qc.invalidateQueries({ queryKey: ['blobstores'] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка создания хранилища'),
  });

  const deleteMut = useMutation({
    mutationFn: (storeName: string) => api.deleteBlobStore(storeName),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['blobstores'] }),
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

      {/* Форма создания */}
      <form
        onSubmit={(e) => {
          e.preventDefault();
          setFormErr('');
          createMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4"
      >
        <h2 className="text-sm font-semibold">Создать файловое хранилище</h2>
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
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="например: docker-local"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            />
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Путь на диске (опционально)</label>
            <input
              value={path}
              onChange={(e) => setPath(e.target.value)}
              placeholder="./data/blobs/<name>"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            />
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Мягкая квота</label>
            <select
              value={quotaType}
              onChange={(e) => setQuotaType(e.target.value)}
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
              min={0}
              disabled={!quotaType}
              value={quotaMB}
              onChange={(e) => setQuotaMB(e.target.value)}
              placeholder="10240"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-50"
            />
          </div>
        </div>
        <button
          type="submit"
          disabled={createMut.isPending}
          className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer"
        >
          <Plus className="w-4 h-4" />
          <span>Создать хранилище</span>
        </button>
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
                      <span className="inline-flex items-center gap-1 text-[var(--ar-warning)] font-semibold">
                        <AlertTriangle className="w-3.5 h-3.5" />
                        Превышена
                      </span>
                    ) : s.soft_quota?.type ? (
                      <span>{formatBytes(s.soft_quota.limit)}</span>
                    ) : (
                      <span className="text-[var(--ar-text-muted)]">—</span>
                    )}
                  </td>
                  <td className="px-4 py-3 text-right">
                    <button
                      type="button"
                      onClick={() => deleteMut.mutate(s.name)}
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
