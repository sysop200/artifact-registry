import React, { useEffect, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { CheckCircle2, FolderTree, Upload as UploadIcon } from 'lucide-react';
import { api, ApiError, hasAnyRepoAdmin, hasPermission, type AssetRecord, type MeResponse } from '../../api/client';

export function UploadPage({ me }: { me: MeResponse }) {
  const { data: repos = [], isLoading } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });

  const hostedRepos = repos.filter(
    (r) =>
      r.type === 'hosted' &&
      r.online &&
      r.format !== 'oci' &&
      hasPermission(me.user, `ar:repository-view:${r.format}:${r.name}:add`)
  );

  const [selectedRepo, setSelectedRepo] = useState('');
  const [directory, setDirectory] = useState('');
  const [customPath, setCustomPath] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [errMsg, setErrMsg] = useState('');
  const [uploaded, setUploaded] = useState<AssetRecord | null>(null);

  useEffect(() => {
    if (!selectedRepo && hostedRepos.length > 0) {
      setSelectedRepo(hostedRepos[0].name);
    }
  }, [hostedRepos, selectedRepo]);

  const currentRepo = hostedRepos.find((r) => r.name === selectedRepo);

  const uploadMut = useMutation({
    mutationFn: () => {
      if (!file || !selectedRepo) {
        throw new Error('Выберите репозиторий и файл');
      }
      return api.uploadComponent(selectedRepo, file, {
        directory: directory.trim() || undefined,
        path: customPath.trim() || undefined,
      });
    },
    onSuccess: (asset) => {
      setUploaded(asset);
      setFile(null);
      setErrMsg('');
    },
    onError: (e) => setErrMsg(e instanceof ApiError ? e.message : (e as Error).message),
  });

  return (
    <div className="max-w-3xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <UploadIcon className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>Загрузка артефактов (Upload)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Загрузите файлы в локальные (`hosted`) репозитории `raw`, `apt` (`.deb`), `rpm` (`.rpm`), `pypi` (`.whl`/`.tar.gz`) или `npm` (`.tgz`). Для `docker / oci` используйте `docker push` / `helm push oci://`.
        </p>
      </div>

      {isLoading ? (
        <div className="text-sm text-[var(--ar-text-muted)]">Загрузка доступных репозиториев...</div>
      ) : hostedRepos.length === 0 ? (
        <div className="p-6 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm text-[var(--ar-text-muted)]">
          Нет доступных активных `hosted`-репозиториев с правами на загрузку.
          {hasAnyRepoAdmin(me.user) ? (
            <>
              {' '}
              Создайте репозиторий в разделе{' '}
              <Link to="/admin/repositories" className="text-[var(--ar-primary)] underline">
                Администрирование → Репозитории
              </Link>
              .
            </>
          ) : (
            ' Обратитесь к администратору для выдачи прав публикации.'
          )}
        </div>
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            setErrMsg('');
            setUploaded(null);
            uploadMut.mutate();
          }}
          className="p-6 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4"
        >
          {errMsg && (
            <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">
              {errMsg}
            </div>
          )}

          <div>
            <label className="block text-xs font-medium mb-1">Целевой Hosted-репозиторий *</label>
            <select
              value={selectedRepo}
              onChange={(e) => {
                setSelectedRepo(e.target.value);
                setUploaded(null);
              }}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            >
              {hostedRepos.map((r) => (
                <option key={r.id} value={r.name}>
                  {r.name} ({r.format})
                </option>
              ))}
            </select>
          </div>

          {currentRepo?.format === 'raw' && (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-medium mb-1">Директория (опционально)</label>
                <input
                  value={directory}
                  onChange={(e) => setDirectory(e.target.value)}
                  placeholder="releases/v1.0"
                  className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
                />
              </div>
              <div>
                <label className="block text-xs font-medium mb-1">Точный путь файла (опционально)</label>
                <input
                  value={customPath}
                  onChange={(e) => setCustomPath(e.target.value)}
                  placeholder="releases/v1.0/app.tar.gz"
                  className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
                />
              </div>
            </div>
          )}

          {currentRepo?.format === 'rpm' && (
            <div>
              <label className="block text-xs font-medium mb-1">Подкаталог в репозитории (опционально)</label>
              <input
                value={directory}
                onChange={(e) => setDirectory(e.target.value)}
                placeholder="el9/x86_64"
                className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
              />
            </div>
          )}

          {currentRepo?.format === 'apt' && (
            <div className="p-3 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-xs text-[var(--ar-text-muted)]">
              Для APT загрузите файл <code>.deb</code> — пакет будет автоматически разобран, размещён в <code>pool/...</code>, а индексы <code>Packages</code>, <code>Release</code> и GPG-подписи <code>InRelease</code>/<code>Release.gpg</code> обновятся автоматически.
            </div>
          )}

          {currentRepo?.format === 'pypi' && (
            <div className="p-3 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-xs text-[var(--ar-text-muted)]">
              Для PyPI загрузите файл <code>.whl</code>, <code>.tar.gz</code> или <code>.zip</code> — метаданные PEP 503/691 извлекутся автоматически.
            </div>
          )}

          {currentRepo?.format === 'npm' && (
            <div className="p-3 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-xs text-[var(--ar-text-muted)]">
              Для npm загрузите архив <code>.tgz</code> (собранный через <code>npm pack</code>) — <code>package.json</code>, <code>shasum</code> и <code>integrity</code> обновят packument автоматически.
            </div>
          )}

          <div>
            <label className="block text-xs font-medium mb-1">
              Файл{' '}
              {currentRepo?.format === 'apt'
                ? '(.deb)'
                : currentRepo?.format === 'rpm'
                  ? '(.rpm)'
                  : currentRepo?.format === 'pypi'
                    ? '(.whl, .tar.gz, .zip)'
                    : currentRepo?.format === 'npm'
                      ? '(.tgz)'
                      : ''}{' '}
              *
            </label>
            <input
              type="file"
              required
              accept={
                currentRepo?.format === 'apt'
                  ? '.deb'
                  : currentRepo?.format === 'rpm'
                    ? '.rpm'
                    : currentRepo?.format === 'pypi'
                      ? '.whl,.tar.gz,.tgz,.zip'
                      : currentRepo?.format === 'npm'
                        ? '.tgz'
                        : undefined
              }
              onChange={(e) => setFile(e.target.files?.[0] ?? null)}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm file:mr-3 file:px-3 file:py-1 file:rounded file:border-0 file:bg-[var(--ar-primary-soft)] file:text-[var(--ar-primary)] file:font-semibold"
            />
          </div>

          <button
            type="submit"
            disabled={uploadMut.isPending || !file}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60"
          >
            <UploadIcon className="w-4 h-4" />
            <span>{uploadMut.isPending ? 'Загрузка и индексация...' : 'Загрузить артефакт'}</span>
          </button>
        </form>
      )}

      {uploaded && (
        <div className="p-5 rounded-xl border border-[var(--ar-success)] bg-[var(--ar-surface)] space-y-2">
          <div className="flex items-center gap-2 font-semibold text-[var(--ar-success)]">
            <CheckCircle2 className="w-5 h-5" />
            <span>Артефакт успешно загружен!</span>
          </div>
          <div className="text-xs space-y-1 font-mono">
            <div>Путь: {uploaded.path}</div>
            {uploaded.checksums?.sha256 && <div>SHA-256: {uploaded.checksums.sha256}</div>}
          </div>
          <div className="pt-2">
            <Link
              to={`/browse/${encodeURIComponent(selectedRepo)}`}
              className="inline-flex items-center gap-1.5 text-sm text-[var(--ar-primary)] font-medium hover:underline"
            >
              <FolderTree className="w-4 h-4" />
              <span>Открыть репозиторий в Browse →</span>
            </Link>
          </div>
        </div>
      )}
    </div>
  );
}
