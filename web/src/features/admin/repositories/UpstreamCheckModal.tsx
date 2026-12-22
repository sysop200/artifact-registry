import { useEffect } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Loader2,
  RefreshCw,
  X,
  XCircle,
} from 'lucide-react';
import type { UpstreamCheckResult } from '../../../api/client';
import { formatBytes } from '../../../utils/format';

export function UpstreamCheckModal({
  repoName,
  loading,
  result,
  error,
  onRetry,
  onClose,
}: {
  repoName: string;
  loading: boolean;
  result: UpstreamCheckResult | null;
  error: string;
  onRetry: () => void;
  onClose: () => void;
}) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose]);

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-3xl max-h-[85vh] flex flex-col rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] shadow-xl overflow-hidden">
        <div className="flex items-center justify-between gap-3 px-5 py-4 border-b border-[var(--ar-border)] bg-[var(--ar-surface-alt)]">
          <div className="min-w-0">
            <h3 className="text-base font-bold truncate">
              Проверка доступности upstream: {repoName}
            </h3>
            <p className="text-xs text-[var(--ar-text-muted)]">
              Выполняется реальное чтение метаданных и фрагментов контента (с проверкой редиректов CDN и прокси).
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg hover:bg-[var(--ar-hover)] cursor-pointer shrink-0"
            title="Закрыть"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 overflow-y-auto space-y-4 flex-1">
          {loading && (
            <div className="flex flex-col items-center justify-center gap-2 py-10 text-sm text-[var(--ar-text-muted)]">
              <Loader2 className="w-6 h-6 animate-spin text-[var(--ar-primary)]" />
              <span>Загрузка метаданных и проверка редиректов upstream...</span>
            </div>
          )}

          {!loading && error && (
            <div className="p-3 rounded-lg border border-[var(--ar-danger)] bg-red-50/70 dark:bg-red-950/30 text-sm text-[var(--ar-danger)] flex items-start gap-2">
              <XCircle className="w-4 h-4 shrink-0 mt-0.5" />
              <span className="break-words">{error}</span>
            </div>
          )}

          {!loading && result && (
            <>
              <div
                className={`p-3.5 rounded-lg border flex flex-wrap items-center justify-between gap-2 ${
                  !result.ok
                    ? 'border-[var(--ar-danger)] bg-red-50/60 dark:bg-red-950/25'
                    : result.has_warnings
                      ? 'border-[var(--ar-warning)] bg-amber-50/60 dark:bg-amber-950/25'
                      : 'border-[var(--ar-success)] bg-green-50/60 dark:bg-green-950/25'
                }`}
              >
                <div className="flex items-center gap-2 text-sm font-semibold">
                  {!result.ok ? (
                    <XCircle className="w-4 h-4 text-[var(--ar-danger)] shrink-0" />
                  ) : result.has_warnings ? (
                    <AlertTriangle className="w-4 h-4 text-[var(--ar-warning)] shrink-0" />
                  ) : (
                    <CheckCircle2 className="w-4 h-4 text-[var(--ar-success)] shrink-0" />
                  )}
                  <span>{result.summary}</span>
                </div>
                <div className="text-xs font-mono text-[var(--ar-text-muted)]">
                  {result.format} / {result.type} · {result.duration_ms} мс
                </div>
              </div>

              <div className="text-xs text-[var(--ar-text-muted)]">
                Upstream URL: <span className="font-mono break-all text-[var(--ar-text)]">{result.remote_url}</span>
              </div>

              <div className="space-y-2.5">
                {result.steps.map((step, i) => (
                  <div
                    key={i}
                    className={`p-3 rounded-lg border text-xs space-y-1.5 ${
                      !step.ok
                        ? 'border-[var(--ar-danger)]/60 bg-[var(--ar-bg)]'
                        : step.warning
                          ? 'border-[var(--ar-warning)]/60 bg-[var(--ar-bg)]'
                          : 'border-[var(--ar-border)] bg-[var(--ar-bg)]'
                    }`}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-2 font-semibold min-w-0">
                        {!step.ok ? (
                          <XCircle className="w-3.5 h-3.5 text-[var(--ar-danger)] shrink-0" />
                        ) : step.warning ? (
                          <AlertTriangle className="w-3.5 h-3.5 text-[var(--ar-warning)] shrink-0" />
                        ) : (
                          <CheckCircle2 className="w-3.5 h-3.5 text-[var(--ar-success)] shrink-0" />
                        )}
                        <span className="truncate">{step.label}</span>
                      </div>
                      <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] shrink-0">
                        {step.status_code ? (
                          <span
                            className={`px-1.5 py-0.5 rounded font-semibold ${
                              step.status_code >= 200 && step.status_code < 300
                                ? 'bg-green-100 text-green-800 dark:bg-green-950 dark:text-green-300'
                                : 'bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-300'
                            }`}
                          >
                            HTTP {step.status_code}
                          </span>
                        ) : null}
                        <span className="text-[var(--ar-text-muted)]">
                          {formatBytes(step.bytes_read)}
                        </span>
                        <span className="text-[var(--ar-text-muted)]">{step.duration_ms} мс</span>
                      </div>
                    </div>

                    <div className="font-mono text-[11px] text-[var(--ar-text-muted)] break-all">
                      {step.url}
                    </div>

                    {step.redirects && step.redirects.length > 0 && (
                      <div className="pl-2 border-l-2 border-[var(--ar-primary)]/40 space-y-0.5">
                        {step.redirects.map((redir, ri) => (
                          <div
                            key={ri}
                            className="flex items-start gap-1 font-mono text-[11px] text-[var(--ar-text-muted)] break-all"
                          >
                            <ArrowRight className="w-3 h-3 mt-0.5 shrink-0 text-[var(--ar-primary)]" />
                            <span>{redir}</span>
                          </div>
                        ))}
                      </div>
                    )}

                    {step.error && (
                      <div className="text-[var(--ar-danger)] font-medium break-words">
                        Ошибка: {step.error}
                      </div>
                    )}
                    {step.detail && (
                      <div className="text-[var(--ar-text-muted)] break-words">
                        {step.detail}
                      </div>
                    )}
                    {step.content_type && (
                      <div className="text-[11px] text-[var(--ar-text-muted)]">
                        Content-Type: <span className="font-mono">{step.content_type}</span>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </>
          )}
        </div>

        <div className="flex items-center justify-end gap-2 px-5 py-3 border-t border-[var(--ar-border)] bg-[var(--ar-surface-alt)]">
          <button
            type="button"
            disabled={loading}
            onClick={onRetry}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] hover:bg-[var(--ar-hover)] text-xs font-semibold cursor-pointer disabled:opacity-50"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            <span>Повторить проверку</span>
          </button>
          <button
            type="button"
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-lg bg-[var(--ar-primary)] text-white text-xs font-semibold cursor-pointer hover:opacity-90"
          >
            Закрыть
          </button>
        </div>
      </div>
    </div>
  );
}
