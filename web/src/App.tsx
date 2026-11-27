import React, { useEffect } from 'react';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { api } from './api/client';
import { Layout } from './components/Layout';
import { LoginPage, OnboardingPage } from './features/auth/AuthPages';
import { WelcomePage } from './features/welcome/WelcomePage';
import { BlobStoresPage } from './features/admin/BlobStoresPage';
import {
  AnonymousPage,
  ApiDocsPage,
  PrivilegesPage,
  ReadOnlyPage,
  RolesPage,
  UsersPage,
} from './features/admin/SecurityPages';
import { ProfilePage, TokensPage } from './features/user/UserPages';

function PhasePlaceholder({ title }: { title: string }) {
  const { t } = useTranslation();
  return (
    <div className="max-w-3xl p-6 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-2">
      <h1 className="text-xl font-bold">{title}</h1>
      <p className="text-sm text-[var(--ar-text-muted)]">{t('common.comingSoonPhase2')}</p>
    </div>
  );
}

export function App() {
  const qc = useQueryClient();
  const { data: me, isLoading } = useQuery({
    queryKey: ['me'],
    queryFn: api.me,
    retry: false,
  });

  // Подписка на SSE для мгновенного обновления статуса Read-Only и BlobStore
  useEffect(() => {
    const es = new EventSource('/api/v1/events/stream');
    es.addEventListener('system', () => {
      qc.invalidateQueries({ queryKey: ['me'] });
      qc.invalidateQueries({ queryKey: ['blobstores'] });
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
          <Route path="/search" element={<PhasePlaceholder title="Поиск компонентов и ассетов" />} />
          <Route path="/browse" element={<PhasePlaceholder title="Обзор дерева репозиториев" />} />
          <Route path="/upload" element={<PhasePlaceholder title="Загрузка артефактов" />} />

          <Route path="/admin/repositories" element={<PhasePlaceholder title="Управление репозиториями (Hosted / Proxy)" />} />
          <Route path="/admin/blobstores" element={<BlobStoresPage />} />
          <Route path="/admin/security/users" element={<UsersPage />} />
          <Route path="/admin/security/roles" element={<RolesPage />} />
          <Route path="/admin/security/privileges" element={<PrivilegesPage />} />
          <Route path="/admin/security/anonymous" element={<AnonymousPage />} />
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
