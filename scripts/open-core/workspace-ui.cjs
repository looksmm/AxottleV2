'use strict';
// Compile one source module shared by the workspace routes. Each export is checked
// before use, and every adapter binds in the existing React tree.
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const crypto = require('node:crypto');
const ts = require('../../web/admin/node_modules/typescript');
const { prepareExport } = require('./static-export.cjs');
const page = (route, hash) => [
  '_next/static/chunks/app/' + route + '/page-' + hash.slice(0, 16) + '.js',
  hash,
];
const list = require('./flow-actions.cjs');
const connections = [
  '_next/static/chunks/app/new/connections/page-e2bf25992fa4d81c.js',
  '87e9800187c16143f688a722c62fb2a2a4b356f5ce2920b5ec15ed9593210fe6',
];
const shared = {
  connections,
  actions: list.listPage,
  home: page('new', 'a6a5284087fd99af9cafb9b585393654ca1c56ddd609917d41c7ccdcf9f488f9'),
  nodes: page('new/nodes', '4fae91a2fadbb0516ecb42fe28ccf21417a40c7985487d16a03ed74e3742e1d1'),
  login: page('login', '5775eca9f6c5350a4bb24b1f5e77393020c24e6a500a972858b9a36a04b7ed8e'),
};
const previous = {
  ...shared,
  auth: page('new/settings', '8f55956f780d461446008a117f5c164df18614b5c00a9577a342373f448b5407'),
  mcp: page('new/mcp', 'e7540876ca4b482842c5f03fee025261caccc39a20d43458a3e4c3ced63d9c07'),
  backups: page('new/backups', '4245bfa336df03eef13cca80c4796b93f9d18c71731bc8246deb7f94e96bce30'),
};
function compile(fileName) {
  const source = fs.readFileSync(path.resolve(__dirname, '../../web/admin/components/new', fileName), 'utf8');
  const result = ts.transpileModule(source, {
    fileName,
    reportDiagnostics: true,
    compilerOptions: {
      target: ts.ScriptTarget.ES2020,
      module: ts.ModuleKind.ESNext,
      jsx: ts.JsxEmit.React,
      removeComments: true,
    },
  });
  if (result.diagnostics?.length) throw Error('Invalid JSX in ' + fileName);
  return result.outputText;
}
const code =
  compile('workspace/connections.jsx') +
  '\n' +
  compile('backups/history.jsx') +
  '\n' +
  compile('workspace/tools.jsx');
const asset =
  '_next/static/chunks/axottle-tools-' +
  crypto.createHash('sha256').update(code).digest('hex').slice(0, 16) +
  '.js';
// Replace the entire retired inspector page module. Leave the export's
// shared chunk modules and its route registration untouched.
function bindConnections(s) {
  const tree = ts.createSourceFile('connections.js', s, ts.ScriptTarget.Latest, true, ts.ScriptKind.JS);
  const matches = [];
  function visit(n) {
    if (ts.isPropertyAssignment(n) && n.name.getText(tree) === '0x176d3' && ts.isArrowFunction(n.initializer))
      matches.push(n.initializer);
    else ts.forEachChild(n, visit);
  }
  visit(tree);
  if (matches.length !== 1) throw Error('Missing connections module');
  const fn = matches[0];
  const source = `(module,exports,load)=>{
    'use strict';
    load.r(exports);
    load.d(exports,{default:()=>ConnectionsPage});
    let Screen;
    function ConnectionsPage(){
      const React=load(0x2f53);
      if(!Screen){
        const fields=load(0x11449);
        const controls={React,Button:load(0x419f).$,Field:fields.zB,Input:fields.pd,Modal:load(0x17683).lG};
        Screen=React.lazy(()=>import('/${asset}').then(m=>({default:m.createWorkspace({
          ...controls,Connections:m.createConnections(controls),mode:'connections',current:load(0x97e4).vA,
        })})));
      }
      return React.createElement(React.Suspense,{fallback:null},React.createElement(Screen));
    }
  }`;
  const result = s.slice(0, fn.getStart(tree)) + source + s.slice(fn.end);
  new vm.Script(result);
  return result;
}
const bindings = {
  home: ['_0x48aeb1', '_0x477945'],
  auth: ['_0x4fb717', '_0x420c0b'],
  mcp: ['_0xcd809c', '_0x2e7010'],
  backups: ['_0x8ad80d', '_0x439011'],
  login: ['_0x3b9488', '_0x471aa9'],
  nodes: ['_0x508a03', '_0x102b8a'],
};
function adapt(mode, s) {
  if (mode === 'connections') return bindConnections(s);
  if (mode === 'actions') return list.upgrade(s);
  const [load, fn] = bindings[mode];
  function at(a) {
    const i = s.indexOf(a);
    if (i < 0 || s.lastIndexOf(a) !== i) throw Error('Unknown ' + mode + ' component ' + a);
    return i;
  }
  function replace(a, b) {
    at(a);
    s = s.replace(a, () => b);
  }
  function cut(a, b, value = '') {
    const i = at(a),
      j = at(b);
    if (i >= j) throw Error('Invalid range ' + mode);
    s = s.slice(0, i) + value + s.slice(j);
  }
  const anchor = 'function ' + fn + '(';
  const host = `
 let sourceScreen;
 function WorkspaceScreen(props){
   const React=${load}(0x2f53);
   const [mounted, mount]=React.useState(false);
   React.useEffect(()=>mount(true),[]);
   if(!mounted)return null;
   if(!sourceScreen){
     const Button=${load}(0x419f).$,fields=${load}(0x11449);
     sourceScreen=React.lazy(()=>import('/${asset}').then(m=>({default:m.createWorkspace({
       React,Button,Input:fields.pd,Field:fields.zB,mode:'${mode}',
       ${mode === 'login' ? '' : 'Modal:' + load + '(0x17683).lG,'}
       ${['nodes', 'mcp', 'home'].includes(mode) ? 'current:' + load + '(0x97e4).vA,' : ''}
       ${mode === 'backups' ? 'History:m.createBackupHistory({React,Button}),' : ''}
     })})));
   }
   return React.createElement(React.Suspense,{fallback:null},React.createElement(sourceScreen,props));
 }
 `;
  if (mode === 'home') {
    replace("{'default':()=>_0x477945}", "{'default':()=>OverviewWithChecklist}");
    replace(
      anchor,
      `function OverviewWithChecklist(props){
      const R=_0x48aeb1(0x2f53);
      return R.createElement(R.Fragment,null,R.createElement(_0x477945,props),R.createElement(WorkspaceScreen));
    }` + anchor,
    );
  } else if (mode === 'login') {
    replace(
      "!_0x3d497c&&(0x0,_0x123c78[_0x49fa3b(0x105)])(_0xa7403e['B'],",
      '!_0x3d497c&&(0x0,_0x123c78[_0x49fa3b(0x105)])(WorkspaceScreen,',
    );
  } else if (mode === 'nodes') {
    replace("(_0x102b8a,{'open':_0x353500,", "(WorkspaceScreen,{'open':_0x353500,");
    // The old two campaign modals are unreachable. Drop their five-second polls.
    cut("_0x193a5c=(0x0,_0x1302b3['st'])", "_0x303025=(0x0,_0x1302b3['y3'])", '_0x193a5c={},_0x765693={},');
  } else {
    const ledger = mode === 'backups';
    const old = ledger ? 'let History;' : 'let Screen;';
    const prev = ledger ? 'axottleHistory' : 'AxottleCapabilities';
    if (s.includes(old)) cut('\n      ' + old, anchor);
    if (mode === 'auth') {
      replace('(' + (s.includes('(' + prev + ',{})') ? prev : fn) + ',{})', '(WorkspaceScreen,{})');
    } else {
      const entry = "{'default':()=>";
      replace(entry + (s.includes(entry + prev + '}') ? prev : fn) + '}', entry + 'WorkspaceScreen}');
    }
  }
  replace(anchor, host + anchor);
  new vm.Script(s);
  return s;
}
function emit(dest) {
  fs.writeFileSync(path.join(dest, asset), code, { flag: 'wx', mode: 0o644 });
}
function upgrade(root, dest) {
  prepareExport(root, dest, {
    required: 'new/connection-units/_.html',
    removed: [],
    inputs: previous,
    transform: adapt,
    clientModule: true,
    studio: true,
    forbidden: /В этой сборке Engine нет сервера MCP/,
  });
  emit(dest);
}
const oldTools = '_next/static/chunks/axottle-tools-fd68649406fed887.js';
const from121 = {
  connections,
  actions: list.listPage,
  login: page('login', '40d182fb8cae3f97206b245ed4566baea0afe84ed077d4e564275bb8c6af1c71'),
  home: page('new', '80db99fc2fdd949325fe096ddc34c40934813dc1b910531a5387c41838bd3c26'),
  nodes: page('new/nodes', '6458915a305fe8fcf097c667160fc628b64f981738b5db8590c2cd8230127d4f'),
  mcp: page('new/mcp', '073ef854fadc711d14590267964e790b1413e8587255b2f0ea000138a2f1180c'),
  backups: page('new/backups', 'af424a6ecf2f1e453b62742c7e201d6dd2e9b714b18505660df1df3e92669d15'),
  auth: page('new/settings', '21a522b6fa99e12f26d177889c98c9f8fd079140ff1bc819c9af9f3fcbe3b70b'),
};
function upgrade121(root, dest) {
  const hash = crypto
    .createHash('sha256')
    .update(fs.readFileSync(path.join(root, oldTools)))
    .digest('hex');
  if (hash !== 'fd68649406fed88744460a4aad75e2ff9969d65ed4b2b328c3f56b2fb87f9585')
    throw Error('Different workspace module');
  prepareExport(root, dest, {
    required: 'new/connection-units/_.html',
    removed: [oldTools],
    inputs: from121,
    clientModule: true,
    studio: true,
    forbidden: /function FlowActions\(\{ item,/,
    transform(name, s) {
      if (name === 'connections') return bindConnections(s);
      if (name === 'actions') return list.upgrade(s);
      if (!s.includes(oldTools)) throw Error('Missing workspace import');
      const next = s.replaceAll(oldTools, asset);
      new vm.Script(next);
      return next;
    },
  });
  emit(dest);
}
module.exports = { oldTools, upgrade121, shared, previous, asset, adapt, emit, upgrade };
