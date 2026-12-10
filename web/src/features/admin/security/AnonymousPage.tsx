import React, { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Database, Save, UserCheck } from 'lucide-react';
import { api, ApiError } from '../../../api/client';

export function AnonymousPage() {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: ['anonymous'],
    queryFn: ({ signal }) => api.getAnonymous(signal),
  });
  const { data: repos = [] } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });
  const { data: anonRepos } = useQuery({
    queryKey: ['anonymous-repos'],
    queryFn: ({ signal }) => api.getAnonymousRepositories(signal),
  });

  const [selectedRepos, setSelectedRepos] = useState<string[]>([]);
  const [saved, setSaved] = useState(false);
  const [reposSavedMsg, setReposSavedMsg] = useState('');
  const [err, setErr] = useState('');

  useEffect(() => {
    if (anonRepos?.repositories) {
      setSelectedRepos(anonRepos.repositories);
    }
  }, [anonRepos]);

  const mut = useMutation({
    mutationFn: api.setAnonymous,
    onSuccess: () => {
      setSaved(true);
      setErr('');
      qc.invalidateQueries({ queryKey: ['anonymous'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка сохранения настроек'),
  });

  const reposMut = useMutation({
    mutationFn: async () => {
      await api.setAnonymousRepositories(selectedRepos);
      let autoEnabled = false;
      if (selectedRepos.length > 0 && data && !data.enabled) {
        await api.setAnonymous({ ...data, enabled: true });
        autoEnabled = true;
      }
      return { autoEnabled };
    },
    onSuccess: ({ autoEnabled }) => {
      setReposSavedMsg(
        autoEnabled
          ? 'Привилегии роли anonymous обновлены и глобальный анонимный доступ включён.'
          : 'Привилегии роли anonymous обновлены.'
      );
      setErr('');
      qc.invalidateQueries({ queryKey: ['anonymous'] });
      qc.invalidateQueries({ queryKey: ['anonymous-repos'] });
      qc.invalidateQueries({ queryKey: ['roles'] });
      qc.invalidateQueries({ queryKey: ['privileges'] });
      qc.invalidateQueries({ queryKey: ['me'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка сохранения прав на репозитории'),
  });

  const toggleRepo = (name: string) => {
    setReposSavedMsg('');
    setSelectedRepos((prev) => (prev.includes(name) ? prev.filter((x) => x !== name) : [...prev, name]));
  };

  if (!data) return <div className="text-sm text-[var(--ar-text-muted)]">Загрузка...</div>;

  return (
    <div className="max-w-3xl space-y-5">
      <h1 className="text-xl font-bold flex items-center gap-2">
        <UserCheck className="w-5 h-5 text-[var(--ar-primary)]" />
        <span>Анонимный доступ</span>
      </h1>

      {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}

      {!data.enabled && (
        <div className="p-3.5 rounded-xl border border-[var(--ar-warning)] bg-[var(--ar-surface)] text-xs space-y-1">
          <div className="font-semibold text-[var(--ar-warning)]">
            Глобальный анонимный доступ сейчас выключен
          </div>
          <p className="text-[var(--ar-text-muted)]">
            При обращении к серверу без учётных данных будет запрашиваться пароль, даже если ниже отмечены репозитории.
            Включите переключатель ниже или отметьте нужные репозитории и нажмите «Сохранить права доступа» — глобальный доступ включится автоматически.
          </p>
        </div>
      )}

      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        <label className="flex items-center gap-3 cursor-pointer">
          <input
            type="checkbox"
            checked={data.enabled}
            onChange={(e) => {
              setSaved(false);
              setReposSavedMsg('');
              mut.mutate({ ...data, enabled: e.target.checked });
            }}
          />
          <span className="text-sm font-medium">
            Включить анонимный доступ (только просмотр и скачивание из разрешённых ниже репозиториев)
          </span>
        </label>
        <p className="text-xs text-[var(--ar-text-muted)]">
          Анонимные пользователи никогда не могут создавать, изменять или удалять репозитории, загружать пакеты или обращаться к разделам администрирования.
        </p>
        {saved && <div className="text-xs text-[var(--ar-success)] font-medium">Настройки сохранены.</div>}
      </div>

      <div className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-4">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold flex items-center gap-2">
              <Database className="w-4 h-4 text-[var(--ar-primary)]" />
              <span>Репозитории с привилегией анонимного просмотра</span>
            </h2>
            <p className="text-xs text-[var(--ar-text-muted)] mt-0.5">
              Отметьте созданные репозитории, к которым разрешён анонимный доступ (<code className="font-mono">browse, read</code>). Неотмеченные репозитории скрыты от неавторизованных пользователей.
            </p>
          </div>
          {repos.length > 0 && (
            <div className="flex items-center gap-2 text-xs">
              <button
                type="button"
                onClick={() => {
                  setReposSavedMsg('');
                  setSelectedRepos(repos.map((r) => r.name));
                }}
                className="px-2.5 py-1 rounded-md border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                Выбрать все
              </button>
              <button
                type="button"
                onClick={() => {
                  setReposSavedMsg('');
                  setSelectedRepos([]);
                }}
                className="px-2.5 py-1 rounded-md border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                Снять все
              </button>
            </div>
          )}
        </div>

        {repos.length === 0 ? (
          <div className="text-xs text-[var(--ar-text-muted)] py-2">
            Пока не создано ни одного репозитория.
          </div>
        ) : (
          <div className="space-y-2">
            {repos.map((r) => (
              <label
                key={r.id}
                className="flex items-center justify-between gap-3 p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] hover:bg-[var(--ar-hover)] cursor-pointer"
              >
                <div className="flex items-center gap-3">
                  <input
                    type="checkbox"
                    checked={selectedRepos.includes(r.name)}
                    onChange={() => toggleRepo(r.name)}
                  />
                  <div>
                    <div className="text-sm font-semibold">{r.name}</div>
                    <div className="text-xs font-mono text-[var(--ar-text-muted)]">
                      {r.format} · {r.type} · {r.online ? 'Online' : 'Offline'}
                    </div>
                  </div>
                </div>
                <span
                  className={`text-xs px-2 py-0.5 rounded-full border ${
                    selectedRepos.includes(r.name)
                      ? 'border-[var(--ar-success)] text-[var(--ar-success)] bg-[var(--ar-surface)]'
                      : 'border-[var(--ar-border)] text-[var(--ar-text-muted)] bg-[var(--ar-bg)]'
                  }`}
                >
                  {selectedRepos.includes(r.name) ? 'Просмотр разрешён' : 'Только авторизованным'}
                </span>
              </label>
            ))}
          </div>
        )}

        <div className="flex items-center gap-3">
          <button
            type="button"
            disabled={reposMut.isPending}
            onClick={() => reposMut.mutate()}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] hover:bg-[var(--ar-primary-hover)] text-white text-sm font-semibold cursor-pointer disabled:opacity-60"
          >
            <Save className="w-4 h-4" />
            <span>{reposMut.isPending ? 'Сохранение...' : 'Сохранить права доступа'}</span>
          </button>
          {reposSavedMsg && (
            <span className="text-xs text-[var(--ar-success)] font-medium">
              {reposSavedMsg}
            </span>
          )}
        </div>
      </div>
    </div>
  );
}
