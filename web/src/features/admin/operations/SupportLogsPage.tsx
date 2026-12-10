import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import { Archive, FileText, RefreshCw, ScrollText } from 'lucide-react';
import { api } from '../../../api/client';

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
                  <span className="text-[var(--ar-text-muted)]">{new Date(l.time).toLocaleString('ru-RU')}</span>{' '}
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
