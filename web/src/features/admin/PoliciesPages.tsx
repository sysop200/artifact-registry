import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Download, Filter, Play, Plus, Route as RouteIcon, Trash2 } from 'lucide-react';
import { api, ApiError, type CleanupCriteria } from '../../api/client';
import { useConfirm } from '../../components/ConfirmDialog';

// --- Content Selectors (CSEL -> PostgreSQL SQL) ---

export function ContentSelectorsPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: selectors = [] } = useQuery({
    queryKey: ['selectors'],
    queryFn: ({ signal }) => api.listSelectors(signal),
  });
  const { data: repos = [] } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [expression, setExpression] = useState('format == "raw" && path =^ "releases/"');
  const [previewRepo, setPreviewRepo] = useState('');
  const [err, setErr] = useState('');

  const createMut = useMutation({
    mutationFn: () => api.createSelector({ name, description, expression }),
    onSuccess: () => {
      setName('');
      setDescription('');
      setErr('');
      qc.invalidateQueries({ queryKey: ['selectors'] });
    },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка создания'),
  });

  const deleteMut = useMutation({
    mutationFn: api.deleteSelector,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['selectors'] }),
  });

  const previewMut = useMutation({
    mutationFn: () => api.previewSelector({ expression, repository: previewRepo || undefined }),
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка CSEL'),
  });

  return (
    <div className="max-w-6xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <Filter className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>Селекторы контента (Content Selectors / CSEL)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Безопасная компиляция выражений CSEL (<code>format</code>, <code>path</code>, <code>coordinate.group</code>, <code>coordinate.name</code>, <code>coordinate.version</code>; операторы <code>==</code>, <code>!=</code>, <code>=^</code>, <code>=~</code>) в параметризованный SQL PostgreSQL.
        </p>
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          setErr('');
          createMut.mutate();
        }}
        className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3"
      >
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <input required value={name} onChange={(e) => setName(e.target.value)} placeholder="Имя селектора *" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <input value={description} onChange={(e) => setDescription(e.target.value)} placeholder="Описание" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <div>
          <label className="block text-xs font-medium mb-1">Выражение CSEL *</label>
          <input required value={expression} onChange={(e) => setExpression(e.target.value)} className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono" />
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
            <Plus className="w-4 h-4" /> Создать селектор
          </button>
          <select value={previewRepo} onChange={(e) => setPreviewRepo(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="">Предпросмотр: все репозитории</option>
            {repos.map((r) => <option key={r.id} value={r.name}>{r.name}</option>)}
          </select>
          <button type="button" onClick={() => { setErr(''); previewMut.mutate(); }} className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm font-medium cursor-pointer">
            <Play className="w-3.5 h-3.5" /> Preview CSEL
          </button>
        </div>

        {previewMut.data && (
          <div className="p-3 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] space-y-2 text-xs">
            <div className="font-mono text-[var(--ar-text-muted)]">SQL WHERE: {previewMut.data.compiled_sql}</div>
            <div className="font-semibold">Найдено ассетов: {previewMut.data.total_count}</div>
            {previewMut.data.items.slice(0, 10).map((it) => (
              <div key={it.asset_id} className="font-mono">{it.repository_name} / {it.path}</div>
            ))}
          </div>
        )}
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Имя</th>
              <th className="px-4 py-3">Выражение CSEL</th>
              <th className="px-4 py-3">Описание</th>
              <th className="px-4 py-3 text-right">Удалить</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {selectors.map((s) => (
              <tr key={s.id}>
                <td className="px-4 py-3 font-semibold">{s.name}</td>
                <td className="px-4 py-3 font-mono text-xs">{s.expression}</td>
                <td className="px-4 py-3 text-xs text-[var(--ar-text-muted)]">{s.description || '—'}</td>
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await confirmAction({
                        title: 'Удаление селектора',
                        message: `Удалить селектор контента «${s.name}»?`,
                      });
                      if (ok) deleteMut.mutate(s.name);
                    }}
                    className="p-1.5 text-[var(--ar-danger)] cursor-pointer"
                  >
                    <Trash2 className="w-4 h-4" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- Routing Rules ---

export function RoutingRulesPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: rules = [] } = useQuery({
    queryKey: ['routing-rules'],
    queryFn: ({ signal }) => api.listRoutingRules(signal),
  });

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [mode, setMode] = useState<'ALLOW' | 'BLOCK'>('BLOCK');
  const [matchersText, setMatchersText] = useState('^/internal/.*\n^/private/.*');
  const [testPath, setTestPath] = useState('/internal/secret.tgz');
  const [err, setErr] = useState('');

  const matchersList = () => matchersText.split('\n').map((s) => s.trim()).filter(Boolean);

  const createMut = useMutation({
    mutationFn: () => api.createRoutingRule({ name, description, mode, matchers: matchersList() }),
    onSuccess: () => { setName(''); setDescription(''); setErr(''); qc.invalidateQueries({ queryKey: ['routing-rules'] }); },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка создания'),
  });
  const deleteMut = useMutation({
    mutationFn: api.deleteRoutingRule,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['routing-rules'] }),
  });
  const testMut = useMutation({
    mutationFn: () => api.previewRoutingRule({ mode, matchers: matchersList(), path: testPath }),
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка проверки'),
  });

  return (
    <div className="max-w-6xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <RouteIcon className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>Правила маршрутизации (Routing Rules)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          RE2 regex-фильтрация (<code>ALLOW</code> / <code>BLOCK</code>) входящих путей к proxy-репозиториям.
        </p>
      </div>

      <form onSubmit={(e) => { e.preventDefault(); setErr(''); createMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
          <input required value={name} onChange={(e) => setName(e.target.value)} placeholder="Имя правила *" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <select value={mode} onChange={(e) => setMode(e.target.value as 'ALLOW' | 'BLOCK')} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="BLOCK">BLOCK (блокировать совпадения)</option>
            <option value="ALLOW">ALLOW (разрешать только совпадения)</option>
          </select>
          <input value={description} onChange={(e) => setDescription(e.target.value)} placeholder="Описание" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <textarea rows={3} value={matchersText} onChange={(e) => setMatchersText(e.target.value)} placeholder="Регулярные выражения (по одному в строке)" className="w-full px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-xs font-mono" />
        <div className="flex flex-wrap items-center gap-2">
          <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
            <Plus className="w-4 h-4" /> Создать правило
          </button>
          <input value={testPath} onChange={(e) => setTestPath(e.target.value)} placeholder="/path/to/test" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono w-64" />
          <button type="button" onClick={() => testMut.mutate()} className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm font-medium cursor-pointer">
            <Play className="w-3.5 h-3.5" /> Проверить путь
          </button>
          {testMut.data && (
            <span className={`text-sm font-semibold ${testMut.data.allowed ? 'text-[var(--ar-success)]' : 'text-[var(--ar-danger)]'}`}>
              {testMut.data.allowed ? '✓ Разрешено' : '✕ Заблокировано'}
              {testMut.data.matched_pattern ? ` (${testMut.data.matched_pattern})` : ''}
            </span>
          )}
        </div>
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Имя</th>
              <th className="px-4 py-3">Режим</th>
              <th className="px-4 py-3">Паттерны</th>
              <th className="px-4 py-3 text-right">Удалить</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {rules.map((r) => (
              <tr key={r.id}>
                <td className="px-4 py-3 font-semibold">{r.name}</td>
                <td className="px-4 py-3"><span className="px-2 py-0.5 rounded bg-[var(--ar-primary-soft)] text-[var(--ar-primary)] text-xs font-mono">{r.mode}</span></td>
                <td className="px-4 py-3 font-mono text-xs">{r.matchers.join(', ')}</td>
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await confirmAction({
                        title: 'Удаление правила маршрутизации',
                        message: `Удалить правило маршрутизации «${r.name}»?`,
                      });
                      if (ok) deleteMut.mutate(r.name);
                    }}
                    className="p-1.5 text-[var(--ar-danger)] cursor-pointer"
                  >
                    <Trash2 className="w-4 h-4" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

// --- Cleanup Policies ---

export function CleanupPoliciesPage() {
  const qc = useQueryClient();
  const confirmAction = useConfirm();
  const { data: policies = [] } = useQuery({
    queryKey: ['cleanup-policies'],
    queryFn: ({ signal }) => api.listCleanupPolicies(signal),
  });
  const { data: repos = [] } = useQuery({
    queryKey: ['repositories'],
    queryFn: ({ signal }) => api.listRepositories(signal),
  });

  const [name, setName] = useState('');
  const [format, setFormat] = useState('ALL');
  const [notes, setNotes] = useState('');
  const [updatedDays, setUpdatedDays] = useState('30');
  const [dlDays, setDlDays] = useState('');
  const [retainN, setRetainN] = useState('5');
  const [assetRegex, setAssetRegex] = useState('');
  const [selectedRepo, setSelectedRepo] = useState('');
  const [err, setErr] = useState('');

  const buildCriteria = (): CleanupCriteria => ({
    last_blob_updated_days: Number(updatedDays) || 0,
    last_downloaded_days: Number(dlDays) || 0,
    retain_last_n: Number(retainN) || 0,
    asset_regex: assetRegex.trim() || undefined,
  });

  const createMut = useMutation({
    mutationFn: () => api.createCleanupPolicy({
      name,
      notes,
      format,
      criteria: buildCriteria(),
      repositories: selectedRepo ? [selectedRepo] : [],
    }),
    onSuccess: () => { setName(''); setNotes(''); setErr(''); qc.invalidateQueries({ queryKey: ['cleanup-policies'] }); },
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка создания политики'),
  });
  const deleteMut = useMutation({
    mutationFn: api.deleteCleanupPolicy,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['cleanup-policies'] }),
  });
  const previewMut = useMutation({
    mutationFn: () => api.previewCleanup({ repository: selectedRepo || repos[0]?.name || '', criteria: buildCriteria() }),
    onError: (e) => setErr(e instanceof ApiError ? e.message : 'Ошибка Preview'),
  });

  const handleCSV = async () => {
    try {
      const target = selectedRepo || repos[0]?.name;
      if (!target) return;
      const blob = await api.downloadCleanupCSV({ repository: target, criteria: buildCriteria() });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `cleanup-dry-run-${target}.csv`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : 'Ошибка CSV Dry-Run');
    }
  };

  return (
    <div className="max-w-6xl space-y-6">
      <div>
        <h1 className="text-xl font-bold flex items-center gap-2">
          <Trash2 className="w-5 h-5 text-[var(--ar-primary)]" />
          <span>Политики очистки (Cleanup Policies)</span>
        </h1>
        <p className="text-sm text-[var(--ar-text-muted)] mt-1">
          Автоматическая очистка старых или неиспользуемых артефактов с удержанием последних N версий, интерактивным Preview и экспортом CSV Dry-Run.
        </p>
      </div>

      <form onSubmit={(e) => { e.preventDefault(); setErr(''); createMut.mutate(); }} className="p-5 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        {err && <div className="p-3 rounded-lg border border-[var(--ar-danger)] text-[var(--ar-danger)] text-sm">{err}</div>}
        <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
          <input required value={name} onChange={(e) => setName(e.target.value)} placeholder="Имя политики *" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          <select value={format} onChange={(e) => setFormat(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="ALL">Все форматы (ALL)</option>
            <option value="raw">raw</option>
            <option value="apt">apt</option>
            <option value="rpm">rpm</option>
            <option value="pypi">pypi</option>
            <option value="npm">npm</option>
            <option value="oci">oci</option>
            <option value="maven2">maven2</option>
            <option value="helm">helm</option>
            <option value="nuget">nuget</option>
            <option value="go">go</option>
            <option value="cargo">cargo</option>
          </select>
          <select value={selectedRepo} onChange={(e) => setSelectedRepo(e.target.value)} className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm">
            <option value="">Репозиторий (привязка / Preview)</option>
            {repos.map((r) => <option key={r.id} value={r.name}>{r.name}</option>)}
          </select>
          <input value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="Заметка" className="px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
        </div>
        <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
          <div>
            <label className="block text-xs mb-1">Старше (дней с публикации)</label>
            <input type="number" min={0} value={updatedDays} onChange={(e) => setUpdatedDays(e.target.value)} className="w-full px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          </div>
          <div>
            <label className="block text-xs mb-1">Не скачивался (дней)</label>
            <input type="number" min={0} value={dlDays} onChange={(e) => setDlDays(e.target.value)} className="w-full px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          </div>
          <div>
            <label className="block text-xs mb-1">Удерживать последние N версий</label>
            <input type="number" min={0} value={retainN} onChange={(e) => setRetainN(e.target.value)} className="w-full px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm" />
          </div>
          <div>
            <label className="block text-xs mb-1">Regex пути ассета</label>
            <input value={assetRegex} onChange={(e) => setAssetRegex(e.target.value)} placeholder=".*-alpha.*" className="w-full px-3 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm font-mono" />
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          <button type="submit" className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-[var(--ar-primary)] text-white text-sm font-semibold cursor-pointer">
            <Plus className="w-4 h-4" /> Создать политику
          </button>
          <button type="button" onClick={() => previewMut.mutate()} className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm cursor-pointer">
            <Play className="w-3.5 h-3.5" /> Preview
          </button>
          <button type="button" onClick={handleCSV} className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface-alt)] text-sm cursor-pointer">
            <Download className="w-3.5 h-3.5" /> CSV Dry-Run
          </button>
        </div>
        {previewMut.data && (
          <div className="p-3 rounded-lg bg-[var(--ar-surface-alt)] border border-[var(--ar-border)] text-xs space-y-1">
            <div className="font-semibold">Кандидатов на удаление: {previewMut.data.total_assets} ({previewMut.data.reclaimable_bytes} Б)</div>
            {previewMut.data.items.slice(0, 10).map((it) => (
              <div key={it.asset_id} className="font-mono">{it.path} — {it.reason}</div>
            ))}
          </div>
        )}
      </form>

      <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
        <table className="w-full text-sm text-left border-collapse">
          <thead className="bg-[var(--ar-surface-alt)] text-xs uppercase text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
            <tr>
              <th className="px-4 py-3">Имя</th>
              <th className="px-4 py-3">Формат</th>
              <th className="px-4 py-3">Репозитории</th>
              <th className="px-4 py-3">Критерии</th>
              <th className="px-4 py-3 text-right">Удалить</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--ar-border)]">
            {policies.map((p) => (
              <tr key={p.id}>
                <td className="px-4 py-3 font-semibold">{p.name}</td>
                <td className="px-4 py-3 font-mono text-xs">{p.format}</td>
                <td className="px-4 py-3 text-xs">{p.repositories.join(', ') || '—'}</td>
                <td className="px-4 py-3 font-mono text-xs">{JSON.stringify(p.criteria)}</td>
                <td className="px-4 py-3 text-right">
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await confirmAction({
                        title: 'Удаление политики очистки',
                        message: `Удалить политику очистки «${p.name}»?`,
                      });
                      if (ok) deleteMut.mutate(p.name);
                    }}
                    className="p-1.5 text-[var(--ar-danger)] cursor-pointer"
                  >
                    <Trash2 className="w-4 h-4" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
