import type { PrivilegeRecord } from '../../../api/client';

export function formatPrivilegeActions(raw?: string): string {
  const val = (raw ?? '*').trim();
  if (!val || val === '*') return 'все действия';
  const labels: Record<string, string> = {
    browse: 'просмотр дерева',
    read: 'чтение/скачивание',
    add: 'добавление/загрузка',
    create: 'создание',
    edit: 'редактирование',
    update: 'изменение',
    delete: 'удаление',
    '*': 'все действия',
  };
  return val
    .split(',')
    .map((s) => labels[s.trim()] ?? s.trim())
    .join(', ');
}

export function describePrivilege(p: PrivilegeRecord): string {
  if (p.description && p.description.trim()) {
    return p.description.trim();
  }
  const props = p.properties || {};
  switch (p.type) {
    case 'wildcard':
      return `Права по маске ${props.pattern || 'ar:*'}`;
    case 'application':
      return `Раздел «${props.domain || '*'}»: ${formatPrivilegeActions(props.actions)}`;
    case 'repository-view': {
      const repo = props.repository && props.repository !== '*' ? `репозиторий «${props.repository}»` : 'все репозитории';
      const fmt = props.format && props.format !== '*' ? ` (${props.format})` : '';
      return `Доступ к контенту — ${repo}${fmt}: ${formatPrivilegeActions(props.actions)}`;
    }
    case 'repository-admin': {
      const repo = props.repository && props.repository !== '*' ? `репозиторий «${props.repository}»` : 'все репозитории';
      const fmt = props.format && props.format !== '*' ? ` (${props.format})` : '';
      return `Администрирование — ${repo}${fmt}: ${formatPrivilegeActions(props.actions)}`;
    }
    case 'repository-content-selector':
      return `Селектор «${props.contentSelector || '*'}» (${props.repository || '*'}): ${formatPrivilegeActions(props.actions)}`;
    default:
      return 'Пользовательская привилегия RBAC';
  }
}

export function privilegeScopeHint(p: PrivilegeRecord): string {
  const props = p.properties || {};
  switch (p.type) {
    case 'wildcard':
      return props.pattern || 'ar:*';
    case 'application':
      return `ar:${props.domain || '*'}:${props.actions || '*'}`;
    case 'repository-view':
      return `ar:repository-view:${props.format || '*'}:${props.repository || '*'}:${props.actions || '*'}`;
    case 'repository-admin':
      return `ar:repository-admin:${props.format || '*'}:${props.repository || '*'}:${props.actions || '*'}`;
    case 'repository-content-selector':
      return `ar:selector:${props.contentSelector || '*'}:${props.repository || '*'}:${props.actions || '*'}`;
    default:
      return p.type;
  }
}
