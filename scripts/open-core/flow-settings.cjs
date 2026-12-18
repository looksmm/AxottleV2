'use strict';
// Bind source components to a verified export. Keep version-dependent names
// here and fail before writing if any mount point has moved.
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('../../web/admin/node_modules/typescript');

module.exports = function bind(s,kind='settings') {
  const fileName='settings.jsx';
  const source = fs.readFileSync(path.resolve(__dirname, '../../web/admin/components/new/flow-studio', fileName),'utf8');
  const compiled = ts.transpileModule(source, {
    fileName, reportDiagnostics:true,
    compilerOptions:{target:ts.ScriptTarget.ES2020, module:ts.ModuleKind.CommonJS, jsx:ts.JsxEmit.React, removeComments:true},
  });
  if (compiled.diagnostics?.length) throw Error('Invalid Studio settings');
  const replace = (before,after) => {
    if (!s.includes(before) || s.indexOf(before)!==s.lastIndexOf(before)) throw Error('Unknown editor binding: '+before);
    s=s.replace(before,()=>after);
  };
  const entry='function _0x485c04(_0x25cfbb){';
  replace(entry,`
    const axoStudioClient=()=>import('/axottle-assets/flow-tools.js');
    const flowPanels=(() => {
      const exports={};
      ${compiled.outputText}
      return exports.createFlowPanels({
        React:_0x4465f6,Button:_0x42aa87.$,Field:_0x5a3a66.zB,Input:_0x5a3a66.pd,
        Select:_0xc7ed61.l,Modal:_0x29db87(0x17683).lG,Tabs:_0x1652b0.tU,
        current:_0x29db87(0x97e4).vA,client:axoStudioClient,
      });
    })();
    `+entry);
  const tabEnd="'label':_0x4fb7bd(0x128a)}]}),";
  replace(tabEnd,tabEnd+"_0x4465f6.createElement(flowPanels.Settings,{unit:_0x5a857f,onSaved:_0xf181b1,active:_0x41f424==='general'}),");
  replace("_0x1652b0['tU'],{'value':_0x32e885", "flowPanels.Pool,{id:_0xd53d40,owner:_0x3ed79a.project_id,'value':_0x32e885");
  replace("'onClick':_0x34a477,", "'onClick':async()=>{const {studioPanels}=await axoStudioClient();studioPanels.manual(_0xd53d40);return _0x34a477()},");
  replace("_0xf14dd3,{'flowId':_0x5a857f['id']}", "flowPanels.Delivery,{unit:_0x5a857f,active:_0x41f424==='subscription'}");
  new vm.Script(s);
  return s;
};
