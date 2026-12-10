import React from 'react';
import { createRoot } from 'react-dom/client';
import { MutationCache, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import './i18n';
import './styles/theme.css';
import { App } from './App';
import { ApiError } from './api/client';
import { ConfirmProvider } from './components/ConfirmDialog';
import { ToastContainer, notifyError } from './components/Toast';

const queryClient = new QueryClient({
  mutationCache: new MutationCache({
    onError: (error) => {
      const msg =
        error instanceof ApiError
          ? error.message
          : error instanceof Error
            ? error.message
            : 'Ошибка выполнения операции';
      notifyError(msg);
    },
  }),
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      refetchOnWindowFocus: false,
    },
  },
});

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <QueryClientProvider client={queryClient}>
      <ConfirmProvider>
        <App />
        <ToastContainer />
      </ConfirmProvider>
    </QueryClientProvider>
  </React.StrictMode>
);
