const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const { createRequire } = require('node:module');
const ts = createRequire(require.resolve('../../web/admin/package.json'))('typescript');
function client(fetch) {
  const src = fs.readFileSync(require.resolve('../../web/admin/lib/api.ts'), 'utf8');
  const js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } });
  const api = {};
  new Function('fetch', 'exports', js.outputText)(fetch, api);
  return api;
}

test('invalid success cannot confirm a write, explicit empty responses still work', async () => {
  for (const [status, data] of [[200, '<html>login</html>'], [202, '{"id":'], [200, '']]) {
    const { request } = client(async () => new Response(data, { status }));
    await assert.rejects(request('action', { method:'POST' }), e =>
      e.code === 'api.invalid_response' && /результат/i.test(e.message));
  }
  const {request} = client(async () => new Response(null, {status:204}));
  assert.deepEqual(await request('resource',{method:'DELETE'}), {});
});

test('API failure carries safe identifiers and validation details', async () => {
  const { request } = client(async () => new Response(JSON.stringify({
    validation:{reasons:[{code:'dns',message:'Проверьте DNS'}]},task_id:'tk_1',code:'site.error',
  }), {status:409}));
  await assert.rejects(request('action'), e=>e.status===409 && e.code==='site.error' &&
    e.task_id==='tk_1' && e.validation.reasons[0].code==='dns' && /DNS/.test(e.message));
  await assert.rejects(client(async()=>new Response('{"error_message":"Подождите"}',{status:503})).request('a'), /Подождите/);
  await assert.rejects(client(async()=>new Response('<html>bad gateway',{status:502})).request('a'), /^Error: HTTP 502$/);
});

test('a late GET cannot populate the cache after a mutation', async () => {
  let release, reads=0;
  const { readResource, request }=client(async (_,options)=>{
    if (options.method==='PATCH') return new Response('{}');
    reads++;
    if (reads===1) await new Promise(resolve=>{ release=resolve; });
    return new Response(JSON.stringify({version:reads}));
  });
  const pending=readResource('flows',{signal:new AbortController().signal,project:'p'});
  await request('flows',{method:'PATCH'});
  release();
  assert.equal((await pending).version,2);
  assert.equal(reads,2);
});

test('conflicts keep action and reason, never expose arbitrary metadata or invalid task links', async () => {
  for (const [action, message] of [['verify','Проверить HTTPS'],['retry','Повторить установку']]) {
    const data = {code:'site.error', step:'cdn.site', action, node_id:'node1', task_id:'../unsafe',
      validation:{reasons:[{code:'reason',message,private_value:'private'}]},payload:'private'};
    const { request } = client(async () => new Response(JSON.stringify(data), {status:409}));
    await assert.rejects(request('action'), (e) => e.message === message && e.action === action &&
      e.node_id === 'node1' && e.step === 'cdn.site' && e.task_id === undefined && !JSON.stringify(e).includes('private'));
  }
});
