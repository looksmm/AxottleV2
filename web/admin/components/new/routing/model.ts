export type Action = 'direct' | 'proxy' | 'block';
export const directions = ['direct', 'proxy', 'block'] as const;
export const names = { direct: 'Direct', proxy: 'Proxy', block: 'Block' };
export const keys = ['domains', 'ips', 'proxy_domains', 'proxy_ips', 'block_domains', 'block_ips'] as const;
export type Field = (typeof keys)[number];
export const dnsKeys = ['direct_dns', 'proxy_dns', 'fallback_dns'] as const;
type Dns = Record<(typeof dnsKeys)[number], string>;
export type Policy = Partial<Record<Field, string[] | null>> &
  Dns & { strategy: string; torrent: boolean; tag: string };
type Asset = { name: string; url: string; size: number; codes: string[]; sha256: string };
export type Release = { tag: string; site: Asset; ip: Asset; verified: string };
type Group = { selector: string; action: Action };
type Profile = { name: string; domain_strategy: string };
type Settings = {
  routes_enabled: boolean;
  geo_enabled: boolean;
  tag: string;
  routes: Policy;
  groups: Group[];
};
export type Delivery = {
  all: boolean;
  clients: string[];
  connection: string;
  auto: boolean;
  detect: boolean;
  inline: boolean;
  updates: boolean;
  sources: Record<string, string>;
};
export type Snapshot = {
  project_id: string;
  version: number;
  settings: Settings;
  profile: Profile;
  catalog?: Release;
  policy: Policy;
  recommended: Policy;
  russian_zones: string;
  manage: boolean;
  assign: boolean;
  all_flows: boolean;
  templates?: { current: boolean; total: number; changed: number };
  available: { id: string; name: string }[];
  delivery?: Delivery;
  clients?: {
    link: string;
    current: boolean;
    pending: boolean;
    options: Delivery;
    tag: string;
    note?: string;
    skipped?: string[];
  };
  routing?: {
    allowed: boolean;
    link?: string;
    connection?: string;
    failed?: boolean;
    message?: string;
    connections: { id: string; name: string }[];
  };
};
export const apps = {
  happ: 'Happ',
  incy: 'INCY',
  xray: 'Xray JSON',
  mihomo: 'Mihomo',
  stash: 'Stash',
  clash: 'Clash',
  singbox: 'sing-box',
};
export function fields(p: Policy) {
  return Object.fromEntries(keys.map((k) => [k, (p[k] || []).join('\n')])) as Record<Field, string>;
}
export function draftFrom(data: Snapshot) {
  const s = data.settings,
    p = s.routes,
    prefs = data.delivery,
    conn = data.routing?.connections || [];
  const delivery: Delivery = {
    clients: prefs?.clients || Object.keys(apps),
    all: prefs?.all ?? true,
    auto: prefs?.auto ?? true,
    updates: false,
    detect: true,
    inline: true,
    connection: conn.length === 1 ? conn[0].id : prefs?.connection || '',
    sources: prefs?.sources || {},
  };
  return {
    manual: s.routes_enabled,
    geo: s.geo_enabled,
    groups: s.groups || [],
    release: data.catalog,
    fields: fields(p),
    torrent: p.torrent,
    profile: data.profile,
    dns: { direct_dns: p.direct_dns, proxy_dns: p.proxy_dns, fallback_dns: p.fallback_dns },
    delivery,
    deliveryChanged: false,
  };
}
export type Draft = ReturnType<typeof draftFrom>;
export type Edit = (value: Partial<Draft>) => void;
export type Props = { data: Snapshot; draft: Draft; edit: Edit; disabled: boolean };
export function list(v: string) {
  return [
    ...new Set(
      v
        .toLowerCase()
        .split(/[\s,;]+/)
        .filter(Boolean),
    ),
  ];
}
export function payload(data: Snapshot, d: Draft, publish = false) {
  const routes = {
    ...Object.fromEntries(keys.map((k) => [k, list(d.fields[k])])),
    torrent: d.torrent,
    ...d.dns,
  };
  return {
    version: data.version,
    profile: d.profile,
    all_flows: true,
    save_only: publish,
    settings: {
      routes_enabled: d.manual,
      geo_enabled: d.geo,
      tag: d.release?.tag || '',
      routes,
      groups: d.groups,
    },
    site_hash: d.release?.site.sha256 || '',
    ip_hash: d.release?.ip.sha256 || '',
    delivery: !data.clients && (d.deliveryChanged || publish) ? d.delivery : undefined,
  };
}
export function label(v: string, zones: string) {
  return v === zones ? '.ru · .su · .рф' : v.replace(/^domain:/, '');
}
export function missing(groups: Group[], rel?: Release) {
  const sites = new Set(rel?.site.codes),
    ips = new Set(rel?.ip.codes);
  return groups.filter((g) => {
    const [key, value] = g.selector.split(':');
    return !(key === 'geoip' ? ips : sites).has(value);
  });
}
