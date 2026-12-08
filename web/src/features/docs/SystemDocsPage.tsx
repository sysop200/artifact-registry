import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import {
  BookOpen,
  Database,
  FileCode2,
  FolderTree,
  HardDrive,
  Search,
  Settings,
  ShieldCheck,
  Terminal,
} from 'lucide-react';
import { canAccessAdmin, type MeResponse } from '../../api/client';

interface DocSection {
  id: string;
  title: string;
  icon: React.ReactNode;
  summary: string;
  keywords: string;
  content: React.ReactNode;
}

export function SystemDocsPage({ me }: { me: MeResponse }) {
  const [activeId, setActiveId] = useState('overview');
  const [query, setQuery] = useState('');
  const canAdmin = canAccessAdmin(me);

  const sections: DocSection[] = useMemo(
    () => [
      {
        id: 'overview',
        title: '1. Назначение и архитектура',
        icon: <BookOpen className="w-4 h-4 text-[var(--ar-primary)]" />,
        summary: 'Общее устройство Artifact Registry, роли компонентов и базовые сценарии работы.',
        keywords: 'архитектура обзор назначение типы форматы',
        content: (
          <div className="space-y-4 text-sm">
            <p>
              <strong>Artifact Registry</strong> — единый менеджер пакетов и бинарных артефактов для внутреннего
              хранения сборок (<code>hosted</code>), кэширующего проксирования внешних реестров (<code>proxy</code>) и
              синхронизируемых локальных зеркал ОС (<code>mirroring</code>).
            </p>
            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div className="p-3.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)]">
                <div className="font-semibold mb-1">Hosted</div>
                <div className="text-xs text-[var(--ar-text-muted)]">
                  Локальные репозитории для публикации собственных пакетов, образов и бинарных файлов через нативные
                  менеджеры или Web UI.
                </div>
              </div>
              <div className="p-3.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)]">
                <div className="font-semibold mb-1">Proxy</div>
                <div className="text-xs text-[var(--ar-text-muted)]">
                  Кэширующий шлюз к внешним или каскадным вышестоящим репозиториям с TTL-политиками, Negative Cache и
                  защитой Anti-SSRF.
                </div>
              </div>
              <div className="p-3.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)]">
                <div className="font-semibold mb-1">Mirroring</div>
                <div className="text-xs text-[var(--ar-text-muted)]">
                  Полное или фильтруемое зеркалирование <code>apt</code>/<code>rpm</code> с проверкой SHA-256, Dry-Run
                  оценкой и режимами <code>upstream_verbatim</code> / <code>re_sign</code>.
                </div>
              </div>
            </div>
            <div className="p-3 rounded-lg border border-dashed border-[var(--ar-border)] text-xs text-[var(--ar-text-muted)]">
              Раздел подготовлен для наполнения подробной интерактивной справкой, схемами и иллюстрированными
              пошаговыми инструкциями.
            </div>
          </div>
        ),
      },
      {
        id: 'repositories',
        title: '2. Репозитории и форматы',
        icon: <Database className="w-4 h-4 text-[var(--ar-primary)]" />,
        summary: 'Работа с RAW, APT, RPM, PyPI, npm и Docker/OCI, настройка клиентов.',
        keywords: 'репозитории raw apt rpm pypi npm oci docker helm',
        content: (
          <div className="space-y-4 text-sm">
            <p>
              Система поддерживает форматы <code>raw</code>, <code>apt</code>, <code>rpm</code>, <code>pypi</code>,{' '}
              <code>npm</code> и единый <code>docker / oci</code>. Готовые команды подключения для каждого
              репозитория отображаются автоматически в разделе{' '}
              <Link to="/browse" className="text-[var(--ar-primary)] underline">
                Обзор
              </Link>
              .
            </p>
            <ul className="list-disc pl-5 space-y-1.5 text-xs text-[var(--ar-text-muted)]">
              <li>
                <strong>RAW:</strong> произвольная иерархия каталогов; загрузка крупных файлов (например,{' '}
                <code>.iso</code>) выполняется потоковым <code>PUT /repository/&lt;repo&gt;/&lt;path&gt;</code>.
              </li>
              <li>
                <strong>APT / RPM:</strong> автоматическая пересборка метаданных и GPG-подпись (<code>InRelease</code>,{' '}
                <code>repomd.xml.asc</code>), объединение подпутей в Proxy через <code>subpaths</code>.
              </li>
              <li>
                <strong>PyPI / npm:</strong> совместимость с <code>pip</code>, <code>twine</code>, <code>npm</code>{' '}
                (включая scoped-пакеты и PEP 503/691/658).
              </li>
              <li>
                <strong>Docker / OCI:</strong> Path-routing (<code>/v2/&lt;repo&gt;/...</code>) и опциональные
                выделенные порты, поддержка Helm OCI.
              </li>
            </ul>
          </div>
        ),
      },
      {
        id: 'blobstores',
        title: '3. Хранилища (BlobStore) и квоты',
        icon: <HardDrive className="w-4 h-4 text-[var(--ar-primary)]" />,
        summary: 'Управление файловыми хранилищами, мягкие квоты и вынесение на отдельные диски.',
        keywords: 'blobstore хранилища диски квоты compact очистка',
        content: (
          <div className="space-y-3 text-sm">
            <p>
              Каждому репозиторию назначается файловый <code>BlobStore</code> с атомарной записью и учётом метрик.
              Размер и тип мягкой квоты (<code>spaceUsedQuota</code> или <code>spaceRemainingQuota</code>) можно
              изменять без пересоздания хранилища.
            </p>
            <ul className="list-disc pl-5 space-y-1.5 text-xs text-[var(--ar-text-muted)]">
              <li>
                При размещении <code>BlobStore</code> вне каталога <code>/opt/artifact-registry</code> добавляйте путь
                в <code>ReadWritePaths=</code> и <code>RequiresMountsFor=</code> через <code>systemd</code> drop-in.
              </li>
              <li>
                Удаление неиспользуемых блобов выполняется штатно задачами планировщика:{' '}
                <code>blobstore.cleanup-unused</code> → <code>blobstore.compact</code> →{' '}
                <code>blobstore.recalculate</code>.
              </li>
            </ul>
          </div>
        ),
      },
      {
        id: 'security',
        title: '4. Безопасность, RBAC и токены',
        icon: <ShieldCheck className="w-4 h-4 text-[var(--ar-primary)]" />,
        summary: 'Пользователи, роли, привилегии, анонимный доступ, PAT и SSL TrustStore.',
        keywords: 'безопасность rbac пользователи роли токены pat ssl truststore',
        content: (
          <div className="space-y-3 text-sm">
            <p>
              Управление доступом строится на ролевой модели RBAC с маской привилегий{' '}
              <code>ar:&lt;domain&gt;:&lt;format&gt;:&lt;repo&gt;:&lt;action&gt;</code>. Для CI/CD и пакетных
              менеджеров рекомендуется выпускать персональные API-токены (PAT) в{' '}
              <Link to="/user/tokens" className="text-[var(--ar-primary)] underline">
                профиле пользователя
              </Link>
              .
            </p>
            <p className="text-xs text-[var(--ar-text-muted)]">
              Доверенные корневые сертификаты корпоративных УЦ добавляются в разделе <em>SSL TrustStore</em> и
              применяются без перезапуска сервиса.
            </p>
          </div>
        ),
      },
      {
        id: 'operations',
        title: '5. Политики, планировщик и обслуживание',
        icon: <Settings className="w-4 h-4 text-[var(--ar-primary)]" />,
        summary: 'Задачи Cron, политики очистки, журналы системы и режим обслуживания.',
        keywords: 'задачи cron журналы аудит support zip режим обслуживания freeze',
        content: (
          <div className="space-y-3 text-sm">
            <ul className="list-disc pl-5 space-y-1.5 text-xs text-[var(--ar-text-muted)]">
              <li>
                <strong>Журналы системы:</strong> объединяют системный лог (<code>slog</code> с переключением уровня на
                лету), журнал аудита и выгрузку единого диагностического ZIP-архива.
              </li>
              <li>
                <strong>Режим обслуживания системы:</strong> глобально блокирует операции записи для безопасного
                резервного копирования PostgreSQL и <code>BlobStore</code>.
              </li>
              <li>
                <strong>Политики:</strong> Content Selectors (CSEL), Routing Rules (<code>ALLOW</code>/<code>BLOCK</code>
                ) и Cleanup Policies с предпросмотром Dry-Run.
              </li>
            </ul>
          </div>
        ),
      },
      {
        id: 'cli-api',
        title: '6. CLI и автономный REST API',
        icon: <Terminal className="w-4 h-4 text-[var(--ar-primary)]" />,
        summary: 'Команды обслуживания бинарника и встроенный справочник OpenAPI 3.1.',
        keywords: 'cli api openapi swagger rest curl migrate',
        content: (
          <div className="space-y-3 text-sm">
            <pre className="p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-xs font-mono overflow-x-auto">
{`artifact-registry version
artifact-registry migrate -c /opt/artifact-registry/config.yaml
artifact-registry reset-password -c /opt/artifact-registry/config.yaml`}
            </pre>
            {canAdmin && (
              <div className="flex flex-wrap gap-2 pt-1">
                <Link
                  to="/admin/system/api"
                  className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-xs font-semibold no-underline"
                >
                  <FileCode2 className="w-4 h-4" />
                  <span>Открыть автономную документацию REST API</span>
                </Link>
                <Link
                  to="/browse"
                  className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-[var(--ar-text)] text-xs font-medium no-underline"
                >
                  <FolderTree className="w-4 h-4" />
                  <span>Перейти к обзору репозиториев</span>
                </Link>
              </div>
            )}
          </div>
        ),
      },
    ],
    [canAdmin]
  );

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return sections;
    return sections.filter(
      (s) =>
        s.title.toLowerCase().includes(q) ||
        s.summary.toLowerCase().includes(q) ||
        s.keywords.toLowerCase().includes(q)
    );
  }, [sections, query]);

  const current = filtered.find((s) => s.id === activeId) ?? filtered[0] ?? sections[0];

  return (
    <div className="max-w-7xl space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <BookOpen className="w-5 h-5 text-[var(--ar-primary)]" />
            <span>Документация по системе</span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">
            Встроенная база знаний и интерактивная справка по работе с Artifact Registry.
          </p>
        </div>
        <div className="relative w-full sm:w-80">
          <Search className="w-4 h-4 absolute left-3 top-2.5 text-[var(--ar-text-muted)]" />
          <input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Поиск по разделам справки..."
            className="w-full pl-9 pr-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm"
          />
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-4 gap-5 items-start">
        <aside className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] p-2.5 space-y-1">
          <div className="px-2.5 py-1 text-xs font-semibold uppercase tracking-wider text-[var(--ar-text-muted)]">
            Оглавление
          </div>
          {filtered.length === 0 ? (
            <div className="px-2.5 py-2 text-xs text-[var(--ar-text-muted)]">Разделы не найдены</div>
          ) : (
            filtered.map((sec) => {
              const active = sec.id === current.id;
              return (
                <button
                  key={sec.id}
                  type="button"
                  onClick={() => setActiveId(sec.id)}
                  className={`w-full flex items-center gap-2 px-3 py-2 rounded-lg text-left text-xs font-medium cursor-pointer transition-colors ${
                    active
                      ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] font-semibold'
                      : 'text-[var(--ar-text)] hover:bg-[var(--ar-hover)]'
                  }`}
                >
                  {sec.icon}
                  <span>{sec.title}</span>
                </button>
              );
            })
          )}
        </aside>

        <div className="lg:col-span-3 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] p-6 space-y-4">
          <div className="border-b border-[var(--ar-border)] pb-3">
            <h2 className="text-lg font-bold flex items-center gap-2">
              {current.icon}
              <span>{current.title}</span>
            </h2>
            <p className="text-xs text-[var(--ar-text-muted)] mt-1">{current.summary}</p>
          </div>
          {current.content}
        </div>
      </div>
    </div>
  );
}
