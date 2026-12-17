const regions = new Intl.DisplayNames('ru', { type: 'region' });
function countryName(code) {
  const key = String(code).toUpperCase();
  if (!/^[A-Z]{2}$/.test(key)) return '—';
  return key === 'US' ? 'США' : regions.of(key);
}

function countryFlag(code) {
  code = String(code).toUpperCase();
  if (!/^[A-Z]{2}$/.test(code)) return '';
  const svg = flagCatalog[code.toLowerCase()];
  // For countries outside the bundled artwork use the native flag emoji.
  const icon = svg || String.fromCodePoint(...[...code].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65));
  return `<span class="country-flag" aria-hidden="true">${icon}</span>`;
}
