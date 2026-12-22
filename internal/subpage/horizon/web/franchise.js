// No configuration fetch, no network status links and no third-party imports.
const data = document.getElementById('account-data');
if (data) {
  try {
    const v = JSON.parse(data.textContent);
    const preview = v.Preview === true;
    if (preview) {
      const s = new URLSearchParams(location.hash.slice(1));
      Object.assign(v, {
        Brand: s.get('brand') || 'Мой сервис',
        Logo: s.get('logo'),
        Title: s.get('title'),
        Theme: s.get('theme'),
        ArtVariation: s.get('variation'),
        Accent: s.get('accent'),
        Status: 'ACTIVE',
        Expiry: new Date(Date.now() + 30 * 86400000).toISOString(),
        Devices: 3,
        Proof: 'sample',
        Limit: '100 ГБ',
        Used: '18 ГБ',
        UsedBytes: 18,
        LimitBytes: 100,
      });
    }
    document.body.dataset.theme = v.Theme || 'horizon';
    document.body.dataset.variation = v.ArtVariation || 0;
    tint(v.Theme, v.Accent);
    const headline = v.Title || 'Моя подписка';
    document.querySelector('.cloudHero h1').textContent = headline;
    document.title = v.Brand + ' · ' + headline;
    const apps = ['INCY', 'Happ'].map((name, i) => ({
      name,
      blocks: [
        {
          title: 'Добавить в ' + name,
          description: 'Откройте приложение и подтвердите добавление подписки.',
          buttons: [
            {
              type: 'subscriptionLink',
              text: { ru: 'Добавить в ' + name },
              link: i ? '{{HAPP_CRYPT4_LINK}}' : '{{INCY_CRYPT1_LINK}}',
            },
          ],
        },
      ],
    }));
    const platforms = Object.fromEntries(Object.keys(osLabels).map((k) => [k, { apps }]));
    const days = Math.ceil((Date.parse(v.Expiry) - Date.now()) / 86400000);
    const user = {
      username: v.Brand,
      userStatus: v.Status,
      expiresAt: v.Expiry,
      daysLeft: days,
      trafficLimit: v.Limit,
      trafficUsed: v.Used || null,
      trafficLimitBytes: v.LimitBytes,
      trafficUsedBytes: v.UsedBytes,
    };
    const url = preview
      ? 'https://example.invalid/preview'
      : location.origin + location.pathname.replace(/\/$/, '');
    account(
      {
        platforms,
        brandingSettings: { title: v.Brand, logoUrl: v.Logo, supportUrl: v.Support },
        baseSettings: {},
        uiConfig: { subscriptionInfoBlockType: 'expanded' },
      },
      { user },
      url,
      preview ? 'ios' : undefined,
      v,
    );
    if (v.Cabinet) {
      const cabinet = document.createElement('a');
      cabinet.href = '/account.html';
      cabinet.textContent = 'Мой кабинет';
      document.querySelector('header .tools').append(cabinet);
    }
    document.getElementById('foot-brand').textContent = v.Brand + ' · ' + headline;
  } catch {
    unavailable();
  }
} else {
  tint(document.body.dataset.theme, document.body.dataset.accent);
  const enter = () => {
    const code = new URLSearchParams(location.hash.slice(1)).get('code');
    const start = document.getElementById('payment-entry');
    if (!location.hash && !start) return;
    history.replaceState(null, '', '/shop');
    if (/^[A-Za-z0-9_-]{80}$/.test(code || '')) {
      const f = start || document.createElement('form');
      if (!start) {
        f.action = '/shop';
        f.method = 'post';
        for (const name of ['action', 'code']) {
          const field = document.createElement('input');
          field.type = 'hidden';
          field.name = name;
          f.append(field);
        }
        f.elements.namedItem('action').value = 'open';
        document.body.append(f);
      }
      f.elements.namedItem('code').value = code;
      f.submit();
    } else if (start) {
      document.getElementById('message').textContent = 'Для оплаты откройте персональную ссылку.';
    }
  };
  window.addEventListener('hashchange', enter);
  enter();
}
