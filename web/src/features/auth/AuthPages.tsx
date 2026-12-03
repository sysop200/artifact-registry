import React, { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Box, KeyRound, ShieldAlert } from 'lucide-react';
import { api, ApiError, type MeResponse } from '../../api/client';

export function LoginPage({ me }: { me: MeResponse }) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');

  const loginMut = useMutation({
    mutationFn: () => api.login(username, password),
    onSuccess: async (res) => {
      await queryClient.invalidateQueries({ queryKey: ['me'] });
      if (res.onboarding_required) {
        navigate('/onboarding');
      } else {
        navigate('/welcome');
      }
    },
    onError: (err) => {
      setError(err instanceof ApiError ? err.message : 'Ошибка входа');
    },
  });

  return (
    <div className="min-h-screen flex flex-col items-center justify-center bg-[var(--ar-bg)] px-4 py-6">
      <div className="w-full max-w-md rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] shadow-lg overflow-hidden">
        <div className="bg-[var(--ar-sidebar-bg)] text-[var(--ar-sidebar-text)] px-6 py-5 flex items-center gap-3">
          <span className="w-10 h-10 rounded-lg bg-white/10 flex items-center justify-center">
            <Box className="w-6 h-6" />
          </span>
          <div>
            <h1 className="text-lg font-bold leading-tight">Artifact Registry</h1>
            <p className="text-xs text-[var(--ar-sidebar-muted)]">Вход в корпоративный реестр артефактов</p>
          </div>
        </div>

        <form
          className="p-6 space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            setError('');
            loginMut.mutate();
          }}
        >
          {me.onboarding.required && me.onboarding.admin_password_file && (
            <div className="p-3.5 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-xs space-y-1">
              <div className="font-semibold text-[var(--ar-primary)] flex items-center gap-1.5">
                <KeyRound className="w-4 h-4" />
                <span>Первичный запуск системы</span>
              </div>
              <p className="text-[var(--ar-text-muted)]">
                Одноразовый пароль пользователя <code className="font-mono font-semibold">admin</code> находится в файле:
              </p>
              <code className="block p-2 rounded bg-[var(--ar-bg)] border border-[var(--ar-border)] font-mono break-all">
                {me.onboarding.admin_password_file}
              </code>
            </div>
          )}

          {error && (
            <div className="p-3 rounded-lg bg-red-50 dark:bg-red-950/40 border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm flex items-center gap-2">
              <ShieldAlert className="w-4 h-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          <div>
            <label className="block text-sm font-medium mb-1">Имя пользователя</label>
            <input
              type="text"
              required
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm focus:outline-none focus:ring-2 focus:ring-[var(--ar-primary)]"
            />
          </div>

          <div>
            <label className="block text-sm font-medium mb-1">Пароль</label>
            <input
              type="password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm focus:outline-none focus:ring-2 focus:ring-[var(--ar-primary)]"
            />
          </div>

          <button
            type="submit"
            disabled={loginMut.isPending}
            className="w-full py-2.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white font-semibold text-sm transition-colors cursor-pointer disabled:opacity-60"
          >
            {loginMut.isPending ? 'Выполняется вход...' : 'Войти'}
          </button>

          {me.anonymous.enabled && (
            <button
              type="button"
              onClick={() => navigate('/welcome')}
              className="w-full py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] text-sm font-medium cursor-pointer"
            >
              Продолжить без входа (анонимно)
            </button>
          )}
        </form>
      </div>
      <footer className="mt-6 text-center text-xs text-[var(--ar-text-muted)] space-y-1">
        <div>Лицензионная политика: &laquo;Eclipse Public License - v 2.0&raquo;</div>
        <div>
          Разработка проекта: Нехорошев М.В, e-mail:{' '}
          <a href="mailto:sysop200@cisec.ru" className="text-[var(--ar-primary)] hover:underline">
            sysop200@cisec.ru
          </a>
        </div>
      </footer>
    </div>
  );
}

export function OnboardingPage() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [newPassword, setNewPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [allowAnonymous, setAllowAnonymous] = useState(false);
  const [error, setError] = useState('');

  const mut = useMutation({
    mutationFn: () => api.completeOnboarding(newPassword, allowAnonymous),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['me'] });
      navigate('/welcome');
    },
    onError: (err) => setError(err instanceof ApiError ? err.message : 'Ошибка настройки'),
  });

  return (
    <div className="min-h-screen flex flex-col items-center justify-center bg-[var(--ar-bg)] px-4 py-6">
      <div className="w-full max-w-lg rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] shadow-lg overflow-hidden">
        <div className="bg-[var(--ar-sidebar-bg)] text-[var(--ar-sidebar-text)] px-6 py-5">
          <h1 className="text-lg font-bold">Первичная настройка Artifact Registry</h1>
          <p className="text-xs text-[var(--ar-sidebar-muted)] mt-1">
            Задайте постоянный пароль администратора и выберите политику анонимного доступа.
          </p>
        </div>

        <form
          className="p-6 space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            setError('');
            if (newPassword.length < 8) {
              setError('Пароль должен содержать минимум 8 символов');
              return;
            }
            if (newPassword !== confirm) {
              setError('Пароли не совпадают');
              return;
            }
            mut.mutate();
          }}
        >
          {error && (
            <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">
              {error}
            </div>
          )}

          <div>
            <label className="block text-sm font-medium mb-1">Новый пароль администратора</label>
            <input
              type="password"
              required
              minLength={8}
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            />
          </div>

          <div>
            <label className="block text-sm font-medium mb-1">Повторите пароль</label>
            <input
              type="password"
              required
              minLength={8}
              value={confirm}
              onChange={(e) => setConfirm(e.target.value)}
              className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            />
          </div>

          <label className="flex items-start gap-3 p-3.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] cursor-pointer">
            <input
              type="checkbox"
              checked={allowAnonymous}
              onChange={(e) => setAllowAnonymous(e.target.checked)}
              className="mt-1"
            />
            <div className="text-sm">
              <div className="font-medium">Включить анонимный доступ (только чтение и поиск)</div>
              <div className="text-xs text-[var(--ar-text-muted)]">
                Позволяет клиентам apt/dnf/pip/npm/docker скачивать публичные пакеты без учётных данных.
              </div>
            </div>
          </label>

          <button
            type="submit"
            disabled={mut.isPending}
            className="w-full py-2.5 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white font-semibold text-sm cursor-pointer disabled:opacity-60"
          >
            {mut.isPending ? 'Сохранение...' : 'Завершить настройку и перейти к работе'}
          </button>
        </form>
      </div>
      <footer className="mt-6 text-center text-xs text-[var(--ar-text-muted)] space-y-1">
        <div>Лицензионная политика: &laquo;Eclipse Public License - v 2.0&raquo;</div>
        <div>
          Разработка проекта: Нехорошев М.В, e-mail:{' '}
          <a href="mailto:sysop200@cisec.ru" className="text-[var(--ar-primary)] hover:underline">
            sysop200@cisec.ru
          </a>
        </div>
      </footer>
    </div>
  );
}
