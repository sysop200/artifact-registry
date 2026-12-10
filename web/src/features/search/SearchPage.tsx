import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, useSearchParams } from 'react-router-dom';
import { Download, FolderTree, Search as SearchIcon } from 'lucide-react';
import { api } from '../../api/client';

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

function encodeAssetDownloadURL(repoName: string, assetPath: string): string {
  const segs = assetPath
    .split('/')
    .filter(Boolean)
    .map((s) => encodeURIComponent(s))
    .join('/');
  return segs ? `/repository/${encodeURIComponent(repoName)}/${segs}` : `/repository/${encodeURIComponent(repoName)}`;
}

export function SearchPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const [mode, setMode] = useState<'components' | 'assets'>('components');
  const [q, setQ] = useState(searchParams.get('q') ?? '');
  const [format, setFormat] = useState(searchParams.get('format') ?? '');
  const [repository, setRepository] = useState(searchParams.get('repository') ?? '');
  const [version, setVersion] = useState(searchParams.get('version') ?? '');
  const [sha256, setSha256] = useState(searchParams.get('sha256') ?? '');

  useEffect(() => {
    setQ(searchParams.get('q') ?? '');
    setFormat(searchParams.get('format') ?? '');
    setRepository(searchParams.get('repository') ?? '');
    setVersion(searchParams.get('version') ?? '');
    setSha256(searchParams.get('sha256') ?? '');
  }, [searchParams]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      const next = new URLSearchParams();
      if (q.trim()) next.set('q', q.trim());
      if (format) next.set('format', format);
      if (repository) next.set('repository', repository);
      if (version.trim()) next.set('version', version.trim());
      if (sha256.trim()) next.set('sha256', sha256.trim());
      if (next.toString() !== searchParams.toString()) {
        setSearchParams(next, { replace: true });
      }
    }, 400);
    return () => window.clearTimeout(timer);
  }, [q, format, repository, version, sha256, searchParams, setSearchParams]);

  const { data: repos = [] } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });

  const activeParams = {
    q: searchParams.get('q') ?? '',
    format: searchParams.get('format') ?? '',
    repository: searchParams.get('repository') ?? '',
    version: searchParams.get('version') ?? '',
    sha256: searchParams.get('sha256') ?? '',
  };

  const compQuery = useQuery({
    queryKey: ['search-components', activeParams],
    queryFn: ({ signal }) => api.searchComponents(activeParams, signal),
    enabled: mode === 'components',
  });

  const assetQuery = useQuery({
    queryKey: ['search-assets', activeParams],
    queryFn: ({ signal }) => api.searchAssets(activeParams, signal),
    enabled: mode === 'assets',
  });

  const submitSearch = (e: React.FormEvent) => {
    e.preventDefault();
    const next = new URLSearchParams();
    if (q.trim()) next.set('q', q.trim());
    if (format) next.set('format', format);
    if (repository) next.set('repository', repository);
    if (version.trim()) next.set('version', version.trim());
    if (sha256.trim()) next.set('sha256', sha256.trim());
    setSearchParams(next);
  };

  return (
    <div className="max-w-7xl space-y-5">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <SearchIcon className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>Поиск компонентов и ассетов</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Полнотекстовый поиск PostgreSQL (`TSVECTOR` + `pg_trgm`) с фильтрацией по формату, репозиторию, версии и контрольной сумме SHA-256.
        </p>
      </div>

      {/* Форма фильтров */}
      <form
        onSubmit={submitSearch}
        className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3"
      >
        <div className="grid grid-cols-1 md:grid-cols-6 gap-3">
          <div className="md:col-span-2">
            <label className="block text-xs font-medium mb-1">Поисковый запрос</label>
            <input
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Имя пакета, путь, фрагмент описания..."
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            />
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Формат</label>
            <select
              value={format}
              onChange={(e) => setFormat(e.target.value)}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            >
              <option value="">Все форматы</option>
              <option value="raw">raw</option>
              <option value="apt">apt</option>
              <option value="rpm">rpm</option>
              <option value="pypi">pypi</option>
              <option value="npm">npm</option>
              <option value="oci">oci (docker)</option>
            </select>
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Репозиторий</label>
            <select
              value={repository}
              onChange={(e) => setRepository(e.target.value)}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            >
              <option value="">Все репозитории</option>
              {repos.map((r) => (
                <option key={r.id} value={r.name}>
                  {r.name}
                </option>
              ))}
            </select>
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">Версия</label>
            <input
              value={version}
              onChange={(e) => setVersion(e.target.value)}
              placeholder="1.0.0"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            />
          </div>
          <div>
            <label className="block text-xs font-medium mb-1">SHA-256</label>
            <input
              value={sha256}
              onChange={(e) => setSha256(e.target.value)}
              placeholder="хэш файла"
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono"
            />
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="inline-flex rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] p-0.5 text-xs font-medium">
            <button
              type="button"
              onClick={() => setMode('components')}
              className={`px-3 py-1.5 rounded-md cursor-pointer ${
                mode === 'components'
                  ? 'bg-[var(--ar-primary)] text-white'
                  : 'text-[var(--ar-text)] hover:bg-[var(--ar-hover)]'
              }`}
            >
              Компоненты
            </button>
            <button
              type="button"
              onClick={() => setMode('assets')}
              className={`px-3 py-1.5 rounded-md cursor-pointer ${
                mode === 'assets'
                  ? 'bg-[var(--ar-primary)] text-white'
                  : 'text-[var(--ar-text)] hover:bg-[var(--ar-hover)]'
              }`}
            >
              Ассеты (файлы)
            </button>
          </div>

          <button
            type="submit"
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer"
          >
            <SearchIcon className="w-4 h-4" />
            <span>Найти</span>
          </button>
        </div>
      </form>

      {/* Результаты */}
      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto">
        {mode === 'components' ? (
          compQuery.isLoading ? (
            <div className="p-6 text-sm text-[var(--ar-text-muted)]">Выполняется поиск...</div>
          ) : (compQuery.data?.items.length ?? 0) === 0 ? (
            <div className="p-8 text-center text-sm text-[var(--ar-text-muted)]">
              По заданным критериям компоненты не найдены.
            </div>
          ) : (
            <table className="w-full text-sm text-left border-collapse">
              <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
                <tr>
                  <th className="px-4 py-3">Компонент</th>
                  <th className="px-4 py-3">Версия</th>
                  <th className="px-4 py-3">Группа / Арх.</th>
                  <th className="px-4 py-3">Репозиторий</th>
                  <th className="px-4 py-3">Формат</th>
                  <th className="px-4 py-3 text-right">Ассеты</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--ar-border)]">
                {compQuery.data!.items.map((c) => (
                  <tr key={c.id} className="hover:bg-[var(--ar-hover)]/40">
                    <td className="px-4 py-3 font-semibold font-mono text-xs">{c.name}</td>
                    <td className="px-4 py-3 font-mono text-xs">{c.version || '—'}</td>
                    <td className="px-4 py-3 font-mono text-xs text-[var(--ar-text-muted)]">
                      {c.namespace || '—'}
                    </td>
                    <td className="px-4 py-3 text-xs">
                      <Link
                        to={`/browse/${encodeURIComponent(c.repository_name)}`}
                        className="inline-flex items-center gap-1 text-[var(--ar-primary)] hover:underline"
                      >
                        <FolderTree className="w-3.5 h-3.5" />
                        <span>{c.repository_name}</span>
                      </Link>
                    </td>
                    <td className="px-4 py-3">
                      <span className="px-2 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] text-xs font-mono">
                        {c.format}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-right">
                      {c.assets.length > 0 && (
                        <a
                          href={encodeAssetDownloadURL(c.repository_name, c.assets[0].path)}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-xs hover:bg-[var(--ar-hover)] no-underline text-[var(--ar-text)]"
                        >
                          <Download className="w-3.5 h-3.5 text-[var(--ar-primary)]" />
                          <span>{formatBytes(c.assets[0].blob_size)}</span>
                        </a>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )
        ) : assetQuery.isLoading ? (
          <div className="p-6 text-sm text-[var(--ar-text-muted)]">Выполняется поиск ассетов...</div>
        ) : (assetQuery.data?.items.length ?? 0) === 0 ? (
          <div className="p-8 text-center text-sm text-[var(--ar-text-muted)]">
            Ассеты не найдены.
          </div>
        ) : (
          <table className="w-full text-sm text-left border-collapse">
            <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
              <tr>
                <th className="px-4 py-3">Путь</th>
                <th className="px-4 py-3">Репозиторий</th>
                <th className="px-4 py-3">Формат</th>
                <th className="px-4 py-3">Размер</th>
                <th className="px-4 py-3">SHA-256</th>
                <th className="px-4 py-3 text-right">Скачать</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--ar-border)]">
              {assetQuery.data!.items.map((a) => (
                <tr key={a.id} className="hover:bg-[var(--ar-hover)]/40">
                  <td className="px-4 py-3 font-mono text-xs break-all">{a.path}</td>
                  <td className="px-4 py-3 text-xs">{a.repository_name}</td>
                  <td className="px-4 py-3">
                    <span className="px-2 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] text-xs font-mono">
                      {a.format}
                    </span>
                  </td>
                  <td className="px-4 py-3 text-xs">{formatBytes(a.blob_size)}</td>
                  <td className="px-4 py-3 font-mono text-xs text-[var(--ar-text-muted)]">
                    {a.checksums?.sha256 ? a.checksums.sha256.slice(0, 16) + '…' : '—'}
                  </td>
                  <td className="px-4 py-3 text-right">
                    <a
                      href={encodeAssetDownloadURL(a.repository_name || '', a.path)}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-[var(--ar-primary)] text-white text-xs no-underline"
                    >
                      <Download className="w-3.5 h-3.5" />
                      <span>Скачать</span>
                    </a>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}
