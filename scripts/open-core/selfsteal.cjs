#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// The separate Next.js export owns the dialog. Keep its select, checklist,
// certificate actions, buttons and project-aware request client.
function readiness(React, Button, Checklist, node, request, validation, ru) {
  const h = React.createElement;
  const retry = () => request.refresh();
  if (!validation && !request.loading) {
    return h(
      'div',
      { role: 'alert', className: 'space-y-2 text-sm text-[var(--axo-text)]' },
      h(
        'p',
        null,
        ru
          ? 'Не удалось получить готовность ноды. Повторите проверку.'
          : 'Could not load node readiness. Retry the check.',
      ),
      h(
        Button,
        { type: 'button', size: 'sm', variant: 'secondary', onClick: retry },
        ru ? 'Повторить' : 'Retry',
      ),
    );
  }
  const deployment = request.data?.deployment;
  const installed =
    deployment?.enabled &&
    deployment.node_id === node &&
    (deployment.metadata?.active_version || deployment.last_deployed_at);
  return h(Checklist, {
    validation,
    nodeId: node,
    nodeName: validation?.node_name,
    templateName: installed ? deployment.template?.name : undefined,
    loading: request.loading,
    onRecheck: retry,
  });
}

function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/selfsteal.html',
    removed: [],
    forbidden: /(?!)/,
    inputs: {
      checklist: [
        '_next/static/chunks/3399-270ee9707ffeaee4.js',
        '4945724996f6f3a2736d4aab963cc76cfd2e5d771777422cc9699171cf5a92ee',
      ],
      page: [
        '_next/static/chunks/app/new/selfsteal/page-943897edb60adf86.js',
        'e484227f6c46df41dffbd67086ca3087d5e41c1889b9a8b57ca48f86f7af1057',
      ],
    },
    transform(name, source) {
      if (name === 'checklist') {
        // A missing installation is normal before the first deployment.
        const output = source
          .replace(
            "'status':_0x3e4544,'value':_0x46593a",
            "'status':(_0x3e4544==='ok'&&_0x50f058.QwVih===_0x4cc5a2.key&&!_0x3e0492?'absent':_0x3e4544),'value':_0x46593a",
          )
          .replace(
            '_0x194582=_0x50f058',
            "_0x194582=_0x51971b==='absent'?(document.documentElement.lang==='en'?'Not installed':'Не установлен'):_0x50f058",
          )
          .replace(
            'function _0x45c46d(_0x1e8106){',
            "function _0x45c46d(_0x1e8106){if(_0x1e8106.status==='absent')return _0x3671b9.jsx('span',{className:'w-7 text-center','aria-hidden':true,children:'—'});",
          );
        new vm.Script(output);
        return output;
      }
      const start = source.indexOf(',_0x8a97fc=');
      const end = source.indexOf(',_0xb46078=', start);
      const child = source.indexOf(
        "(0x0,_0x4b43e4[_0x3900b9(0x2db)])(_0x4fb94f['m'],{'validation':_0x8a97fc",
        end,
      );
      const close = source.indexOf("'nodeId':_0x35780c})", child);
      if (start < 0 || end <= start || child <= end || close <= child)
        throw Error('Missing SelfSteal wizard');
      const code =
        source.slice(0, start) +
        ',_0x8a97fc=_0x482c14.data?.validation?.node_id===_0x35780c?_0x482c14.data.validation:null' +
        ",_0x5d985a=!_0x482c14.loading&&!!_0x8a97fc?.can_enable&&_0x2af9e2.some(t=>t.id===_0x58906d&&!['disabled','draft'].includes(t.status))" +
        source.slice(end, child) +
        '(' +
        readiness.toString() +
        ")(_0x450d95,_0x134189['$'],_0x4fb94f.m,_0x35780c,_0x482c14,_0x8a97fc,document.documentElement.lang!=='en')" +
        source.slice(close + "'nodeId':_0x35780c})".length);
      const output = code
        .replace(
          "(0x0,_0x4b43e4['jsxs'])('a',{'href':''[_0x1c8ce4(0x153)](_0x402456['tE'],'/selfsteal-preview/')",
          "!['draft','disabled'].includes(_0x235492.status)&&(0x0,_0x4b43e4['jsxs'])('a',{'href':''[_0x1c8ce4(0x153)](_0x402456['tE'],'/selfsteal-preview/')",
        )
        .replace(
          "'onClick':()=>_0x1cc331(_0x235492['id'])",
          "'disabled':['disabled','draft'].includes(_0x235492.status),'onClick':()=>_0x1cc331(_0x235492['id'])",
        )
        .replace('_0x2af9e2[0x0]', "_0x2af9e2.find(t=>!['disabled','draft'].includes(t.status))");
      new vm.Script(output);
      return output;
    },
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, readiness };
