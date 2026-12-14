#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { prepareExport } = require('./static-export.cjs');

// Map the native API's deployed state to the existing badge + rebuild action.
// Operation failures are distinct from the last successful publication.
function row(site) {
  const meta = site.metadata || {};
  if (meta.remove_task_id && !meta.remove_error)
    return { ...site, deploy_status: 'updating', metadata: { ...meta, pending_task_kind: 'decoy.remove' } };
  if (site.deploy_status === 'deployed') return { ...site, deploy_status: 'installed' };
  return site;
}

function details(error, fallback) {
  const body = error?.body;
  const message = typeof body?.error === 'string' && body.error.trim() ? body.error.slice(0, 600) : fallback;
  const taskId =
    typeof body?.task_id === 'string' && /^[a-zA-Z0-9_-]{1,128}$/.test(body.task_id) ? body.task_id : '';
  return { message, taskId };
}

function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/selfsteal.html',
    removed: [],
    forbidden: /(?!)/,
    inputs: {
      page: [
        '_next/static/chunks/app/new/selfsteal/page-1af9257872333f8c.js',
        '1af9257872333f8c14a63dbbc8a84ea31ad778217ec25fa5c80a150c50aac324',
      ],
    },
    transform(name, source) {
      const replace = (from, to) => {
        assert(
          source.includes(from) && source.indexOf(from) === source.lastIndexOf(from),
          'SelfSteal action changed: ' + from,
        );
        source = source.replace(from, () => to);
      };
      replace(
        '(_0x4f5b69,_0x265081)=>{',
        '(_0x4f5b69,_0x265081)=>{_0x4f5b69=(' + row.toString() + ')(_0x4f5b69);',
      );
      // Preserve the installed badge when a later removal fails. Use the
      // callback receipt directly, even when the optional diagnostics are off.
      replace(
        "_0x265081},'className':_0x363b2e",
        "_0x265081},'data-axo-site-native':(_0x4f5b69.metadata?.local_tls||_0x4f5b69.metadata?.remove_task_id)?'1':undefined,'className':_0x363b2e",
      );
      replace(
        'function(_0x5d549a,_0x586864){',
        `function(_0x5d549a,_0x586864){
        const m=_0x5d549a.metadata;
        if(m?.remove_error)return m.remove_error+' · '+m.remove_task_id;
        if(m?.local_tls&&m.last_task_kind==='decoy.install'&&m.last_task_status==='succeeded'&&m.active_version&&_0x5d549a.deploy_status==='installed'&&_0x5d549a.enabled)
          return document.documentElement.lang==='en'?'Agent verified the site over local HTTPS on port 8443.':'Агент проверил сайт по локальному HTTPS на порту 8443.';
      `,
      );
      replace(
        'let _0x4923c9=_0x334b24?',
        `_0x450d95.useEffect(()=>{
        if(!_0x2a431b.data?.deployments?.some(s=>s.deploy_status==='installing'||(s.metadata?.remove_task_id&&!s.metadata?.remove_error)))return;
        const timer=setTimeout(()=>_0x2a431b.refresh(),2500);
        return ()=>clearTimeout(timer);
      },[_0x2a431b.data]);
      let _0x4923c9=_0x334b24?`,
      );
      replace(
        "let _0x8bd9dd=(0x0,_0x5ee2f0['X'])(_0x2b71e0,_0x3d342c)",
        'let {message:_0x8bd9dd,taskId:actionTask}=(' +
          details.toString() +
          ")(_0x2b71e0,(0x0,_0x5ee2f0['X'])(_0x2b71e0,_0x3d342c))",
      );
      replace(
        "'deployment':_0x42978c,'validation':_0x16755b",
        "'deployment':_0x42978c,actionTask,'validation':_0x16755b",
      );
      replace(
        "'taskId':_0x334b24?",
        "'taskId':_0x334b24?.actionTask!==undefined?_0x334b24.actionTask:_0x334b24?",
      );
      replace(
        "_0x1a14ee,(0x0,_0x5ee2f0['X'])(_0x3517e7,_0x38b874)",
        "_0x1a14ee,(({message,taskId})=>taskId?message+' · '+taskId:message)((" +
          details.toString() +
          ")(_0x3517e7,(0x0,_0x5ee2f0['X'])(_0x3517e7,_0x38b874)))",
      );
      replace(
        'try{await _0x39d6cc[_0x18f6fe(0x1cb)](_0x50a2ca),_0x855d33',
        `try{const result=await _0x50a2ca();
      if(['installing','removing'].includes(result?.status))return;
      if(result?.ok===false)throw {body:result};
      _0x855d33`,
      );
      replace(
        "_0x363b2e['MthSQ'](confirm,_0x363b2e['yVybX'](_0x3d342c,_0x125e43(0x1af),{'label':_0x54e2b1}))",
        `confirm(_0x363b2e['yVybX'](_0x3d342c,_0x125e43(0x1af),{'label':_0x54e2b1})+
      (_0x4f5b69.metadata?.local_tls?(document.documentElement.lang==='en'?' The local HTTPS endpoint will stop serving the site. Check any REALITY entries using it.':' Локальный HTTPS перестанет отдавать сайт. Проверьте входы REALITY, которые используют этот домен.'):''))`,
      );
      replace(
        "'disabled':!!_0x320b6c,'className':_0x363b2e",
        "'disabled':!!_0x320b6c||['installing','updating'].includes(_0x4f5b69.deploy_status),'className':_0x363b2e",
      );
      new vm.Script(source);
      return source;
    },
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, row, details };
