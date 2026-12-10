import React from 'react';
import { CloudDownload, Gauge, Play, Square, X } from 'lucide-react';
import type { MirrorDryRunResult, MirrorSyncRun, RepositoryRecord } from '../../../api/client';
import { formatBytes } from '../../../utils/format';

export function MirrorSyncPanel({
  repo,
  canEdit,
  mirrorRuns,
  dryRunResult,
  onClearDryRun,
  onDryRun,
  dryRunPending,
  onSync,
  syncPending,
  onStop,
  stopPending,
}: {
  repo: RepositoryRecord;
  canEdit: boolean;
  mirrorRuns: MirrorSyncRun[];
  dryRunResult: MirrorDryRunResult | null;
  onClearDryRun: () => void;
  onDryRun: (name: string) => void;
  dryRunPending: boolean;
  onSync: (name: string) => void;
  syncPending: boolean;
  onStop: (name: string) => void;
  stopPending: boolean;
}) {
  const activeRun = mirrorRuns.find((r) => r.active || r.status === 'running');
  const pct =
    activeRun && activeRun.to_download > 0
      ? Math.min(100, Math.round((activeRun.downloaded / activeRun.to_download) * 100))
      : activeRun && activeRun.phase === 'rebuilding_index'
      ? 98
      : 0;

  return (
    <div className="p-4 rounded-xl bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2 text-sm font-semibold">
          <CloudDownload className="w-4 h-4 text-[var(--ar-primary)]" />
          <span>Управление зеркалированием (Mirror Sync)</span>
        </div>
        {canEdit && (
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={dryRunPending || Boolean(activeRun)}
              onClick={() => onDryRun(repo.name)}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] hover:bg-[var(--ar-hover)] text-xs font-semibold cursor-pointer disabled:opacity-50"
            >
              <Gauge className="w-3.5 h-3.5 text-[var(--ar-primary)]" />
              <span>{dryRunPending ? 'Оценка...' : 'Оценить объём (Dry-Run)'}</span>
            </button>
            {!activeRun ? (
              <button
                type="button"
                disabled={syncPending}
                onClick={() => onSync(repo.name)}
                className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-xs font-semibold cursor-pointer disabled:opacity-50"
              >
                <Play className="w-3.5 h-3.5" />
                <span>{syncPending ? 'Запуск...' : 'Синхронизировать зеркало'}</span>
              </button>
            ) : (
              <button
                type="button"
                disabled={stopPending}
                onClick={() => onStop(repo.name)}
                className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-[var(--ar-danger)] text-white text-xs font-semibold cursor-pointer disabled:opacity-50"
              >
                <Square className="w-3.5 h-3.5" />
                <span>Остановить</span>
              </button>
            )}
          </div>
        )}
      </div>

      {/* Live прогресс-бар активной синхронизации */}
      {activeRun && (
        <div className="p-3.5 rounded-lg bg-[var(--ar-surface)] border border-[var(--ar-primary)] space-y-2 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-semibold text-[var(--ar-primary)]">
              Выполняется синхронизация · фаза: <code className="font-mono">{activeRun.phase}</code>
            </span>
            <span className="font-mono text-[var(--ar-text-muted)]">
              {activeRun.downloaded} / {activeRun.to_download} пакетов ({pct}%) ·{' '}
              {formatBytes(activeRun.downloaded_bytes)} / {formatBytes(activeRun.total_bytes)}
              {activeRun.bytes_per_sec ? ` · ${formatBytes(activeRun.bytes_per_sec)}/с` : ''}
            </span>
          </div>
          <div className="w-full h-2.5 rounded-full bg-[var(--ar-bg)] overflow-hidden border border-[var(--ar-border)]">
            <div
              className="h-full bg-[var(--ar-primary)] transition-all duration-300"
              style={{ width: `${Math.max(4, pct)}%` }}
            />
          </div>
          <div className="flex flex-wrap gap-4 text-[var(--ar-text-muted)]">
            <span>Всего в индексе: {activeRun.total_packages}</span>
            <span>Уже в кэше: {activeRun.skipped}</span>
            <span>Удалено (prune): {activeRun.pruned}</span>
            {activeRun.failed_count > 0 && (
              <span className="text-[var(--ar-danger)] font-semibold">
                Ошибок: {activeRun.failed_count}
              </span>
            )}
          </div>
        </div>
      )}

      {/* Результат Dry-Run оценки */}
      {dryRunResult && dryRunResult.repository_name === repo.name && (
        <div className="p-3.5 rounded-lg bg-[var(--ar-surface)] border border-[var(--ar-border)] space-y-2.5 text-xs">
          <div className="flex items-center justify-between">
            <span className="font-semibold">Результат оценки объёма (Dry-Run)</span>
            <button
              type="button"
              onClick={onClearDryRun}
              className="text-[var(--ar-text-muted)] hover:text-[var(--ar-text)] cursor-pointer"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
            <div className="p-2 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)]">
              <div className="text-[var(--ar-text-muted)]">В upstream / после фильтров</div>
              <div className="font-semibold mt-0.5">
                {dryRunResult.total_upstream_packages} / {dryRunResult.matching_packages}
              </div>
            </div>
            <div className="p-2 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)]">
              <div className="text-[var(--ar-text-muted)]">К загрузке</div>
              <div className="font-semibold mt-0.5 text-[var(--ar-primary)]">
                {dryRunResult.to_download_count} ({formatBytes(dryRunResult.to_download_bytes)})
              </div>
            </div>
            <div className="p-2 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)]">
              <div className="text-[var(--ar-text-muted)]">Уже локально / к удалению</div>
              <div className="font-semibold mt-0.5">
                {dryRunResult.already_cached_count} / {dryRunResult.to_prune_count}
              </div>
            </div>
            <div className="p-2 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)]">
              <div className="text-[var(--ar-text-muted)]">Свободно на BlobStore</div>
              <div
                className={`font-semibold mt-0.5 ${
                  dryRunResult.enough_space ? 'text-[var(--ar-success)]' : 'text-[var(--ar-danger)]'
                }`}
              >
                {formatBytes(dryRunResult.available_bytes)} ({dryRunResult.enough_space ? 'OK' : 'Мало места'})
              </div>
            </div>
          </div>
          {dryRunResult.warning && (
            <div className="p-2 rounded border border-[var(--ar-danger)] text-[var(--ar-danger)] font-medium">
              {dryRunResult.warning}
            </div>
          )}
          {dryRunResult.sample_to_download && dryRunResult.sample_to_download.length > 0 && (
            <div className="space-y-1">
              <div className="text-[var(--ar-text-muted)]">Примеры пакетов к загрузке:</div>
              <div className="max-h-24 overflow-y-auto p-2 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)] font-mono text-[11px] space-y-0.5">
                {dryRunResult.sample_to_download.map((sp) => (
                  <div key={sp} className="truncate">
                    {sp}
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}

      {/* История синхронизаций */}
      {mirrorRuns.length > 0 && (
        <div className="space-y-1.5">
          <div className="text-xs font-semibold uppercase text-[var(--ar-text-muted)]">
            История запусков синхронизации
          </div>
          <div className="rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] max-h-52 overflow-auto">
            <table className="w-full text-xs text-left border-collapse">
              <thead className="bg-[var(--ar-bg)] text-[var(--ar-text-muted)] uppercase border-b border-[var(--ar-border)] sticky top-0">
                <tr>
                  <th className="px-3 py-2">Старт</th>
                  <th className="px-3 py-2">Режим</th>
                  <th className="px-3 py-2">Статус</th>
                  <th className="px-3 py-2">Скачано / Кэш / Prune</th>
                  <th className="px-3 py-2">Объём</th>
                  <th className="px-3 py-2">Сообщение</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--ar-border)]">
                {mirrorRuns.map((run) => (
                  <tr key={run.id}>
                    <td className="px-3 py-1.5 font-mono whitespace-nowrap">
                      {new Date(run.started_at).toLocaleString('ru-RU')}
                    </td>
                    <td className="px-3 py-1.5 font-mono">
                      {run.mode} ({run.trigger})
                    </td>
                    <td className="px-3 py-1.5">
                      <span
                        className={`font-semibold ${
                          run.status === 'completed'
                            ? 'text-[var(--ar-success)]'
                            : run.status === 'running'
                            ? 'text-[var(--ar-primary)]'
                            : run.status === 'cancelled'
                            ? 'text-[var(--ar-warning)]'
                            : 'text-[var(--ar-danger)]'
                        }`}
                      >
                        {run.status}
                      </span>
                    </td>
                    <td className="px-3 py-1.5 font-mono whitespace-nowrap">
                      {run.downloaded} / {run.skipped} / {run.pruned}
                      {run.failed_count > 0 ? ` (ош: ${run.failed_count})` : ''}
                    </td>
                    <td className="px-3 py-1.5 font-mono whitespace-nowrap">
                      {formatBytes(run.mode === 'dry_run' ? run.total_bytes : run.downloaded_bytes)}
                    </td>
                    <td className="px-3 py-1.5 text-[var(--ar-text-muted)] max-w-xs truncate" title={run.error_message}>
                      {run.error_message || '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
