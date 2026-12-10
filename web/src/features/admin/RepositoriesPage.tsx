import React, { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import {
  AlertTriangle,
  Check,
  CloudDownload,
  Copy,
  Database,
  Download,
  FolderTree,
  Gauge,
  KeyRound,
  Pencil,
  Play,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  ShieldAlert,
  ShieldCheck,
  Square,
  Trash2,
  X,
} from 'lucide-react';
import {
  api,
  ApiError,
  hasPermission,
  type MeResponse,
  type MirrorDryRunResult,
  type RepositoryConfig,
  type RepositoryRecord,
  type TLSCheckResult,
} from '../../api/client';
import { useConfirm } from '../../components/ConfirmDialog';

function UpstreamTLSChecker({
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

function formatBytes(b = 0): string {
  if (!b || b < 0) return '0 Б';
  if (b < 1024) return `${b} Б`;
  const units = ['КБ', 'МБ', 'ГБ', 'ТБ'];
  let val = b / 1024;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val.toFixed(1)} ${units[idx]}`;
}

function splitCSV(raw: string): string[] {
  return raw
    .split(/[,\s]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

export function RepositoriesPage({ me }: { me: MeResponse }) {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const canCreateRepo =
    me.authenticated &&
    !me.user?.anonymous &&
    (hasPermission(me.user, 'ar:repository-admin:*:*:add') ||
      ['raw', 'apt', 'rpm', 'pypi', 'npm', 'oci'].some((f) =>
        hasPermission(me.user, `ar:repository-admin:${f}:*:add`)
      ));
  const { data: repos = [], isLoading, error } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });
  const { data: stores = [] } = useQuery({
    queryKey: ['blobstores'],
    queryFn: ({ signal }) => api.listBlobStores(signal),
    enabled: me.authenticated && hasPermission(me.user, 'ar:blobstores:read'),
  });
  const { data: routingRules = [] } = useQuery({
    queryKey: ['routing-rules'],
    queryFn: ({ signal }) => api.listRoutingRules(signal),
    enabled: me.authenticated && hasPermission(me.user, 'ar:settings:read'),
  });

  // Состояние формы создания / редактирования
  const [showForm, setShowForm] = useState(false);
  const [editingRepo, setEditingRepo] = useState<RepositoryRecord | null>(null);
  const [name, setName] = useState('');
  const [format, setFormat] = useState<'raw' | 'apt' | 'rpm' | 'pypi' | 'npm' | 'oci'>('raw');
  const [repoType, setRepoType] = useState<'hosted' | 'proxy' | 'mirroring'>('hosted');
  const [blobStore, setBlobStore] = useState('default');
  const defaultBlobStoreName =
    stores.find((s) => s.name === 'default')?.name ?? stores[0]?.name ?? 'default';

  useEffect(() => {
    if (editingRepo || stores.length === 0) return;
    if (!stores.some((s) => s.name === blobStore)) {
      setBlobStore(defaultBlobStoreName);
    }
  }, [editingRepo, stores, blobStore, defaultBlobStoreName]);
  const [routingRuleID, setRoutingRuleID] = useState('');
  const [online, setOnline] = useState(true);
  const [strictMime, setStrictMime] = useState(true);
  const [writePolicy, setWritePolicy] = useState('ALLOW');

  // Raw
  const [rawDisposition, setRawDisposition] = useState('INLINE');
  const [rawRedirectIndex, setRawRedirectIndex] = useState(false);

  // Proxy
  const [remoteURL, setRemoteURL] = useState('');
  const [contentMaxAge, setContentMaxAge] = useState('1440');
  const [metadataMaxAge, setMetadataMaxAge] = useState('1440');
  const [negCache, setNegCache] = useState(true);
  const [autoBlock, setAutoBlock] = useState(true);
  const [proxyAuthType, setProxyAuthType] = useState('');
  const [proxyUsername, setProxyUsername] = useState('');
  const [proxyPassword, setProxyPassword] = useState('');

  // Mirroring (RPM / APT)
  const [mirrorSigningMode, setMirrorSigningMode] = useState<'re_sign' | 'upstream_verbatim'>('re_sign');
  const [mirrorPrune, setMirrorPrune] = useState(false);
  const [mirrorConcurrency, setMirrorConcurrency] = useState('4');
  const [mirrorMaxBW, setMirrorMaxBW] = useState('0');
  const [mirrorContinueOnErr, setMirrorContinueOnErr] = useState(true);
  const [mirrorVerifyGPG, setMirrorVerifyGPG] = useState(false);
  const [mirrorUpstreamGPGKey, setMirrorUpstreamGPGKey] = useState('');
  const [mirrorArches, setMirrorArches] = useState('');
  const [mirrorComponents, setMirrorComponents] = useState('');
  const [mirrorExcludeDebug, setMirrorExcludeDebug] = useState(true);
  const [mirrorExcludeSource, setMirrorExcludeSource] = useState(true);
  const [mirrorIncludeRegex, setMirrorIncludeRegex] = useState('');
  const [mirrorExcludeRegex, setMirrorExcludeRegex] = useState('');
  const [mirrorKeepLastN, setMirrorKeepLastN] = useState('0');

  // APT / RPM + GPG
  const [aptDist, setAptDist] = useState('stable');
  const [aptComp, setAptComp] = useState('main');
  const [aptSubpaths, setAptSubpaths] = useState('');
  const [aptFlat, setAptFlat] = useState(false);
  const [rpmDepth, setRpmDepth] = useState('0');
  const [rpmSubpaths, setRpmSubpaths] = useState('');
  const [rpmGpgSign, setRpmGpgSign] = useState(true);
  const [gpgPrivateKey, setGpgPrivateKey] = useState('');
  const [gpgPassphrase, setGpgPassphrase] = useState('');

  // OCI (Docker / Helm OCI)
  const [ociHTTPPort, setOciHTTPPort] = useState('');
  const [ociForceBasic, setOciForceBasic] = useState(false);
  const [ociIndexType, setOciIndexType] = useState('REGISTRY');

  const [formErr, setFormErr] = useState('');
  const [notice, setNotice] = useState('');
  const [selectedRepoName, setSelectedRepoName] = useState<string | null>(null);
  const [dryRunResult, setDryRunResult] = useState<MirrorDryRunResult | null>(null);
  const [copiedKey, setCopiedKey] = useState('');

  const { data: detailData } = useQuery({
    queryKey: ['repository-detail', selectedRepoName],
    queryFn: ({ signal }) => api.getRepository(selectedRepoName!, signal),
    enabled: Boolean(selectedRepoName),
  });

  const isSelectedMirroring = detailData?.repository.type === 'mirroring';
  const { data: mirrorRuns = [] } = useQuery({
    queryKey: ['mirror-runs', selectedRepoName],
    queryFn: ({ signal }) => api.mirrorRuns(selectedRepoName!, 20, signal),
    enabled: Boolean(selectedRepoName && isSelectedMirroring),
    refetchInterval: (q) => {
      const list = q.state.data;
      return list?.some((r) => r.active || r.status === 'running') ? 1500 : false;
    },
  });

  const resetForm = () => {
    setEditingRepo(null);
    setName('');
    setFormat('raw');
    setRepoType('hosted');
    setBlobStore(defaultBlobStoreName);
    setRoutingRuleID('');
    setOnline(true);
    setStrictMime(true);
    setWritePolicy('ALLOW');
    setRawDisposition('INLINE');
    setRawRedirectIndex(false);
    setRemoteURL('');
    setContentMaxAge('1440');
    setMetadataMaxAge('1440');
    setNegCache(true);
    setAutoBlock(true);
    setProxyAuthType('');
    setProxyUsername('');
    setProxyPassword('');
    setMirrorSigningMode('re_sign');
    setMirrorPrune(false);
    setMirrorConcurrency('4');
    setMirrorMaxBW('0');
    setMirrorContinueOnErr(true);
    setMirrorVerifyGPG(false);
    setMirrorUpstreamGPGKey('');
    setMirrorArches('');
    setMirrorComponents('');
    setMirrorExcludeDebug(true);
    setMirrorExcludeSource(true);
    setMirrorIncludeRegex('');
    setMirrorExcludeRegex('');
    setMirrorKeepLastN('0');
    setAptDist('');
    setAptComp('');
    setAptSubpaths('');
    setAptFlat(false);
    setRpmDepth('0');
    setRpmSubpaths('');
    setRpmGpgSign(true);
    setGpgPrivateKey('');
    setGpgPassphrase('');
    setOciHTTPPort('');
    setOciForceBasic(false);
    setOciIndexType('REGISTRY');
    setFormErr('');
  };

  const startEdit = (r: RepositoryRecord) => {
    setEditingRepo(r);
    setName(r.name);
    setFormat(r.format as 'raw' | 'apt' | 'rpm' | 'pypi' | 'npm' | 'oci');
    setRepoType(r.type);
    setBlobStore(r.blob_store_name || 'default');
    setRoutingRuleID(r.routing_rule_id ?? '');
    setOnline(r.online);
    setStrictMime(Boolean(r.config.strict_content_type_validation));
    setWritePolicy(r.config.write_policy || 'ALLOW');
    setRawDisposition(r.config.raw?.content_disposition || 'INLINE');
    setRawRedirectIndex(Boolean(r.config.raw?.redirect_index));
    if (r.type === 'mirroring' && r.config.mirroring) {
      const m = r.config.mirroring;
      setRemoteURL(m.remote_url || '');
      setProxyAuthType(m.auth_type || '');
      setProxyUsername(m.username || '');
      setProxyPassword('');
      setMirrorSigningMode(m.signing_mode || 're_sign');
      setMirrorPrune(Boolean(m.prune));
      setMirrorConcurrency(String(m.concurrency || 4));
      setMirrorMaxBW(String(m.max_bandwidth_mbps || 0));
      setMirrorContinueOnErr(Boolean(m.continue_on_error));
      setMirrorVerifyGPG(Boolean(m.verify_upstream_gpg));
      setMirrorUpstreamGPGKey(m.upstream_gpg_key || '');
      setMirrorArches((m.architectures || []).join(', '));
      setMirrorComponents((m.components || []).join(', '));
      setMirrorExcludeDebug(Boolean(m.exclude_debuginfo));
      setMirrorExcludeSource(Boolean(m.exclude_source));
      setMirrorIncludeRegex(m.include_regex || '');
      setMirrorExcludeRegex(m.exclude_regex || '');
      setMirrorKeepLastN(String(m.keep_last_n_versions || 0));
    } else {
      setRemoteURL(r.config.proxy?.remote_url || '');
      setContentMaxAge(String(r.config.proxy?.content_max_age_minutes ?? 1440));
      setMetadataMaxAge(String(r.config.proxy?.metadata_max_age_minutes ?? 1440));
      setNegCache(r.config.proxy?.negative_cache_enabled ?? true);
      setAutoBlock(r.config.proxy?.auto_block ?? true);
      setProxyAuthType(r.config.proxy?.auth_type || '');
      setProxyUsername(r.config.proxy?.username || '');
      setProxyPassword('');
    }
    setAptDist(r.config.apt?.distribution || (r.type === 'proxy' ? '' : 'stable'));
    setAptComp(r.config.apt?.component || (r.type === 'proxy' ? '' : 'main'));
    setAptSubpaths((r.config.apt?.subpaths || []).join(', '));
    setAptFlat(Boolean(r.config.apt?.flat));
    setRpmDepth(String(r.config.rpm?.repodata_depth ?? 0));
    setRpmSubpaths((r.config.rpm?.subpaths || []).join(', '));
    setRpmGpgSign(r.config.rpm?.gpg_sign ?? true);
    setGpgPrivateKey('');
    setGpgPassphrase('');
    setOciHTTPPort(r.config.oci?.http_port ? String(r.config.oci.http_port) : '');
    setOciForceBasic(Boolean(r.config.oci?.force_basic_auth));
    setOciIndexType(r.config.oci?.index_type || 'REGISTRY');
    setFormErr('');
    setShowForm(true);
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const saveMut = useMutation({
    mutationFn: () => {
      const cfg: RepositoryConfig = {
        strict_content_type_validation: strictMime,
      };
      if (repoType === 'hosted') {
        cfg.write_policy = writePolicy;
      } else if (repoType === 'proxy') {
        const parsedContentMaxAge = Number(contentMaxAge);
        const parsedMetadataMaxAge = Number(metadataMaxAge);
        cfg.proxy = {
          remote_url: remoteURL.trim(),
          content_max_age_minutes: Number.isNaN(parsedContentMaxAge) ? 1440 : parsedContentMaxAge,
          metadata_max_age_minutes: Number.isNaN(parsedMetadataMaxAge) ? 1440 : parsedMetadataMaxAge,
          negative_cache_enabled: negCache,
          negative_cache_ttl_minutes: editingRepo?.config.proxy?.negative_cache_ttl_minutes ?? 1440,
          auto_block: autoBlock,
          blocked: editingRepo?.config.proxy?.blocked ?? false,
          auth_type: proxyAuthType || undefined,
          username: proxyUsername || undefined,
        };
      } else if (repoType === 'mirroring') {
        const isReSign = mirrorSigningMode === 're_sign';
        cfg.mirroring = {
          remote_url: remoteURL.trim(),
          auth_type: proxyAuthType || undefined,
          username: proxyUsername || undefined,
          signing_mode: mirrorSigningMode,
          prune: mirrorPrune,
          concurrency: Math.max(1, Math.min(16, Number(mirrorConcurrency) || 4)),
          max_bandwidth_mbps: Math.max(0, Number(mirrorMaxBW) || 0),
          continue_on_error: mirrorContinueOnErr,
          verify_upstream_gpg: mirrorVerifyGPG,
          upstream_gpg_key: mirrorVerifyGPG ? mirrorUpstreamGPGKey.trim() || undefined : undefined,
          architectures: splitCSV(mirrorArches),
          components: format === 'apt' ? splitCSV(mirrorComponents) : undefined,
          exclude_debuginfo: isReSign ? mirrorExcludeDebug : false,
          exclude_source: isReSign ? mirrorExcludeSource : false,
          include_regex: isReSign ? mirrorIncludeRegex.trim() || undefined : undefined,
          exclude_regex: isReSign ? mirrorExcludeRegex.trim() || undefined : undefined,
          keep_last_n_versions: isReSign ? Math.max(0, Number(mirrorKeepLastN) || 0) : 0,
        };
      }
      if (format === 'raw') {
        cfg.raw = {
          content_disposition: rawDisposition,
          redirect_index: rawRedirectIndex,
        };
      } else if (format === 'apt') {
        const subList = repoType === 'proxy' ? splitCSV(aptSubpaths) : undefined;
        cfg.apt = {
          distribution: aptDist.trim() || (repoType === 'proxy' ? undefined : 'stable'),
          component: aptComp.trim() || (repoType === 'proxy' ? undefined : 'main'),
          subpaths: subList && subList.length > 0 ? subList : undefined,
          flat: aptFlat,
        };
      } else if (format === 'rpm') {
        const subList = repoType === 'proxy' ? splitCSV(rpmSubpaths) : undefined;
        cfg.rpm = {
          repodata_depth: Math.max(0, Math.min(5, Number(rpmDepth) || 0)),
          subpaths: subList && subList.length > 0 ? subList : undefined,
          gpg_sign: repoType === 'mirroring' ? mirrorSigningMode === 're_sign' : rpmGpgSign,
        };
      } else if (format === 'oci') {
        cfg.oci = {
          http_port: ociHTTPPort ? Number(ociHTTPPort) : 0,
          force_basic_auth: ociForceBasic,
          index_type: repoType === 'proxy' ? ociIndexType : undefined,
        };
      }

      if (editingRepo) {
        return api.updateRepository(editingRepo.name, {
          online,
          routing_rule_id: repoType === 'proxy' && routingRuleID ? routingRuleID : undefined,
          clear_routing_rule: repoType === 'proxy' && !routingRuleID,
          config: cfg,
          proxy_password: repoType === 'proxy' ? proxyPassword || undefined : undefined,
          mirror_password: repoType === 'mirroring' ? proxyPassword || undefined : undefined,
          gpg_private_key: gpgPrivateKey.trim() || undefined,
          gpg_passphrase: gpgPassphrase || undefined,
        });
      }

      const selectedBlobStore =
        stores.length > 0 && !stores.some((s) => s.name === blobStore)
          ? defaultBlobStoreName
          : blobStore || defaultBlobStoreName;

      return api.createRepository({
        name: name.trim(),
        format,
        type: repoType,
        online,
        blob_store_name: selectedBlobStore,
        routing_rule_id: repoType === 'proxy' && routingRuleID ? routingRuleID : undefined,
        config: cfg,
        proxy_password: repoType === 'proxy' ? proxyPassword || undefined : undefined,
        mirror_password: repoType === 'mirroring' ? proxyPassword || undefined : undefined,
        gpg_private_key: gpgPrivateKey.trim() || undefined,
        gpg_passphrase: gpgPassphrase || undefined,
      });
    },
    onSuccess: (saved) => {
      const wasEditing = Boolean(editingRepo);
      resetForm();
      setShowForm(false);
      if (saved.type === 'mirroring') {
        setSelectedRepoName(saved.name);
      }
      setNotice(
        wasEditing
          ? `Настройки репозитория «${saved.name}» успешно сохранены.`
          : `Репозиторий «${saved.name}» (${saved.format}/${saved.type}) успешно создан.`
      );
      qc.invalidateQueries({ queryKey: ['repositories'] });
      qc.invalidateQueries({ queryKey: ['repository-detail', saved.name] });
    },
    onError: (e) =>
      setFormErr(
        e instanceof ApiError
          ? e.message
          : editingRepo
          ? 'Ошибка сохранения настроек репозитория'
          : 'Ошибка создания репозитория'
      ),
  });

  const mirrorDryRunMut = useMutation({
    mutationFn: (repoName: string) => api.mirrorDryRun(repoName),
    onSuccess: (res) => {
      setSelectedRepoName(res.repository_name);
      setDryRunResult(res);
      setFormErr('');
      setNotice(
        `Оценка Dry-Run для «${res.repository_name}»: к загрузке ${res.to_download_count} пакетов (${formatBytes(res.to_download_bytes)}), уже в кэше ${res.already_cached_count}.`
      );
      qc.invalidateQueries({ queryKey: ['mirror-runs', res.repository_name] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка оценки Dry-Run'),
  });

  const mirrorSyncMut = useMutation({
    mutationFn: (repoName: string) => api.mirrorSync(repoName),
    onSuccess: (run) => {
      setSelectedRepoName(run.repository_name);
      setDryRunResult(null);
      setFormErr('');
      setNotice(`Синхронизация зеркала «${run.repository_name}» запущена в фоне.`);
      qc.invalidateQueries({ queryKey: ['mirror-runs', run.repository_name] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка запуска синхронизации'),
  });

  const mirrorStopMut = useMutation({
    mutationFn: (repoName: string) => api.mirrorStop(repoName),
    onSuccess: (_, repoName) => {
      setNotice(`Запрос на остановку синхронизации «${repoName}» отправлен.`);
      qc.invalidateQueries({ queryKey: ['mirror-runs', repoName] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка остановки синхронизации'),
  });

  const toggleOnlineMut = useMutation({
    mutationFn: (r: RepositoryRecord) =>
      api.updateRepository(r.name, { online: !r.online, config: r.config }),
    onSuccess: (u) => {
      setNotice(`Репозиторий «${u.name}» переведён в статус ${u.online ? 'Online' : 'Offline'}.`);
      qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка обновления'),
  });

  const invalidateMut = useMutation({
    mutationFn: (repoName: string) => api.invalidateCache(repoName),
    onSuccess: (u) => {
      setNotice(`Кэш proxy-репозитория «${u.name}» сброшен (cache_token обновлён).`);
      qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка сброса кэша'),
  });

  const rebuildMut = useMutation({
    mutationFn: (repoName: string) => api.rebuildIndex(repoName),
    onSuccess: (_, repoName) => {
      setNotice(`Метаданные, дерево BrowseNode и Search Index для «${repoName}» пересобраны.`);
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка пересборки индексов'),
  });

  const deleteMut = useMutation({
    mutationFn: (repoName: string) => api.deleteRepository(repoName),
    onSuccess: (_, repoName) => {
      if (selectedRepoName === repoName) setSelectedRepoName(null);
      setNotice(`Репозиторий «${repoName}» удалён.`);
      qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (e) => setFormErr(e instanceof ApiError ? e.message : 'Ошибка удаления репозитория'),
  });

  const copyText = async (id: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(id);
      setTimeout(() => setCopiedKey(''), 1600);
    } catch {
      // ignore
    }
  };

  return (
    <div className="max-w-7xl space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <Database className="w-5 h-5 text-[var(--ar-primary)]" />
            <span>Репозитории (Hosted / Proxy / Mirroring)</span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">
            Управление локальными (`hosted`), кэширующими прокси (`proxy`) и полными локальными зеркалами (`mirroring` для `rpm` и `apt`).
          </p>
        </div>
        {canCreateRepo && (
          <button
            type="button"
            onClick={() => {
              if (showForm) {
                resetForm();
                setShowForm(false);
              } else {
                resetForm();
                setShowForm(true);
              }
            }}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer"
          >
            {showForm && !editingRepo ? <X className="w-4 h-4" /> : <Plus className="w-4 h-4" />}
            <span>{showForm && !editingRepo ? 'Скрыть форму' : 'Создать репозиторий'}</span>
          </button>
        )}
      </div>

      {notice && (
        <div className="p-3 rounded-lg border border-[var(--ar-success)] bg-[var(--ar-surface)] text-sm flex items-center justify-between">
          <span>{notice}</span>
          <button type="button" onClick={() => setNotice('')} className="text-xs underline cursor-pointer">
            Скрыть
          </button>
        </div>
      )}

      {formErr && !showForm && (
        <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">
          {formErr}
        </div>
      )}

      {/* Мастер создания / редактирования репозитория */}
      {showForm && (editingRepo || canCreateRepo) && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            setFormErr('');
            saveMut.mutate();
          }}
          className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-5"
        >
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-base font-semibold">
              {editingRepo ? `Редактирование репозитория «${editingRepo.name}»` : 'Новый репозиторий'}
            </h2>
            <button
              type="button"
              onClick={() => {
                resetForm();
                setShowForm(false);
              }}
              className="p-1 rounded hover:bg-[var(--ar-hover)] cursor-pointer"
              title="Закрыть форму"
            >
              <X className="w-4 h-4" />
            </button>
          </div>
          {formErr && (
            <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">
              {formErr}
            </div>
          )}

          {/* Базовые поля */}
          <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
            <div>
              <label className="block text-xs font-medium mb-1">Формат *</label>
              <select
                disabled={Boolean(editingRepo)}
                value={format}
                onChange={(e) => {
                  const nextFmt = e.target.value as 'raw' | 'apt' | 'rpm' | 'pypi' | 'npm' | 'oci';
                  setFormat(nextFmt);
                  if (repoType === 'mirroring' && nextFmt !== 'rpm' && nextFmt !== 'apt') {
                    setRepoType('hosted');
                  }
                }}
                className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
              >
                <option value="raw">Raw (произвольные файлы)</option>
                <option value="apt">APT / DEB (Debian, Ubuntu, Kali)</option>
                <option value="rpm">RPM / YUM / DNF</option>
                <option value="pypi">PyPI (pip / twine)</option>
                <option value="npm">npm (JavaScript / TS)</option>
                <option value="oci">Docker / OCI (образы и Helm OCI)</option>
              </select>
            </div>
            <div>
              <label className="block text-xs font-medium mb-1">Тип репозитория *</label>
              <select
                disabled={Boolean(editingRepo)}
                value={repoType}
                onChange={(e) => {
                  const nextType = e.target.value as 'hosted' | 'proxy' | 'mirroring';
                  setRepoType(nextType);
                  if (nextType === 'mirroring' && format !== 'rpm' && format !== 'apt') {
                    setFormat('rpm');
                  }
                }}
                className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
              >
                <option value="hosted">Hosted (внутреннее хранение)</option>
                <option value="proxy">Proxy (кэширующий прокси)</option>
                <option value="mirroring">Mirroring (полное локальное зеркало — RPM / APT)</option>
              </select>
            </div>
            <div>
              <label className="block text-xs font-medium mb-1">Имя репозитория *</label>
              <input
                required
                disabled={Boolean(editingRepo)}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={`например: ${format}-${repoType}`}
                className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
              />
            </div>
            <div>
              <label className="block text-xs font-medium mb-1">Хранилище BlobStore *</label>
              <select
                disabled={Boolean(editingRepo)}
                value={
                  stores.length > 0
                    ? stores.some((s) => s.name === blobStore)
                      ? blobStore
                      : defaultBlobStoreName
                    : blobStore || 'default'
                }
                onChange={(e) => setBlobStore(e.target.value)}
                className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
              >
                {stores.length > 0 ? (
                  stores.map((s) => (
                    <option key={s.id} value={s.name}>
                      {s.name} ({s.type})
                    </option>
                  ))
                ) : (
                  <option value={blobStore || 'default'}>{blobStore || 'default'}</option>
                )}
              </select>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-6 text-sm">
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input type="checkbox" checked={online} onChange={(e) => setOnline(e.target.checked)} />
              <span>Активен (Online)</span>
            </label>
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={strictMime}
                onChange={(e) => setStrictMime(e.target.checked)}
              />
              <span>Строгая проверка Content-Type (magic bytes)</span>
            </label>
            {repoType === 'hosted' && (
              <div className="flex items-center gap-2">
                <span className="text-xs font-medium">Политика записи:</span>
                <select
                  value={writePolicy}
                  onChange={(e) => setWritePolicy(e.target.value)}
                  className="px-2.5 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs"
                >
                  <option value="ALLOW">ALLOW (разрешить перезапись)</option>
                  <option value="ALLOW_ONCE">ALLOW_ONCE (запрет перезаписи)</option>
                  <option value="DENY">DENY (запретить запись)</option>
                  <option value="READ_ONLY">READ_ONLY (только чтение)</option>
                </select>
              </div>
            )}
          </div>

          {/* Настройки формата */}
          {format === 'raw' && (
            <div className="p-4 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] grid grid-cols-1 md:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-medium mb-1">Content-Disposition</label>
                <select
                  value={rawDisposition}
                  onChange={(e) => setRawDisposition(e.target.value)}
                  className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                >
                  <option value="INLINE">INLINE (открывать в браузере)</option>
                  <option value="ATTACHMENT">ATTACHMENT (принудительное скачивание)</option>
                </select>
              </div>
              <div className="flex items-end pb-2">
                <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                  <input
                    type="checkbox"
                    checked={rawRedirectIndex}
                    onChange={(e) => setRawRedirectIndex(e.target.checked)}
                  />
                  <span>Редирект корня `/` → `/index.html`</span>
                </label>
              </div>
            </div>
          )}

          {format === 'apt' && (
            <div className="p-4 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-3">
              <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                <div>
                  <label className="block text-xs font-medium mb-1">Дистрибутив (Distribution)</label>
                  <input
                    value={aptDist}
                    onChange={(e) => setAptDist(e.target.value)}
                    placeholder={repoType === 'proxy' ? 'Авто по InRelease / stable' : 'stable / bookworm / noble'}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium mb-1">Компоненты (Components)</label>
                  <input
                    value={aptComp}
                    onChange={(e) => setAptComp(e.target.value)}
                    placeholder={repoType === 'proxy' ? 'Авто / main contrib non-free' : 'main'}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
                {repoType === 'proxy' && (
                  <div className="flex items-end pb-2">
                    <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                      <input
                        type="checkbox"
                        checked={aptFlat}
                        onChange={(e) => setAptFlat(e.target.checked)}
                      />
                      <span>Flat-репозиторий</span>
                    </label>
                  </div>
                )}
              </div>
              {repoType === 'proxy' && (
                <div>
                  <label className="block text-xs font-medium mb-1">
                    Подпути прокси (через запятую, опционально — при пустом значении определяются автоматически из кэша)
                  </label>
                  <input
                    value={aptSubpaths}
                    onChange={(e) => setAptSubpaths(e.target.value)}
                    placeholder="repository-main, repository-extended"
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm font-mono"
                  />
                </div>
              )}
              {(repoType === 'hosted' || (repoType === 'mirroring' && mirrorSigningMode === 're_sign')) && (
                <div className="space-y-2">
                  <label className="block text-xs font-medium">
                    Приватный GPG-ключ ASCII-armored (опционально — если оставить пустым, будет сгенерирован автоматически)
                  </label>
                  <textarea
                    rows={3}
                    value={gpgPrivateKey}
                    onChange={(e) => setGpgPrivateKey(e.target.value)}
                    placeholder="-----BEGIN PGP PRIVATE KEY BLOCK-----"
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-xs font-mono"
                  />
                  {gpgPrivateKey && (
                    <input
                      type="password"
                      value={gpgPassphrase}
                      onChange={(e) => setGpgPassphrase(e.target.value)}
                      placeholder="Парольная фраза ключа (если ключ зашифрован)"
                      className="w-full md:w-1/2 px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                    />
                  )}
                </div>
              )}
            </div>
          )}

          {format === 'rpm' && (
            <div className="p-4 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-3">
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                <div>
                  <label className="block text-xs font-medium mb-1">Глубина repodata (0..5)</label>
                  <input
                    type="number"
                    min={0}
                    max={5}
                    value={rpmDepth}
                    onChange={(e) => setRpmDepth(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
                {repoType === 'proxy' && (
                  <div>
                    <label className="block text-xs font-medium mb-1">
                      Подпути прокси (через запятую, опционально — автоопределяются по repomd.xml)
                    </label>
                    <input
                      value={rpmSubpaths}
                      onChange={(e) => setRpmSubpaths(e.target.value)}
                      placeholder="x86_64/os, x86_64/updates"
                      className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm font-mono"
                    />
                  </div>
                )}
                {repoType === 'hosted' && (
                  <div className="flex items-end pb-2">
                    <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                      <input
                        type="checkbox"
                        checked={rpmGpgSign}
                        onChange={(e) => setRpmGpgSign(e.target.checked)}
                      />
                      <span>Подписывать `repomd.xml` GPG-ключом (`repomd.xml.asc`)</span>
                    </label>
                  </div>
                )}
              </div>
              {(repoType === 'hosted' || (repoType === 'mirroring' && mirrorSigningMode === 're_sign')) &&
                (repoType === 'mirroring' || rpmGpgSign) && (
                <div className="space-y-2">
                  <label className="block text-xs font-medium">
                    Свой приватный GPG-ключ (опционально — при пустом поле генерируется автоматически)
                  </label>
                  <textarea
                    rows={3}
                    value={gpgPrivateKey}
                    onChange={(e) => setGpgPrivateKey(e.target.value)}
                    placeholder="-----BEGIN PGP PRIVATE KEY BLOCK-----"
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-xs font-mono"
                  />
                </div>
              )}
            </div>
          )}

          {format === 'oci' && (
            <div className="p-4 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-3">
              <div className="text-xs text-[var(--ar-text-muted)]">
                Имя OCI-репозитория должно быть <strong>строго в нижнем регистре</strong>. По умолчанию используется Path-routing на основном порту (<code>host:8081/&lt;repo&gt;/&lt;image&gt;:&lt;tag&gt;</code>); при желании можно указать выделенный HTTP-порт.
              </div>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                <div>
                  <label className="block text-xs font-medium mb-1">Выделенный HTTP-порт (опционально)</label>
                  <input
                    type="number"
                    min={0}
                    max={65535}
                    value={ociHTTPPort}
                    onChange={(e) => setOciHTTPPort(e.target.value)}
                    placeholder="например: 5000 (0 = только Path-routing)"
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
                {repoType === 'proxy' && (
                  <div>
                    <label className="block text-xs font-medium mb-1">Тип индекса Upstream</label>
                    <select
                      value={ociIndexType}
                      onChange={(e) => setOciIndexType(e.target.value)}
                      className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                    >
                      <option value="REGISTRY">Стандартный OCI/Docker Registry (GHCR, Quay, Harbor)</option>
                      <option value="HUB">Docker Hub (авто-префикс library/)</option>
                    </select>
                  </div>
                )}
                <div className="flex items-end pb-2">
                  <label className="inline-flex items-center gap-2 text-sm cursor-pointer">
                    <input
                      type="checkbox"
                      checked={ociForceBasic}
                      onChange={(e) => setOciForceBasic(e.target.checked)}
                    />
                    <span>Принудительный Basic Auth вместо Bearer</span>
                  </label>
                </div>
              </div>
            </div>
          )}

          {/* Настройки Proxy */}
          {repoType === 'proxy' && (
            <div className="p-4 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-3">
              <div className="text-xs font-semibold uppercase text-[var(--ar-text-muted)]">
                Параметры проксирования (Upstream, TTL, Negative Cache, Auto-Block)
              </div>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                <div className="md:col-span-3">
                  <label className="block text-xs font-medium mb-1">Remote URL (Upstream) *</label>
                  <input
                    required
                    type="url"
                    value={remoteURL}
                    onChange={(e) => setRemoteURL(e.target.value)}
                    placeholder="https://deb.debian.org/debian"
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                  <UpstreamTLSChecker
                    remoteURL={remoteURL}
                    repoName={editingRepo?.name || name}
                    canImportSSL={hasPermission(me.user, 'ar:settings:update')}
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium mb-1">Content Max Age (мин, -1 = беск.)</label>
                  <input
                    type="number"
                    value={contentMaxAge}
                    onChange={(e) => setContentMaxAge(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium mb-1">Metadata Max Age (мин)</label>
                  <input
                    type="number"
                    value={metadataMaxAge}
                    onChange={(e) => setMetadataMaxAge(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium mb-1">Аутентификация upstream</label>
                  <select
                    value={proxyAuthType}
                    onChange={(e) => setProxyAuthType(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  >
                    <option value="">Без аутентификации</option>
                    <option value="basic">HTTP Basic Auth</option>
                    <option value="bearer">Bearer Token</option>
                  </select>
                </div>
              </div>
              {proxyAuthType && (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                  {proxyAuthType === 'basic' && (
                    <input
                      value={proxyUsername}
                      onChange={(e) => setProxyUsername(e.target.value)}
                      placeholder="Логин upstream"
                      className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                    />
                  )}
                  <input
                    type="password"
                    value={proxyPassword}
                    onChange={(e) => setProxyPassword(e.target.value)}
                    placeholder={proxyAuthType === 'bearer' ? 'Bearer-токен' : 'Пароль upstream (AES-256-GCM)'}
                    className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
              )}
              {routingRules.length > 0 && (
                <div>
                  <label className="block text-xs font-medium mb-1">Правило маршрутизации (Routing Rule)</label>
                  <select
                    value={routingRuleID}
                    onChange={(e) => setRoutingRuleID(e.target.value)}
                    className="w-full max-w-md px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  >
                    <option value="">Без правила маршрутизации</option>
                    {routingRules.map((rr) => (
                      <option key={rr.id} value={rr.id}>
                        {rr.name} ({rr.mode})
                      </option>
                    ))}
                  </select>
                </div>
              )}
              <div className="flex flex-wrap gap-6 text-sm">
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <input type="checkbox" checked={negCache} onChange={(e) => setNegCache(e.target.checked)} />
                  <span>Negative Cache (кэшировать 404)</span>
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <input type="checkbox" checked={autoBlock} onChange={(e) => setAutoBlock(e.target.checked)} />
                  <span>Auto-Block при сбоях upstream (+ stale fallback)</span>
                </label>
              </div>
            </div>
          )}

          {/* Настройки Mirroring (полного локального зеркалирования RPM / APT) */}
          {repoType === 'mirroring' && (
            <div className="p-4 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="text-xs font-semibold uppercase text-[var(--ar-primary)] flex items-center gap-1.5">
                  <CloudDownload className="w-4 h-4" />
                  <span>Параметры зеркалирования (Mirroring — {format.toUpperCase()})</span>
                </div>
                <span className="text-[11px] text-[var(--ar-text-muted)]">
                  Только чтение для клиентов · наполняется синхронизацией (кнопкой или Cron)
                </span>
              </div>

              <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                <div className="md:col-span-3">
                  <label className="block text-xs font-medium mb-1">
                    Remote URL (FQDN удалённого репозитория) *
                  </label>
                  <input
                    required
                    type="url"
                    value={remoteURL}
                    onChange={(e) => setRemoteURL(e.target.value)}
                    placeholder={
                      format === 'rpm'
                        ? 'https://mirror.yandex.ru/rockylinux/9/BaseOS/x86_64/os'
                        : 'https://deb.debian.org/debian'
                    }
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                  <UpstreamTLSChecker
                    remoteURL={remoteURL}
                    repoName={editingRepo?.name || name}
                    canImportSSL={hasPermission(me.user, 'ar:settings:update')}
                  />
                </div>

                <div>
                  <label className="block text-xs font-medium mb-1">Режим подписи метаданных *</label>
                  <select
                    value={mirrorSigningMode}
                    onChange={(e) => setMirrorSigningMode(e.target.value as 're_sign' | 'upstream_verbatim')}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  >
                    <option value="re_sign">Переподпись своим GPG-ключом (поддерживает фильтры)</option>
                    <option value="upstream_verbatim">Точное зеркало 1-в-1 (родные подписи upstream)</option>
                  </select>
                </div>

                <div>
                  <label className="block text-xs font-medium mb-1">Потоков загрузки (1..16)</label>
                  <input
                    type="number"
                    min={1}
                    max={16}
                    value={mirrorConcurrency}
                    onChange={(e) => setMirrorConcurrency(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>

                <div>
                  <label className="block text-xs font-medium mb-1">Лимит скорости (МБ/с, 0 = без лимита)</label>
                  <input
                    type="number"
                    min={0}
                    value={mirrorMaxBW}
                    onChange={(e) => setMirrorMaxBW(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>

                <div>
                  <label className="block text-xs font-medium mb-1">Аутентификация upstream</label>
                  <select
                    value={proxyAuthType}
                    onChange={(e) => setProxyAuthType(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  >
                    <option value="">Без аутентификации</option>
                    <option value="basic">HTTP Basic Auth</option>
                    <option value="bearer">Bearer Token</option>
                  </select>
                </div>

                <div>
                  <label className="block text-xs font-medium mb-1">
                    Архитектуры (через запятую, пусто = все)
                  </label>
                  <input
                    value={mirrorArches}
                    onChange={(e) => setMirrorArches(e.target.value)}
                    placeholder={format === 'rpm' ? 'x86_64, noarch' : 'amd64, all'}
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>

                {format === 'apt' && (
                  <div>
                    <label className="block text-xs font-medium mb-1">
                      Компоненты APT (через запятую, пусто = все из Release)
                    </label>
                    <input
                      value={mirrorComponents}
                      onChange={(e) => setMirrorComponents(e.target.value)}
                      placeholder="main, contrib, non-free"
                      className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                    />
                  </div>
                )}
              </div>

              {proxyAuthType && (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                  {proxyAuthType === 'basic' && (
                    <input
                      value={proxyUsername}
                      onChange={(e) => setProxyUsername(e.target.value)}
                      placeholder="Логин upstream"
                      className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                    />
                  )}
                  <input
                    type="password"
                    value={proxyPassword}
                    onChange={(e) => setProxyPassword(e.target.value)}
                    placeholder={
                      editingRepo?.config.mirroring?.has_password
                        ? 'Оставьте пустым, чтобы сохранить текущий секрет'
                        : proxyAuthType === 'bearer'
                        ? 'Bearer-токен'
                        : 'Пароль upstream (AES-256-GCM)'
                    }
                    className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
              )}

              <div className="flex flex-wrap gap-5 text-sm">
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={mirrorPrune}
                    onChange={(e) => setMirrorPrune(e.target.checked)}
                  />
                  <span>
                    Очищать устаревшие пакеты (<strong>Prune</strong>) — удалять пропавшие из upstream
                  </span>
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={mirrorContinueOnErr}
                    onChange={(e) => setMirrorContinueOnErr(e.target.checked)}
                  />
                  <span>Продолжать при единичных ошибках пакетов</span>
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={mirrorVerifyGPG}
                    onChange={(e) => setMirrorVerifyGPG(e.target.checked)}
                  />
                  <span>Проверять GPG-подпись upstream</span>
                </label>
              </div>

              {mirrorVerifyGPG && (
                <div className="space-y-1">
                  <label className="block text-xs font-medium">
                    Публичный GPG-ключ upstream (ASCII-armored)
                  </label>
                  <textarea
                    rows={3}
                    value={mirrorUpstreamGPGKey}
                    onChange={(e) => setMirrorUpstreamGPGKey(e.target.value)}
                    placeholder="-----BEGIN PGP PUBLIC KEY BLOCK-----"
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-xs font-mono"
                  />
                </div>
              )}

              {mirrorSigningMode === 're_sign' ? (
                <div className="pt-3 border-t border-[var(--ar-border)] space-y-3">
                  <div className="text-xs font-semibold text-[var(--ar-text-muted)] uppercase">
                    Фильтры пакетов (доступны в режиме локальной переподписи re_sign)
                  </div>
                  <div className="flex flex-wrap gap-5 text-sm">
                    <label className="inline-flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={mirrorExcludeDebug}
                        onChange={(e) => setMirrorExcludeDebug(e.target.checked)}
                      />
                      <span>Исключить debuginfo / dbgsym</span>
                    </label>
                    <label className="inline-flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={mirrorExcludeSource}
                        onChange={(e) => setMirrorExcludeSource(e.target.checked)}
                      />
                      <span>Исключить исходники (.src.rpm / source)</span>
                    </label>
                  </div>
                  <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                    <div>
                      <label className="block text-xs font-medium mb-1">Include Regex (RE2)</label>
                      <input
                        value={mirrorIncludeRegex}
                        onChange={(e) => setMirrorIncludeRegex(e.target.value)}
                        placeholder="например: ^(nginx|curl|openssl)"
                        className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-xs font-mono"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-medium mb-1">Exclude Regex (RE2)</label>
                      <input
                        value={mirrorExcludeRegex}
                        onChange={(e) => setMirrorExcludeRegex(e.target.value)}
                        placeholder="например: -doc$|-devel$"
                        className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-xs font-mono"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-medium mb-1">
                        Хранить последних N версий (0 = все)
                      </label>
                      <input
                        type="number"
                        min={0}
                        value={mirrorKeepLastN}
                        onChange={(e) => setMirrorKeepLastN(e.target.value)}
                        className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                      />
                    </div>
                  </div>
                </div>
              ) : (
                <div className="p-2.5 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)] text-xs text-[var(--ar-text-muted)]">
                  В режиме <strong>upstream_verbatim</strong> сохраняются оригинальные метаданные и GPG-подписи вендора, поэтому поштучная фильтрация пакетов (debuginfo/src/regex/keep_last_n) отключена.
                </div>
              )}
            </div>
          )}

          <div className="flex items-center gap-3">
            <button
              type="submit"
              disabled={saveMut.isPending}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60"
            >
              {editingRepo ? <Save className="w-4 h-4" /> : <Plus className="w-4 h-4" />}
              <span>
                {saveMut.isPending
                  ? 'Сохранение...'
                  : editingRepo
                  ? 'Сохранить изменения'
                  : 'Создать репозиторий'}
              </span>
            </button>
            <button
              type="button"
              onClick={() => {
                resetForm();
                setShowForm(false);
              }}
              className="px-4 py-2 rounded-lg border border-[var(--ar-border)] text-sm cursor-pointer"
            >
              Отмена
            </button>
          </div>
        </form>
      )}

      {/* Таблица репозиториев */}
      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto">
        {isLoading ? (
          <div className="p-6 text-sm text-[var(--ar-text-muted)]">Загрузка репозиториев...</div>
        ) : error ? (
          <div className="p-6 text-sm text-[var(--ar-danger)]">Не удалось загрузить список репозиториев</div>
        ) : repos.length === 0 ? (
          <div className="p-8 text-center text-sm text-[var(--ar-text-muted)]">
            Репозитории ещё не созданы. Нажмите «Создать репозиторий», чтобы добавить первый `raw`, `apt` или `rpm` репозиторий.
          </div>
        ) : (
          <table className="w-full text-sm text-left border-collapse">
            <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
              <tr>
                <th className="px-4 py-3">Имя</th>
                <th className="px-4 py-3">Формат</th>
                <th className="px-4 py-3">Тип</th>
                <th className="px-4 py-3">Статус</th>
                <th className="px-4 py-3">BlobStore</th>
                <th className="px-4 py-3">URL</th>
                <th className="px-4 py-3 text-right">Действия</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--ar-border)]">
              {repos.map((r) => {
                const hasGPG = Boolean(r.config.apt?.gpg_public_key || r.config.rpm?.gpg_public_key);
                return (
                  <tr
                    key={r.id}
                    className={`hover:bg-[var(--ar-hover)]/40 ${
                      selectedRepoName === r.name ? 'bg-[var(--ar-primary-soft)]/35' : ''
                    }`}
                  >
                    <td className="px-4 py-3 font-semibold">
                      <button
                        type="button"
                        onClick={() => setSelectedRepoName(selectedRepoName === r.name ? null : r.name)}
                        className="text-left hover:text-[var(--ar-primary)] cursor-pointer underline-offset-2 hover:underline"
                      >
                        {r.name}
                      </button>
                    </td>
                    <td className="px-4 py-3">
                      <span className="px-2 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] text-xs font-mono font-semibold">
                        {r.format}
                      </span>
                    </td>
                    <td className="px-4 py-3">
                      <span
                        className={`px-2 py-0.5 rounded border text-xs font-mono ${
                          r.type === 'mirroring'
                            ? 'border-[var(--ar-primary)] bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] font-semibold'
                            : 'border-[var(--ar-border)] bg-[var(--ar-surface-alt)]'
                        }`}
                      >
                        {r.type}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-xs">
                      <div className="flex flex-col gap-1">
                        <span
                          className={`inline-flex items-center gap-1 font-semibold ${
                            r.online ? 'text-[var(--ar-success)]' : 'text-[var(--ar-text-muted)]'
                          }`}
                        >
                          ● {r.online ? 'Online' : 'Offline'}
                        </span>
                        {r.proxy_status?.auto_blocked && (
                          <span className="inline-flex items-center gap-1 text-[var(--ar-warning)] font-medium">
                            <AlertTriangle className="w-3 h-3" />
                            Auto-Blocked
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="px-4 py-3 text-xs font-mono text-[var(--ar-text-muted)]">
                      {r.blob_store_name}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex items-center gap-1.5 max-w-xs">
                        <span className="font-mono text-xs truncate text-[var(--ar-text-muted)]">
                          {r.url}
                        </span>
                        <button
                          type="button"
                          onClick={() => copyText('url-' + r.id, r.url)}
                          title="Копировать URL"
                          className="p-1 rounded hover:bg-[var(--ar-hover)] cursor-pointer shrink-0"
                        >
                          {copiedKey === 'url-' + r.id ? (
                            <Check className="w-3.5 h-3.5 text-[var(--ar-success)]" />
                          ) : (
                            <Copy className="w-3.5 h-3.5" />
                          )}
                        </button>
                      </div>
                    </td>
                    <td className="px-4 py-3 text-right">
                      <div className="inline-flex items-center gap-1">
                        <Link
                          to={`/browse/${encodeURIComponent(r.name)}`}
                          title="Открыть в дереве Browse"
                          className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-primary)]"
                        >
                          <FolderTree className="w-4 h-4" />
                        </Link>
                        {hasGPG && (
                          <a
                            href={`/api/v1/repositories/${encodeURIComponent(r.name)}/gpg-key`}
                            download={`${r.name}-public.asc`}
                            title="Скачать публичный GPG-ключ (.asc)"
                            className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-primary)]"
                          >
                            <KeyRound className="w-4 h-4" />
                          </a>
                        )}
                        {r.type === 'proxy' &&
                          hasPermission(me.user, `ar:repository-admin:${r.format}:${r.name}:edit`) && (
                            <button
                              type="button"
                              onClick={() => invalidateMut.mutate(r.name)}
                              title="Invalidate Cache (сбросить кэш и Auto-Block)"
                              className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-warning)] cursor-pointer"
                            >
                              <RotateCcw className="w-4 h-4" />
                            </button>
                          )}
                        {r.type === 'mirroring' &&
                          hasPermission(me.user, `ar:repository-admin:${r.format}:${r.name}:edit`) && (
                            <>
                              <button
                                type="button"
                                disabled={mirrorDryRunMut.isPending}
                                onClick={() => mirrorDryRunMut.mutate(r.name)}
                                title="Оценить объём зеркала (Dry-Run)"
                                className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-primary)] cursor-pointer disabled:opacity-50"
                              >
                                <Gauge className="w-4 h-4" />
                              </button>
                              <button
                                type="button"
                                disabled={mirrorSyncMut.isPending}
                                onClick={() => mirrorSyncMut.mutate(r.name)}
                                title="Синхронизировать зеркало (Mirror Sync)"
                                className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-success)] cursor-pointer disabled:opacity-50"
                              >
                                <CloudDownload className="w-4 h-4" />
                              </button>
                            </>
                          )}
                        {hasPermission(me.user, `ar:repository-admin:${r.format}:${r.name}:edit`) && (
                          <>
                            <button
                              type="button"
                              onClick={() => startEdit(r)}
                              title="Редактировать настройки репозитория"
                              className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-primary)] cursor-pointer"
                            >
                              <Pencil className="w-4 h-4" />
                            </button>
                            <button
                              type="button"
                              onClick={() => rebuildMut.mutate(r.name)}
                              title="Rebuild Index (метаданные, BrowseNode, Search)"
                              className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-text)] cursor-pointer"
                            >
                              <RefreshCw className="w-4 h-4" />
                            </button>
                            <button
                              type="button"
                              onClick={() => toggleOnlineMut.mutate(r)}
                              title={r.online ? 'Перевести в Offline' : 'Включить Online'}
                              className="p-1.5 rounded hover:bg-[var(--ar-hover)] text-[var(--ar-text)] cursor-pointer"
                            >
                              <Power className="w-4 h-4" />
                            </button>
                          </>
                        )}
                        {hasPermission(me.user, `ar:repository-admin:${r.format}:${r.name}:delete`) && (
                          <button
                            type="button"
                            onClick={async () => {
                              const ok = await confirmAction({
                                title: 'Удаление репозитория',
                                message: `Удалить репозиторий «${r.name}» и все его артефакты?`,
                              });
                              if (ok) {
                                deleteMut.mutate(r.name);
                              }
                            }}
                            title="Удалить репозиторий"
                            className="p-1.5 rounded hover:bg-red-100 dark:hover:bg-red-950 text-[var(--ar-danger)] cursor-pointer"
                          >
                            <Trash2 className="w-4 h-4" />
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>

      {/* Карточка выбранного репозитория: GPG-ключ и сниппеты подключения */}
      {detailData && (
        <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 className="text-base font-bold">
                Подключение и метаданные: {detailData.repository.name}
              </h2>
              <p className="text-xs text-[var(--ar-text-muted)]">
                URL: <span className="font-mono">{detailData.repository.url}</span>
                {detailData.repository.config.proxy?.remote_url && (
                  <>
                    {' '}
                    · Upstream:{' '}
                    <span className="font-mono">{detailData.repository.config.proxy.remote_url}</span>
                  </>
                )}
                {detailData.repository.config.mirroring?.remote_url && (
                  <>
                    {' '}
                    · Mirror Upstream:{' '}
                    <span className="font-mono">{detailData.repository.config.mirroring.remote_url}</span>
                    {' · '}
                    <span>
                      Режим:{' '}
                      <strong>
                        {detailData.repository.config.mirroring.signing_mode === 'upstream_verbatim'
                          ? '1-в-1 (оригинальная подпись)'
                          : 're_sign (локальная GPG-подпись)'}
                      </strong>
                    </span>
                    {' · '}
                    <span>
                      Prune:{' '}
                      <strong>{detailData.repository.config.mirroring.prune ? 'включён' : 'выключен'}</strong>
                    </span>
                  </>
                )}
              </p>
            </div>
            <div className="flex items-center gap-2">
              {hasPermission(
                me.user,
                `ar:repository-admin:${detailData.repository.format}:${detailData.repository.name}:edit`
              ) && (
                <button
                  type="button"
                  onClick={() => startEdit(detailData.repository)}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] text-xs font-semibold cursor-pointer"
                >
                  <Pencil className="w-3.5 h-3.5 text-[var(--ar-primary)]" />
                  <span>Редактировать</span>
                </button>
              )}
              <button
                type="button"
                onClick={() => setSelectedRepoName(null)}
                className="p-1.5 rounded hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
          </div>

          {/* Панель управления Mirroring: Dry-Run, Синхронизация, Live-прогресс и История */}
          {detailData.repository.type === 'mirroring' && (() => {
            const activeRun = mirrorRuns.find((r) => r.active || r.status === 'running');
            const pct =
              activeRun && activeRun.to_download > 0
                ? Math.min(100, Math.round((activeRun.downloaded / activeRun.to_download) * 100))
                : activeRun && activeRun.phase === 'rebuilding_index'
                ? 98
                : 0;
            const canEditThis = hasPermission(
              me.user,
              `ar:repository-admin:${detailData.repository.format}:${detailData.repository.name}:edit`
            );
            return (
              <div className="p-4 rounded-xl bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="flex items-center gap-2 text-sm font-semibold">
                    <CloudDownload className="w-4 h-4 text-[var(--ar-primary)]" />
                    <span>Управление зеркалированием (Mirror Sync)</span>
                  </div>
                  {canEditThis && (
                    <div className="flex flex-wrap items-center gap-2">
                      <button
                        type="button"
                        disabled={mirrorDryRunMut.isPending || Boolean(activeRun)}
                        onClick={() => mirrorDryRunMut.mutate(detailData.repository.name)}
                        className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] hover:bg-[var(--ar-hover)] text-xs font-semibold cursor-pointer disabled:opacity-50"
                      >
                        <Gauge className="w-3.5 h-3.5 text-[var(--ar-primary)]" />
                        <span>{mirrorDryRunMut.isPending ? 'Оценка...' : 'Оценить объём (Dry-Run)'}</span>
                      </button>
                      {!activeRun ? (
                        <button
                          type="button"
                          disabled={mirrorSyncMut.isPending}
                          onClick={() => mirrorSyncMut.mutate(detailData.repository.name)}
                          className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-xs font-semibold cursor-pointer disabled:opacity-50"
                        >
                          <Play className="w-3.5 h-3.5" />
                          <span>{mirrorSyncMut.isPending ? 'Запуск...' : 'Синхронизировать зеркало'}</span>
                        </button>
                      ) : (
                        <button
                          type="button"
                          disabled={mirrorStopMut.isPending}
                          onClick={() => mirrorStopMut.mutate(detailData.repository.name)}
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
                {dryRunResult && dryRunResult.repository_name === detailData.repository.name && (
                  <div className="p-3.5 rounded-lg bg-[var(--ar-surface)] border border-[var(--ar-border)] space-y-2.5 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="font-semibold">Результат оценки объёма (Dry-Run)</span>
                      <button
                        type="button"
                        onClick={() => setDryRunResult(null)}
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
          })()}

          {(detailData.repository.config.apt?.gpg_key_fingerprint ||
            detailData.repository.config.rpm?.gpg_key_fingerprint) && (
            <div className="p-3 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] flex flex-wrap items-center justify-between gap-3">
              <div className="text-xs space-y-0.5">
                <div className="font-semibold flex items-center gap-1.5">
                  <KeyRound className="w-3.5 h-3.5 text-[var(--ar-primary)]" />
                  <span>Ключ GPG подписи репозитория</span>
                </div>
                <div className="font-mono text-[var(--ar-text-muted)]">
                  Fingerprint:{' '}
                  {detailData.repository.config.apt?.gpg_key_fingerprint ||
                    detailData.repository.config.rpm?.gpg_key_fingerprint}
                </div>
              </div>
              <a
                href={`/api/v1/repositories/${encodeURIComponent(detailData.repository.name)}/gpg-key`}
                download={`${detailData.repository.name}-public.asc`}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[var(--ar-primary)] text-white text-xs font-medium no-underline"
              >
                <Download className="w-3.5 h-3.5" />
                <span>Скачать публичный ключ (.asc)</span>
              </a>
            </div>
          )}

          {detailData.snippets && detailData.snippets.length > 0 && (
            <div className="space-y-3">
              {detailData.snippets.map((sn, idx) => (
                <div key={idx} className="space-y-1">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold">{sn.title}</span>
                    <button
                      type="button"
                      onClick={() => copyText('sn-' + idx, sn.command)}
                      className="inline-flex items-center gap-1 text-xs text-[var(--ar-primary)] hover:underline cursor-pointer"
                    >
                      {copiedKey === 'sn-' + idx ? (
                        <>
                          <Check className="w-3.5 h-3.5" /> Скопировано
                        </>
                      ) : (
                        <>
                          <Copy className="w-3.5 h-3.5" /> Копировать
                        </>
                      )}
                    </button>
                  </div>
                  <pre className="p-3 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)] text-xs font-mono overflow-x-auto whitespace-pre-wrap">
                    {sn.command}
                  </pre>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
