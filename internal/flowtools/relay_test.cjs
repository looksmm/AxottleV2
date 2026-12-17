const test=require('node:test');
const assert=require('node:assert/strict');
const {readFileSync}=require('node:fs');
const {join}=require('node:path');
test('Relay panel and Flow share only an explicit project-scoped binding',
  {skip:!process.env.AXOTTLE_TEST_BROWSER},async t=>{
  const {chromium}=require('playwright');
  const browser=await chromium.launch();
  t.after(()=>browser.close());
  const page=await browser.newPage({viewport:{width:390,height:844}});
  page.setDefaultTimeout(3500);
  const errors=[],writes=[];
  page.on('pageerror',e=>errors.push(String(e)));
  const pair={id:'relay',target_id:'ru',bridge:'RU-test',name:'Relay-1',
    listen_ip:'192.0.2.1',port:8443,target_ip:'192.0.2.2',server_name:'test.example.org',
    backend:'systemd',state:'verified',connection_id:'c',limit:256,updated_at:'2026-01-01T10:00:00Z'};
  const data={mode:'inject_hosts',tcp_relays:{},relay_options:[pair]};
  await page.route('**/*',async r=>{
    const req=r.request(),url=new URL(req.url()),path=url.pathname;
    if(url.hostname!=='test.invalid')return r.abort();
    if(path==='/test/')return r.fulfill({contentType:'text/html',body:'<main><div id="cfg"></div><div id="node"></div></main>'});
    if(req.headers()['x-axottle-project']!=='p')return r.fulfill({status:403});
    if(path.endsWith('/configurator')){
      if(req.method()==='PUT'){
        const patch=req.postDataJSON();
        writes.push(patch);
        Object.assign(data,patch);
      }
      return r.fulfill({json:data});
    }
    if(path.endsWith('/nodes/relay'))return r.fulfill({json:{node_type:'relay'}});
    if(path.endsWith('relay-status'))return r.fulfill({json:pair});
    if(path.endsWith('relay-targets'))return r.fulfill({json:{targets:[{id:'ru',domain:pair.server_name,name:pair.bridge}]}});
    if(path.endsWith('relay-switch')){
      const body=req.postDataJSON();
      writes.push(body);pair.backend=body.backend;
      return r.fulfill({json:{ok:true}});
    }
    if(path.endsWith('relay-remove')){
      if(data.tcp_relays.ru)return r.fulfill({status:409,json:{error:'Сначала переведите связанные Flow'}});
      pair.state='disabled';
      return r.fulfill({json:{ok:true}});
    }
    if(path.endsWith('relay-verify')){
      writes.push(req.postDataJSON());pair.state='verified';
      return r.fulfill({json:{ok:true}});
    }
    return r.abort();
  });
  await page.goto('https://test.invalid/test/');
  await page.evaluate(()=>sessionStorage.setItem('axo.workspace','p'));
  const load=f=>readFileSync(join(__dirname,f),'utf8');
  const names=['canvas','selfsteal','ipv6','warp','region','pool_geo','pool_rollout','node_directory','node_polling','reality_defaults','relay','configurator','pointjson','operations'];
  await page.addScriptTag({content:'const flowLinksEnabled=true; const nativeButtonTheme='+load('../../web/admin/components/new/button-theme/classes.json')+';\n'+names.map(x=>load(x+'.js')).join('\n')});
  await page.addStyleTag({content:load('operations.css')});
  const render=()=>page.evaluate(async()=>{
    const box=document.querySelector('#cfg');box.replaceChildren();
    await configuratorEditor(box,'flow');
    mountTCPRelay(document.querySelector('#node'),'relay');
  });
  await render();
  await page.getByLabel('RU-test').selectOption('relay');
  await page.getByText('Настройки сохранены.',{exact:false}).waitFor();
  assert.deepEqual(writes,[{tcp_relays:{ru:'relay'}}]);
  page.on('dialog',d=>d.accept());
  for(const backend of ['nginx','systemd']){
    await page.getByLabel('Служба TCP').selectOption(backend);
    await page.getByText('Переключить службу',{exact:true}).click();
    await page.getByText('Переключить службу',{exact:true}).waitFor({state:'hidden'});
    assert.deepEqual(writes.at(-1),{node_id:'relay',backend});
    assert.equal(data.tcp_relays.ru,'relay');
  }
  await page.getByText('Отключить',{exact:true}).click();
  await page.getByText('Сначала переведите связанные Flow').waitFor();
  data.relay_options=[];
  await render();
  await page.getByLabel('Вход ru').selectOption('');
  await page.getByText('Настройки сохранены.',{exact:false}).waitFor();
  assert.deepEqual(writes.at(-1),{tcp_relays:{}});
  await page.getByText('Отключить',{exact:true}).click();
  await page.getByText('Включить и проверить').click();
  await page.getByText('Проверить и восстановить').waitFor();
  assert.deepEqual(writes.at(-1),{node_id:'relay',target_id:'ru',port:8443,limit:256,backend:'systemd'});
  assert.deepEqual(errors,[]);
});
