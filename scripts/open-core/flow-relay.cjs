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
    return (
      '((exports,require)=>{\n' + result.outputText + '\n})(modules[' + JSON.stringify(key) + ']={},load);'
    );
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
  if (['connections','actions','home','auth','mcp','nodes','login','backups'].includes(name)) return require('./workspace-ui.cjs').adapt(name,s);
  if (name==='settings') return require('./flow-settings.cjs')(s, name);
  if (name === 'services')
    return require('./node-services.cjs').bind(require('./panel.cjs').componentSource(name, s));
  if (name !== 'canvas' && name !== 'runtime') return require('./panel.cjs').transform(name, s);
  if (name === 'runtime') {
    const [a, b] = [...renamed].find(([file]) => file.startsWith('8944.'));
    replace(a.split('.')[1], b.split('.')[1]);
    s = s.replace('window.axottleRelayPalette=true;', '');
  } else {
    if (s.includes('studioAppearance||') && s.includes('flowStudio.Editor,{')) {
      range(
        '\n     const studioSource=',
        '\n     const flowIcons=',
        `\n     const studioSource=${bundle()}(_0x85e246);`,
      );
      // Only the original canvas handles selection and keyboard deletion.
      if (s.includes('onNodesChange:_0x32e499,queue:')) {
        replace('onNodesChange:_0x32e499,queue:', 'queue:');
      }
      new vm.Script(s);
      return s;
    }
    const unified = s.includes('const studioSource=');
    const hasRelay = unified || s.includes('relayStudio.Provider,{');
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

      replace(
        "let _0x2e8d00={'layout':{}",
        "let _0x2e8d00={'layout':{},...(_0x407212?{}:{relay_graph_version:1})",
      );
    }
    if (hasRelay) replace("'deletable':_0x2a431e!=='tcp_relay'&&!_0x36af30", "'deletable':!_0x36af30");
    const inspector = "if(_0x4c2024['UjvyP'](_0x4c2024[_0x5a2112(0x346)],_0x22c33e)){let _0x414327=";
    replace(
      inspector,
      `if(_0x22c33e==='tcp_relay')return _0x85e246.createElement(flowStudio.Editor,{
      key:_0x43d00a.node.id,node:_0x43d00a.node,onSave:_0x5e7f38,onCancel:()=>_0x3ba86d(_0x43d00a)
    });` + inspector,
    );
    replace('_0x322ae5=_0x1de26c[', '_0x322ae5=_0x80478e.studioAppearance||_0x1de26c[');
    replace("_0x42f6bc=''", "_0x42f6bc=_0x80478e.studioSubtitle||''");
    replace(
      "'data-onboarding':_0x24a566",
      "'data-axo-relay':_0x80478e.blockType==='tcp_relay'?(_0x80478e.payload.target_id||'draft'):undefined,'data-onboarding':_0x24a566",
    );
    replace(
      'let _0x15d167=',
      'if(!flowStudio.relayLinkAllowed(_0x30075b.current,_0x25f830.current,_0x1e680d))return false;let _0x15d167=',
    );
    replace(
      'let _0x3089b1=',
      'if(!flowStudio.relayLinkAllowed(_0x30075b.current,_0x25f830.current,_0x35dfe6))return;let _0x3089b1=',
    );
    range(
      unified ? '\n     const studioSource=' : 'let _0x23f35f=',
      '_0x116587=',
      `
     const studioSource=${bundle()}(_0x85e246);
     const flowIcons={output:_0x2770f5.A,gateway:_0x2cfaba.A,globe:_0x2b1cb8.A,server:_0xe50f55.A,
       network:_0x40ceef.A,tower:_0x6a6b8e.A,route:_0x1ab3ef.A,cloud:_0x36f0f7.A,
       internet:_0x4e4f7f.A,ban:_0x1c8bd7.A,geo:_0x4e1407.A,error:_0x2a5921.A};
     let _0x1de26c=studioSource.canvasTypes(flowIcons),`,
    );
    range(
      unified ? '\n      const flowStudio=' : 'function _0x488f66(',
      'function _0x202d49(',
      `
      const flowStudio=studioSource.createStudio({
        icons:flowIcons,newId:_0x34e853,newEdge:_0x7616ee,poolChoices:_0x1cab6c.yX,
        label:(t,type)=>_0x123a68.jL(t,type).label,
        Button:_0x335881.$,Modal:_0x49a683.lG,Field:_0x4d62c6.zB,
        Select:_0x51d41c.l,useLocale:_0x5ac442.s,CanvasContext:_0x2c71ff,Block:_0x5ca8e9.block,
        Input:_0x4d62c6.pd
      });
      const editorTypes={..._0x5ca8e9,block:flowStudio.Node};`,
    );
    if (!unified) {
      replace('_0x574f92,{', 'flowStudio.Sidebar,{');
      replace(hasRelay ? "'nodeTypes':relayTypes" : "'nodeTypes':_0x5ca8e9", "'nodeTypes':editorTypes");
      range('let _0x850d6c=', '_0x4f1d90=', 'let ');
      replace("'onDrop':_0x5d822f?void 0x0:_0x850d6c,", '');
      replace(
        hasRelay ? "relayStudio.Surface,{'ref':_0x3e1f52" : "_0x4c2024[_0x587c(0x2d1)],{'ref':_0x3e1f52",
        "flowStudio.Surface,{'ref':_0x3e1f52",
      );
    }
    range(
      unified
        ? 'flowStudio.Provider,{'
        : hasRelay
          ? 'relayStudio.Provider,{'
          : "_0x2c71ff['Provider'],{'value':",
      '_0x1e3a94,',
      `flowStudio.Provider,{
      readOnly:_0x1dda2c,compact:_0x4c5ada,pool:_0x407212,mode:_0x4b6cb1,t:_0x1d6127,
      project:_0x7765c9,flow:_0x5d36f6,nodes:_0x5f139c,edges:_0x2ef8fb,
      queue:_0x31cba1,
      nodesRef:_0x30075b,edgesRef:_0x25f830,setNodes:_0x2c055f,setEdges:_0x17be5c,
      walkthrough:_0x4b79e1,initialEditor:_0x5e5385,panelRef:_0x3e1f52,screenToFlow:_0x9338e9,
      report:_0x213ada,value:`,
    );
  }
  new vm.Script(s);
  return s;
}
function migrate(root, dest) {
  const workspace = require('./workspace-ui.cjs');
  if (fs.existsSync(path.join(root,workspace.oldTools))) return workspace.upgrade121(root,dest);
  if (fs.existsSync(path.join(root, workspace.previous.auth[0]))) return workspace.upgrade(root,dest);
  const sourcePanels = fs.existsSync(path.join(root, '_next/static/chunks/8944.ddbfb5d90fadaea7.js'));
  const withResources = fs.existsSync(path.join(root, '_next/static/chunks/8944.f4924ae656aa7f94.js'));
  const previous = fs.existsSync(path.join(root, '_next/static/chunks/8944.6ac175d55657efe4.js'));
  const studioAssets = withResources
    ? {
        canvas: [
          '_next/static/chunks/8944.f4924ae656aa7f94.js',
          'f4924ae656aa7f94b01edced2134ed32c8081b35d4ebacb91df25260b54cbb08',
        ],
        runtime: [
          '_next/static/chunks/webpack-fd868227a639ba3a.js',
          'fd868227a639ba3a0c378efcac5356908a7f8ed8351b6bf5a48001950a088342',
        ],
      }
    : {
        canvas: [
          '_next/static/chunks/8944.6ac175d55657efe4.js',
          '6ac175d55657efe46070bbd662bd38db02446f63a68735c804c138b1c14ed0b7',
        ],
        runtime: [
          '_next/static/chunks/webpack-44eb741af3072b18.js',
          '44eb741af3072b18ac485c785d7323a0a376363be864653e2f06d6e632e2a838',
        ],
      };
  const withDomain = fs.existsSync(path.join(root, '_next/static/chunks/8944.2c1e6018f8f28151.js'));
  const withSite = fs.existsSync(path.join(root, '_next/static/chunks/8944.c506fbb02272094e.js'));
  const nativeInspector = fs.existsSync(path.join(root, '_next/static/chunks/8944.894fc6c4e7235221.js'));
  const unified = fs.existsSync(path.join(root, '_next/static/chunks/8944.c69c09c24f2079d6.js'));
  const hasRelay = fs.existsSync(path.join(root, '_next/static/chunks/8944.5e0934e2e769e0c6.js'));
  prepareExport(root, dest, {
    required: 'new/connection-units/_.html',
    removed: [],
    studio: sourcePanels || withResources,
    inputs: sourcePanels || withResources ? {
      ...workspace.shared,
      auth: [
        '_next/static/chunks/app/new/settings/page-856ef6261297586c.js',
        '856ef6261297586c2e16a20f9b422757dd8c466b752e713804aa64393dd2cdee',
      ],
      mcp: [
        '_next/static/chunks/app/new/mcp/page-f7a90d806197fcab.js',
        '7d628754f55247da07e7bc2b5d031b5a7a6133dd59c425049eab4eab197d5311',
      ],
      backups: [
        '_next/static/chunks/app/new/backups/page-465f8e167ba447a5.js',
        '2352cc45d0a36eb3f43503adfe781408596cdd68ae1396c220393c8bd6a03765',
      ],
      settings: [
        '_next/static/chunks/app/new/connection-units/%5Bid%5D/page-eef532285a023bd4.js',
        'eef532285a023bd4808567b750227977740ebecee0c6f1c0d065dab4c1623147',
      ],
      ...(sourcePanels ? {
        canvas: ['_next/static/chunks/8944.ddbfb5d90fadaea7.js','ddbfb5d90fadaea7d6c41554b2e5f083c2d690c37c4c6680837255584a0371a4'],
        runtime: ['_next/static/chunks/webpack-b376731f3a07205f.js','b376731f3a07205f3222d41b62de5d84d2ef54302b586a1adc1ba5dadd8e8523'],
      } : studioAssets),
    } : previous ? studioAssets : withDomain
      ? {
          ...require('./panel.cjs').panelInputs(),
          canvas: [
            '_next/static/chunks/8944.2c1e6018f8f28151.js',
            '2c1e6018f8f28151bf90826f99cf870cbd950722436cb9adbad297a9f5011719',
          ],
          services: [
            '_next/static/chunks/app/new/nodes/%5Bid%5D/page-e3077e1a9c790525.js',
            'e3077e1a9c79052526d8eb6f2ae353d15034e8d32aa262d848fcd2942710cf94',
          ],
          runtime: [
            '_next/static/chunks/webpack-b9fa35368d06b0c7.js',
            'b9fa35368d06b0c7ddbca14d4ae94008e6c8b96884cc4cee2833ffeca4217849',
          ],
        }
      : withSite
        ? {
            canvas: [
              '_next/static/chunks/8944.c506fbb02272094e.js',
              'c506fbb02272094eeb0b03d624b32421fc86bfe145f34986208bf74d11e51f03',
            ],
            runtime: [
              '_next/static/chunks/webpack-8273c45fa1699720.js',
              '8273c45fa16997203dc931e1a15e2f5f0196d533251f830f517e83de94fd056f',
            ],
          }
        : nativeInspector
          ? {
              canvas: [
                '_next/static/chunks/8944.894fc6c4e7235221.js',
                '894fc6c4e72352219b1e3d2809fe19c90cdff7dda0fa63008b9bb2c3fd472c89',
              ],
              runtime: [
                '_next/static/chunks/webpack-5acbe86a1729114d.js',
                '5acbe86a1729114d603017430e6583a28999b0aff5de7257bdc2ba1befbf68e0',
              ],
            }
          : unified
            ? {
                canvas: [
                  '_next/static/chunks/8944.c69c09c24f2079d6.js',
                  'c69c09c24f2079d62c87205530383ce778d14c6e5e0fc775f9c2f988c03be876',
                ],
                runtime: [
                  '_next/static/chunks/webpack-1be4f2f873b54a4e.js',
                  '1be4f2f873b54a4eab93e38b6fb46e5060fe928b8406b174f3597cac0a906afa',
                ],
              }
            : hasRelay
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
    // A capability marker in the export tells Core the application owns
    // the client. It does not depend on a filename or display language.
    clientModule: sourcePanels || withResources || previous || withDomain,

    forbidden:
      /0b3546ae896706da|7595a305afed2c65|5e0934e2e769e0c6|629e08ba7241e8e5|1be4f2f873b54a4e|c69c09c24f2079d6|894fc6c4e7235221|5acbe86a1729114d|relayStudio\.palette/,
  });
  if (sourcePanels || withResources) workspace.emit(dest);
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate };
