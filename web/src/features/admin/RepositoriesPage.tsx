import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import {
  AlertTriangle,
  Check,
  Copy,
  Database,
  Download,
  FolderTree,
  KeyRound,
  Pencil,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  Trash2,
  X,
} from 'lucide-react';
import { api, ApiError, hasPermission, type MeResponse, type RepositoryConfig, type RepositoryRecord } from '../../api/client';

export function RepositoriesPage({ me }: { me: MeResponse }) {
  const qc = useQueryClient();
  const canCreateRepo =
    me.authenticated &&
    !me.user?.anonymous &&
    (hasPermission(me.user, 'ar:repository-admin:*:*:add') ||
      ['raw', 'apt', 'rpm', 'pypi', 'npm', 'oci'].some((f) =>
        hasPermission(me.user, `ar:repository-admin:${f}:*:add`)
      ));
  const { data: repos = [], isLoading, error } = useQuery({
    queryKey: ['repositories'],
    queryFn: api.listRepositories,
  });
  const { data: stores = [] } = useQuery({
    queryKey: ['blobstores'],
    queryFn: api.listBlobStores,
    enabled: me.authenticated && hasPermission(me.user, 'ar:blobstores:read'),
  });
  const { data: routingRules = [] } = useQuery({
    queryKey: ['routing-rules'],
    queryFn: api.listRoutingRules,
    enabled: me.authenticated && hasPermission(me.user, 'ar:settings:read'),
  });

  // Состояние формы создания / редактирования
  const [showForm, setShowForm] = useState(false);
  const [editingRepo, setEditingRepo] = useState<RepositoryRecord | null>(null);
  const [name, setName] = useState('');
  const [format, setFormat] = useState<'raw' | 'apt' | 'rpm' | 'pypi' | 'npm' | 'oci'>('raw');
  const [repoType, setRepoType] = useState<'hosted' | 'proxy'>('hosted');
  const [blobStore, setBlobStore] = useState('default');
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

  // APT / RPM + GPG
  const [aptDist, setAptDist] = useState('stable');
  const [aptComp, setAptComp] = useState('main');
  const [aptFlat, setAptFlat] = useState(false);
  const [rpmDepth, setRpmDepth] = useState('0');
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
  const [copiedKey, setCopiedKey] = useState('');

  const { data: detailData } = useQuery({
    queryKey: ['repository-detail', selectedRepoName],
    queryFn: () => api.getRepository(selectedRepoName!),
    enabled: Boolean(selectedRepoName),
  });

  const resetForm = () => {
    setEditingRepo(null);
    setName('');
    setFormat('raw');
    setRepoType('hosted');
    setBlobStore('default');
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
    setAptDist('stable');
    setAptComp('main');
    setAptFlat(false);
    setRpmDepth('0');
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
    setRemoteURL(r.config.proxy?.remote_url || '');
    setContentMaxAge(String(r.config.proxy?.content_max_age_minutes ?? 1440));
    setMetadataMaxAge(String(r.config.proxy?.metadata_max_age_minutes ?? 1440));
    setNegCache(r.config.proxy?.negative_cache_enabled ?? true);
    setAutoBlock(r.config.proxy?.auto_block ?? true);
    setProxyAuthType(r.config.proxy?.auth_type || '');
    setProxyUsername(r.config.proxy?.username || '');
    setProxyPassword('');
    setAptDist(r.config.apt?.distribution || 'stable');
    setAptComp(r.config.apt?.component || 'main');
    setAptFlat(Boolean(r.config.apt?.flat));
    setRpmDepth(String(r.config.rpm?.repodata_depth ?? 0));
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
      } else {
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
      }
      if (format === 'raw') {
        cfg.raw = {
          content_disposition: rawDisposition,
          redirect_index: rawRedirectIndex,
        };
      } else if (format === 'apt') {
        cfg.apt = {
          distribution: aptDist.trim() || 'stable',
          component: aptComp.trim() || 'main',
          flat: aptFlat,
        };
      } else if (format === 'rpm') {
        cfg.rpm = {
          repodata_depth: Math.max(0, Math.min(5, Number(rpmDepth) || 0)),
          gpg_sign: rpmGpgSign,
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
          clear_routing: repoType === 'proxy' && !routingRuleID,
          config: cfg,
          proxy_password: proxyPassword || undefined,
          gpg_private_key: gpgPrivateKey.trim() || undefined,
          gpg_passphrase: gpgPassphrase || undefined,
        });
      }

      return api.createRepository({
        name: name.trim(),
        format,
        type: repoType,
        online,
        blob_store_name: blobStore || 'default',
        routing_rule_id: repoType === 'proxy' && routingRuleID ? routingRuleID : undefined,
        config: cfg,
        proxy_password: proxyPassword || undefined,
        gpg_private_key: gpgPrivateKey.trim() || undefined,
        gpg_passphrase: gpgPassphrase || undefined,
      });
    },
    onSuccess: (saved) => {
      const wasEditing = Boolean(editingRepo);
      resetForm();
      setShowForm(false);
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
            <span>Репозитории (Hosted / Proxy)</span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">
            Управление локальными (`hosted`) и кэширующими прокси (`proxy`) репозиториями для всех 6 форматов v1 (`raw`, `apt`, `rpm`, `pypi`, `npm`, `oci`).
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
                onChange={(e) => setFormat(e.target.value as 'raw' | 'apt' | 'rpm' | 'pypi' | 'npm' | 'oci')}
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
                onChange={(e) => setRepoType(e.target.value as 'hosted' | 'proxy')}
                className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm disabled:opacity-60"
              >
                <option value="hosted">Hosted (внутреннее хранение)</option>
                <option value="proxy">Proxy (кэширующий прокси)</option>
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
                value={blobStore}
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
                    placeholder="stable / bookworm / noble / kali-rolling"
                    className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium mb-1">Компонент (Component)</label>
                  <input
                    value={aptComp}
                    onChange={(e) => setAptComp(e.target.value)}
                    placeholder="main"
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
              {repoType === 'hosted' && (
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
              {repoType === 'hosted' && rpmGpgSign && (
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
                      <span className="px-2 py-0.5 rounded border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-xs font-mono">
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
                            onClick={() => {
                              if (confirm(`Удалить репозиторий «${r.name}» и все его артефакты?`)) {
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
