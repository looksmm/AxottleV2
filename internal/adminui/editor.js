// Render in the panel's light DOM so that its own Tailwind utilities,
// focus rings, breakpoints, fonts and live palette changes apply directly.
const icons = {
  refresh: 'M20 6v5h-5 M4 18v-5h5 M20 11a8 8 0 0 0-14-4 M4 13a8 8 0 0 0 14 4',
  save: 'M5 3h11l5 5v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2Z M7 3v6h9V3 M7 21v-8h10v8',
  open: 'M7 17 17 7 M7 7h10v10',
  plus: 'M12 5v14 M5 12h14',
};

function decorateActions(root) {
  for (const action of root.querySelectorAll('button, a.button')) {
    const variant = action.dataset.variant || 'outline';
    const size = action.dataset.size || 'md';
    const icon = icons[action.dataset.icon];
    if (icon && !action.querySelector('svg')) {
      const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      for (const [k, v] of Object.entries({
        width: 16,
        height: 16,
        viewBox: '0 0 24 24',
        fill: 'none',
        stroke: 'currentColor',
        'stroke-width': 2,
        'stroke-linecap': 'round',
        'stroke-linejoin': 'round',
        'aria-hidden': 'true',
      }))
        svg.setAttribute(k, v);
      const path = document.createElementNS(svg.namespaceURI, 'path');
      path.setAttribute('d', icon);
      svg.append(path);
      action.prepend(svg);
    }
    action.classList.add(...[theme.base, theme.variants[variant], theme.sizes[size]].join(' ').split(' '));
  }
}

function decoratePanel(root) {
  const apply = (selector, classes) => {
    for (const el of root.querySelectorAll(selector)) el.classList.add(...classes.split(' '));
  };
  apply('header', theme.pageHeader);
  apply('header > div:first-child', theme.pageIntro);
  apply('h1', theme.pageTitle);
  apply('h1 + p', theme.pageDescription);
  apply('header > div:last-child', theme.pageActions);
  apply('section', theme.cardBase + ' ' + theme.card + ' p-5');
  apply('h2, h3', theme.cardHeading);
  apply('label', 'text-[13px] font-medium text-[var(--axo-text)]');
  apply('input:not([type=checkbox]), select', theme.field + ' ' + theme.input);
  apply('textarea', theme.field + ' ' + theme.textarea);
  apply('select', 'axo-panel-select');
  apply('input[type=checkbox]', theme.checkbox + ' axo-panel-check');
  apply('summary', 'axo-focus-ring');
  apply('.state, .badge', theme.badgeBase + ' ' + theme.badgeMedium);
  apply('.state.live', theme.badgeOk);
  apply('.state:not(.live)', theme.badgeNeutral);
  apply('.badge', theme.badgeAccent);
  decorateActions(root);
}
