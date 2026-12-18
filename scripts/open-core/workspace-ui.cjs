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
const shared = {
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
const code = compile('backups/history.jsx') + '\n' + compile('workspace/tools.jsx');
const asset =
  '_next/static/chunks/axottle-tools-' +
  crypto.createHash('sha256').update(code).digest('hex').slice(0, 16) +
  '.js';
const bindings = {
  home: ['_0x48aeb1', '_0x477945'],
  auth: ['_0x4fb717', '_0x420c0b'],
  mcp: ['_0xcd809c', '_0x2e7010'],
  backups: ['_0x8ad80d', '_0x439011'],
  login: ['_0x3b9488', '_0x471aa9'],
  nodes: ['_0x508a03', '_0x102b8a'],
};
function adapt(mode, s) {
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
module.exports = { shared, previous, asset, adapt, emit, upgrade };
