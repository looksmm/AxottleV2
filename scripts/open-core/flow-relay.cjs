#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

const path = require('node:path');
const fs = require('node:fs');

// The legacy editor is distributed as a static export. Compile the source
// modules against its React instance, without another runtime or eval.
function bundle() {
  const ts = require('../../web/admin/node_modules/typescript');
  const dir = path.resolve(__dirname, '../../web/admin/components/new/flow-studio');
  const modules = ['blocks.ts', 'palette.tsx', 'relay-editor.jsx', 'studio.jsx'].map((fileName) => {
    const result = ts.transpileModule(fs.readFileSync(path.join(dir, fileName), 'utf8'), {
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
        throw Error(fileName + ': ' + ts.flattenDiagnosticMessageText(d.messageText, '\n'));
    const key = './' + path.parse(fileName).name;
    return '((exports,require)=>{\n' + result.outputText + '\n})(modules[' + JSON.stringify(key) + ']={},load);';
  });
  return `(react=>{
    const modules={react};
    const load=id=>{if(!Object.hasOwn(modules,id)) throw Error('Unknown Studio dependency: '+id);return modules[id];};
    ${modules.join('\n')}
    return {...modules['./blocks'],...modules['./studio']};
  })`;
}

// Only host bindings belong here. Remove the old registry, React component
// and drop handler in full. Reject unknown exports before writing any files.
function adapt(name, s, renamed) {
  const unique = (anchor) => {
    const start = s.indexOf(anchor);
    if (start < 0 || start !== s.lastIndexOf(anchor)) throw Error('Unsupported Flow editor anchor ' + anchor);
    return start;
  };
  const replace = (anchor, value) => {
    const i = unique(anchor);
    s = s.slice(0, i) + value + s.slice(i + anchor.length);
  };
  const range = (start, end, value) => {
    const a = unique(start),
      b = unique(end);
    if (b <= a) throw Error('Unexpected Flow editor layout');
    s = s.slice(0, a) + value + s.slice(b);
  };
  if (name === 'runtime') {
    const [a, b] = renamed.entries().next().value;
    replace(a.split('.')[1], b.split('.')[1]);
    if (!s.includes('window.axottleRelayPalette=true;')) s += '\nwindow.axottleRelayPalette=true;\n';
  } else {
    const hasRelay = s.includes('relayStudio.Provider,{');
    if (!hasRelay) {
      replace('_0x134b5d=new Set([', "_0x134b5d=new Set(['tcp_relay',");
      const link = 'function _0x1992fd(_0x5b1fc9,_0xa6599b){';
      replace(
        link,
        link +
          `if(_0x5b1fc9==='tcp_relay'||_0xa6599b==='tcp_relay')return !arguments[2]&&((_0x5b1fc9==='gateway_root'&&_0xa6599b==='tcp_relay')||(_0x5b1fc9==='tcp_relay'&&_0xa6599b==='entry_node'));`,
      );
      const caption = "(0x0,_0x123a68['jL'])(_0x49861f,_0x2a431e)[_0x327479(0xb48)]";
      replace(caption, "_0x2a431e==='tcp_relay'?'TCP Relay':" + caption);
      replace("'deletable':!_0x36af30", "'deletable':_0x2a431e!=='tcp_relay'&&!_0x36af30");
      replace("let _0x2e8d00={'layout':{}", "let _0x2e8d00={'layout':{},...(_0x407212?{}:{relay_graph_version:1})");
    }
    range(
      'let _0x23f35f=',
      '_0x116587=',
      `
     const studioSource=${bundle()}(_0x85e246);
     const flowIcons={output:_0x2770f5.A,gateway:_0x2cfaba.A,globe:_0x2b1cb8.A,server:_0xe50f55.A,
       network:_0x40ceef.A,tower:_0x6a6b8e.A,route:_0x1ab3ef.A,cloud:_0x36f0f7.A,
       internet:_0x4e4f7f.A,ban:_0x1c8bd7.A,geo:_0x4e1407.A,error:_0x2a5921.A};
     let _0x1de26c=studioSource.canvasTypes(flowIcons),`,
    );
    range(
      'function _0x488f66(',
      'function _0x202d49(',
      `
      const flowStudio=studioSource.createStudio({
        icons:flowIcons,newId:_0x34e853,newEdge:_0x7616ee,poolChoices:_0x1cab6c.yX,
        label:(t,type)=>_0x123a68.jL(t,type).label,
        Button:_0x335881.$,Modal:_0x49a683.lG,Field:_0x4d62c6.zB,
        Select:_0x51d41c.l,useLocale:_0x5ac442.s,CanvasContext:_0x2c71ff,Block:_0x5ca8e9.block,
        Handle:_0x42a3b0.h7, Position:_0x22f4aa.yX
      });
      const editorTypes={..._0x5ca8e9,block:flowStudio.Node};`,
    );
    replace('_0x574f92,{', 'flowStudio.Sidebar,{');
    replace(hasRelay ? "'nodeTypes':relayTypes" : "'nodeTypes':_0x5ca8e9", "'nodeTypes':editorTypes");
    range('let _0x850d6c=', '_0x4f1d90=', 'let ');
    replace("'onDrop':_0x5d822f?void 0x0:_0x850d6c,", '');
    replace(
      hasRelay ? "relayStudio.Surface,{'ref':_0x3e1f52" : "_0x4c2024[_0x587c(0x2d1)],{'ref':_0x3e1f52",
      "flowStudio.Surface,{'ref':_0x3e1f52",
    );
    range(
      hasRelay ? 'relayStudio.Provider,{' : "_0x2c71ff['Provider'],{'value':",
      '_0x1e3a94,',
      `flowStudio.Provider,{
      readOnly:_0x1dda2c,compact:_0x4c5ada,pool:_0x407212,mode:_0x4b6cb1,t:_0x1d6127,
      project:_0x7765c9,flow:_0x5d36f6,nodes:_0x5f139c,edges:_0x2ef8fb,
      history:_0xc09306,dirty:_0xca6cb0,generation:_0x34e52a,save:_0x535bd9,queue:_0x31cba1,
      nodesRef:_0x30075b,edgesRef:_0x25f830,setNodes:_0x2c055f,setEdges:_0x17be5c,
      walkthrough:_0x4b79e1,initialEditor:_0x5e5385,panelRef:_0x3e1f52,screenToFlow:_0x9338e9,
      report:_0x213ada,value:`,
    );
  }
  new vm.Script(s);
  return s;
}
function migrate(root, dest) {
  const hasRelay = fs.existsSync(path.join(root, '_next/static/chunks/8944.5e0934e2e769e0c6.js'));
  prepareExport(root, dest, {
    required: 'new/connection-units/_.html',
    removed: [],
    inputs: hasRelay
      ? {
          canvas: [
            '_next/static/chunks/8944.5e0934e2e769e0c6.js',
            '5e0934e2e769e0c68cfcc75d3a019ee4fc5d204210ea6319b85aa470f2417db5',
          ],
          runtime: [
            '_next/static/chunks/webpack-629e08ba7241e8e5.js',
            '629e08ba7241e8e5341ab590ddc423a4d012b54407bdc6371b46fb1fe9981066',
          ],
        }
      : {
          canvas: [
            '_next/static/chunks/8944.0b3546ae896706da.js',
            '0b3546ae896706da43fdbbbe356786eb9114c79b05d2db5106e0b339ad304d63',
          ],
          runtime: [
            '_next/static/chunks/webpack-7595a305afed2c65.js',
            '7595a305afed2c657b182184f4310a48d81537f657d6bafb296fdc3895ced3b6',
          ],
        },
    transform: adapt,

    forbidden: /0b3546ae896706da|7595a305afed2c65|5e0934e2e769e0c6|629e08ba7241e8e5|relayStudio\.palette/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate };
