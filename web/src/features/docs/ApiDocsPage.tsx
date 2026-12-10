import React, { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ChevronDown, ChevronRight, Download, ExternalLink, FileCode2, Play, Search } from 'lucide-react';
import { useConfirm } from '../../components/ConfirmDialog';

interface OpenAPISpec {
  info?: { title?: string; version?: string; description?: string };
  paths?: Record<string, Record<string, OpenAPIOperation>>;
  components?: { schemas?: Record<string, unknown> };
}

interface OpenAPIParam {
  name: string;
  in: string;
  required?: boolean;
  description?: string;
  schema?: { type?: string };
}

interface OpenAPIOperation {
  summary?: string;
  description?: string;
  tags?: string[];
  parameters?: OpenAPIParam[];
  requestBody?: {
    content?: Record<string, { schema?: Record<string, unknown> }>;
  };
  responses?: Record<
    string,
    {
      description?: string;
      content?: Record<string, { schema?: Record<string, unknown> }>;
    }
  >;
}

const METHOD_COLORS: Record<string, string> = {
  get: 'bg-[var(--ar-success)]',
  post: 'bg-[var(--ar-primary)]',
  put: 'bg-[var(--ar-warning)]',
  patch: 'bg-purple-700',
  delete: 'bg-[var(--ar-danger)]',
  head: 'bg-slate-600',
};

function readCookie(name: string): string {
  const match = document.cookie.match(new RegExp(`(?:^|; )${name}=([^;]*)`));
  return match ? decodeURIComponent(match[1]) : '';
}

function resolveRef(spec: OpenAPISpec, ref: string): unknown {
  if (!ref.startsWith('#/')) return null;
  const parts = ref.slice(2).split('/');
  let cur: unknown = spec;
  for (const part of parts) {
    if (!cur || typeof cur !== 'object') return null;
    cur = (cur as Record<string, unknown>)[part];
  }
  return cur ?? null;
}

function expandSchema(spec: OpenAPISpec, schema: unknown, depth = 0): unknown {
  if (!schema || typeof schema !== 'object' || depth > 4) return schema;
  const obj = schema as Record<string, unknown>;
  if (typeof obj.$ref === 'string') {
    const target = resolveRef(spec, obj.$ref);
    return target ? expandSchema(spec, target, depth + 1) : { $ref: obj.$ref };
  }
  if (obj.type === 'array' && obj.items) {
    return { type: 'array', items: expandSchema(spec, obj.items, depth + 1) };
  }
  if (obj.properties && typeof obj.properties === 'object') {
    const props: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(obj.properties as Record<string, unknown>)) {
      props[k] = expandSchema(spec, v, depth + 1);
    }
    return {
      type: obj.type || 'object',
      ...(obj.required ? { required: obj.required } : {}),
      properties: props,
    };
  }
  return schema;
}

function buildSampleJSON(spec: OpenAPISpec, schema: unknown, depth = 0): unknown {
  if (!schema || typeof schema !== 'object' || depth > 3) return null;
  const obj = schema as Record<string, unknown>;
  if (typeof obj.$ref === 'string') {
    const target = resolveRef(spec, obj.$ref);
    return target ? buildSampleJSON(spec, target, depth + 1) : {};
  }
  if (obj.example !== undefined) return obj.example;
  if (obj.default !== undefined) return obj.default;
  if (obj.type === 'array') return [buildSampleJSON(spec, obj.items ?? { type: 'string' }, depth + 1)];
  if (obj.type === 'object' || obj.properties) {
    const res: Record<string, unknown> = {};
    if (obj.properties && typeof obj.properties === 'object') {
      for (const [k, v] of Object.entries(obj.properties as Record<string, unknown>)) {
        res[k] = buildSampleJSON(spec, v, depth + 1);
      }
    }
    return res;
  }
  if (obj.type === 'integer' || obj.type === 'number') return 0;
  if (obj.type === 'boolean') return false;
  return '';
}

function EndpointCard({
  spec,
  method,
  path,
  op,
}: {
  spec: OpenAPISpec;
  method: string;
  path: string;
  op: OpenAPIOperation;
}) {
  const confirmAction = useConfirm();
  const [open, setOpen] = useState(false);
  const [paramValues, setParamValues] = useState<Record<string, string>>({});
  const reqSchema = op.requestBody?.content?.['application/json']?.schema;
  const [bodyText, setBodyText] = useState(() =>
    reqSchema ? JSON.stringify(buildSampleJSON(spec, reqSchema), null, 2) : ''
  );
  const [tryResult, setTryResult] = useState<string>('');
  const [running, setRunning] = useState(false);

  const params = op.parameters ?? [];
  const responses = op.responses ?? {};

  const runRequest = async () => {
    if (method.toLowerCase() === 'delete') {
      const ok = await confirmAction({
        title: 'Подтверждение DELETE-запроса',
        message: `Выполнить разрушающий запрос DELETE ${path}?`,
        confirmLabel: 'Выполнить DELETE',
      });
      if (!ok) return;
    }
    setRunning(true);
    setTryResult('');
    try {
      let urlPath = path;
      const query: string[] = [];
      for (const p of params) {
        const val = (paramValues[`${p.in}:${p.name}`] ?? '').trim();
        if (p.in === 'path') {
          urlPath = urlPath.replace(`{${p.name}}`, encodeURIComponent(val));
        } else if (p.in === 'query' && val !== '') {
          query.push(`${encodeURIComponent(p.name)}=${encodeURIComponent(val)}`);
        }
      }
      if (query.length > 0) {
        urlPath += `?${query.join('&')}`;
      }
      const headers: Record<string, string> = {};
      const csrf = readCookie('AR_CSRF');
      if (csrf) headers['X-CSRF-Token'] = csrf;
      const init: RequestInit = {
        method: method.toUpperCase(),
        credentials: 'same-origin',
        headers,
      };
      if (reqSchema && method !== 'get' && method !== 'head') {
        headers['Content-Type'] = 'application/json';
        init.body = bodyText;
      }
      const res = await fetch(urlPath, init);
      const text = await res.text();
      let formatted = text;
      try {
        formatted = JSON.stringify(JSON.parse(text), null, 2);
      } catch {
        // plain text response
      }
      setTryResult(`HTTP ${res.status} ${res.statusText}\n\n${formatted}`);
    } catch (e) {
      setTryResult(`Ошибка запроса: ${(e as Error).message}`);
    } finally {
      setRunning(false);
    }
  };

  return (
    <div className="rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-hidden">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="w-full px-4 py-2.5 flex flex-wrap items-center gap-3 text-left hover:bg-[var(--ar-hover)]/40 cursor-pointer"
      >
        {open ? (
          <ChevronDown className="w-4 h-4 text-[var(--ar-text-muted)] shrink-0" />
        ) : (
          <ChevronRight className="w-4 h-4 text-[var(--ar-text-muted)] shrink-0" />
        )}
        <span
          className={`inline-block min-w-[64px] text-center px-2 py-0.5 rounded text-[11px] font-bold font-mono uppercase text-white ${
            METHOD_COLORS[method] ?? 'bg-slate-600'
          }`}
        >
          {method}
        </span>
        <span className="font-mono text-xs sm:text-sm font-semibold break-all">{path}</span>
        {op.summary && (
          <span className="text-xs text-[var(--ar-text-muted)] sm:ml-auto">{op.summary}</span>
        )}
      </button>

      {open && (
        <div className="border-t border-[var(--ar-border)] bg-[var(--ar-bg)] p-4 space-y-4 text-xs">
          {op.description && <p className="text-sm text-[var(--ar-text)]">{op.description}</p>}

          {params.length > 0 && (
            <div className="space-y-1.5">
              <div className="font-semibold uppercase text-[var(--ar-text-muted)]">Параметры</div>
              <div className="rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto">
                <table className="w-full text-left border-collapse">
                  <thead className="bg-[var(--ar-surface-alt)] text-[var(--ar-text-muted)] border-b border-[var(--ar-border)]">
                    <tr>
                      <th className="px-3 py-2">Имя</th>
                      <th className="px-3 py-2">Расположение</th>
                      <th className="px-3 py-2">Обязат.</th>
                      <th className="px-3 py-2">Тип</th>
                      <th className="px-3 py-2">Описание</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--ar-border)]">
                    {params.map((p) => (
                      <tr key={`${p.in}:${p.name}`}>
                        <td className="px-3 py-1.5 font-mono font-semibold">{p.name}</td>
                        <td className="px-3 py-1.5 font-mono">{p.in}</td>
                        <td className="px-3 py-1.5">{p.required ? 'да' : 'нет'}</td>
                        <td className="px-3 py-1.5 font-mono">{p.schema?.type ?? 'string'}</td>
                        <td className="px-3 py-1.5 text-[var(--ar-text-muted)]">{p.description ?? '—'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          {reqSchema && (
            <div className="space-y-1.5">
              <div className="font-semibold uppercase text-[var(--ar-text-muted)]">Схема тела запроса</div>
              <pre className="p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto font-mono">
                {JSON.stringify(expandSchema(spec, reqSchema), null, 2)}
              </pre>
            </div>
          )}

          <div className="space-y-1.5">
            <div className="font-semibold uppercase text-[var(--ar-text-muted)]">Ответы</div>
            <div className="space-y-2">
              {Object.entries(responses)
                .sort(([a], [b]) => a.localeCompare(b))
                .map(([code, r]) => {
                  const rSchema = r.content?.['application/json']?.schema;
                  return (
                    <div key={code} className="space-y-1">
                      <div>
                        <span className="font-mono font-bold">{code}</span>
                        {r.description && <span className="text-[var(--ar-text-muted)]"> — {r.description}</span>}
                      </div>
                      {rSchema && (
                        <pre className="p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto font-mono">
                          {JSON.stringify(expandSchema(spec, rSchema), null, 2)}
                        </pre>
                      )}
                    </div>
                  );
                })}
            </div>
          </div>

          <div className="pt-3 border-t border-dashed border-[var(--ar-border)] space-y-2">
            <div className="font-semibold uppercase text-[var(--ar-text-muted)]">Выполнить запрос (Try it)</div>
            {params.length > 0 && (
              <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
                {params.map((p) => {
                  const key = `${p.in}:${p.name}`;
                  return (
                    <div key={key}>
                      <label className="block font-mono text-[11px] text-[var(--ar-text-muted)] mb-1">
                        {p.in}: {p.name}
                      </label>
                      <input
                        value={paramValues[key] ?? ''}
                        onChange={(e) => setParamValues((prev) => ({ ...prev, [key]: e.target.value }))}
                        placeholder={p.schema?.type ?? 'string'}
                        className="w-full px-2.5 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] font-mono"
                      />
                    </div>
                  );
                })}
              </div>
            )}
            {reqSchema && (
              <textarea
                rows={5}
                value={bodyText}
                onChange={(e) => setBodyText(e.target.value)}
                className="w-full px-2.5 py-1.5 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] font-mono"
              />
            )}
            <div>
              <button
                type="button"
                disabled={running}
                onClick={runRequest}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[var(--ar-primary)] text-white font-semibold cursor-pointer disabled:opacity-60"
              >
                <Play className="w-3.5 h-3.5" />
                <span>{running ? 'Выполнение...' : 'Отправить запрос'}</span>
              </button>
            </div>
            {tryResult && (
              <pre className="p-3 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] overflow-x-auto font-mono max-h-80">
                {tryResult}
              </pre>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

export function ApiDocsPage() {
  const [search, setSearch] = useState('');
  const [activeTag, setActiveTag] = useState('ALL');

  const { data: spec, isLoading, error } = useQuery<OpenAPISpec>({
    queryKey: ['openapi-spec'],
    queryFn: async ({ signal }) => {
      const res = await fetch('/api/openapi.json', { credentials: 'same-origin', signal });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      return res.json();
    },
  });

  const ops = useMemo(() => {
    const out: { path: string; method: string; op: OpenAPIOperation; tags: string[] }[] = [];
    if (!spec?.paths) return out;
    const methods = ['get', 'post', 'put', 'patch', 'delete', 'head'];
    for (const path of Object.keys(spec.paths).sort()) {
      const item = spec.paths[path];
      for (const method of methods) {
        const op = item[method];
        if (!op) continue;
        const tags = op.tags && op.tags.length > 0 ? op.tags : ['Прочее'];
        out.push({ path, method, op, tags });
      }
    }
    return out;
  }, [spec]);

  const allTags = useMemo(() => {
    const set = new Set<string>();
    ops.forEach((o) => o.tags.forEach((t) => set.add(t)));
    return ['ALL', ...Array.from(set).sort()];
  }, [ops]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return ops.filter((o) => {
      if (activeTag !== 'ALL' && !o.tags.includes(activeTag)) return false;
      if (!q) return true;
      return (
        o.path.toLowerCase().includes(q) ||
        o.method.includes(q) ||
        (o.op.summary ?? '').toLowerCase().includes(q) ||
        (o.op.description ?? '').toLowerCase().includes(q) ||
        o.tags.join(' ').toLowerCase().includes(q)
      );
    });
  }, [ops, activeTag, search]);

  const grouped = useMemo(() => {
    const map = new Map<string, typeof filtered>();
    for (const item of filtered) {
      const tag = item.tags[0] ?? 'Прочее';
      const arr = map.get(tag) ?? [];
      arr.push(item);
      map.set(tag, arr);
    }
    return Array.from(map.entries()).sort(([a], [b]) => a.localeCompare(b));
  }, [filtered]);

  return (
    <div className="max-w-7xl space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold flex items-center gap-2">
            <FileCode2 className="w-5 h-5 text-[var(--ar-primary)]" />
            <span>
              Документация REST API (OpenAPI 3.1{spec?.info?.version ? ` · v${spec.info.version}` : ''})
            </span>
          </h1>
          <p className="text-sm text-[var(--ar-text-muted)] mt-1">
            Полностью автономный интерактивный справочник API (работает в закрытом контуре без доступа в интернет).
          </p>
        </div>

        <div className="flex flex-wrap gap-2 text-xs">
          <a
            href="/api/docs"
            target="_blank"
            rel="noreferrer"
            className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg bg-[var(--ar-primary)] text-white font-semibold no-underline"
          >
            <ExternalLink className="w-3.5 h-3.5" />
            <span>Отдельная вкладка (/api/docs)</span>
          </a>
          <a
            href="/api/openapi.json"
            download="openapi.json"
            className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-[var(--ar-text)] font-medium no-underline"
          >
            <Download className="w-3.5 h-3.5" />
            <span>openapi.json</span>
          </a>
          <a
            href="/api/openapi.yaml"
            download="openapi.yaml"
            className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-surface)] text-[var(--ar-text)] font-medium no-underline"
          >
            <Download className="w-3.5 h-3.5" />
            <span>openapi.yaml</span>
          </a>
        </div>
      </div>

      <div className="p-4 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <div className="relative flex-1 min-w-[240px]">
            <Search className="w-4 h-4 absolute left-3 top-2.5 text-[var(--ar-text-muted)]" />
            <input
              type="search"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Фильтр по пути, методу (GET/POST...), тегу или описанию..."
              className="w-full pl-9 pr-3 py-2 rounded-lg border border-[var(--ar-border)] bg-[var(--ar-bg)] text-sm"
            />
          </div>
          <span className="text-xs text-[var(--ar-text-muted)]">
            Эндпоинтов: {filtered.length} из {ops.length}
          </span>
        </div>

        <div className="flex flex-wrap gap-1.5">
          {allTags.map((tag) => (
            <button
              key={tag}
              type="button"
              onClick={() => setActiveTag(tag)}
              className={`px-2.5 py-1 rounded-full text-xs font-semibold border cursor-pointer ${
                activeTag === tag
                  ? 'bg-[var(--ar-primary)] text-white border-[var(--ar-primary)]'
                  : 'bg-[var(--ar-bg)] text-[var(--ar-text)] border-[var(--ar-border)] hover:bg-[var(--ar-hover)]'
              }`}
            >
              {tag === 'ALL' ? `Все (${ops.length})` : tag}
            </button>
          ))}
        </div>
      </div>

      {isLoading ? (
        <div className="p-6 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm text-[var(--ar-text-muted)]">
          Загрузка спецификации OpenAPI...
        </div>
      ) : error || !spec ? (
        <div className="p-6 rounded-xl border border-[var(--ar-danger)] bg-[var(--ar-surface)] text-sm text-[var(--ar-danger)]">
          Не удалось загрузить /api/openapi.json: {(error as Error)?.message ?? 'ошибка'}
        </div>
      ) : grouped.length === 0 ? (
        <div className="p-6 rounded-xl border border-[var(--ar-border)] bg-[var(--ar-surface)] text-sm text-[var(--ar-text-muted)]">
          По вашему запросу эндпоинты не найдены.
        </div>
      ) : (
        <div className="space-y-6">
          {grouped.map(([tag, items]) => (
            <section key={tag} className="space-y-2">
              <h2 className="text-sm font-bold uppercase tracking-wide text-[var(--ar-primary)]">{tag}</h2>
              <div className="space-y-2">
                {items.map((item) => (
                  <EndpointCard
                    key={`${item.method}:${item.path}`}
                    spec={spec}
                    method={item.method}
                    path={item.path}
                    op={item.op}
                  />
                ))}
              </div>
            </section>
          ))}
        </div>
      )}
    </div>
  );
}
