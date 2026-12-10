import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Plus, Trash2, Webhook } from 'lucide-react';
import { api } from '../../../api/client';
import { useConfirm } from '../../../components/ConfirmDialog';

export function WebhooksPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: hooks = [] } = useQuery({
    queryKey: ['webhooks'],
    queryFn: ({ signal }) => api.listWebhooks(signal),
  });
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
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await confirmAction({
                        title: 'Удаление вебхука',
                        message: `Удалить вебхук «${h.name}» (${h.url})?`,
                      });
                      if (ok) delMut.mutate(h.id);
                    }}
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
    </div>
  );
}
