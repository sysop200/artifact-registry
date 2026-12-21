import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { Database, HardDrive, Package, ShieldCheck, Activity } from 'lucide-react';
import { api, hasPermission, type MeResponse } from '../../api/client';
import { formatBytes } from '../../utils/format';

export function WelcomePage({ me }: { me: MeResponse }) {
  const isAuthenticated = Boolean(me.authenticated && me.user && !me.user.anonymous);
  const canReadBlobs = isAuthenticated && hasPermission(me.user, 'ar:blobstores:read');
  const canLoadRepos = isAuthenticated || Boolean(me.anonymous?.enabled);
  const { data: stores } = useQuery({
    queryKey: ['blobstores'],
    queryFn: ({ signal }) => api.listBlobStores(signal),
    enabled: canReadBlobs,
  });
  const { data: repos = [] } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
    enabled: canLoadRepos,
  });

  const totalBlobs = stores?.reduce((acc, s) => acc + (s.metrics?.blob_count ?? 0), 0) ?? 0;
  const totalSize = stores?.reduce((acc, s) => acc + (s.metrics?.total_size_bytes ?? 0), 0) ?? 0;

  const v1Formats = [
    { key: 'raw', label: 'Raw (Произвольные файлы)', phase: 'Активен', ready: true },
    { key: 'apt', label: 'APT / DEB (Debian, Ubuntu, Kali)', phase: 'Активен', ready: true },
    { key: 'rpm', label: 'RPM / YUM / DNF', phase: 'Активен', ready: true },
    { key: 'pypi', label: 'PyPI (pip / twine)', phase: 'Активен', ready: true },
    { key: 'npm', label: 'npm (JavaScript / TS)', phase: 'Активен', ready: true },
    { key: 'oci', label: 'Docker / OCI (образы и Helm OCI)', phase: 'Активен', ready: true },
    { key: 'maven2', label: 'Maven 2 (Java / JVM)', phase: 'Активен', ready: true },
    { key: 'helm', label: 'Helm Charts (Classic index.yaml)', phase: 'Активен', ready: true },
    { key: 'nuget', label: 'NuGet v3 (.NET / C#)', phase: 'Активен', ready: true },
    { key: 'go', label: 'Go Modules (GOPROXY)', phase: 'Активен', ready: true },
    { key: 'cargo', label: 'Cargo (Rust Sparse Registry)', phase: 'Активен', ready: true },
  ];

  return (
    <div className="max-w-6xl space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-2xl font-bold tracking-tight">Добро пожаловать в Artifact Registry</h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">
            Универсальный менеджер пакетов и бинарных артефактов
          </p>
        </div>
        <span className="inline-flex items-center gap-2 px-3 py-1.5 rounded-full text-xs font-semibold bg-[var(--ar-surface)] border border-[var(--ar-border)]">
          <Activity className="w-3.5 h-3.5 text-[var(--ar-success)]" />
          <span>Состояние: Активен (Релиз v{me.version})</span>
        </span>
      </div>

      {/* Сводные карточки статистики — только для авторизованного пользователя */}
      {isAuthenticated && (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
          <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)]">
            <div className="flex items-center justify-between text-xs text-[var(--ar-text-muted)]">
              <span>Репозитории</span>
              <Database className="w-4 h-4 text-[var(--ar-primary)]" />
            </div>
            <div className="text-2xl font-bold mt-2">{repos.length}</div>
            <div className="text-xs text-[var(--ar-text-muted)] mt-1">
              Hosted: {repos.filter((r) => r.type === 'hosted').length} · Proxy:{' '}
              {repos.filter((r) => r.type === 'proxy').length} · Mirroring:{' '}
              {repos.filter((r) => r.type === 'mirroring').length}
            </div>
          </div>

          {canReadBlobs && (
            <>
              <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)]">
                <div className="flex items-center justify-between text-xs text-[var(--ar-text-muted)]">
                  <span>Файловых BlobStore</span>
                  <HardDrive className="w-4 h-4 text-[var(--ar-primary)]" />
                </div>
                <div className="text-2xl font-bold mt-2">{stores ? stores.length : '—'}</div>
                <div className="text-xs text-[var(--ar-text-muted)] mt-1">Тип v1: Local FileBlobStore</div>
              </div>

              <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)]">
                <div className="flex items-center justify-between text-xs text-[var(--ar-text-muted)]">
                  <span>Объектов в хранилище</span>
                  <Package className="w-4 h-4 text-[var(--ar-primary)]" />
                </div>
                <div className="text-2xl font-bold mt-2">{totalBlobs}</div>
                <div className="text-xs text-[var(--ar-text-muted)] mt-1">Занято: {formatBytes(totalSize)}</div>
              </div>
            </>
          )}

          <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)]">
            <div className="flex items-center justify-between text-xs text-[var(--ar-text-muted)]">
              <span>Текущий пользователь</span>
              <ShieldCheck className="w-4 h-4 text-[var(--ar-success)]" />
            </div>
            <div className="text-2xl font-bold mt-2">{me.user?.username ?? 'Гость'}</div>
            <div className="text-xs text-[var(--ar-text-muted)] mt-1">
              Роли: {me.user?.roles.join(', ') || 'нет'}
            </div>
          </div>
        </div>
      )}

      {/* Форматы v1 и быстрые действия */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-6">
        <div className="lg:col-span-2 p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
          <h2 className="text-base font-semibold">Система поддерживает следующие форматы репозиториев:</h2>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            {v1Formats.map((f) => (
              <div
                key={f.key}
                className="p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] flex items-center justify-between"
              >
                <div>
                  <div className="text-sm font-semibold">{f.label}</div>
                  <div className="text-xs font-mono text-[var(--ar-text-muted)]">{f.key}</div>
                </div>
                <span
                  className={`text-xs px-2 py-0.5 rounded-md border font-medium ${
                    f.ready
                      ? 'bg-[var(--ar-surface)] border-[var(--ar-success)] text-[var(--ar-success)]'
                      : 'bg-[var(--ar-surface)] border-[var(--ar-border)] text-[var(--ar-primary)]'
                  }`}
                >
                  {f.phase}
                </span>
              </div>
            ))}
          </div>
        </div>

        <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
          <h2 className="text-base font-semibold">Быстрые переходы</h2>
          <div className="flex flex-col gap-2 text-sm">
            <Link
              to="/browse"
              className="px-3.5 py-2.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] font-medium text-[var(--ar-text)] no-underline"
            >
              Обзор доступных репозиториев →
            </Link>
            <Link
              to="/search"
              className="px-3.5 py-2.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] font-medium text-[var(--ar-text)] no-underline"
            >
              Поиск пакетов и артефактов →
            </Link>
            <Link
              to="/docs"
              className="px-3.5 py-2.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] font-medium text-[var(--ar-text)] no-underline"
            >
              Документация по системе →
            </Link>
            {me.authenticated && canReadBlobs && (
              <Link
                to="/admin/blobstores"
                className="px-3.5 py-2.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] font-medium text-[var(--ar-text)] no-underline"
              >
                Управление файловыми BlobStore →
              </Link>
            )}
            {me.authenticated && hasPermission(me.user, 'ar:users:read') && (
              <Link
                to="/admin/security/users"
                className="px-3.5 py-2.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] font-medium text-[var(--ar-text)] no-underline"
              >
                Пользователи, роли и привилегии →
              </Link>
            )}
            {me.authenticated && (
              <>
                <Link
                  to="/user/tokens"
                  className="px-3.5 py-2.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] font-medium text-[var(--ar-text)] no-underline"
                >
                  Выпустить Personal Access Token →
                </Link>
                <a
                  href="/api/docs"
                  target="_blank"
                  rel="noreferrer"
                  className="px-3.5 py-2.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] font-medium text-[var(--ar-primary)] no-underline"
                >
                  Открыть интерактивную OpenAPI 3.1 документацию ↗
                </a>
              </>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
