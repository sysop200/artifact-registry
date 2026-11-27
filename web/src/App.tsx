import React, { useEffect } from 'react';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from './api/client';
import { Layout } from './components/Layout';
import { LoginPage, OnboardingPage } from './features/auth/AuthPages';
import { WelcomePage } from './features/welcome/WelcomePage';
import { BlobStoresPage } from './features/admin/BlobStoresPage';
import { RepositoriesPage } from './features/admin/RepositoriesPage';
import { CleanupPoliciesPage, ContentSelectorsPage, RoutingRulesPage } from './features/admin/PoliciesPages';
import {
  AuditLogPage,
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
import {
  AnonymousPage,
  ApiDocsPage,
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
    queryFn: api.me,
    retry: false,
  });

  // Подписка на SSE для мгновенного обновления статуса Read-Only, BlobStore и Repositories
  useEffect(() => {
    const es = new EventSource('/api/v1/events/stream');
    es.addEventListener('system', () => {
      qc.invalidateQueries({ queryKey: ['me'] });
      qc.invalidateQueries({ queryKey: ['blobstores'] });
      qc.invalidateQueries({ queryKey: ['repositories'] });
      qc.invalidateQueries({ queryKey: ['read-only'] });
    });
    return () => es.close();
  }, [qc]);

  if (isLoading || !me) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ar-bg)] text-[var(--ar-text-muted)] text-sm">
        Загрузка Artifact Registry...
      </div>
    );
  }

  const canEnterApp = me.authenticated || me.anonymous.enabled;

  return (
    <BrowserRouter>
      <Routes>
        <Route path="/login" element={<LoginPage me={me} />} />
        <Route
          path="/onboarding"
          element={me.authenticated ? <OnboardingPage /> : <Navigate to="/login" replace />}
        />

        <Route
          element={
            !canEnterApp ? (
              <Navigate to="/login" replace />
            ) : me.authenticated && me.user?.must_change_password ? (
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
          <Route path="/upload" element={<UploadPage me={me} />} />

          <Route path="/admin/repositories" element={<RepositoriesPage />} />
          <Route path="/admin/blobstores" element={<BlobStoresPage />} />
          <Route path="/admin/cleanup-policies" element={<CleanupPoliciesPage />} />
          <Route path="/admin/routing-rules" element={<RoutingRulesPage />} />
          <Route path="/admin/content-selectors" element={<ContentSelectorsPage />} />
          <Route path="/admin/security/users" element={<UsersPage />} />
          <Route path="/admin/security/roles" element={<RolesPage />} />
          <Route path="/admin/security/privileges" element={<PrivilegesPage />} />
          <Route path="/admin/security/anonymous" element={<AnonymousPage />} />
          <Route path="/admin/security/ssl-certificates" element={<SSLCertificatesPage />} />
          <Route path="/admin/security/audit" element={<AuditLogPage />} />
          <Route path="/admin/system/tasks" element={<TasksPage />} />
          <Route path="/admin/system/http" element={<HTTPProxyPage />} />
          <Route path="/admin/system/email" element={<EmailSMTPPage />} />
          <Route path="/admin/system/webhooks" element={<WebhooksPage />} />
          <Route path="/admin/support/logs" element={<SupportLogsPage />} />
          <Route path="/admin/system/api" element={<ApiDocsPage />} />
          <Route path="/admin/system/read-only" element={<ReadOnlyPage />} />

          <Route path="/user/profile" element={<ProfilePage me={me} />} />
          <Route path="/user/tokens" element={<TokensPage />} />
        </Route>

        <Route path="*" element={<Navigate to="/welcome" replace />} />
      </Routes>
    </BrowserRouter>
  );
}
