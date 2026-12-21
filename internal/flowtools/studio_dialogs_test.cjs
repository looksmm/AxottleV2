const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

function screen(lang) {
  function element(tag) {
    const listeners = {};
    return {
      tag, textContent: '', dataset: {}, attributes: {}, children: [], options: [], isConnected: true,
      classList: {add() {}},
      append(...items) { this.children.push(...items); },
      prepend(...items) { this.children.unshift(...items); },
      replaceChildren(...items) { this.children = items; },
      remove() { this.isConnected = false; },
      add(item) { this.options.push(item); },
      setAttribute(k,v) { this.attributes[k] = v; },
      addEventListener(event,fn) { (listeners[event] ||= []).push(fn); },
      fire(event, extra) {
        const e = {currentTarget: this, ...extra};
        return Promise.all([this['on'+event]?.(e), ...(listeners[event] || []).map(fn=>fn(e))]);
      },
      closest() { return null; },
      showModal() { this.open = true; },
      close(value) { this.open = false; this.returnValue = value; this.fire('close'); },
      focus() { document.activeElement = this; }
    };
  }
  const body = element('body');
  const all = (root=body) => root.isConnected ? [root, ...root.children.flatMap(all)] : [];
  const find = (key, value, root=body) => all(root).find(n=>Object.hasOwn(n.dataset,key) && (value===undefined||n.dataset[key]===value));
  const dialog = () => all().find(n=>n.tag==='dialog' && n.open);
  const title = () => all(dialog()).find(n=>n.tag==='h2').textContent;
  const document = {
    body, documentElement: {lang}, createElement: element,
    createTextNode(value) { return {...element('text'),textContent:value}; },
    querySelector(selector) { return selector.startsWith('meta') ? {content:'source'} : dialog(); }
  };
  const ctx=vm.createContext({
    document, Element: class {}, MutationObserver: class {}, Option: class {constructor(text,value){this.text=text; this.value=value;}},
    nativeButtonTheme:{sizes:{},variants:{}}, requestAnimationFrame:cb=>cb(), structuredClone,
    sessionStorage:{getItem:()=>ctx.projectID}, projectID:'p', setTimeout, clearTimeout, Intl,
    opsScope(node) { const id=ctx.projectID; return ()=>node.isConnected&&ctx.projectID===id; }
  });
  for (const file of ['canvas','pool_rollout','pointjson','region','pool_geo','configurator']) {
    vm.runInContext(readFileSync(join(__dirname,file+'.js'),'utf8'),ctx,{filename:file+'.js'});
  }
  return {ctx, body, document, element, all, find, dialog, title};
}

for (const lang of ['ru','en']) {
  const en=lang==='en';
  test(lang+' · linked flows, refresh after invalid data and permission changes',async()=>{
    const {ctx,body,find,dialog,title,all}=screen(lang);
    const button=ctx.flowButton('Flows');
    body.append(button);
    button.dataset.poolRollout='p/pool';
    vm.runInContext("poolReview.key='p/pool'",ctx);
    const ready={id:'f',name:'A'.repeat(220),state:'ready',update:{pool_id:'pool',digest:'saved',active_version_id:'v'}};
    let data={pool_id:'other',can_apply:true,flows:[ready]};
    ctx.api=async()=>data;
    await ctx.loadPoolReview('pool',button,true);
    assert.equal(title(),en?'Linked flows':'Связанные Flow');
    assert.equal(find('poolApply'),undefined);
    assert.equal(find('poolRefresh').textContent,en?'Refresh list':'Обновить список');
    for (const can_apply of [false,'true',true]) {
      data={...data,pool_id:'pool',can_apply};
      await find('poolRefresh').fire('click');
      await new Promise(resolve=>setImmediate(resolve));
      assert.ok(dialog());
      assert.equal(all(dialog()).find(n=>n.tag==='a').href,'/new/connection-units/f');
      assert.ok(all(dialog()).some(n=>n.textContent===(en?'Pool changes ready':'Есть изменения пула')));
      assert.equal(!!find('poolApply'),can_apply===true);
      if (en) assert.ok(!all(dialog()).some(n=>/[а-яё]/i.test(n.textContent)));
    }
    dialog().close();
    assert.equal(button.attributes['aria-expanded'],'false');
  });

  test(lang+' · host template confirmation isolates the editor and keeps JSON when cancelled', async()=>{
    const {ctx,body,document,element,find,dialog,title,all}=screen(lang);
    const box=element('section');
    body.append(box);
    const settings={source:'t',actual:'t',pinned:'t',owned:'t',templates:[{uuid:'t',name:'Template'}],revision:'r',document:{routing:{rules:[]}}};
    const writes=[];
    ctx.xjApi=async(path,payload)=>{
      if(payload)writes.push(payload);
      if(path==='f')return {points:[{id:'p1',name:'Point'}]};
      if(path.endsWith('choices=hosts'))return {hosts:[],groups:[]};
      if(path.endsWith('summary=1'))return {...settings,templates:null,document:null,revision:''};
      return settings;
    };
    await ctx.pointEditor(box,'f');
    await find('xjToggle').fire('click');
    assert.equal(find('xjTab','rules').textContent,en?'Rules':'Правила');
    if(en)assert.ok(!all(box).some(n=>/[а-яё]/i.test(n.textContent)));
    await find('xjTab','json').fire('click');
    const input=all().find(n=>n.tag==='textarea');
    input.value='{"test":"edited"}';
    input.oninput();
    const refresh=find('xjRefresh');
    const pending=refresh.fire('click');
    assert.equal(title(),en?'Discard changes':'Сбросить правки');
    assert.equal(document.activeElement,find('flowCancel'));
    assert.equal(find('flowCancel').textContent,en?'Cancel':'Отмена');
    const stopped=[];
    for (const key of ['Escape','Tab','Home']) {
      await dialog().fire('keydown',{key,stopPropagation(){stopped.push(key);}});
    }
    assert.deepEqual(stopped,['Escape','Tab']);
    await find('flowCancel').fire('click');
    await pending;
    assert.equal(document.activeElement,refresh);
    assert.equal(all().find(n=>n.tag==='textarea').value,'{"test":"edited"}');
    const release=find('xjRelease').fire('click');
    assert.equal(title(),en?'Restore the default template':'Вернуть шаблон по умолчанию');
    assert.equal(find('flowAccept').textContent,en?'Unlink template':'Снять привязку');
    ctx.projectID='other';
    await find('flowAccept').fire('click');
    await release;
    assert.deepEqual(writes,[]);
  });

  test(lang+' · both geo actions require an eligible member and explicit permissions', async()=>{
    const {ctx,body,find,all}=screen(lang);
    const member={node_id:'a',name:'NL',agent_status:'online',enabled:true,can_check:true,region_check:{state:'idle'}};
    const report={pool_id:'pool',can_check:true,members:[member]};
    let data=report;
    const writes=[];
    ctx.poolGeoApi=async(path,method,payload)=>{
      if (method==='POST') writes.push(JSON.stringify(payload));
      return data;
    };
    const cleanup=ctx.renderPoolGeo(body,'pool',()=>true);
    await new Promise(resolve=>setImmediate(resolve));
    const bulk=find('geoCheckAll'),refresh=find('geoRefresh');
    assert.equal(bulk.disabled,false);
    assert.equal(find('geoCheck','a').disabled,false);
    const check=find('geoCheck','a').fire('click');
    assert.equal(bulk.disabled,true);
    await bulk.fire('click');
    await check;
    await bulk.fire('click');
    assert.deepEqual(writes,['{"node_id":"a"}','{}']);
    for (const patch of [
      {enabled:false}, {drained:true}, {agent_status:'agentless'}, {agent_status:'offline'},
      {region_check:null}, {region_check:{state:'idle',agent_status:'offline'}},
      {can_check:false}, {can_check:undefined}, {region_check:{state:'pending'}}, {region_check:{state:'no_agent'}}
    ]) {
      data={...report,members:[{...member,...patch}]};
      await refresh.fire('click');
      const individual=find('geoCheck','a');
      assert.equal(individual.disabled,true);
      assert.equal(bulk.disabled,true);
      await individual.fire('click');
      await bulk.fire('click');
      if(en)assert.ok(!all(body).some(n=>/[а-яё]/i.test(n.textContent)));
    }
    for (const can_check of [false,undefined,'true']) {
      data={...report,can_check};
      await refresh.fire('click');
      assert.equal(find('geoCheck','a').disabled,true);
      assert.equal(bulk.disabled,true);
    }
    data={...report,members:[]};
    await refresh.fire('click');
    assert.equal(bulk.disabled,true);
    data=report;
    await refresh.fire('click');
    ctx.poolGeoApi=async()=>{throw Error('403');};
    await refresh.fire('click');
    assert.equal(find('geoCheck','a'),undefined);
    assert.equal(bulk.disabled,true);
    assert.equal(writes.length,2);
    cleanup();
  });
}

test('Localized server verdict and preset on a language change',()=>{
  const {ctx,document}=screen('ru');
  const row={google:'Russia',gemini:{state:'ok',code:'NL',label:'Доступен (NL)'}};
  assert.equal(ctx.geminiStatusForRow(row).label,'Доступен (NL)');
  document.documentElement.lang='en-GB';
  assert.equal(ctx.geminiStatusForRow(row).state,'ok');
  assert.equal(ctx.geminiStatusForRow(row).label,'Available (NL)');
  assert.equal(ctx.regionLabel('DE'),'Germany');
  assert.equal(ctx.regionIssue('dns'),'DNS error');
  const summary=ctx.cfgPresetSummary({mode:'m',disable_xhttp_ping:true},[{id:'m',title:'Mode'}]);
  assert.match(summary,/Mode.*block fingerprint.*pool strategy.*XHTTP PING off/);
});

test('Do not report an unconfirmed template save as successful',async()=>{
  const {ctx}=screen('en');
  ctx.fetch=async()=>({ok:true,json:async()=>({})});
  await assert.rejects(ctx.xjApi('f/p1',{mode:'release'}),/Save not confirmed/);
});

test('A host keeps its draft until Remnawave confirms the new assignment',async()=>{
  const {ctx,body,find,all}=screen('en');
  const template={id:'p1',source:'t',actual:'t',pinned:'t',owned:'t',templates:[{uuid:'t',name:'Custom'}],
    revision:'r',document:{routing:{rules:[]}}};
  const writes=[];
  ctx.fetch=async(path,opt)=>{
    let response=template;
    if(opt.method==='PUT'){
      writes.push(JSON.parse(opt.body));
      response={saved:true};
    }else if(path.endsWith('/xray-json'))response={points:[{id:'p1',name:'Host'}]};
    else if(path.endsWith('choices=hosts'))response={hosts:[],groups:[]};
    return {ok:true,json:async()=>response};
  };
  await ctx.pointEditor(body,'f');
  await find('xjToggle').fire('click');
  await find('xjTab','json').fire('click');
  const input=all().find(n=>n.tag==='textarea');
  input.value='{"new":true}';
  input.oninput();
  const release=async()=>{
    const request=find('xjRelease').fire('click');
    await find('flowAccept').fire('click');
    await request;
  };
  await release();
  assert.ok(all().some(n=>n.textContent.includes('assignment not confirmed')));
  assert.equal(all().find(n=>n.tag==='textarea').value,'{"new":true}');
  Object.assign(template,{pinned:'inherit',actual:''});
  await release();
  assert.ok(all().some(n=>n.textContent.includes('Template unlinked')));
  assert.equal(find('xjRelease'),undefined);
  assert.deepEqual(writes.map(r=>r.mode),['release','release']);
});
