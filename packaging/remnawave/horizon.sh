#!/bin/sh
# Optional entrypoint for the official Remnawave subscription-page image.
# Patch only the image's HTML shell before it is read into memory. Recreate
# the service without this entrypoint to restore the stock image.
set -eu
if ! node <<'JS'
const fs = require('node:fs');
const filename = 'frontend/index.html';
const original = fs.readFileSync(filename, 'utf8');
const clean = original.replace(/<!-- axottle:start -->[\s\S]*?<!-- axottle:end -->/g, '');
let next = clean;
const address = process.env.AXOTTLE_THEME_URL || '';
const path = '/assets/axottle-horizon.js';
if (/^https:\/\/[a-zA-Z0-9.-]+(:[0-9]+)?\/subscription-theme\/[a-f0-9]{32}$/.test(address)
  && clean.includes('id="sbpg"') && clean.includes('data-panel=')
  && clean.includes('</body>') && fs.existsSync('frontend' + path)) {
  const script = '<script src="' + path + '" data-settings="' + address + '" referrerpolicy="no-referrer"></script>';
  next = clean.replace('</body>', '<!-- axottle:start -->' + script + '<!-- axottle:end --></body>');
} else {
  console.warn('Horizon unavailable, retaining the original page');
}
if (next !== original) {
  fs.writeFileSync(filename + '.next', next, { mode: 0o644 });
  fs.renameSync(filename + '.next', filename);
}
JS
then
  echo 'Could not prepare Horizon, starting Remnawave unchanged' >&2
fi
exec /bin/sh docker-entrypoint.sh "$@"
