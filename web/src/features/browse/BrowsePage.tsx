import React, { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useNavigate, useParams, useSearchParams } from 'react-router-dom';
import {
  ArrowLeft,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Database,
  Download,
  File,
  Folder,
  FolderOpen,
  FolderTree,
  KeyRound,
  RefreshCw,
  Search as SearchIcon,
  Terminal,
  Trash2,
} from 'lucide-react';
import { api, ApiError, hasPermission, type BrowseNode, type MeResponse } from '../../api/client';
import { useConfirm } from '../../components/ConfirmDialog';

function formatBytes(b = 0): string {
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

interface TreeBranchProps {
  repoName: string;
  repoType?: string;
  path: string;
  depth: number;
  selectedAssetId: string | null;
  onSelectAsset: (assetId: string) => void;
  refreshKey: number;
}

function TreeBranch({
  repoName,
  repoType,
  path,
  depth,
  selectedAssetId,
  onSelectAsset,
  refreshKey,
}: TreeBranchProps) {
  const { data: nodes = [], isLoading, isError, error } = useQuery({
    queryKey: ['browse-nodes', repoName, path, refreshKey],
    queryFn: ({ signal }) => api.browseRepository(repoName, path, signal),
    staleTime: 45_000,
    refetchOnWindowFocus: false,
  });
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});

  if (isLoading) {
    return (
      <div style={{ paddingLeft: `${depth * 16 + 12}px` }} className="py-1 text-xs text-[var(--ar-text-muted)]">
        Загрузка...
      </div>
    );
  }
  if (isError) {
    return (
      <div style={{ paddingLeft: `${depth * 16 + 12}px` }} className="p-3 text-xs text-[var(--ar-danger)]">
        Не удалось загрузить дерево файлов: {error instanceof ApiError ? error.message : 'ошибка запроса'}
      </div>
    );
  }
  if (nodes.length === 0 && depth === 0) {
    const emptyHint =
      repoType === 'mirroring'
        ? 'Зеркало пока пусто. Запустите синхронизацию в разделе «Администрирование → Репозитории».'
        : repoType === 'proxy'
          ? 'Кэш proxy-репозитория пока пуст. Артефакты появятся здесь после первого запроса клиента.'
          : 'Репозиторий пока пуст. Загрузите артефакты через раздел «Загрузка» или CLI.';
    return (
      <div className="p-4 text-xs text-[var(--ar-text-muted)]">
        {emptyHint}
      </div>
    );
  }

  return (
    <div>
      {nodes.map((node: BrowseNode) => {
        const isOpen = Boolean(expanded[node.request_path]);
        const isSelected = Boolean(node.asset_id && node.asset_id === selectedAssetId);
        return (
          <div key={node.id}>
            <button
              type="button"
              onClick={() => {
                if (node.is_leaf && node.asset_id) {
                  onSelectAsset(node.asset_id);
                } else {
                  setExpanded((prev) => ({ ...prev, [node.request_path]: !prev[node.request_path] }));
                  if (node.asset_id) {
                    onSelectAsset(node.asset_id);
                  }
                }
              }}
              style={{ paddingLeft: `${depth * 16 + 10}px` }}
              className={`w-full flex items-center gap-2 py-1.5 pr-3 text-left text-sm rounded-md transition-colors cursor-pointer ${
                isSelected
                  ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] font-semibold'
                  : 'hover:bg-[var(--ar-hover)] text-[var(--ar-text)]'
              }`}
            >
              {node.is_leaf ? (
                <>
                  <span className="w-3.5 shrink-0" />
                  <File className="w-4 h-4 shrink-0 text-[var(--ar-text-muted)]" />
                </>
              ) : (
                <>
                  {isOpen ? (
                    <ChevronDown className="w-3.5 h-3.5 shrink-0 text-[var(--ar-text-muted)]" />
                  ) : (
                    <ChevronRight className="w-3.5 h-3.5 shrink-0 text-[var(--ar-text-muted)]" />
                  )}
                  {isOpen ? (
                    <FolderOpen className="w-4 h-4 shrink-0 text-[var(--ar-primary)]" />
                  ) : (
                    <Folder className="w-4 h-4 shrink-0 text-[var(--ar-primary)]" />
                  )}
                </>
              )}
              <span className="truncate font-mono text-xs">{node.display_name}</span>
            </button>

            {!node.is_leaf && isOpen && (
              <TreeBranch
                repoName={repoName}
                repoType={repoType}
                path={node.request_path}
                depth={depth + 1}
                selectedAssetId={selectedAssetId}
                onSelectAsset={onSelectAsset}
                refreshKey={refreshKey}
              />
            )}
          </div>
        );
      })}
    </div>
  );
}

export function BrowsePage({ me }: { me: MeResponse }) {
  const { repo: repoParam } = useParams();
  const [searchParams] = useSearchParams();
  const formatFilter = (searchParams.get('format') || '').trim().toLowerCase();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const confirmAction = useConfirm();

  const { data: repos = [], isLoading } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });

  const [selectedRepo, setSelectedRepo] = useState(repoParam ?? '');
  const [selectedAssetId, setSelectedAssetId] = useState<string | null>(null);
  const [repoFilter, setRepoFilter] = useState('');
  const [refreshKey, setRefreshKey] = useState(0);
  const [copied, setCopied] = useState('');
  const [errMsg, setErrMsg] = useState('');

  useEffect(() => {
    if (repoParam) {
      if (repos.length === 0 || repos.some((r) => r.name === repoParam)) {
        setSelectedRepo(repoParam);
      } else {
        setSelectedRepo('');
      }
      setSelectedAssetId(null);
    } else {
      setSelectedRepo('');
      setSelectedAssetId(null);
    }
  }, [repoParam, repos]);

  const currentRepo = repos.find((r) => r.name === selectedRepo);

  const formatFilteredRepos = formatFilter
    ? repos.filter((r) => r.format.toLowerCase() === formatFilter)
    : repos;

  const filteredRepos = formatFilteredRepos.filter((r) => {
    const q = repoFilter.trim().toLowerCase();
    if (!q) return true;
    return (
      r.name.toLowerCase().includes(q) ||
      r.format.toLowerCase().includes(q) ||
      r.type.toLowerCase().includes(q)
    );
  });

  const formatQuerySuffix = formatFilter ? `?format=${encodeURIComponent(formatFilter)}` : '';

  const enterRepo = (name: string) => {
    setSelectedRepo(name);
    setSelectedAssetId(null);
    navigate(`/browse/${encodeURIComponent(name)}${formatQuerySuffix}`);
  };

  const exitToRepoList = () => {
    setSelectedRepo('');
    setSelectedAssetId(null);
    navigate(`/browse${formatQuerySuffix}`);
  };

  const { data: repoDetail, isLoading: repoDetailLoading } = useQuery({
    queryKey: ['repository-detail', selectedRepo],
    queryFn: ({ signal }) => api.getRepository(selectedRepo, signal),
    enabled: Boolean(selectedRepo && currentRepo),
  });

  const { data: assetDetail, isLoading: assetLoading } = useQuery({
    queryKey: ['asset-detail', selectedAssetId],
    queryFn: ({ signal }) => api.getAsset(selectedAssetId!, signal),
    enabled: Boolean(selectedAssetId),
  });

  const deleteAssetMut = useMutation({
    mutationFn: (id: string) => api.deleteAsset(id),
    onSuccess: () => {
      setSelectedAssetId(null);
      setRefreshKey((k) => k + 1);
      qc.invalidateQueries({ queryKey: ['browse-nodes'] });
    },
    onError: (e) => setErrMsg(e instanceof ApiError ? e.message : 'Ошибка удаления ассета'),
  });

  const copyVal = async (key: string, val: string) => {
    try {
      await navigator.clipboard.writeText(val);
      setCopied(key);
      setTimeout(() => setCopied(''), 1500);
    } catch {
      // ignore
    }
  };

  const canDelete =
    currentRepo &&
    hasPermission(me.user, `ar:repository-view:${currentRepo.format}:${currentRepo.name}:delete`);

  return (
    <div className="max-w-7xl space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <FolderTree className="w-5 h-5 text-[var(--ar-primary)]" />
            <span>Обзор дерева репозиториев (Browse)</span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-0.5">
            Иерархическая навигация по ассетам, просмотр контрольных сумм и сниппетов подключения.
          </p>
        </div>

        <div className="flex items-center gap-2">
          {selectedRepo && (
            <button
              type="button"
              onClick={exitToRepoList}
              className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] hover:bg-[var(--ar-hover)] text-sm font-medium cursor-pointer"
            >
              <ArrowLeft className="w-4 h-4" />
              <span>Все репозитории</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => {
              setRefreshKey((k) => k + 1);
              qc.invalidateQueries({ queryKey: ['repositories'] });
            }}
            title="Обновить дерево"
            className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] hover:bg-[var(--ar-hover)] cursor-pointer"
          >
            <RefreshCw className="w-4 h-4" />
          </button>
        </div>
      </div>

      {errMsg && (
        <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">
          {errMsg}
        </div>
      )}

      {isLoading ? (
        <div className="p-6 text-sm text-[var(--ar-text-muted)]">Загрузка репозиториев...</div>
      ) : repos.length === 0 ? (
        <div className="p-8 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm text-[var(--ar-text-muted)]">
          Нет репозиториев, доступных для просмотра. Обратитесь к администратору для выдачи прав или войдите в систему.
        </div>
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
          {/* Левая колонка: список всех репозиториев ИЛИ дерево файлов выбранного репозитория */}
          <div className="lg:col-span-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] p-3 min-h-[420px] max-h-[75vh] overflow-y-auto">
            {!selectedRepo ? (
              <div className="space-y-2">
                <div className="px-2 pb-2 border-b border-[var(--ar-border)] flex items-center justify-between gap-2">
                  <span className="text-xs font-semibold uppercase tracking-wide text-[var(--ar-text-muted)]">
                    {formatFilter
                      ? `Репозитории: ${formatFilter.toUpperCase()} (${formatFilteredRepos.length})`
                      : `Репозитории (${repos.length})`}
                  </span>
                </div>
                {formatFilteredRepos.length > 3 && (
                  <div className="relative px-1">
                    <SearchIcon className="w-3.5 h-3.5 absolute left-3.5 top-1/2 -translate-y-1/2 text-[var(--ar-text-muted)]" />
                    <input
                      type="search"
                      value={repoFilter}
                      onChange={(e) => setRepoFilter(e.target.value)}
                      placeholder="Фильтр по имени, формату или типу..."
                      className="w-full pl-8 pr-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs focus:outline-none focus:ring-2 focus:ring-[var(--ar-primary)]"
                    />
                  </div>
                )}
                {filteredRepos.length === 0 ? (
                  <div className="p-4 text-xs text-[var(--ar-text-muted)]">
                    {formatFilter && !repoFilter
                      ? `Репозитории формата ${formatFilter.toUpperCase()} не найдены.`
                      : `По фильтру «${repoFilter}» репозитории не найдены.`}
                  </div>
                ) : (
                  <div className="space-y-1">
                    {filteredRepos.map((r) => {
                      const typeBadgeClass =
                        r.type === 'mirroring'
                          ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30'
                          : r.type === 'proxy'
                            ? 'bg-amber-500/15 text-amber-700 dark:text-amber-300 border-amber-500/30'
                            : 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] border-[var(--ar-primary)]/20';
                      return (
                        <button
                          key={r.id}
                          type="button"
                          onClick={() => enterRepo(r.name)}
                          className="w-full flex items-center justify-between gap-2 px-2.5 py-2.5 rounded-lg text-left hover:bg-[var(--ar-hover)] transition-colors cursor-pointer group"
                        >
                          <div className="flex items-center gap-2.5 min-w-0">
                            <Database className="w-4 h-4 shrink-0 text-[var(--ar-primary)]" />
                            <div className="min-w-0">
                              <div className="text-sm font-semibold truncate flex items-center gap-1.5">
                                <span className="truncate">{r.name}</span>
                                {!r.online && (
                                  <span className="text-[10px] px-1.5 py-0.5 rounded bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] font-normal">
                                    Offline
                                  </span>
                                )}
                              </div>
                            </div>
                          </div>
                          <div className="flex items-center gap-1.5 shrink-0">
                            {!formatFilter && (
                              <span className="text-[11px] font-mono uppercase px-1.5 py-0.5 rounded bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-[var(--ar-text-muted)]">
                                {r.format}
                              </span>
                            )}
                            <span className={`text-[11px] font-mono px-1.5 py-0.5 rounded border ${typeBadgeClass}`}>
                              {r.type}
                            </span>
                            <ChevronRight className="w-4 h-4 text-[var(--ar-text-muted)] group-hover:text-[var(--ar-primary)]" />
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            ) : (
              <>
                <div className="mb-2 pb-2 border-b border-[var(--ar-border)] space-y-1.5">
                  <button
                    type="button"
                    onClick={exitToRepoList}
                    className="w-full px-2 py-1.5 rounded-md flex items-center gap-1.5 text-xs font-medium text-[var(--ar-text-muted)] hover:text-[var(--ar-text)] hover:bg-[var(--ar-hover)] transition-colors cursor-pointer"
                  >
                    <ArrowLeft className="w-3.5 h-3.5 shrink-0" />
                    <span>
                      {formatFilter
                        ? `${formatFilter.toUpperCase()} репозитории (${formatFilteredRepos.length})`
                        : `Все репозитории (${repos.length})`}
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setSelectedAssetId(null)}
                    title="Показать конфигурацию подключения репозитория"
                    className={`w-full px-2.5 py-2 flex items-center justify-between text-xs rounded-md transition-colors cursor-pointer ${
                      !selectedAssetId
                        ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] font-semibold'
                        : 'text-[var(--ar-text)] hover:bg-[var(--ar-hover)]'
                    }`}
                  >
                    <span className="inline-flex items-center gap-1.5 font-semibold truncate">
                      <Database className="w-3.5 h-3.5 shrink-0" />
                      <span className="truncate">{selectedRepo}</span>
                    </span>
                    <span className="font-mono shrink-0">
                      {currentRepo?.format} / {currentRepo?.type}
                    </span>
                  </button>
                </div>
                <TreeBranch
                  repoName={selectedRepo}
                  repoType={currentRepo?.type}
                  path=""
                  depth={0}
                  selectedAssetId={selectedAssetId}
                  onSelectAsset={setSelectedAssetId}
                  refreshKey={refreshKey}
                />
              </>
            )}
          </div>

          {/* Правая колонка: подсказка корня, конфигурация репозитория в ОС либо детали выбранного ассета */}
          <div className="lg:col-span-7 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] p-5 min-h-[420px]">
            {!selectedRepo ? (
              <div className="h-full flex flex-col justify-center space-y-4 py-8">
                <div className="flex items-center gap-3">
                  <div className="w-10 h-10 rounded-xl bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] flex items-center justify-center shrink-0">
                    <FolderTree className="w-5 h-5" />
                  </div>
                  <div>
                    <h2 className="text-base font-bold">Выберите репозиторий в дереве слева</h2>
                    <p className="text-sm text-[var(--ar-text-muted)]">
                      Нажмите на нужный репозиторий, чтобы перейти к его файлам и увидеть готовую конфигурацию подключения в ОС.
                    </p>
                  </div>
                </div>
                <div className="grid grid-cols-3 gap-3 pt-2">
                  <div className="p-3 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)]">
                    <div className="text-xs text-[var(--ar-text-muted)]">Hosted</div>
                    <div className="text-xl font-bold mt-0.5">
                      {repos.filter((r) => r.type === 'hosted').length}
                    </div>
                  </div>
                  <div className="p-3 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)]">
                    <div className="text-xs text-[var(--ar-text-muted)]">Proxy</div>
                    <div className="text-xl font-bold mt-0.5">
                      {repos.filter((r) => r.type === 'proxy').length}
                    </div>
                  </div>
                  <div className="p-3 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)]">
                    <div className="text-xs text-[var(--ar-text-muted)]">Mirroring</div>
                    <div className="text-xl font-bold mt-0.5">
                      {repos.filter((r) => r.type === 'mirroring').length}
                    </div>
                  </div>
                </div>
              </div>
            ) : !selectedAssetId ? (
              repoDetailLoading || !repoDetail ? (
                <div className="text-sm text-[var(--ar-text-muted)]">
                  Загрузка конфигурации подключения репозитория...
                </div>
              ) : (
                <div className="space-y-5">
                  <div className="flex flex-wrap items-start justify-between gap-3 pb-3 border-b border-[var(--ar-border)]">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2 text-xs text-[var(--ar-text-muted)] font-mono">
                        <span className="uppercase font-semibold text-[var(--ar-primary)]">
                          {repoDetail.repository.format}
                        </span>
                        <span>·</span>
                        <span>{repoDetail.repository.type}</span>
                        <span>·</span>
                        <span
                          className={
                            repoDetail.repository.online
                              ? 'text-[var(--ar-success)] font-semibold'
                              : 'text-[var(--ar-text-muted)]'
                          }
                        >
                          {repoDetail.repository.online ? 'Online' : 'Offline'}
                        </span>
                      </div>
                      <h2 className="text-base font-bold mt-0.5 flex items-center gap-2">
                        <Terminal className="w-4 h-4 text-[var(--ar-primary)] shrink-0" />
                        <span>Подключение репозитория «{repoDetail.repository.name}» в ОС</span>
                      </h2>
                    </div>
                  </div>

                  {/* Прямой URL репозитория */}
                  <div className="space-y-1.5">
                    <div className="text-xs font-semibold uppercase text-[var(--ar-text-muted)]">
                      URL репозитория
                    </div>
                    <div className="flex items-center justify-between gap-2 px-3 py-2 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)] text-xs">
                      <span className="font-mono truncate flex-1">{repoDetail.repository.url}</span>
                      <button
                        type="button"
                        onClick={() => copyVal('repo-url', repoDetail.repository.url)}
                        className="inline-flex items-center gap-1 text-[var(--ar-primary)] hover:underline cursor-pointer shrink-0"
                      >
                        {copied === 'repo-url' ? (
                          <>
                            <Check className="w-3.5 h-3.5 text-[var(--ar-success)]" /> Скопировано
                          </>
                        ) : (
                          <>
                            <Copy className="w-3.5 h-3.5" /> Копировать
                          </>
                        )}
                      </button>
                    </div>
                  </div>

                  {/* GPG-ключ, если настроен для hosted APT/RPM */}
                  {(repoDetail.repository.config.apt?.gpg_key_fingerprint ||
                    repoDetail.repository.config.rpm?.gpg_key_fingerprint) && (
                    <div className="p-3 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] flex flex-wrap items-center justify-between gap-3">
                      <div className="text-xs space-y-0.5">
                        <div className="font-semibold flex items-center gap-1.5">
                          <KeyRound className="w-3.5 h-3.5 text-[var(--ar-primary)]" />
                          <span>Публичный GPG-ключ подписи</span>
                        </div>
                        <div className="font-mono text-[var(--ar-text-muted)]">
                          {repoDetail.repository.config.apt?.gpg_key_fingerprint ||
                            repoDetail.repository.config.rpm?.gpg_key_fingerprint}
                        </div>
                      </div>
                      <a
                        href={`/api/v1/repositories/${encodeURIComponent(repoDetail.repository.name)}/gpg-key`}
                        download={`${repoDetail.repository.name}-public.asc`}
                        className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-xs font-medium no-underline"
                      >
                        <Download className="w-3.5 h-3.5" />
                        <span>Скачать ключ (.asc)</span>
                      </a>
                    </div>
                  )}

                  {/* Сниппеты настройки ОС / клиента */}
                  {repoDetail.snippets && repoDetail.snippets.length > 0 ? (
                    <div className="space-y-3">
                      <h3 className="text-xs font-semibold uppercase text-[var(--ar-text-muted)]">
                        Конфигурация настройки в ОС и пакетных менеджерах
                      </h3>
                      {repoDetail.snippets.map((sn, idx) => (
                        <div key={idx} className="space-y-1">
                          <div className="flex items-center justify-between text-xs">
                            <span className="font-medium">{sn.title}</span>
                            <button
                              type="button"
                              onClick={() => copyVal('repo-snip-' + idx, sn.command)}
                              className="inline-flex items-center gap-1 text-[var(--ar-primary)] hover:underline cursor-pointer"
                            >
                              {copied === 'repo-snip-' + idx ? (
                                <>
                                  <Check className="w-3.5 h-3.5 text-[var(--ar-success)]" /> Скопировано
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
                  ) : (
                    <div className="text-xs text-[var(--ar-text-muted)]">
                      Выберите файл в дереве слева, чтобы увидеть метаданные и хэши.
                    </div>
                  )}

                  <div className="pt-2 border-t border-[var(--ar-border)] text-xs text-[var(--ar-text-muted)]">
                    Подсказка: выберите любой файл в дереве слева, чтобы просмотреть его контрольные суммы, метаданные и прямую ссылку на скачивание.
                  </div>
                </div>
              )
            ) : assetLoading || !assetDetail ? (
              <div className="text-sm text-[var(--ar-text-muted)]">Загрузка карточки ассета...</div>
            ) : (
              <div className="space-y-5">
                <div>
                  <button
                    type="button"
                    onClick={() => setSelectedAssetId(null)}
                    className="inline-flex items-center gap-1 text-xs text-[var(--ar-primary)] hover:underline cursor-pointer mb-2"
                  >
                    <ArrowLeft className="w-3.5 h-3.5" />
                    <span>Конфигурация репозитория «{selectedRepo}»</span>
                  </button>
                </div>
                <div className="flex flex-wrap items-start justify-between gap-3 pb-3 border-b border-[var(--ar-border)]">
                  <div className="min-w-0">
                    <div className="text-xs text-[var(--ar-text-muted)] font-mono">
                      {assetDetail.asset.repository_name} · {assetDetail.asset.format}
                    </div>
                    <h2 className="text-base font-bold break-all mt-0.5 font-mono">
                      {assetDetail.asset.path}
                    </h2>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <a
                      href={`/repository/${encodeURIComponent(assetDetail.asset.repository_name || selectedRepo)}/${assetDetail.asset.path.split('/').filter(Boolean).map(encodeURIComponent).join('/')}`}
                      className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-xs font-semibold no-underline"
                    >
                      <Download className="w-3.5 h-3.5" />
                      <span>Скачать</span>
                    </a>
                    {canDelete && (
                      <button
                        type="button"
                        onClick={async () => {
                          const ok = await confirmAction({
                            title: 'Удаление ассета',
                            message: `Удалить ассет «${assetDetail.asset.path}»? Это действие необратимо.`,
                          });
                          if (ok) {
                            deleteAssetMut.mutate(assetDetail.asset.id);
                          }
                        }}
                        disabled={deleteAssetMut.isPending}
                        className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-xs font-semibold hover:bg-red-50 dark:hover:bg-red-950 cursor-pointer"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                        <span>Удалить</span>
                      </button>
                    )}
                  </div>
                </div>

                {/* Метаданные */}
                <div className="grid grid-cols-2 sm:grid-cols-3 gap-3 text-xs">
                  <div className="p-2.5 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)]">
                    <div className="text-[var(--ar-text-muted)]">Размер</div>
                    <div className="font-semibold mt-0.5">{formatBytes(assetDetail.asset.blob_size)}</div>
                  </div>
                  <div className="p-2.5 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)]">
                    <div className="text-[var(--ar-text-muted)]">Content-Type</div>
                    <div className="font-mono mt-0.5 truncate">{assetDetail.asset.content_type || '—'}</div>
                  </div>
                  <div className="p-2.5 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)]">
                    <div className="text-[var(--ar-text-muted)]">Последнее скачивание</div>
                    <div className="mt-0.5">
                      {assetDetail.asset.last_downloaded
                        ? new Date(assetDetail.asset.last_downloaded).toLocaleString('ru-RU')
                        : 'Ещё не скачивался'}
                    </div>
                  </div>
                </div>

                {/* Контрольные суммы */}
                {assetDetail.asset.checksums && (
                  <div className="space-y-2">
                    <h3 className="text-xs font-semibold uppercase text-[var(--ar-text-muted)]">
                      Контрольные суммы
                    </h3>
                    <div className="space-y-1.5">
                      {(['sha256', 'sha1', 'md5', 'sha512'] as const).map((alg) => {
                        const val = assetDetail.asset.checksums?.[alg];
                        if (!val) return null;
                        return (
                          <div
                            key={alg}
                            className="flex items-center justify-between gap-2 px-3 py-1.5 rounded-lg bg-[var(--ar-bg)] border border-[var(--ar-border)] text-xs"
                          >
                            <span className="font-semibold uppercase w-14 shrink-0 text-[var(--ar-text-muted)]">
                              {alg}
                            </span>
                            <span className="font-mono truncate flex-1">{val}</span>
                            <button
                              type="button"
                              onClick={() => copyVal(alg, val)}
                              className="p-1 rounded hover:bg-[var(--ar-hover)] cursor-pointer shrink-0"
                            >
                              {copied === alg ? (
                                <Check className="w-3.5 h-3.5 text-[var(--ar-success)]" />
                              ) : (
                                <Copy className="w-3.5 h-3.5" />
                              )}
                            </button>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                )}

                {/* Сниппеты */}
                {assetDetail.snippets && assetDetail.snippets.length > 0 && (
                  <div className="space-y-2.5">
                    <h3 className="text-xs font-semibold uppercase text-[var(--ar-text-muted)]">
                      Команды использования
                    </h3>
                    {assetDetail.snippets.map((sn, idx) => (
                      <div key={idx} className="space-y-1">
                        <div className="flex items-center justify-between text-xs">
                          <span className="font-medium">{sn.title}</span>
                          <button
                            type="button"
                            onClick={() => copyVal('snip-' + idx, sn.command)}
                            className="inline-flex items-center gap-1 text-[var(--ar-primary)] hover:underline cursor-pointer"
                          >
                            {copied === 'snip-' + idx ? (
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
        </div>
      )}
    </div>
  );
}
