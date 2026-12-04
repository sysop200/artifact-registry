import React, { useEffect, useMemo, useState } from 'react';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import {
  AlertTriangle,
  Archive,
  Box,
  ChevronLeft,
  ChevronRight,
  Clock,
  Database,
  FileCode2,
  Filter,
  FolderTree,
  Globe,
  HardDrive,
  Home,
  KeyRound,
  Lock,
  LogIn,
  LogOut,
  Mail,
  Moon,
  Route as RouteIcon,
  ScrollText,
  Search,
  Settings,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Sun,
  Trash2,
  Upload,
  User,
  UserCheck,
  Users,
  Webhook,
} from 'lucide-react';
import { api, canAccessAdmin, canUploadAny, hasAnyRepoAdmin, hasPermission, type MeResponse } from '../api/client';

interface LayoutProps {
  me: MeResponse;
}

export function Layout({ me }: LayoutProps) {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const [collapsed, setCollapsed] = useState(false);
  const [dark, setDark] = useState(() => localStorage.getItem('ar_theme') === 'dark');
  const [quickQuery, setQuickQuery] = useState('');
  const [browseHover, setBrowseHover] = useState(false);

  const { data: repos = [] } = useQuery({
    queryKey: ['repositories'],
    queryFn: api.listRepositories,
    enabled: Boolean(me.authenticated || me.anonymous.enabled),
  });

  const formatCounts = useMemo(() => {
    const counts: Record<string, number> = {};
    for (const r of repos) {
      const f = r.format.toLowerCase();
      counts[f] = (counts[f] || 0) + 1;
    }
    return counts;
  }, [repos]);

  const browseFormats = ['raw', 'apt', 'rpm', 'pypi', 'npm', 'oci'] as const;
  const isBrowseArea = location.pathname.startsWith('/browse');
  const activeBrowseFormat = isBrowseArea
    ? (new URLSearchParams(location.search).get('format') || '').toLowerCase()
    : '';

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
    localStorage.setItem('ar_theme', dark ? 'dark' : 'light');
  }, [dark]);

  const logoutMut = useMutation({
    mutationFn: api.logout,
    onSuccess: async () => {
      queryClient.clear();
      await queryClient.invalidateQueries({ queryKey: ['me'] });
      navigate('/login');
    },
  });

  const isAdminArea = location.pathname.startsWith('/admin');
  const canAdmin = canAccessAdmin(me);
  const canUpload = me.authenticated && canUploadAny(me.user);
  const canRepoAdmin = me.authenticated && hasAnyRepoAdmin(me.user);

  const navLinkClass = ({ isActive }: { isActive: boolean }) =>
    `flex items-center gap-3 px-3 py-2.5 rounded-lg text-sm font-medium transition-colors ${
      isActive
        ? 'bg-[var(--ar-sidebar-active)] text-white shadow-sm'
        : 'text-[var(--ar-sidebar-text)] hover:bg-[var(--ar-sidebar-hover)]'
    }`;

  const subLinkClass = ({ isActive }: { isActive: boolean }) =>
    `flex items-center gap-2.5 px-3 py-2 rounded-md text-sm transition-colors ${
      isActive
        ? 'bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] font-semibold'
        : 'text-[var(--ar-text)] hover:bg-[var(--ar-hover)]'
    }`;

  return (
    <div className="min-h-screen flex flex-col bg-[var(--ar-bg)] text-[var(--ar-text)]">
      {/* Системный баннер Read-Only Freeze */}
      {me.frozen && (
        <div className="bg-[var(--ar-warning)] text-white px-4 py-2 text-sm font-medium flex items-center justify-center gap-2">
          <AlertTriangle className="w-4 h-4 shrink-0" />
          <span>{t('app.readOnlyBanner')}</span>
        </div>
      )}

      {/* Глобальная шапка */}
      <header className="h-14 border-b border-[var(--ar-border)] bg-[var(--ar-surface)] px-4 flex items-center justify-between gap-4 sticky top-0 z-30">
        <div className="flex items-center gap-3">
          <Link to="/welcome" className="flex items-center gap-2.5 font-bold text-[var(--ar-text)] no-underline">
            <span className="w-8 h-8 rounded-lg bg-[var(--ar-sidebar-bg)] text-[var(--ar-sidebar-text)] flex items-center justify-center shadow-sm">
              <Box className="w-5 h-5" />
            </span>
            <span className="text-base tracking-tight">{t('app.title')}</span>
          </Link>
          <span className="hidden sm:inline-block text-xs px-2 py-0.5 rounded-full bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-[var(--ar-text-muted)]">
            v{me.version}
          </span>
        </div>

        {/* Быстрый поиск */}
        <form
          onSubmit={(e) => {
            e.preventDefault();
            navigate(`/search?q=${encodeURIComponent(quickQuery)}`);
          }}
          className="flex-1 max-w-md hidden md:flex items-center relative"
        >
          <Search className="w-4 h-4 absolute left-3 text-[var(--ar-text-muted)]" />
          <input
            type="search"
            value={quickQuery}
            onChange={(e) => setQuickQuery(e.target.value)}
            placeholder="Быстрый поиск компонентов, пакетов, SHA-256..."
            className="w-full pl-9 pr-3 py-1.5 text-sm rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-[var(--ar-text)] focus:outline-none focus:ring-2 focus:ring-[var(--ar-primary)]"
          />
        </form>

        {/* Правая панель */}
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setDark((d) => !d)}
            title={dark ? 'Светлая сине-бежевая тема' : 'Тёмная синяя тема'}
            className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] text-[var(--ar-text)] cursor-pointer"
          >
            {dark ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
          </button>

          {me.authenticated && me.user ? (
            <>
              <Link
                to="/user/tokens"
                title={t('nav.tokens')}
                className="hidden sm:flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] text-xs font-medium text-[var(--ar-text)] no-underline"
              >
                <KeyRound className="w-3.5 h-3.5" />
                <span>PAT</span>
              </Link>
              <Link
                to="/user/profile"
                className="flex items-center gap-2 px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] text-sm font-medium text-[var(--ar-text)] no-underline"
              >
                <User className="w-4 h-4 text-[var(--ar-primary)]" />
                <span>{me.user.username}</span>
              </Link>
              <button
                type="button"
                onClick={() => logoutMut.mutate()}
                title={t('nav.logout')}
                className="p-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] text-[var(--ar-danger)] cursor-pointer"
              >
                <LogOut className="w-4 h-4" />
              </button>
            </>
          ) : (
            <Link
              to="/login"
              className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-medium no-underline"
            >
              <LogIn className="w-4 h-4" />
              <span>{t('nav.login')}</span>
            </Link>
          )}
        </div>
      </header>

      {/* Основная область: Левое меню + Вторичное меню админки + Контент */}
      <div className="flex flex-1 min-h-0">
        {/* Первичный тёмно-синий сайдбар (в духе Nexus) */}
        <aside
          className={`${
            collapsed ? 'w-16' : 'w-56'
          } bg-[var(--ar-sidebar-bg)] text-[var(--ar-sidebar-text)] flex flex-col justify-between transition-all shrink-0 border-r border-black/10`}
        >
          <nav className="p-2.5 space-y-1">
            <NavLink to="/welcome" className={navLinkClass}>
              <Home className="w-4 h-4 shrink-0" />
              {!collapsed && <span>{t('nav.welcome')}</span>}
            </NavLink>
            <NavLink to="/search" className={navLinkClass}>
              <Search className="w-4 h-4 shrink-0" />
              {!collapsed && <span>{t('nav.search')}</span>}
            </NavLink>
            <div
              className="relative"
              onMouseEnter={() => setBrowseHover(true)}
              onMouseLeave={() => setBrowseHover(false)}
            >
              <NavLink
                to="/browse"
                className={() =>
                  `flex items-center gap-3 px-3 py-2.5 rounded-lg text-sm font-medium transition-colors ${
                    isBrowseArea && !activeBrowseFormat
                      ? 'bg-[var(--ar-sidebar-active)] text-white shadow-sm'
                      : 'text-[var(--ar-sidebar-text)] hover:bg-[var(--ar-sidebar-hover)]'
                  }`
                }
              >
                <FolderTree className="w-4 h-4 shrink-0" />
                {!collapsed && <span>{t('nav.browse')}</span>}
              </NavLink>

              {!collapsed && (isBrowseArea || browseHover) && (
                <div className="mt-1 ml-4 pl-2.5 border-l border-white/15 space-y-0.5">
                  {browseFormats.map((fmt) => {
                    const isFmtActive = isBrowseArea && activeBrowseFormat === fmt;
                    const cnt = formatCounts[fmt] || 0;
                    return (
                      <Link
                        key={fmt}
                        to={`/browse?format=${fmt}`}
                        className={`flex items-center justify-between px-2.5 py-1.5 rounded-md text-xs font-medium transition-colors no-underline ${
                          isFmtActive
                            ? 'bg-[var(--ar-sidebar-active)] text-white shadow-sm'
                            : 'text-[var(--ar-sidebar-text)]/85 hover:bg-[var(--ar-sidebar-hover)] hover:text-white'
                        }`}
                      >
                        <span className="font-mono uppercase tracking-wide">{fmt}</span>
                        {cnt > 0 && (
                          <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-white/15 text-white/90">
                            {cnt}
                          </span>
                        )}
                      </Link>
                    );
                  })}
                </div>
              )}

              {collapsed && browseHover && (
                <div className="absolute left-full top-0 ml-1 w-36 rounded-lg bg-[var(--ar-sidebar-bg)] border border-white/15 shadow-lg p-1.5 space-y-0.5 z-40">
                  <Link
                    to="/browse"
                    className={`flex items-center justify-between px-2.5 py-1.5 rounded-md text-xs font-medium no-underline ${
                      isBrowseArea && !activeBrowseFormat
                        ? 'bg-[var(--ar-sidebar-active)] text-white'
                        : 'text-[var(--ar-sidebar-text)] hover:bg-[var(--ar-sidebar-hover)]'
                    }`}
                  >
                    <span>Все</span>
                    <span className="text-[10px] opacity-80">{repos.length}</span>
                  </Link>
                  {browseFormats.map((fmt) => {
                    const isFmtActive = isBrowseArea && activeBrowseFormat === fmt;
                    const cnt = formatCounts[fmt] || 0;
                    return (
                      <Link
                        key={fmt}
                        to={`/browse?format=${fmt}`}
                        className={`flex items-center justify-between px-2.5 py-1.5 rounded-md text-xs font-medium no-underline ${
                          isFmtActive
                            ? 'bg-[var(--ar-sidebar-active)] text-white'
                            : 'text-[var(--ar-sidebar-text)] hover:bg-[var(--ar-sidebar-hover)]'
                        }`}
                      >
                        <span className="font-mono uppercase">{fmt}</span>
                        {cnt > 0 && <span className="text-[10px] opacity-80">{cnt}</span>}
                      </Link>
                    );
                  })}
                </div>
              )}
            </div>
            {canUpload && (
              <NavLink to="/upload" className={navLinkClass}>
                <Upload className="w-4 h-4 shrink-0" />
                {!collapsed && <span>{t('nav.upload')}</span>}
              </NavLink>
            )}

            {canAdmin && (
              <>
                <div className="my-3 border-t border-white/15" />
                <NavLink
                  to="/admin/repositories"
                  className={() =>
                    `flex items-center gap-3 px-3 py-2.5 rounded-lg text-sm font-medium transition-colors ${
                      isAdminArea
                        ? 'bg-[var(--ar-sidebar-active)] text-white shadow-sm'
                        : 'text-[var(--ar-sidebar-text)] hover:bg-[var(--ar-sidebar-hover)]'
                    }`
                  }
                >
                  <Settings className="w-4 h-4 shrink-0" />
                  {!collapsed && <span>{t('nav.admin')}</span>}
                </NavLink>
              </>
            )}
          </nav>

          <div className="p-2.5 border-t border-white/10">
            <button
              type="button"
              onClick={() => setCollapsed((c) => !c)}
              className="w-full flex items-center justify-center gap-2 py-2 rounded-lg text-xs text-[var(--ar-sidebar-muted)] hover:bg-[var(--ar-sidebar-hover)] cursor-pointer"
            >
              {collapsed ? <ChevronRight className="w-4 h-4" /> : <ChevronLeft className="w-4 h-4" />}
              {!collapsed && <span>Свернуть меню</span>}
            </button>
          </div>
        </aside>

        {/* Вторичная панель администрирования */}
        {isAdminArea && canAdmin && (
          <aside className="w-60 bg-[var(--ar-surface)] border-r border-[var(--ar-border)] p-3 space-y-5 shrink-0 overflow-y-auto">
            <div>
              <div className="px-3 mb-1.5 text-xs font-semibold uppercase tracking-wider text-[var(--ar-text-muted)]">
                {t('nav.repoGroup')}
              </div>
              <div className="space-y-0.5">
                {canRepoAdmin && (
                  <NavLink to="/admin/repositories" className={subLinkClass}>
                    <Database className="w-4 h-4" />
                    <span>{t('nav.repositories')}</span>
                  </NavLink>
                )}
                {hasPermission(me.user, 'ar:blobstores:read') && (
                  <NavLink to="/admin/blobstores" className={subLinkClass}>
                    <HardDrive className="w-4 h-4" />
                    <span>{t('nav.blobstores')}</span>
                  </NavLink>
                )}
                {hasPermission(me.user, 'ar:settings:read') && (
                  <>
                    <NavLink to="/admin/cleanup-policies" className={subLinkClass}>
                      <Trash2 className="w-4 h-4" />
                      <span>Политики очистки</span>
                    </NavLink>
                    <NavLink to="/admin/routing-rules" className={subLinkClass}>
                      <RouteIcon className="w-4 h-4" />
                      <span>Правила маршрутизации</span>
                    </NavLink>
                    <NavLink to="/admin/content-selectors" className={subLinkClass}>
                      <Filter className="w-4 h-4" />
                      <span>Content Selectors</span>
                    </NavLink>
                  </>
                )}
              </div>
            </div>

            <div>
              <div className="px-3 mb-1.5 text-xs font-semibold uppercase tracking-wider text-[var(--ar-text-muted)]">
                {t('nav.securityGroup')}
              </div>
              <div className="space-y-0.5">
                {hasPermission(me.user, 'ar:users:read') && (
                  <NavLink to="/admin/security/users" className={subLinkClass}>
                    <Users className="w-4 h-4" />
                    <span>{t('nav.users')}</span>
                  </NavLink>
                )}
                {hasPermission(me.user, 'ar:roles:read') && (
                  <NavLink to="/admin/security/roles" className={subLinkClass}>
                    <ShieldCheck className="w-4 h-4" />
                    <span>{t('nav.roles')}</span>
                  </NavLink>
                )}
                {hasPermission(me.user, 'ar:privileges:read') && (
                  <NavLink to="/admin/security/privileges" className={subLinkClass}>
                    <Shield className="w-4 h-4" />
                    <span>{t('nav.privileges')}</span>
                  </NavLink>
                )}
                {hasPermission(me.user, 'ar:settings:read') && (
                  <>
                    <NavLink to="/admin/security/anonymous" className={subLinkClass}>
                      <UserCheck className="w-4 h-4" />
                      <span>{t('nav.anonymous')}</span>
                    </NavLink>
                    <NavLink to="/admin/security/ssl-certificates" className={subLinkClass}>
                      <ShieldAlert className="w-4 h-4" />
                      <span>SSL TrustStore</span>
                    </NavLink>
                    <NavLink to="/admin/security/audit" className={subLinkClass}>
                      <ScrollText className="w-4 h-4" />
                      <span>Журнал аудита</span>
                    </NavLink>
                  </>
                )}
              </div>
            </div>

            <div>
              <div className="px-3 mb-1.5 text-xs font-semibold uppercase tracking-wider text-[var(--ar-text-muted)]">
                {t('nav.systemGroup')}
              </div>
              <div className="space-y-0.5">
                {hasPermission(me.user, 'ar:settings:read') && (
                  <>
                    <NavLink to="/admin/system/tasks" className={subLinkClass}>
                      <Clock className="w-4 h-4" />
                      <span>Задачи (Cron)</span>
                    </NavLink>
                    <NavLink to="/admin/system/http" className={subLinkClass}>
                      <Globe className="w-4 h-4" />
                      <span>HTTP Прокси</span>
                    </NavLink>
                    <NavLink to="/admin/system/email" className={subLinkClass}>
                      <Mail className="w-4 h-4" />
                      <span>Почта (SMTP)</span>
                    </NavLink>
                    <NavLink to="/admin/system/webhooks" className={subLinkClass}>
                      <Webhook className="w-4 h-4" />
                      <span>Вебхуки</span>
                    </NavLink>
                    <NavLink to="/admin/support/logs" className={subLinkClass}>
                      <Archive className="w-4 h-4" />
                      <span>Логи и Support ZIP</span>
                    </NavLink>
                  </>
                )}
                <NavLink to="/admin/system/api" className={subLinkClass}>
                  <FileCode2 className="w-4 h-4" />
                  <span>{t('nav.apiDocs')}</span>
                </NavLink>
                {hasPermission(me.user, 'ar:*') && (
                  <NavLink to="/admin/system/read-only" className={subLinkClass}>
                    <Lock className="w-4 h-4" />
                    <span>{t('nav.readOnly')}</span>
                  </NavLink>
                )}
              </div>
            </div>
          </aside>
        )}

        {/* Рабочая область страницы и футер */}
        <div className="flex-1 flex flex-col min-w-0 overflow-y-auto">
          <main className="flex-1 p-6">
            <Outlet />
          </main>
          <footer className="border-t border-[var(--ar-border)] bg-[var(--ar-surface)]/80 px-6 py-3 text-xs text-[var(--ar-text-muted)] flex flex-wrap items-center justify-between gap-x-6 gap-y-1">
            <span>Лицензионная политика: &laquo;Eclipse Public License - v 2.0&raquo;</span>
            <span>
              Разработка проекта: Нехорошев М.В, e-mail:{' '}
              <a href="mailto:sysop200@cisec.ru" className="text-[var(--ar-primary)] hover:underline">
                sysop200@cisec.ru
              </a>
            </span>
          </footer>
        </div>
      </div>
    </div>
  );
}
