import React, { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useNavigate, useParams } from 'react-router-dom';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  File,
  Folder,
  FolderOpen,
  FolderTree,
  RefreshCw,
  Trash2,
} from 'lucide-react';
import { api, ApiError, hasPermission, type BrowseNode, type MeResponse } from '../../api/client';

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
  path: string;
  depth: number;
  selectedAssetId: string | null;
  onSelectAsset: (assetId: string) => void;
  refreshKey: number;
}

function TreeBranch({
  repoName,
  path,
  depth,
  selectedAssetId,
  onSelectAsset,
  refreshKey,
}: TreeBranchProps) {
  const { data: nodes = [], isLoading } = useQuery({
    queryKey: ['browse-nodes', repoName, path, refreshKey],
    queryFn: () => api.browseRepository(repoName, path),
  });
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});

  if (isLoading) {
    return (
      <div style={{ paddingLeft: `${depth * 16 + 12}px` }} className="py-1 text-xs text-[var(--ar-text-muted)]">
        Загрузка...
      </div>
    );
  }
  if (nodes.length === 0 && depth === 0) {
    return (
      <div className="p-4 text-xs text-[var(--ar-text-muted)]">
        Репозиторий пока пуст. Загрузите артефакты через раздел «Загрузка» или CLI.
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
  const navigate = useNavigate();
  const qc = useQueryClient();

  const { data: repos = [], isLoading } = useQuery({
    queryKey: ['repositories'],
    queryFn: api.listRepositories,
  });

  const [selectedRepo, setSelectedRepo] = useState(repoParam ?? '');
  const [selectedAssetId, setSelectedAssetId] = useState<string | null>(null);
  const [refreshKey, setRefreshKey] = useState(0);
  const [copied, setCopied] = useState('');
  const [errMsg, setErrMsg] = useState('');

  useEffect(() => {
    if (repoParam) {
      setSelectedRepo(repoParam);
      setSelectedAssetId(null);
    } else if (!selectedRepo && repos.length > 0) {
      setSelectedRepo(repos[0].name);
    }
  }, [repoParam, repos, selectedRepo]);

  const currentRepo = repos.find((r) => r.name === selectedRepo);

  const { data: assetDetail, isLoading: assetLoading } = useQuery({
    queryKey: ['asset-detail', selectedAssetId],
    queryFn: () => api.getAsset(selectedAssetId!),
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
          <select
            value={selectedRepo}
            onChange={(e) => {
              const v = e.target.value;
              setSelectedRepo(v);
              setSelectedAssetId(null);
              navigate(v ? `/browse/${encodeURIComponent(v)}` : '/browse');
            }}
            className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm font-medium"
          >
            {repos.length === 0 && <option value="">Нет доступных репозиториев</option>}
            {repos.map((r) => (
              <option key={r.id} value={r.name}>
                {r.name} ({r.format} / {r.type})
              </option>
            ))}
          </select>
          <button
            type="button"
            onClick={() => setRefreshKey((k) => k + 1)}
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
      ) : !selectedRepo ? (
        <div className="p-8 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm text-[var(--ar-text-muted)]">
          Выберите или создайте репозиторий, чтобы просмотреть его содержимое.
        </div>
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
          {/* Левая колонка: дерево BrowseNode */}
          <div className="lg:col-span-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] p-3 min-h-[420px] max-h-[75vh] overflow-y-auto">
            <div className="px-2 pb-2 mb-2 border-b border-[var(--ar-border)] flex items-center justify-between text-xs text-[var(--ar-text-muted)]">
              <span className="font-semibold text-[var(--ar-text)]">{selectedRepo}</span>
              <span className="font-mono">
                {currentRepo?.format} / {currentRepo?.type}
              </span>
            </div>
            <TreeBranch
              repoName={selectedRepo}
              path=""
              depth={0}
              selectedAssetId={selectedAssetId}
              onSelectAsset={setSelectedAssetId}
              refreshKey={refreshKey}
            />
          </div>

          {/* Правая колонка: детали выбранного ассета */}
          <div className="lg:col-span-7 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] p-5 min-h-[420px]">
            {!selectedAssetId ? (
              <div className="h-full flex flex-col items-center justify-center py-16 text-center text-sm text-[var(--ar-text-muted)] space-y-2">
                <FolderTree className="w-8 h-8 opacity-40" />
                <div>Выберите файл в дереве слева, чтобы увидеть метаданные, хэши и команды скачивания.</div>
              </div>
            ) : assetLoading || !assetDetail ? (
              <div className="text-sm text-[var(--ar-text-muted)]">Загрузка карточки ассета...</div>
            ) : (
              <div className="space-y-5">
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
                      href={`/repository/${encodeURIComponent(assetDetail.asset.repository_name || selectedRepo)}/${assetDetail.asset.path}`}
                      className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-xs font-semibold no-underline"
                    >
                      <Download className="w-3.5 h-3.5" />
                      <span>Скачать</span>
                    </a>
                    {canDelete && (
                      <button
                        type="button"
                        onClick={() => {
                          if (confirm(`Удалить ассет «${assetDetail.asset.path}»?`)) {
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
