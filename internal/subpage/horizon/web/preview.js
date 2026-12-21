// This entry point exists only in the sandboxed Axottle preview.
function renderSample({settings: s, platform}) {
  const platforms = {};
  for (const [os, apps] of Object.entries(s.apps)) {
    for (const a of apps)
      for (const b of a.blocks)
        for (const item of b.buttons) {
          item.type ??= item.url ? 'external' : 'subscriptionLink';
          item.link = item.url;
        }
    platforms[os] = { apps };
  }
  const cfg = {
    platforms,
    brandingSettings: { title: s.brand, supportUrl: s.support, logoUrl: s.logo },
    uiConfig: { subscriptionInfoBlockType: s.info, installationGuidesBlockType: s.guide },
    baseSettings: { hideGetLinkButton: s.hide_link, showConnectionKeys: s.show_keys },
  };
  account(
    cfg,
    {
      user: {
        username: 'Алексей',
        userStatus: 'ACTIVE',
        isActive: true,
        daysLeft: 30,
        expiresAt: new Date(Date.now() + 30 * 86400000).toISOString(),
        trafficUsed: '18,4 ГБ',
        trafficLimit: '100 ГБ',
        trafficUsedBytes: '18400000000',
        trafficLimitBytes: '100000000000',
      },
      links: s.show_keys ? ['https://example.invalid/preview'] : [],
    },
    'https://example.invalid/preview',
    platform,
  );
}

const legacy = document.querySelector('#sample');
if (legacy) {
  try { renderSample(JSON.parse(legacy.textContent)); } catch { unavailable(); }
} else if (window.parent !== window) {
  // The frame has an opaque origin. Transfer a single-use channel to the
  // same-site panel without putting the draft into a URL or HTML source.
  const {port1, port2} = new MessageChannel();
  port1.onmessage = ({data}) => {
    try {
      renderSample(data);
      port1.postMessage(true);
    } catch {
      unavailable();
      port1.postMessage(false);
    } finally {
      port1.close();
    }
  };
  window.parent.postMessage('axottle:subscription-preview', location.origin, [port2]);
} else {
  unavailable();
}
