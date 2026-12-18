#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// The private export supplies React, its API client and its own controls.
// All actions, permission checks and dialogs live in web/admin.
function bindings() {
  const ts = require('../../web/admin/node_modules/typescript');
  const source = require('node:fs').readFileSync(
    require.resolve('../../web/admin/components/new/flow-studio/list-actions.jsx'),
    'utf8',
  );
  const result = ts.transpileModule(source, {
    fileName: 'list-actions.jsx',
    reportDiagnostics: true,
    compilerOptions: {
      target: ts.ScriptTarget.ES2020,
      module: ts.ModuleKind.CommonJS,
      jsx: ts.JsxEmit.React,
      removeComments: true,
    },
  });
  if (result.diagnostics.length) throw Error('Invalid Flow list actions');
  return `let BoundListActions;
  function FlowActions(props) {
    if (!BoundListActions) BoundListActions=(exports=>{
    ${result.outputText}
    return exports.createListActions({React:_0x114c5b,Button:_0x22b743.$,Modal:_0x3806a7.lG,
    Input:_0x123cce.pd,Field:_0x123cce.zB,Trash:_0x1862af.A,api:_0x13945a.FH,
    useRights:_0x5ce5e2.A,useLanguage:_0x2ef25b.s});
  })({});
    return _0x114c5b.createElement(BoundListActions,props);
  }`;
}

const listPage = [
  '_next/static/chunks/app/new/connection-units/page-ea16dd9cd8441ee1.js',
  'ea16dd9cd8441ee14cd5ca4a6ae2e20648f3749879d2b8d10d751398461dc797',
];
function upgrade(s) {
  const first = 'function FlowActions(',
    last = 'function _0x17842c(';
  const start = s.indexOf(first),
    end = s.indexOf(last);
  if (start < 0 || end <= start || start !== s.lastIndexOf(first) || end !== s.lastIndexOf(last))
    throw Error('Unsupported list component');
  const next = s.slice(0, start) + bindings() + s.slice(end);
  new vm.Script(next);
  return next;
}
function adapt(_, s) {
  // Keep the card's Next link and delete button as siblings. The stretched
  // link cannot intercept clicks on a button or the portalled dialog.
  const edits = [
    [114634, 114634, bindings() + '\n'],
    [
      119526,
      119879,
      '_0x114c5b.createElement(FlowActions,{item:_0x1e9c54,point:true,refresh:_0x49553c},' +
        s.slice(119526, 119879) +
        ')',
    ],
    [295553, 295697, "_0x114c5b.createElement('div',{className:'block h-full group'},"],
    [302556, 302556, ',_0x114c5b.createElement(FlowActions,{item:_0x4befb4,refresh:_0x405bcc.refresh})'],
    [
      302559,
      302559,
      ",_0x114c5b.createElement(_0x286682(),{href:_0x56bbba,'aria-label':_0x4befb4.name,style:{position:'absolute',inset:0,zIndex:1}})",
    ],
    [302562, 302563, ''],
    [s.indexOf("'unit':_0x41ab1b", 378090), s.indexOf("'unit':_0x41ab1b", 378090), 'refresh:_0x38bf2d,'],
  ];
  for (const [a, b, text] of edits.reverse()) s = s.slice(0, a) + text + s.slice(b);
  new vm.Script(s);
  return s;
}
function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/connection-units.html',
    removed: [],
    inputs: {
      studio: [
        '_next/static/chunks/app/new/connection-units/page-6843035aa47861cc.js',
        '6843035aa47861cccef1750e4601855989b13bb17ea1188414883c6b1ad2e3ef',
      ],
    },
    transform: adapt,
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, listPage, upgrade };
