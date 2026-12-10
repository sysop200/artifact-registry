import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { FileText, Pencil, Plus, Save, ShieldAlert, Trash2, X } from 'lucide-react';
import { api, ApiError } from '../../../api/client';
import { useConfirm } from '../../../components/ConfirmDialog';

function sslSourceLabel(sourceType?: string): string {
  switch (sourceType) {
    case 'network_import':
      return 'Импорт по сети';
    case 'repository_check':
      return 'Проверка репозитория';
    default:
      return 'PEM вручную';
  }
}

export function SSLCertificatesPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: certs = [] } = useQuery({
    queryKey: ['ssl-certs'],
    queryFn: ({ signal }) => api.listSSLCerts(signal),
  });
  const [hostPort, setHostPort] = useState('');
  const [note, setNote] = useState('');
  const [pem, setPem] = useState('');
  const [err, setErr] = useState('');
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingNote, setEditingNote] = useState('');
  const [viewingPemId, setViewingPemId] = useState<string | null>(null);

  const addMut = useMutation({
    mutationFn: () =>
      api.addSSLCert(
        hostPort.trim()
          ? {
              host_port: hostPort.trim(),
              source_type: 'network_import',
              note: note.trim() || undefined,
            }
          : {
              pem,
              source_type: 'manual_pem',
              note: note.trim() || undefined,
            }
      ),
    onSuccess: () => {
      setHostPort('');
      setNote('');
      setPem('');
      setErr('');
      qc.invalidateQueries({ queryKey: ['ssl-certs'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка импорта сертификата'),
  });
  const noteMut = useMutation({
    mutationFn: ({ id, nextNote }: { id: string; nextNote: string }) => api.updateSSLCertNote(id, nextNote),
    onSuccess: () => {
      setEditingId(null);
      setEditingNote('');
      qc.invalidateQueries({ queryKey: ['ssl-certs'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка обновления примечания'),
  });
  const delMut = useMutation({
    mutationFn: api.deleteSSLCert,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['ssl-certs'] }),
  });

  const viewingCert = certs.find((c) => c.id === viewingPemId);

  return (
    <div className="max-w-7xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <ShieldAlert className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>SSL TrustStore (Доверенные сертификаты)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Пользовательские корневые и корпоративные TLS-сертификаты для исходящих соединений (Proxy, Mirroring, Webhooks, SMTP).
        </p>
      </div>
      <form onSubmit={(e) => { e.preventDefault(); setErr(''); addMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input
            value={hostPort}
            onChange={(e) => setHostPort(e.target.value)}
            placeholder="Импорт по сети: host:443 или https://registry.npmjs.org (опционально)"
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono"
          />
          <input
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="Примечание / назначение (напр.: Корпоративный прокси Sub-CA)"
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
          />
        </div>
        <textarea rows={4} value={pem} onChange={(e) => setPem(e.target.value)} placeholder="Или вставьте PEM (поддерживается цепочка из нескольких сертификатов): -----BEGIN CERTIFICATE-----" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs font-mono" />
        <button type="submit" disabled={addMut.isPending} className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60">
          <Plus className="w-4 h-4" /> Добавить сертификат
        </button>
      </form>
      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Сертификат и роль</th>
              <th className="px-4 py-3">Источник и примечание</th>
              <th className="px-4 py-3">SHA-256</th>
              <th className="px-4 py-3">Действителен до</th>
              <th className="px-4 py-3 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {certs.map((c) => {
              const role = c.role || (c.is_ca ? 'CA' : 'Leaf');
              const sans = c.dns_names ?? [];
              const isEditing = editingId === c.id;
              return (
                <tr key={c.id} className="align-top hover:bg-[var(--ar-hover)]/30">
                  <td className="px-4 py-3 text-xs space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span
                        className={`px-1.5 py-0.5 rounded text-[10px] font-bold uppercase ${
                          c.is_ca
                            ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)]'
                            : 'bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] border border-[var(--ar-border)]'
                        }`}
                      >
                        {role}
                      </span>
                      <span className="font-semibold break-all">{c.subject}</span>
                    </div>
                    <div className="text-[var(--ar-text-muted)] break-all">Издатель: {c.issuer}</div>
                    {sans.length > 0 && (
                      <div className="flex flex-wrap gap-1 pt-0.5">
                        {sans.slice(0, 3).map((d) => (
                          <span key={d} className="px-1.5 py-0.5 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)] font-mono text-[10px]">
                            {d}
                          </span>
                        ))}
                        {sans.length > 3 && (
                          <span className="text-[10px] text-[var(--ar-text-muted)]" title={sans.join(', ')}>
                            +{sans.length - 3}
                          </span>
                        )}
                      </div>
                    )}
                  </td>
                  <td className="px-4 py-3 text-xs space-y-1 min-w-[230px]">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="px-1.5 py-0.5 rounded border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-[10px] font-medium">
                        {sslSourceLabel(c.source_type)}
                      </span>
                      {c.created_by && (
                        <span className="text-[11px] text-[var(--ar-text-muted)]">({c.created_by})</span>
                      )}
                    </div>
                    {c.source_target && (
                      <div className="font-mono text-[11px] text-[var(--ar-primary)] break-all">
                        {c.source_target}
                      </div>
                    )}
                    {isEditing ? (
                      <div className="flex items-center gap-1 pt-1">
                        <input
                          value={editingNote}
                          onChange={(e) => setEditingNote(e.target.value)}
                          placeholder="Примечание..."
                          className="flex-1 px-2 py-1 rounded border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs"
                        />
                        <button
                          type="button"
                          onClick={() => noteMut.mutate({ id: c.id, nextNote: editingNote })}
                          title="Сохранить примечание"
                          className="p-1 text-[var(--ar-success)] cursor-pointer"
                        >
                          <Save className="w-3.5 h-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => setEditingId(null)}
                          title="Отмена"
                          className="p-1 text-[var(--ar-text-muted)] cursor-pointer"
                        >
                          <X className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    ) : (
                      <div className="flex items-center gap-1 text-[var(--ar-text-muted)]">
                        <span>{c.note || 'Без примечания'}</span>
                        <button
                          type="button"
                          onClick={() => {
                            setEditingId(c.id);
                            setEditingNote(c.note || '');
                          }}
                          title="Редактировать примечание"
                          className="p-0.5 text-[var(--ar-primary)] cursor-pointer"
                        >
                          <Pencil className="w-3 h-3" />
                        </button>
                      </div>
                    )}
                  </td>
                  <td className="px-4 py-3 font-mono text-xs whitespace-nowrap" title={c.fingerprint_sha256}>
                    {c.fingerprint_sha256.slice(0, 16)}…
                  </td>
                  <td className="px-4 py-3 text-xs whitespace-nowrap">
                    {c.not_after ? new Date(c.not_after).toLocaleDateString('ru-RU') : '—'}
                  </td>
                  <td className="px-4 py-3 text-right whitespace-nowrap space-x-1">
                    <button
                      type="button"
                      onClick={() => setViewingPemId(viewingPemId === c.id ? null : c.id)}
                      title="Показать PEM"
                      className="p-1.5 text-[var(--ar-primary)] cursor-pointer"
                    >
                      <FileText className="w-4 h-4" />
                    </button>
                    <button
                      type="button"
                      onClick={async () => {
                        const ok = await confirmAction({
                          title: 'Удаление SSL-сертификата',
                          message: `Удалить сертификат «${c.subject}» из TrustStore?`,
                        });
                        if (ok) delMut.mutate(c.id);
                      }}
                      title="Удалить сертификат"
                      className="p-1.5 text-[var(--ar-danger)] cursor-pointer"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {viewingCert && (
        <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-2">
          <div className="flex items-center justify-between text-xs font-semibold">
            <span>PEM сертификата: {viewingCert.subject}</span>
            <button type="button" onClick={() => setViewingPemId(null)} className="text-[var(--ar-text-muted)] cursor-pointer">
              Закрыть
            </button>
          </div>
          <pre className="p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs font-mono overflow-x-auto">
            {viewingCert.pem}
          </pre>
        </div>
      )}
    </div>
  );
}
