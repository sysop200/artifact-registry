import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { AlertTriangle, X } from 'lucide-react';

export interface ConfirmOptions {
  title: string;
  message: string;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
}

type ConfirmFn = (opts: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = createContext<ConfirmFn | null>(null);

export function useConfirm(): ConfirmFn {
  const fn = useContext(ConfirmContext);
  if (!fn) {
    throw new Error('useConfirm must be used inside ConfirmProvider');
  }
  return fn;
}

export function ConfirmProvider({ children }: { children: React.ReactNode }) {
  const [opts, setOpts] = useState<ConfirmOptions | null>(null);
  const resolverRef = useRef<((confirmed: boolean) => void) | null>(null);

  const settle = useCallback((confirmed: boolean) => {
    const resolve = resolverRef.current;
    resolverRef.current = null;
    setOpts(null);
    if (resolve) resolve(confirmed);
  }, []);

  const confirmAction = useCallback((nextOpts: ConfirmOptions): Promise<boolean> => {
    if (resolverRef.current) {
      resolverRef.current(false);
    }
    setOpts(nextOpts);
    return new Promise<boolean>((resolve) => {
      resolverRef.current = resolve;
    });
  }, []);

  useEffect(() => {
    if (!opts) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        settle(false);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [opts, settle]);

  return (
    <ConfirmContext.Provider value={confirmAction}>
      {children}
      {opts && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="ar-confirm-title"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => settle(false)}
        >
          <div
            className="w-full max-w-md rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] shadow-xl p-5 space-y-4"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3">
              <div className="flex items-center gap-2.5">
                <AlertTriangle
                  className={`w-5 h-5 shrink-0 ${
                    opts.danger === false ? 'text-[var(--ar-warning)]' : 'text-[var(--ar-danger)]'
                  }`}
                />
                <h3 id="ar-confirm-title" className="text-base font-bold text-[var(--ar-text)]">
                  {opts.title}
                </h3>
              </div>
              <button
                type="button"
                onClick={() => settle(false)}
                className="p-1 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-text-muted)] cursor-pointer"
                title="Закрыть"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <p className="text-sm text-[var(--ar-text-muted)] break-words">{opts.message}</p>
            <div className="flex justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={() => settle(false)}
                className="px-4 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-medium hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                {opts.cancelLabel ?? 'Отмена'}
              </button>
              <button
                type="button"
                autoFocus
                onClick={() => settle(true)}
                className={`px-4 py-2 rounded-lg text-white text-sm font-semibold cursor-pointer ${
                  opts.danger === false
                    ? 'bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)]'
                    : 'bg-[var(--ar-danger)] hover:opacity-90'
                }`}
              >
                {opts.confirmLabel ?? 'Удалить'}
              </button>
            </div>
          </div>
        </div>
      )}
    </ConfirmContext.Provider>
  );
}
