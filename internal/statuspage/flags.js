const regions = new Intl.DisplayNames('ru', { type: 'region' });
const countryName = (code) => (code === 'US' ? 'США' : regions.of(code));

function countryFlag(code) {
  if (!/^[A-Z]{2}$/.test(code)) return '';
  const svg = flagCatalog[code.toLowerCase()];
  // For countries outside the bundled artwork use the native flag emoji.
  const icon = svg || String.fromCodePoint(...[...code].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65));
  return `<span class="country-flag" aria-hidden="true">${icon}</span>`;
}
