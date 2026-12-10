import React, { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Globe } from 'lucide-react';
import { api, ApiError } from '../../../api/client';

export function HTTPProxyPage() {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: ['http-proxy'],
    queryFn: ({ signal }) => api.getHTTPProxy(signal),
  });
  const [enabled, setEnabled] = useState(false);
  const [httpProxy, setHttpProxy] = useState('');
  const [httpsProxy, setHttpsProxy] = useState('');
  const [nonProxy, setNonProxy] = useState('');
  const [allowCIDRs, setAllowCIDRs] = useState('');
  const [timeoutSec, setTimeoutSec] = useState('60');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const syncedRef = useRef(false);

  useEffect(() => {
    if (data && !syncedRef.current) {
      syncedRef.current = true;
      setEnabled(data.enabled);
      setHttpProxy(data.http_proxy_url ?? '');
      setHttpsProxy(data.https_proxy_url ?? '');
      setNonProxy((data.non_proxy_hosts ?? []).join(', '));
      setAllowCIDRs((data.allow_private_cidrs ?? []).join('\n'));
      setTimeoutSec(String(data.timeout_sec ?? 60));
    }
  }, [data]);

  const saveMut = useMutation({
    mutationFn: () => api.saveHTTPProxy({
      enabled,
      http_proxy_url: httpProxy,
      https_proxy_url: httpsProxy,
      non_proxy_hosts: nonProxy.split(/[,\n]/).map((s) => s.trim()).filter(Boolean),
      allow_private_cidrs: allowCIDRs.split(/[,\n]/).map((s) => s.trim()).filter(Boolean),
      timeout_sec: Number(timeoutSec) || 60,
    }),
    onSuccess: (saved) => {
      setErr('');
      setMsg('Настройки исходящих HTTP-соединений и Anti-SSRF whitelist сохранены и применены без перезапуска.');
      qc.setQueryData(['http-proxy'], saved);
    },
    onError: (e) => {
      setMsg('');
      setErr(e instanceof ApiError ? e.message : 'Ошибка сохранения настроек');
    },
  });

  const staticCIDRs = data?.config_allow_private_cidrs ?? [];
  const envHttp = data?.env_http_proxy ?? '';
  const envHttps = data?.env_https_proxy ?? '';
  const envNoProxy = data?.env_no_proxy ?? '';
  const hasEnvProxy = Boolean(envHttp || envHttps || envNoProxy);

  const applyEnvProxy = () => {
    setEnabled(true);
    if (envHttp) setHttpProxy(envHttp);
    if (envHttps) {
      setHttpsProxy(envHttps);
    } else if (envHttp) {
      setHttpsProxy((prev) => prev || envHttp);
    }
    if (envNoProxy) setNonProxy(envNoProxy);
  };

  return (
    <div className="max-w-3xl space-y-5">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2"><Globe className="w-5 h-5 text-[var(--ar-primary)]" /><span>Исходящий HTTP/HTTPS Прокси и Anti-SSRF</span></h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Настройка корпоративного исходящего прокси и белого списка приватных IP/CIDR для проксирования, зеркалирования и импорта SSL-сертификатов.
        </p>
      </div>

      <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] space-y-2 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-semibold text-sm">Системный прокси из окружения процесса (ENV)</span>
          {hasEnvProxy && (
            <button
              type="button"
              onClick={applyEnvProxy}
              className="px-2.5 py-1 rounded-md border border-[var(--ar-primary)] text-[var(--ar-primary)] bg-[var(--ar-surface)] font-semibold cursor-pointer hover:bg-[var(--ar-primary-soft)]"
            >
              Подставить в поля ниже
            </button>
          )}
        </div>
        {hasEnvProxy ? (
          <div className="grid grid-cols-1 gap-1 font-mono text-[var(--ar-text)]">
            <div>HTTP_PROXY: {envHttp || '—'}</div>
            <div>HTTPS_PROXY: {envHttps || '—'}</div>
            <div>NO_PROXY: {envNoProxy || '—'}</div>
          </div>
        ) : (
          <p className="text-[var(--ar-text-muted)]">
            В окружении процесса системные переменные <code>HTTP_PROXY</code> / <code>HTTPS_PROXY</code> не обнаружены
            (при запуске через <code>systemd</code> их можно задать в <code>/opt/artifact-registry/env</code> или настроить вручную ниже).
          </p>
        )}
      </div>

      <form onSubmit={(e) => { e.preventDefault(); setMsg(''); setErr(''); saveMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        {msg && <div className="p-2.5 rounded border border-[var(--ar-success)] text-[var(--ar-success)] text-sm">{msg}</div>}
        {err && <div className="p-2.5 rounded border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <label className="inline-flex items-start gap-2 text-sm cursor-pointer">
          <input type="checkbox" className="mt-1" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          <span>
            Переопределить исходящий корпоративный прокси вручную{' '}
            <span className="block text-xs text-[var(--ar-text-muted)]">
              Если выключено — автоматически используются системные переменные окружения процесса (если заданы), либо прямое подключение.
            </span>
          </span>
        </label>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input value={httpProxy} onChange={(e) => setHttpProxy(e.target.value)} placeholder="http://proxy.corp:3128" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input value={httpsProxy} onChange={(e) => setHttpsProxy(e.target.value)} placeholder="http://proxy.corp:3128" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <input value={nonProxy} onChange={(e) => setNonProxy(e.target.value)} placeholder="nonProxyHosts через запятую (localhost, *.corp.local)" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        <div className="space-y-1.5 pt-2 border-t border-[var(--ar-border)]">
          <label className="block text-sm font-medium">
            Разрешённые приватные IP / CIDR-подсети (Anti-SSRF whitelist)
          </label>
          <p className="text-xs text-[var(--ar-text-muted)]">
            Укажите внутренние IP или CIDR через запятую или с новой строки (например, <code>10.227.5.52/32</code>, <code>10.0.0.0/8</code>, <code>192.168.0.0/16</code>). Адреса облачных метаданных (<code>169.254.169.254</code>) заблокированы безусловно.
          </p>
          <textarea
            rows={3}
            value={allowCIDRs}
            onChange={(e) => setAllowCIDRs(e.target.value)}
            placeholder={'10.227.5.52/32\n10.0.0.0/8'}
            className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono"
          />
          {staticCIDRs.length > 0 && (
            <div className="text-xs text-[var(--ar-text-muted)]">
              Дополнительно задано в <code>config.yaml</code> (<code>outbound.allow_private_cidrs</code>):{' '}
              <span className="font-mono">{staticCIDRs.join(', ')}</span>
            </div>
          )}
        </div>
        <div>
          <label className="block text-xs text-[var(--ar-text-muted)] mb-1">Таймаут исходящего HTTP-запроса (сек)</label>
          <input type="number" value={timeoutSec} onChange={(e) => setTimeoutSec(e.target.value)} placeholder="Таймаут (сек)" className="w-40 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <div><button type="submit" disabled={saveMut.isPending} className="px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60">Сохранить</button></div>
      </form>
    </div>
  );
}
