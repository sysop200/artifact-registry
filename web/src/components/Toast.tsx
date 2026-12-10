import React, { useEffect, useState } from 'react';
import { AlertCircle, CheckCircle2, X } from 'lucide-react';

export interface ToastItem {
  id: number;
  kind: 'error' | 'success';
  message: string;
}

type Listener = (items: ToastItem[]) => void;

let nextId = 1;
let toasts: ToastItem[] = [];
const listeners = new Set<Listener>();

function emit() {
  const snapshot = [...toasts];
  listeners.forEach((fn) => fn(snapshot));
}

export function dismissToast(id: number) {
  toasts = toasts.filter((t) => t.id !== id);
  emit();
}

function pushToast(kind: ToastItem['kind'], message: string) {
  const clean = message.trim() || (kind === 'error' ? 'Произошла ошибка' : 'Выполнено');
  // Избегаем дублирования одинакового активного уведомления подряд
  if (toasts.some((t) => t.kind === kind && t.message === clean)) {
    return;
  }
  const id = nextId++;
  toasts = [...toasts.slice(-4), { id, kind, message: clean }];
  emit();
  window.setTimeout(() => dismissToast(id), 6000);
}

export function notifyError(message: string) {
  pushToast('error', message);
}

export function notifySuccess(message: string) {
  pushToast('success', message);
}

export function ToastContainer() {
  const [items, setItems] = useState<ToastItem[]>(() => [...toasts]);

  useEffect(() => {
    listeners.add(setItems);
    return () => {
      listeners.delete(setItems);
    };
  }, []);

  if (items.length === 0) return null;

  return (
    <div
      aria-live="polite"
      className="fixed bottom-4 right-4 z-50 flex flex-col gap-2 max-w-md w-[calc(100vw-2rem)] pointer-events-none"
    >
      {items.map((t) => {
        const isErr = t.kind === 'error';
        return (
          <div
            key={t.id}
            role={isErr ? 'alert' : 'status'}
            className={`pointer-events-auto flex items-start gap-2.5 p-3.5 rounded-xl border shadow-lg bg-[var(--ar-surface)] text-sm ${
              isErr ? 'border-[var(--ar-danger)] text-[var(--ar-danger)]' : 'border-[var(--ar-success)] text-[var(--ar-success)]'
            }`}
          >
            {isErr ? <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" /> : <CheckCircle2 className="w-4 h-4 shrink-0 mt-0.5" />}
            <span className="flex-1 text-[var(--ar-text)] break-words">{t.message}</span>
            <button
              type="button"
              onClick={() => dismissToast(t.id)}
              title="Закрыть"
              className="p-0.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-text-muted)] cursor-pointer shrink-0"
            >
              <X className="w-4 h-4" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
