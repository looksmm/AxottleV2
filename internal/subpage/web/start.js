// Load synchronously after #sbpg but before the stock application's modules.
// The original app consumes the same data and remains the fallback.
const loader = document.currentScript;
const panel = document.getElementById('sbpg')?.dataset.panel;
const original = document.getElementById('root');
async function boot() {
  if (!panel || !original || !loader?.dataset.settings || location.protocol !== 'https:') return;
  const endpoint = new URL(loader.dataset.settings);
  if (
    endpoint.protocol !== 'https:' ||
    !/^\/subscription-theme\/[a-f0-9]{32}$/.test(endpoint.pathname) ||
    endpoint.username ||
    endpoint.password ||
    endpoint.search ||
    endpoint.hash
  )
    return;
  const { response } = JSON.parse(
    new TextDecoder().decode(Uint8Array.from(atob(panel), (ch) => ch.charCodeAt(0))),
  );
  const u = response?.user;
  if (!response?.isFound || !u?.username || !/^[a-zA-Z0-9_-]{1,128}$/.test(u.shortUuid)) return;
  const url = new URL(location.href);
  url.pathname = url.pathname.replace(/[^/]+\/?$/, u.shortUuid);
  url.search = url.hash = url.username = url.password = '';
  const abort = new AbortController();
  const timer = setTimeout(() => abort.abort(), 3500);
  try {
    async function read(url, credentials) {
      const r = await fetch(url, {
        credentials,
        referrerPolicy: 'no-referrer',
        redirect: 'error',
        cache: 'no-store',
        signal: abort.signal,
      });
      if (!r.ok) throw Error();
      return r.json();
    }
    const [theme, cfg] = await Promise.all([
      read(endpoint, 'omit'),
      read('/assets/.app-config-v2.json', 'same-origin'),
    ]);
    if (
      typeof theme?.brand !== 'string' ||
      !theme.brand ||
      !cfg?.platforms ||
      typeof cfg.baseSettings?.hideGetLinkButton !== 'boolean'
    )
      return;
    const host = document.createElement('div');
    const before = { title: document.title, hidden: original.hidden };
    const restore = () => {
      original.hidden = before.hidden;
      host.remove();
      document.title = before.title;
    };
    account(host, theme, cfg, u, url.href, restore);
    original.after(host);
    original.hidden = true;
    document.title = theme.brand + ' · Моя подписка';
  } finally {
    clearTimeout(timer);
  }
}
boot().catch(() => {});
