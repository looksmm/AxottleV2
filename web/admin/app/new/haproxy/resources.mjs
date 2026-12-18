export const sections = [
  { kind: 'instance', title: 'Серверы HAProxy', label: 'Сервер HAProxy' },
  { kind: 'pool', title: 'Пулы HAProxy', label: 'Пул HAProxy' },
  { kind: 'proxy', title: 'Внешние прокси', label: 'Внешний прокси' },
];
export const keyFor = (item) => (item.kind === 'proxy' ? 'proxy:' : 'ha:') + item.id;
export const paths = {
  resources: 'connection-units/haproxy-park/resources',
  proxies: 'connection-units/proxy-park/items',
  groups: 'connection-units/proxy-park/groups',
  usage: 'connection-units/resource-park/usage',
  nodes: 'nodes',
};
const lists = { resources: 'resources', proxies: 'items', groups: 'groups', usage: 'links', nodes: 'items' };

export async function readDirectory(api, project, nodes) {
  const entries = Object.entries(paths).filter(([key]) => key !== 'nodes' || nodes);
  const results = await Promise.allSettled(entries.map(([, path]) => api.get(path)));
  const data = { resources: [], proxies: [], groups: [], usage: [], nodes: [], errors: {} };
  results.forEach((result, index) => {
    const key = entries[index][0];
    const value = result.value?.[lists[key]];
    if (
      result.status === 'rejected' ||
      !Array.isArray(value) ||
      (result.value?.project_id && result.value.project_id !== project)
    ) {
      data.errors[key] = true;
      return;
    }
    data[key] = value;
  });
  data.proxies = data.proxies.map((p) => ({ ...p, kind: 'proxy' }));
  return data;
}

export const membersOf = (item) => item?.spec?.pool?.members || [];
export const listenersOf = (item) => item?.spec?.instance?.listeners || [];
export const portOf = (listener) => listener?.port || listener?.listen_port;
export function connections(item, resources) {
  const result = [];
  const server = item.kind === 'instance';
  for (const pool of server ? resources.filter((r) => r.kind === 'pool') : [item]) {
    for (const member of membersOf(pool)) {
      if (server && member.instance_id !== item.id) continue;
      const instance = server
        ? item
        : resources.find((r) => r.kind === 'instance' && r.id === member.instance_id);
      const listener = listenersOf(instance).find((l) => l.id === member.listener_id);
      result.push({ item: server ? pool : instance, member, port: portOf(listener) });
    }
  }
  return result;
}

export function linkStatus(link) {
  if (link.pending) return ['warn', link.active ? 'Опубликован · сверка' : 'Требует сверки'];
  if (link.active) return ['ok', 'Опубликован'];
  if (link.unverified) return ['warn', link.draft ? 'Черновик · нужна сверка' : 'Нужна сверка'];
  return ['warn', 'Черновик'];
}

export function proxyMeasurement(item) {
  if (!item.enabled) return ['muted', 'Отключён'];
  if (!item.last_checked_at || item.health_status === 'unknown') return ['muted', 'Нет замера'];
  if (item.health_status === 'healthy')
    return ['ok', item.latency_ms != null ? item.latency_ms + ' мс' : 'Доступен'];
  if (item.health_status === 'unhealthy') return ['crit', 'Сбой HTTPS'];
  return ['muted', 'Нет замера'];
}
