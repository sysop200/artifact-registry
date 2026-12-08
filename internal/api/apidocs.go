package api

import "net/http"

func (s *Server) handleAutonomousAPIDocs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(autonomousAPIDocsHTML))
}

func (s *Server) handleAutonomousAPIDocsJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(autonomousAPIDocsJS))
}

const autonomousAPIDocsHTML = `<!doctype html>
<html lang="ru">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Artifact Registry — Документация REST API (OpenAPI 3.1)</title>
  <style>
    :root {
      --bg: #f7f3ec;
      --surface: #ffffff;
      --surface-alt: #efe8dc;
      --border: #ddd4c4;
      --text: #14213d;
      --muted: #5c564c;
      --primary: #2563eb;
      --primary-soft: #dbeafe;
      --sidebar: #1b365d;
      --get: #15803d;
      --post: #2563eb;
      --put: #b45309;
      --patch: #7c3aed;
      --delete: #b91c1c;
    }
    @media (prefers-color-scheme: dark) {
      :root {
        --bg: #0e1a2b;
        --surface: #15253d;
        --surface-alt: #1b2f4d;
        --border: #253b5e;
        --text: #f2eae0;
        --muted: #c5b9a5;
        --primary: #60a5fa;
        --primary-soft: rgba(96, 165, 250, 0.16);
        --sidebar: #091322;
      }
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
      background: var(--bg);
      color: var(--text);
      line-height: 1.5;
    }
    header {
      background: var(--sidebar);
      color: #f8fafc;
      padding: 14px 24px;
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      position: sticky;
      top: 0;
      z-index: 10;
      border-bottom: 1px solid rgba(255,255,255,0.12);
    }
    header h1 { margin: 0; font-size: 18px; }
    header .sub { font-size: 12px; opacity: 0.85; }
    .hdr-actions { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; }
    .btn {
      display: inline-flex; align-items: center; gap: 6px;
      padding: 7px 12px; border-radius: 8px; font-size: 13px; font-weight: 600;
      border: 1px solid rgba(255,255,255,0.22); color: #fff; background: rgba(255,255,255,0.1);
      text-decoration: none; cursor: pointer;
    }
    .btn:hover { background: rgba(255,255,255,0.2); }
    .container { max-width: 1280px; margin: 0 auto; padding: 20px 24px 48px; }
    .toolbar {
      display: flex; flex-wrap: wrap; gap: 12px; align-items: center;
      margin-bottom: 18px; background: var(--surface); border: 1px solid var(--border);
      border-radius: 12px; padding: 14px;
    }
    .toolbar input {
      flex: 1; min-width: 240px; padding: 9px 12px; border-radius: 8px;
      border: 1px solid var(--border); background: var(--bg); color: var(--text); font-size: 14px;
    }
    .tags { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 18px; }
    .tag-btn {
      padding: 5px 11px; border-radius: 999px; font-size: 12px; font-weight: 600;
      border: 1px solid var(--border); background: var(--surface); color: var(--text); cursor: pointer;
    }
    .tag-btn.active { background: var(--primary); color: #fff; border-color: var(--primary); }
    .tag-group { margin-bottom: 22px; }
    .tag-title { font-size: 15px; font-weight: 700; margin: 0 0 10px; color: var(--primary); }
    .op {
      background: var(--surface); border: 1px solid var(--border); border-radius: 10px;
      margin-bottom: 8px; overflow: hidden;
    }
    .op-head {
      display: flex; align-items: center; gap: 10px; padding: 10px 14px; cursor: pointer;
      flex-wrap: wrap;
    }
    .op-head:hover { background: var(--surface-alt); }
    .method {
      display: inline-block; min-width: 68px; text-align: center; padding: 3px 8px;
      border-radius: 6px; font-size: 11px; font-weight: 700; color: #fff; text-transform: uppercase;
      font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    }
    .m-get { background: var(--get); }
    .m-post { background: var(--post); }
    .m-put { background: var(--put); }
    .m-patch { background: var(--patch); }
    .m-delete { background: var(--delete); }
    .op-path { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 13px; font-weight: 600; }
    .op-summary { font-size: 13px; color: var(--muted); margin-left: auto; }
    .op-body { border-top: 1px solid var(--border); padding: 14px; background: var(--bg); display: none; }
    .op.open .op-body { display: block; }
    pre {
      background: var(--surface); border: 1px solid var(--border); border-radius: 8px;
      padding: 10px 12px; font-size: 12px; overflow: auto; margin: 6px 0 0;
      font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    }
    table { width: 100%; border-collapse: collapse; font-size: 12px; margin-top: 6px; background: var(--surface); }
    th, td { border: 1px solid var(--border); padding: 6px 8px; text-align: left; }
    th { background: var(--surface-alt); }
    .sec-title { font-size: 12px; font-weight: 700; text-transform: uppercase; color: var(--muted); margin: 12px 0 4px; }
    .try-box { margin-top: 12px; padding-top: 12px; border-top: 1px dashed var(--border); }
    .try-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 8px; margin-bottom: 8px; }
    .try-field label { display: block; font-size: 11px; color: var(--muted); margin-bottom: 2px; font-family: monospace; }
    .try-field input, .try-box textarea {
      width: 100%; padding: 6px 8px; border-radius: 6px; border: 1px solid var(--border);
      background: var(--surface); color: var(--text); font-size: 12px; font-family: monospace;
    }
    .try-btn {
      padding: 7px 14px; border-radius: 8px; border: 0; background: var(--primary);
      color: #fff; font-size: 12px; font-weight: 600; cursor: pointer;
    }
  </style>
</head>
<body>
  <header>
    <div>
      <h1 id="api-title">Artifact Registry REST API (OpenAPI 3.1)</h1>
      <div class="sub" id="api-desc">Автономная спецификация без внешних CDN-зависимостей</div>
    </div>
    <div class="hdr-actions">
      <a class="btn" href="/admin/system/api">← В интерфейс системы</a>
      <a class="btn" href="/api/openapi.json" download="openapi.json">Скачать openapi.json</a>
      <a class="btn" href="/api/openapi.yaml" download="openapi.yaml">Скачать openapi.yaml</a>
    </div>
  </header>
  <div class="container">
    <div class="toolbar">
      <input id="search" type="search" placeholder="Поиск по пути, методу, тегу или описанию..." />
      <span id="count-info" style="font-size:12px;color:var(--muted);">Загрузка спецификации...</span>
    </div>
    <div class="tags" id="tags"></div>
    <div id="endpoints"></div>
  </div>
  <script src="/api/docs.js" defer></script>
</body>
</html>
`

const autonomousAPIDocsJS = `(function () {
  var spec = null;
  var activeTag = 'ALL';
  var searchQuery = '';

  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  }

  function resolveRef(ref) {
    if (!ref || !spec || typeof ref !== 'string' || !ref.startsWith('#/')) return null;
    var parts = ref.slice(2).split('/');
    var cur = spec;
    for (var i = 0; i < parts.length; i++) {
      if (!cur || typeof cur !== 'object') return null;
      cur = cur[parts[i]];
    }
    return cur || null;
  }

  function expandSchema(schema, depth) {
    if (!schema || depth > 4) return schema;
    if (schema.$ref) {
      var target = resolveRef(schema.$ref);
      return target ? expandSchema(target, depth + 1) : { $ref: schema.$ref };
    }
    if (schema.type === 'array' && schema.items) {
      return { type: 'array', items: expandSchema(schema.items, depth + 1) };
    }
    if (schema.properties) {
      var props = {};
      Object.keys(schema.properties).forEach(function (k) {
        props[k] = expandSchema(schema.properties[k], depth + 1);
      });
      var out = { type: schema.type || 'object', properties: props };
      if (schema.required) out.required = schema.required;
      return out;
    }
    return schema;
  }

  function buildSample(schema, depth) {
    if (!schema || depth > 3) return null;
    if (schema.$ref) {
      var t = resolveRef(schema.$ref);
      return t ? buildSample(t, depth + 1) : {};
    }
    if (schema.example !== undefined) return schema.example;
    if (schema.default !== undefined) return schema.default;
    if (schema.type === 'array') return [buildSample(schema.items || { type: 'string' }, depth + 1)];
    if (schema.type === 'object' || schema.properties) {
      var obj = {};
      var p = schema.properties || {};
      Object.keys(p).forEach(function (k) { obj[k] = buildSample(p[k], depth + 1); });
      return obj;
    }
    if (schema.type === 'integer' || schema.type === 'number') return 0;
    if (schema.type === 'boolean') return false;
    return '';
  }

  function readCookie(name) {
    var m = document.cookie.match(new RegExp('(?:^|; )' + name + '=([^;]*)'));
    return m ? decodeURIComponent(m[1]) : '';
  }

  function collectOps() {
    var list = [];
    var paths = (spec && spec.paths) || {};
    var methods = ['get', 'post', 'put', 'patch', 'delete', 'head'];
    Object.keys(paths).sort().forEach(function (path) {
      var item = paths[path];
      methods.forEach(function (m) {
        if (!item[m]) return;
        var op = item[m];
        var tags = (op.tags && op.tags.length) ? op.tags : ['Прочее'];
        list.push({ path: path, method: m, op: op, tags: tags });
      });
    });
    return list;
  }

  function render() {
    if (!spec) return;
    var ops = collectOps();
    var allTags = ['ALL'];
    ops.forEach(function (item) {
      item.tags.forEach(function (t) {
        if (allTags.indexOf(t) === -1) allTags.push(t);
      });
    });

    var tagsEl = document.getElementById('tags');
    tagsEl.innerHTML = allTags.map(function (t) {
      var label = t === 'ALL' ? 'Все (' + ops.length + ')' : t;
      return '<button type="button" class="tag-btn' + (activeTag === t ? ' active' : '') + '" data-tag="' + esc(t) + '">' + esc(label) + '</button>';
    }).join('');

    var q = searchQuery.trim().toLowerCase();
    var filtered = ops.filter(function (item) {
      if (activeTag !== 'ALL' && item.tags.indexOf(activeTag) === -1) return false;
      if (!q) return true;
      return (
        item.path.toLowerCase().indexOf(q) !== -1 ||
        item.method.indexOf(q) !== -1 ||
        (item.op.summary || '').toLowerCase().indexOf(q) !== -1 ||
        (item.op.description || '').toLowerCase().indexOf(q) !== -1 ||
        item.tags.join(' ').toLowerCase().indexOf(q) !== -1
      );
    });

    document.getElementById('count-info').textContent = 'Показано эндпоинтов: ' + filtered.length + ' из ' + ops.length;

    var grouped = {};
    filtered.forEach(function (item) {
      var tag = item.tags[0] || 'Прочее';
      if (!grouped[tag]) grouped[tag] = [];
      grouped[tag].push(item);
    });

    var root = document.getElementById('endpoints');
    if (filtered.length === 0) {
      root.innerHTML = '<div class="op" style="padding:16px;color:var(--muted);">Ничего не найдено.</div>';
      return;
    }

    root.innerHTML = Object.keys(grouped).sort().map(function (tag) {
      var cards = grouped[tag].map(function (item, idx) {
        var params = item.op.parameters || [];
        var reqSchema = item.op.requestBody && item.op.requestBody.content && item.op.requestBody.content['application/json'] && item.op.requestBody.content['application/json'].schema;
        var resps = item.op.responses || {};
        var opId = tag.replace(/\W+/g, '_') + '_' + idx;
        var html = '<div class="op" id="op_' + esc(opId) + '">';
        html += '<div class="op-head" data-toggle="op_' + esc(opId) + '">';
        html += '<span class="method m-' + esc(item.method) + '">' + esc(item.method) + '</span>';
        html += '<span class="op-path">' + esc(item.path) + '</span>';
        html += '<span class="op-summary">' + esc(item.op.summary || '') + '</span>';
        html += '</div><div class="op-body">';
        if (item.op.description) {
          html += '<div style="font-size:13px;margin-bottom:8px;">' + esc(item.op.description) + '</div>';
        }
        if (params.length > 0) {
          html += '<div class="sec-title">Параметры</div><table><thead><tr><th>Имя</th><th>Где</th><th>Обяз.</th><th>Тип</th><th>Описание</th></tr></thead><tbody>';
          params.forEach(function (p) {
            html += '<tr><td><code>' + esc(p.name) + '</code></td><td>' + esc(p.in) + '</td><td>' + (p.required ? 'да' : 'нет') + '</td><td><code>' + esc((p.schema && p.schema.type) || 'string') + '</code></td><td>' + esc(p.description || '') + '</td></tr>';
          });
          html += '</tbody></table>';
        }
        if (reqSchema) {
          html += '<div class="sec-title">Тело запроса (application/json)</div>';
          html += '<pre>' + esc(JSON.stringify(expandSchema(reqSchema, 0), null, 2)) + '</pre>';
        }
        html += '<div class="sec-title">Ответы</div>';
        Object.keys(resps).sort().forEach(function (code) {
          var rObj = resps[code];
          var rSchema = rObj.content && rObj.content['application/json'] && rObj.content['application/json'].schema;
          html += '<div style="margin-top:4px;font-size:12px;"><strong>' + esc(code) + '</strong> — ' + esc(rObj.description || '') + '</div>';
          if (rSchema) {
            html += '<pre>' + esc(JSON.stringify(expandSchema(rSchema, 0), null, 2)) + '</pre>';
          }
        });

        html += '<div class="try-box" data-method="' + esc(item.method) + '" data-path="' + esc(item.path) + '">';
        html += '<div class="sec-title">Проверить запрос (Try it)</div>';
        if (params.length > 0) {
          html += '<div class="try-grid">';
          params.forEach(function (p) {
            html += '<div class="try-field"><label>' + esc(p.in) + ': ' + esc(p.name) + '</label><input data-pin="' + esc(p.in) + '" data-pname="' + esc(p.name) + '" placeholder="' + esc((p.schema && p.schema.type) || 'string') + '" /></div>';
          });
          html += '</div>';
        }
        if (reqSchema) {
          var sample = JSON.stringify(buildSample(reqSchema, 0), null, 2);
          html += '<textarea rows="5" class="try-json">' + esc(sample) + '</textarea>';
        }
        html += '<div style="margin-top:8px;"><button type="button" class="try-btn">Выполнить запрос</button></div>';
        html += '<pre class="try-out" style="display:none;"></pre>';
        html += '</div></div></div>';
        return html;
      }).join('');
      return '<section class="tag-group"><h2 class="tag-title">' + esc(tag) + '</h2>' + cards + '</section>';
    }).join('');
  }

  document.addEventListener('click', function (ev) {
    var tagBtn = ev.target.closest('.tag-btn');
    if (tagBtn) {
      activeTag = tagBtn.getAttribute('data-tag') || 'ALL';
      render();
      return;
    }
    var head = ev.target.closest('.op-head');
    if (head) {
      var id = head.getAttribute('data-toggle');
      var el = document.getElementById(id);
      if (el) el.classList.toggle('open');
      return;
    }
    var tryBtn = ev.target.closest('.try-btn');
    if (tryBtn) {
      var box = tryBtn.closest('.try-box');
      var method = box.getAttribute('data-method').toUpperCase();
      var urlPath = box.getAttribute('data-path');
      var query = [];
      box.querySelectorAll('input[data-pin]').forEach(function (inp) {
        var pin = inp.getAttribute('data-pin');
        var pname = inp.getAttribute('data-pname');
        var val = inp.value.trim();
        if (pin === 'path') {
          urlPath = urlPath.replace('{' + pname + '}', encodeURIComponent(val));
        } else if (pin === 'query' && val !== '') {
          query.push(encodeURIComponent(pname) + '=' + encodeURIComponent(val));
        }
      });
      if (query.length > 0) urlPath += '?' + query.join('&');
      var opts = { method: method, credentials: 'same-origin', headers: {} };
      var csrf = readCookie('AR_CSRF');
      if (csrf) opts.headers['X-CSRF-Token'] = csrf;
      var bodyEl = box.querySelector('.try-json');
      if (bodyEl && method !== 'GET' && method !== 'HEAD') {
        opts.headers['Content-Type'] = 'application/json';
        opts.body = bodyEl.value;
      }
      var out = box.querySelector('.try-out');
      out.style.display = 'block';
      out.textContent = 'Выполнение ' + method + ' ' + urlPath + '...';
      fetch(urlPath, opts).then(function (resp) {
        return resp.text().then(function (txt) {
          var formatted = txt;
          try { formatted = JSON.stringify(JSON.parse(txt), null, 2); } catch (_) {}
          out.textContent = 'HTTP ' + resp.status + ' ' + resp.statusText + '\n\n' + formatted;
        });
      }).catch(function (err) {
        out.textContent = 'Ошибка: ' + err;
      });
    }
  });

  document.getElementById('search').addEventListener('input', function (ev) {
    searchQuery = ev.target.value || '';
    render();
  });

  fetch('/api/openapi.json', { credentials: 'same-origin' })
    .then(function (r) {
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.json();
    })
    .then(function (data) {
      spec = data;
      if (data.info) {
        document.getElementById('api-title').textContent = (data.info.title || 'Artifact Registry API') + ' v' + (data.info.version || '');
        if (data.info.description) document.getElementById('api-desc').textContent = data.info.description;
      }
      render();
    })
    .catch(function (err) {
      document.getElementById('count-info').textContent = 'Ошибка загрузки /api/openapi.json: ' + err;
    });
})();
`
