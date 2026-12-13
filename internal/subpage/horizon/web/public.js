async function boot() {
  const data = document.querySelector('#subscription');
  const bytes = Uint8Array.from(atob(data.dataset.panel), (c) => c.charCodeAt(0));
  data.remove();
  const { response } = JSON.parse(new TextDecoder().decode(bytes));
  if (!response?.isFound || !response.user?.username) throw Error();
  const cfg = await pageSettings;
  if (!cfg?.platforms || typeof cfg.baseSettings?.hideGetLinkButton !== 'boolean') throw Error();
  const url = subscriptionURL(location.href, response.user.shortUuid);
  account(cfg, response, url);
}
boot().catch(unavailable);
