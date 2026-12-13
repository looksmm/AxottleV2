#!/usr/bin/env node
// Offline migration for the separate Next.js export used in flow-126 through flow-131.
'use strict';
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');
const assets = require('./flow-126-ui.json');

const removed = [
  'new/providers.html',
  'new/providers.txt',
  'new/providers',
  'new/providers.segments',
  '_next/static/chunks/app/new/providers',
];

// Host display metadata, auth providers, external probes and manual cloud-init
// are independent of VPS provisioning. Match only the retired integration.
const forbidden =
  /\/(?:new|api\/v1)\/providers\b|provider_(?:api|bundle_id|resource_id|plan_code)|provider[-_]accounts?\b|provider-provision|operations\/providers|delete(?:Also)?Provider|navProviders|replacementServer\.|provider(?:Account|Order)Options|check_provider_(?:account|readiness)|resume_provider_order|reboot_provider_server|create_replacement_server|transfer_replacement_(?:role|haproxy)|rotate_provider_ip/i;

// UTF-16 offsets of complete syntax nodes in the exact SHA-256 pinned assets.
// Keep the manual alternatives of the existing wizard, including SSH, DNS,
// existing Remnawave nodes, TLS, agent installation and the review step.
const edits = {
  layout: [
    [127663, 127788],
    [238020, 238056],
  ], // navigation and search
  nodes: [
    [81066, 93950],
    [93954, 94000], // pricing, catalog selector, order import
    [101533, 101714], // deployment defaults
    [105801, 105811],
    [106239, 106325],
    [106531, 106727],
    [106764, 106841],
    [106943, 107048], // steps
    [108368, 108712], // cloud permission, request ID, order state and polling
    [111262, 111362],
    [111386, 111464],
    [111760, 111931],
    [112430, 112507],
    [112776, 112880, 'true'], // validation
    [113093, 113192],
    [118028, 118076],
    [118862, 118912],
    [119217, 119724],
    [120043, 120072], // reset and create
    [120467, 120558],
    [120671, 121836],
    [122319, 122412],
    [123382, 123545], // progress and confirmation
    [124491, 124659],
    [124713, 124954],
    [126484, 127252],
    [128326, 128710], // wizard panels
    [132183, 132373],
    [135341, 135516],
    [136063, 136232],
    [139576, 139842], // DNS and certificate choices
    [146677, 148388], // cloud/manual selector
    [154682, 154756],
    [154843, 154846],
    [160634, 160720],
    [160834, 160837], // keep manual choices
    [180481, 180577],
    [180587, 180683],
    [181217, 181322],
    [181487, 182318],
    [186127, 186202], // review
    [196088, 196144],
    [196630, 196695],
    [203807, 204260],
    [204485, 204581],
    [207946, 207990],
    [218364, 218767], // bulk deletion
  ],
  node: [
    [831300, 831379],
    [831805, 831949],
    [832712, 832775], // polling, deletion request and state
    [834743, 835271],
    [836200, 836346],
    [850024, 850075],
    [850099, 850159],
    [850663, 851234], // confirmation
    [862085, 862307],
    [866692, 866814],
    [1007849, 1007983],
    [1160868, 1165425], // linked VPS tab and mode
  ],
  flow: [
    [290725, 311197], // replacement order form and catalog helpers
    [436742, 436853], // account and provision requests
    [475262, 476931],
    [477808, 477983],
    [508874, 509013], // action editor options
    [515935, 515964],
    [517005, 517831],
    [519364, 519848], // fields for orders and their dependent transfers
    [935212, 941306], // first two entries of the serialized checks object
  ],
  orders: [[13523, 34399]], // order history module shares a chunk with node data hooks
  recovery: [[199772, 200136]],
  actions: [[28775, 28813]],
  health: [
    [22247, 22312],
    [25406, 26054],
  ],
  mcp: [[138025, 138569]],
  help: [[31470, 31560]], // keep the separate health/probes destination
};

const copy = {
  ru: {
    empty: 'Подключите первую ноду по SSH или импортируйте существующую.',
    hint: 'Подключение по SSH',
    login: 'Подключайте ноды, собирайте схемы и следите за состоянием системы.',
  },
  en: {
    empty: 'Connect your first node over SSH or import an existing one.',
    hint: 'Connect over SSH',
    login: 'Connect nodes, build configurations and monitor system health.',
  },
};

function dictionaries(source) {
  const locales = new Set();
  const result = source.replace(/"(?:\\.|[^"\\])*"/g, (literal) => {
    if (!literal.startsWith('"{\\"telegramInvite')) return literal;
    const d = JSON.parse(JSON.parse(literal), (key, value) =>
      forbidden.test(key) || key === 'rotate_ip' ? undefined : value,
    );
    const locale = d.nav.providers === 'Провайдеры' ? 'ru' : 'en';
    locales.add(locale);
    delete d.nav.providers;

    delete d.providers;
    delete d.provider.account;
    delete d.replacementServer;
    for (const key of [
      'stepProvider',
      'provisioningMode',
      'provManual',
      'provManualDesc',
      'provApi',
      'provApiDesc',
      'provImport',
      'provImportDesc',
      'provTerraform',
      'provTerraformDesc',
      'noBundlesInstalled',
      'noBundlesHint',
      'providerBundle',
      'selectProvider',
      'providerAccount',
      'selectAccount',
      'planSize',
      'planPlaceholder',
      'planHint',
      'terraformHint',
      'providerRegion',
      'planCreateServer',
      'planVia',
      'allowIpRotation',
      'allowReplacement',
    ])
      delete d.nodes[key];
    delete d.health.panel.action.rotateIp;
    delete d.health.panel.capability.provider;
    delete d.health.capability.provider;
    delete d.eagent.actionKind.refresh_provider_status;
    delete d.eagent.actionKind.refresh_provider_node_metadata;
    delete d.eagent.actionKind.change_provider_ip;
    for (const key of [
      'providerApiTitle',
      'providerApiHint',
      'providerProvisioningLabel',
      'reviewDeploymentProviderApi',
    ]) {
      delete d.node.create[key];
    }
    const detail = d.nodes.detail.client;
    for (const key of Object.keys(detail)) {
      if (
        /^(tabProvider|providerCardDescription|providerAccountLabel|notLinkedToProviderPrefix|deleteConsequenceProvider|deleteAlsoProvider)/.test(
          key,
        )
      )
        delete detail[key];
    }
    d.nodes.emptyDescriptionNone = copy[locale].empty;
    d.page.quickActionAddNodeHint = copy[locale].hint;
    d.login.heroDescription = copy[locale].login;
    return JSON.stringify(JSON.stringify(d)).replaceAll('<', '\\u003c');
  });
  assert.equal(locales.size, 2);
  return result;
}

function transform(name, raw, rename) {
  const { orphanProperties = [], unusedStrings = [] } = assets[name];
  // Preserve all indices in the shared lookup arrays. Only blank entries for
  // which every call site was removed, leaving the numeric rotation keys intact.
  const quoted = /'(?:\\.|[^'\\])*'/y;
  const ranges = [...orphanProperties, ...(edits[name] || [])];
  for (const start of unusedStrings) {
    quoted.lastIndex = start;
    assert(quoted.test(raw), name);
    ranges.push([start, quoted.lastIndex, "''"]);
  }
  let data = '',
    offset = 0;
  for (const [start, end, value = ''] of ranges.sort(([a], [b]) => a - b)) {
    assert(offset <= start && start < end && end <= raw.length, name);
    data += raw.slice(offset, start) + value;
    offset = end;
  }
  data += raw.slice(offset);
  if (name === 'runtime') for (const [before, after] of rename) data = data.replaceAll(before, after);
  if (name === 'translations') data = dictionaries(data);
  if (name === 'nodes')
    data = data.replace(/'Добавьте\\x20первую\\x20ноду[^']*'/g, JSON.stringify(copy.ru.empty));
  if (name === 'home') data = data.replaceAll('Через\\x20провайдер\\x20или\\x20вручную', copy.ru.hint);
  if (name === 'flow') {
    // Older paired Engines can still advertise removed actions dynamically.
    const filter = '_0x2ecf19=>null!==_0x2ecf19';
    assert(data.includes(filter));
    data = data.replace(
      filter,
      filter +
        '&&!/^(?:(?:check|reboot|resume)_provider_|(?:create|transfer)_replacement_|rotate_(?:provider_)?ip$)/.test(_0x2ecf19.id)',
    );
  }
  new vm.Script(data, { filename: name, displayErrors: false });
  return data;
}

function prepare(root, dest) {
  const inputs = Object.fromEntries(
    Object.entries(assets).map(([name, { file, sha256 }]) => [name, [file, sha256]]),
  );
  prepareExport(root, dest, { required: 'new/providers.html', removed, inputs, transform, forbidden });
}

if (require.main === module) {
  if (process.argv.length !== 4)
    throw Error('Usage: node prune-providers.cjs <flow-126-export> <new-directory>');
  prepare(...process.argv.slice(2));
}
module.exports = { prepare };
