'use strict';
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('../../web/admin/node_modules/typescript');

// Bind a source component to the services slot in the signed 191 export.
// No DOM discovery, page observers or second React root.
function bind(source) {
  const fileName = path.resolve(__dirname, '../../web/admin/components/new/relay-service.tsx');
  const result = ts.transpileModule(fs.readFileSync(fileName, 'utf8'), {
    fileName,
    reportDiagnostics: true,
    compilerOptions: {
      target: ts.ScriptTarget.ES2020,
      module: ts.ModuleKind.CommonJS,
      jsx: ts.JsxEmit.React,
      removeComments: true,
      esModuleInterop: false,
    },
  });
  for (const d of result.diagnostics)
    if (d.category === ts.DiagnosticCategory.Error)
      throw Error(ts.flattenDiagnosticMessageText(d.messageText, '\n'));
  function replace(anchor, value) {
    if (!source.includes(anchor) || source.indexOf(anchor) !== source.lastIndexOf(anchor))
      throw Error('Unknown node services export');
    source = source.replace(anchor, () => value);
  }
  const slot = "(_0x1b3dc5,{'nodeId':_0x81a4d5,";
  replace(slot, "(NodeServices,{'node':_0x442177,'nodeId':_0x81a4d5,");
  const declaration = 'function _0x1b3dc5(_0x58b9c3){';
  replace(
    declaration,
    `
    const RelayService=((exports,require)=>{
      ${result.outputText}
      return exports.createRelayService({
        Button:_0x31c0da(0x419f).$,Modal:_0x31c0da(0x17683).lG,
        Field:_0x31c0da(0x11449).zB,Input:_0x31c0da(0x11449).pd,
        Select:_0x31c0da(0x4e3f).l,useLocale:_0x31c0da(0x7917).s
      });
    })({},id=>{if(id==='react')return _0x1136ce;throw Error('Unknown node dependency')});
    function NodeServices({node,...props}){
      const scope=_0x31c0da(0x97e4).vA();
      const h=_0x1136ce.createElement;
      const relay=node?.node_type==='relay'&&node.id===props.nodeId&&scope.id&&(!node.project_id||node.project_id===scope.id);
      return h(_0x1136ce.Fragment,null,
        relay?h(RelayService,{key:scope.id+':'+props.nodeId,project:scope.id,nodeId:props.nodeId,signal:scope.signal}):null,
        h(_0x1b3dc5,props));
    }
    ${declaration}`,
  );
  new vm.Script(source);
  return source;
}
module.exports = { bind };
