import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Lock } from 'lucide-react';
import { api } from '../../../api/client';

export function ReadOnlyPage() {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: ['read-only'],
    queryFn: ({ signal }) => api.getReadOnly(signal),
  });
  const [reason, setReason] = useState('Плановое резервное копирование');

  const mut = useMutation({
    mutationFn: (frozen: boolean) => api.setReadOnly(frozen, reason),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['read-only'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
  });

  const frozen = data?.frozen ?? false;

  return (
    <div className="max-w-2xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <Lock className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Режим обслуживания системы</span>
      </h1>
      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        <p className="text-sm text-[var(--ar-text-muted)]">
          Текущий статус:{' '}
          <strong className={frozen ? 'text-[var(--ar-warning)]' : 'text-[var(--ar-success)]'}>
            {frozen ? 'ВКЛЮЧЁН (только чтение, запись заблокирована)' : 'Штатный режим (чтение и запись)'}
          </strong>
        </p>
        <input
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          placeholder="Причина перевода в режим обслуживания"
          className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
        />
        <button
          type="button"
          onClick={() => mut.mutate(!frozen)}
          className={`px-4 py-2 rounded-lg text-white text-sm font-semibold cursor-pointer ${
            frozen ? 'bg-[var(--ar-success)]' : 'bg-[var(--ar-warning)]'
          }`}
        >
          {frozen ? 'Отключить режим обслуживания' : 'Включить режим обслуживания системы'}
        </button>
      </div>
    </div>
  );
}
