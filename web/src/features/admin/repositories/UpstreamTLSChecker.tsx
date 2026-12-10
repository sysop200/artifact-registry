import React, { useEffect, useRef, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Check, Plus, ShieldAlert, ShieldCheck } from 'lucide-react';
import { api, ApiError, type TLSCheckResult } from '../../../api/client';

export function UpstreamTLSChecker({
  remoteURL,
  repoName,
  canImportSSL,
}: {
  remoteURL: string;
  repoName: string;
  canImportSSL: boolean;
}) {
  const qc = useQueryClient();
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const [result, setResult] = useState<TLSCheckResult | null>(null);
  const [checkErr, setCheckErr] = useState('');
  const [importMsg, setImportMsg] = useState('');

  const trimmed = remoteURL.trim();
  const isHTTPS = /^https:\/\//i.test(trimmed);

  useEffect(() => {
    setResult(null);
    setCheckErr('');
    setImportMsg('');
  }, [trimmed]);

  const checkMut = useMutation({
    mutationFn: () => api.checkTLS(trimmed),
    onSuccess: (res) => {
      if (!mountedRef.current) return;
      setResult(res);
      setCheckErr('');
    },
    onError: (e) => {
      if (!mountedRef.current) return;
      setResult(null);
      setCheckErr(e instanceof ApiError ? e.message : 'Ошибка проверки TLS');
    },
  });

  const importMut = useMutation({
    mutationFn: (pemPayload?: string) =>
      api.addSSLCert(
        pemPayload
          ? {
              pem: pemPayload,
              source_type: 'repository_check',
              source_target: `${repoName.trim() || 'репозиторий'} (${result?.host_port || trimmed})`,
              note: `Репозиторий ${repoName.trim() || result?.host_port || trimmed}`,
            }
          : {
              host_port: trimmed,
              source_type: 'repository_check',
              source_target: `${repoName.trim() || 'репозиторий'} (${result?.host_port || trimmed})`,
              note: `Репозиторий ${repoName.trim() || result?.host_port || trimmed}`,
            }
      ),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['ssl-certs'] });
      if (!mountedRef.current) return;
      setImportMsg('Сертификат добавлен в TrustStore. Повторная проверка TLS...');
      checkMut.mutate();
    },
    onError: (e) => {
      if (!mountedRef.current) return;
      setCheckErr(e instanceof ApiError ? e.message : 'Не удалось добавить сертификат');
    },
  });

  if (!isHTTPS) {
    return null;
  }

  const missingChain = (result?.chain ?? []).filter((c) => !c.in_truststore);
  const missingCAs = missingChain.filter((c) => c.is_ca);

  return (
    <div className="mt-2 space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          disabled={checkMut.isPending}
          onClick={() => {
            setImportMsg('');
            checkMut.mutate();
          }}
          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] hover:bg-[var(--ar-hover)] text-xs font-medium cursor-pointer disabled:opacity-60"
        >
          <ShieldCheck className="w-3.5 h-3.5 text-[var(--ar-primary)]" />
          <span>{checkMut.isPending ? 'Проверка цепочки TLS...' : 'Проверить цепочку TLS'}</span>
        </button>
        {result && (
          <span
            className={`text-xs font-medium inline-flex items-center gap-1 ${
              result.trusted ? 'text-[var(--ar-success)]' : 'text-[var(--ar-warning)]'
            }`}
          >
            {result.trusted ? (
              <>
                <Check className="w-3.5 h-3.5" />
                <span>
                  Цепочка доверена{result.via_proxy ? ` (через прокси ${result.via_proxy})` : ' (напрямую)'}
                </span>
              </>
            ) : (
              <>
                <ShieldAlert className="w-3.5 h-3.5" />
                <span>
                  Сертификат не доверен{result.via_proxy ? ` (через прокси ${result.via_proxy})` : ''}
                </span>
              </>
            )}
          </span>
        )}
      </div>

      {checkErr && (
        <div className="p-2.5 rounded-lg border border-[var(--ar-danger)] bg-[var(--ar-surface)] text-xs text-[var(--ar-danger)]">
          {checkErr}
        </div>
      )}
      {importMsg && (
        <div className="p-2 rounded-lg border border-[var(--ar-primary)] bg-[var(--ar-surface)] text-xs text-[var(--ar-primary)]">
          {importMsg}
        </div>
      )}

      {result && !result.trusted && (
        <div className="p-3 rounded-lg border border-[var(--ar-warning)] bg-[var(--ar-surface)] space-y-2 text-xs">
          {result.error && (
            <div className="text-[var(--ar-danger)] font-mono break-all">Причина: {result.error}</div>
          )}
          {result.chain.length > 0 ? (
            <>
              <div className="font-semibold">Полученная цепочка сертификатов ({result.host_port}):</div>
              <div className="space-y-1.5">
                {result.chain.map((cert) => (
                  <div
                    key={cert.fingerprint_sha256}
                    className="p-2 rounded border border-[var(--ar-border)] bg-[var(--ar-bg)] flex flex-wrap items-center justify-between gap-2"
                  >
                    <div className="space-y-0.5 min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="px-1.5 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] text-[10px] font-bold uppercase">
                          {cert.role}
                        </span>
                        <span className="font-semibold break-all">{cert.subject}</span>
                      </div>
                      <div className="text-[var(--ar-text-muted)] break-all">
                        Издатель: {cert.issuer} · До:{' '}
                        {cert.not_after ? new Date(cert.not_after).toLocaleDateString('ru-RU') : '—'}
                      </div>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      {cert.in_truststore ? (
                        <span className="text-[var(--ar-success)] font-semibold">В TrustStore</span>
                      ) : (
                        <>
                          <span className="text-[var(--ar-warning)]">Отсутствует</span>
                          {canImportSSL && (
                            <button
                              type="button"
                              disabled={importMut.isPending}
                              onClick={() => importMut.mutate(cert.pem)}
                              className="px-2 py-1 rounded bg-[var(--ar-primary)] text-white text-[11px] font-semibold cursor-pointer disabled:opacity-60"
                            >
                              Добавить
                            </button>
                          )}
                        </>
                      )}
                    </div>
                  </div>
                ))}
              </div>
              {canImportSSL && missingChain.length > 0 && (
                <div className="pt-1 flex flex-wrap gap-2">
                  <button
                    type="button"
                    disabled={importMut.isPending}
                    onClick={() => importMut.mutate(undefined)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[var(--ar-primary)] text-white text-xs font-semibold cursor-pointer disabled:opacity-60"
                  >
                    <Plus className="w-3.5 h-3.5" />
                    <span>
                      {missingCAs.length > 0
                        ? `Добавить CA из цепочки в TrustStore (${missingCAs.length})`
                        : 'Добавить сертификат сервера в TrustStore'}
                    </span>
                  </button>
                </div>
              )}
              {!canImportSSL && (
                <div className="text-[var(--ar-text-muted)]">
                  Обратитесь к администратору безопасности для добавления недостающего CA-сертификата в SSL TrustStore.
                </div>
              )}
            </>
          ) : (
            <div className="text-[var(--ar-text-muted)]">
              Цепочка сертификатов не получена (проверьте доступность хоста, настройки HTTP-прокси и Anti-SSRF whitelist).
            </div>
          )}
        </div>
      )}
    </div>
  );
}
