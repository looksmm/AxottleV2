#!/usr/bin/env node
// Offline migration from the external UI installed with flow-112.
// Older exports must first pass prune-support.cjs. No production files are shipped.
'use strict';
const assert = require('node:assert/strict');
const path = require('node:path');
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');
const assets = require('./flow-112-ui.json');

const removed = [
  'new/cdn.html',
  'new/cdn',
  '_next/static/chunks/app/new/cdn',
  '_next/static/chunks/5215-6da0411e293969d8.js',
];
const forbidden =
  /\/(?:new\/cdn\b|api\/v1\/(?:cdn(?:-provider(?:s|-accounts)?)?|telegram-proxies|support)\b|new\/support\b)|section=telegram\b|cdn_provider_account_id|cdn\.(?:view|manage)\b|telegram-proxy\b|telegramproxy\b|mtproto\b|mtproxy\b/i;

// UTF-16 offsets of complete syntax nodes in the SHA-256 pinned UI. The
// orphanProperties lists contain lookup properties used only by deleted nodes.
// Preserve the indices of shared string arrays and all unrelated modules.
const edits = {
  layout: [
    [128025, 128105],
    [202121, 202137, "'Собирайте входы и маршруты на холсте'"],
  ],
  home: [
    [69919, 69988],
    [80653, 80858],
  ], // dashboard shortcut
  settings: [
    [221702, 221723],
    [230957, 230991],
    [234802, 234871],
  ], // permissions
  nodes: [
    [37073, 37089, "'Домен сохранится в списке доменов ноды для выбора в Flow Studio.'"],
    [161531, 161695, "'The domain will be available in Flow Studio from the node domain list.'"],
  ],
  node: [
    [
      288497,
      288513,
      "'Управляйте DNS и TLS для каждого домена. Эти домены можно выбрать в конструкторе входов.'",
    ],
    [288522, 288538, "'Manage DNS and TLS for each domain. Entry configurations use this list.'"],
    [
      293205,
      293221,
      "'DNS-запись и файлы сертификата останутся. Привязку, используемую в Flow, удалить нельзя.'",
    ],
    [
      293230,
      293247,
      "'The DNS record and certificate files remain. Bindings used by Flow cannot be removed.'",
    ],
    [483965, 494588],
    [907570, 907635], // Telegram service card, including its polling hook
  ],
  flow: [
    [18179, 18196, "'Failure Lab подберёт сценарии, когда в Flow появятся вход, транзит или выход.'"],
    [114702, 114719, "'grid-cols-2 md:grid-cols-4'"],
    [115102, 115116],
    [725446, 725541], // retired provider count on the Flow overview
  ],
  units: [
    [
      95883,
      95900,
      "'Добавьте входную ноду и выберите, куда направить трафик. Затем настройте транзит и правила маршрутизации.'",
    ],
    [97624, 97649],
    [161233, 161417],
    [161677, 231996], // defaults, wizard and fleet
    [389352, 389388],
    [394641, 394710], // allow old section links to fall back to overview
    [410624, 410764],
    [413628, 413722],
    [443270, 443359], // tab, help and mount
  ],
  mcp: [
    [132325, 132516],
    [141376, 141774],
    [147016, 147033],
  ], // capability groups
  navigation: [[31380, 31462]],
  actions: [
    [14985, 15035],
    [22297, 22391],
  ], // provider refresh
  editor: [
    [921248, 947005], // provider account, provisioning and DNS wizard
    [1010491, 1011683, "if(_0x22c33e==='cdn')return null;"],
    [1186131, 1186334], // provider block in the palette, retain saved graphs and transport settings
  ],
};

function dictionaries(source) {
  let count = 0;
  const result = source.replace(/"(?:\\.|[^"\\])*"/g, (literal) => {
    if (!literal.startsWith('"{\\"telegramInvite')) return literal;
    const d = JSON.parse(JSON.parse(literal));
    assert(d.cdn && d.flowStudio.sections.telegram && d.nav.cdnProviders);
    count++;
    delete d.cdn;
    delete d.nav.cdnProviders;
    delete d.permissions.group.cdn;
    delete d.permissions.perm['cdn.view'];
    delete d.permissions.perm['cdn.manage'];
    delete d.flowStudio.sections.telegram;
    delete d.flowStudio.sections.telegramHint;
    delete d.page.quickActionConnectCdnHint;
    delete d.page.quickActionConnectCdnLabel;
    delete d.eagent.actionKind.refresh_cdn_status;
    delete d.health.panel.action.refreshCdnStatus;
    delete d.health.action.refresh_cdn_status;
    for (const key of Object.keys(d.connectionUnits)) {
      if (
        /^cdn[A-Z]/.test(key) &&
        !['cdnGatewayLinkSystem', 'cdnGatewayMissing', 'cdnSingleEntry'].includes(key)
      )
        delete d.connectionUnits[key];
    }
    for (const [object, k] of [
      [d.flowStudio.empty, 'description'],
      [d.flowStudio.failureLab, 'noScenariosDescription'],
      [d.onboarding.whatIs, 'canUnitsHint'],
      [d.connection.units, 'pageDescription'],
      [d.connection.units, 'emptyStateNoUnitsDescription'],
      [d.connection.units, 'explainBody'],
    ]) {
      object[k] = object[k].replace(
        /whether there's a CDN layer, |есть ли CDN-прокладка, |CDN (?=или )| (?:and|и) CDN\b|CDN, /g,
        '',
      );
    }
    return JSON.stringify(JSON.stringify(d)).replaceAll('<', '\\u003c');
  });
  assert.equal(count, 2);
  return result;
}

function transform(name, raw, rename) {
  let data = '',
    offset = 0;
  const ranges = [...(assets[name].orphanProperties || []), ...(edits[name] || [])].sort(([a], [b]) => a - b);
  for (const [start, end, replace = ''] of ranges) {
    assert(offset <= start && start < end && end <= raw.length, name);
    data += raw.slice(offset, start) + replace;
    offset = end;
  }
  data += raw.slice(offset);
  if (name === 'translations') data = dictionaries(data);
  if (name === 'runtime') {
    // Lazy imports use a mix of full filenames and standalone hashes.
    const hash = (n) => n.match(/([a-f0-9]{16})\.js$/)[1];
    assert(data.includes(hash(path.basename(assets.editor.file))));
    for (const [old, next] of rename) data = data.replaceAll(hash(old), hash(next));
  } else if (name !== 'translations') {
    data = data.replace(/'(?:\\.|[^'\\])*'/g, (s) => {
      const v = s.replaceAll('\\x20', ' ');
      return forbidden.test(v) ||
        /flowStudio\.sections\.telegram|quickActionConnectCdn|connectionUnits\.cdn(?:Account|NoAccount|OpenAccount)|Telegram[ -](?:прокси|prox(?:y|ies)|WEB)|прокси Telegram|@?MTProxyBot|data-telegram-proxy|CDN-аккаунт|CDN accounts|CDN resources|^'tgp-|Telegram Flow/i.test(
          v,
        )
        ? "''"
        : s;
    });
  }
  new vm.Script(data, { filename: name, displayErrors: false });
  return data;
}

function prepare(root, dest) {
  const inputs = Object.fromEntries(
    Object.entries(assets).map(([name, { file, sha256 }]) => [name, [file, sha256]]),
  );
  prepareExport(root, dest, { required: 'new/cdn.html', removed, inputs, transform, forbidden });
}
if (require.main === module) {
  if (process.argv.length !== 4)
    throw Error('Usage: node prune-integrations.cjs <flow-112-export> <new-directory>');
  prepare(...process.argv.slice(2));
}
module.exports = { prepare };
