import React, { useEffect } from 'react';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { api, canAccessAdmin, canUploadAny, hasAnyRepoAdmin, hasPermission } from './api/client';
import { Layout } from './components/Layout';
import { LoginPage, OnboardingPage } from './features/auth/AuthPages';
import { WelcomePage } from './features/welcome/WelcomePage';
import { BlobStoresPage } from './features/admin/BlobStoresPage';
import { RepositoriesPage } from './features/admin/RepositoriesPage';
import { CleanupPoliciesPage, ContentSelectorsPage, RoutingRulesPage } from './features/admin/PoliciesPages';
import {
  EmailSMTPPage,
  HTTPProxyPage,
  SSLCertificatesPage,
  SupportLogsPage,
  TasksPage,
  WebhooksPage,
} from './features/admin/OperationsPages';
import { BrowsePage } from './features/browse/BrowsePage';
import { SearchPage } from './features/search/SearchPage';
import { UploadPage } from './features/upload/UploadPage';
import { ApiDocsPage } from './features/docs/ApiDocsPage';
import { SystemDocsPage } from './features/docs/SystemDocsPage';
import {
  AnonymousPage,
  PrivilegesPage,
  ReadOnlyPage,
  RolesPage,
  UsersPage,
} from './features/admin/SecurityPages';
import { ProfilePage, TokensPage } from './features/user/UserPages';

export function App() {
  const qc = useQueryClient();
  const { data: me, isLoading } = useQuery({
    queryKey: ['me'],
    queryFn: ({ signal }) => api.me(signal),
    retry: false,
  });

  const canEnterApp = Boolean(me && (me.authenticated || me.anonymous.enabled));
  const isAuth = Boolean(me && me.authenticated && me.user && !me.user.anonymous);

  // Подписка на SSE только для аутентифицированных пользователей (иначе анонимный браузер получит 401)
  useEffect(() => {
    if (!isAuth) return;
    const es = new EventSource('/api/v1/events/stream');
    es.addEventListener('system', () => {
      qc.invalidateQueries({ queryKey: ['me'] });
      qc.invalidateQueries({ queryKey: ['blobstores'] });
      qc.invalidateQueries({ queryKey: ['repositories'] });
      qc.invalidateQueries({ queryKey: ['read-only'] });
      qc.invalidateQueries({ queryKey: ['anonymous-repos'] });
      qc.invalidateQueries({ queryKey: ['mirror-runs'] });
    });
    return () => es.close();
  }, [qc, isAuth]);

  if (isLoading || !me) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ar-bg)] text-[var(--ar-text-muted)] text-sm">
        Загрузка Artifact Registry...
      </div>
    );
  }

  const guard = (allowed: boolean, element: React.ReactElement) =>
    allowed ? element : <Navigate to={canEnterApp ? '/welcome' : '/login'} replace />;

  const canAdmin = canAccessAdmin(me);

  return (
    <BrowserRouter>
      <Routes>
        <Route path="/login" element={<LoginPage me={me} />} />
        <Route
          path="/onboarding"
          element={isAuth ? <OnboardingPage /> : <Navigate to="/login" replace />}
        />

        <Route
          element={
            !canEnterApp ? (
              <Navigate to="/login" replace />
            ) : isAuth && me.user?.must_change_password ? (
              <Navigate to="/onboarding" replace />
            ) : (
              <Layout me={me} />
            )
          }
        >
          <Route index element={<Navigate to="/welcome" replace />} />
          <Route path="/welcome" element={<WelcomePage me={me} />} />
          <Route path="/search" element={<SearchPage />} />
          <Route path="/browse" element={<BrowsePage me={me} />} />
          <Route path="/browse/:repo" element={<BrowsePage me={me} />} />
          <Route path="/upload" element={guard(isAuth && canUploadAny(me.user), <UploadPage me={me} />)} />
          <Route path="/docs" element={<SystemDocsPage me={me} />} />

          <Route
            path="/admin/repositories"
            element={guard(isAuth && hasAnyRepoAdmin(me.user), <RepositoriesPage me={me} />)}
          />
          <Route
            path="/admin/blobstores"
            element={guard(isAuth && hasPermission(me.user, 'ar:blobstores:read'), <BlobStoresPage />)}
          />
          <Route
            path="/admin/cleanup-policies"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <CleanupPoliciesPage />)}
          />
          <Route
            path="/admin/routing-rules"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <RoutingRulesPage />)}
          />
          <Route
            path="/admin/content-selectors"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <ContentSelectorsPage />)}
          />
          <Route
            path="/admin/security/users"
            element={guard(isAuth && hasPermission(me.user, 'ar:users:read'), <UsersPage />)}
          />
          <Route
            path="/admin/security/roles"
            element={guard(isAuth && hasPermission(me.user, 'ar:roles:read'), <RolesPage />)}
          />
          <Route
            path="/admin/security/privileges"
            element={guard(isAuth && hasPermission(me.user, 'ar:privileges:read'), <PrivilegesPage />)}
          />
          <Route
            path="/admin/security/anonymous"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <AnonymousPage />)}
          />
          <Route
            path="/admin/security/ssl-certificates"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <SSLCertificatesPage />)}
          />
          <Route
            path="/admin/security/audit"
            element={<Navigate to="/admin/support/logs?tab=audit" replace />}
          />
          <Route
            path="/admin/system/tasks"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <TasksPage />)}
          />
          <Route
            path="/admin/system/http"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <HTTPProxyPage />)}
          />
          <Route
            path="/admin/system/email"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <EmailSMTPPage />)}
          />
          <Route
            path="/admin/system/webhooks"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <WebhooksPage />)}
          />
          <Route
            path="/admin/support/logs"
            element={guard(isAuth && hasPermission(me.user, 'ar:settings:read'), <SupportLogsPage />)}
          />
          <Route path="/admin/system/api" element={guard(canAdmin, <ApiDocsPage />)} />
          <Route
            path="/admin/system/read-only"
            element={guard(isAuth && hasPermission(me.user, 'ar:*'), <ReadOnlyPage />)}
          />

          <Route path="/user/profile" element={guard(isAuth, <ProfilePage me={me} />)} />
          <Route path="/user/tokens" element={guard(isAuth, <TokensPage />)} />
        </Route>

        <Route path="*" element={<Navigate to="/welcome" replace />} />
      </Routes>
    </BrowserRouter>
  );
}
