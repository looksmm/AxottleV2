const {readFileSync}=require('node:fs');
const {join}=require('node:path');
const vm=require('node:vm');
const assert=require('node:assert/strict');
const test=require('node:test');

test('configurator script reads modes from the Engine and calls native configurator API on GET/PUT',async()=>{
  const calls=[];
  const ui=vm.createContext({flowText:ru=>ru,
    project:()=>'proj-1',
    fetch:async(url,opt)=>{
      calls.push({url,opt});
      return {ok:true,status:200,json:async()=>({flow_id:'flow-1',mode:'server_balancer',modes:[{id:'server_balancer'}]})};
    }
  });
  vm.runInContext(readFileSync(join(__dirname,'configurator.js'),'utf8'),ui);
  const got=await ui.cfgApi('flow-1');
  assert.equal(got.mode,'server_balancer');
  assert.equal(got.modes.length,1);
  assert.equal(calls[0].url,'/api/v1/connection-units/flow-1/configurator');
  assert.equal(calls[0].opt.method,undefined);

  await ui.cfgApi('flow-1',{mode:'inject_hosts'});
  assert.equal(calls[1].url,'/api/v1/connection-units/flow-1/configurator');
  assert.equal(calls[1].opt.method,'PUT');
  assert.equal(calls[1].opt.body,JSON.stringify({mode:'inject_hosts'}));
});

test('fingerprint saves independently, restores on failure and can be reset',async()=>{
  const writes=[];
  const data={can_edit:true,modes:[{id:'inject_hosts',title:'A'}],mode:'inject_hosts',tcp_relays:{bridge:'r'},fingerprint:'chrome',fingerprints:['chrome','firefox','ios'],
    transit_service:{squad:'System',username:'axottle-cu-11111111-transit',inbounds:2,checked_at:'2026-01-01T10:00:00Z'}};
  function element(tag,text='',classes=''){
    return {tag,textContent:text,classes,children:[],dataset:{},
      append(...nodes){this.children.push(...nodes)},
      replaceChildren(){this.children=[]},
      setAttribute(){},
      addEventListener(event,fn){this[event]=fn}
    };
  }
  const ui=vm.createContext({flowText:ru=>ru,
    project:()=>'project',opsScope:()=>()=>true,element,
    fetch:async(url,opt)=>{
      if(opt.method==='PUT'){
        const patch=JSON.parse(opt.body);
        writes.push(patch);
        if(patch.fingerprint==='ios')return {ok:false,status:503,json:async()=>({error:'storage unavailable'})};
        Object.assign(data,patch);
      }
      return {ok:true,json:async()=>({...data})};
    }
  });
  vm.runInContext(readFileSync(join(__dirname,'configurator.js'),'utf8'),ui);
  const box=element('section');
  await ui.configuratorEditor(box,'flow');
  const shown=()=>box.children.some(e=>!e.hidden&&e.children.some(x=>x.textContent==='TCP-ретрансляторы'));
  assert.ok(!shown(),'legacy server payload cannot restore the obsolete form');
  const select=box.children.find(el=>el.tag==='label').children.find(el=>el.tag==='select');
  const feedback=box.children.at(-1);
  assert.ok(box.children.some(e=>!e.hidden&&e.children.some(x=>x.textContent===data.transit_service.username)));
  assert.equal(select.value,'chrome');
  const change=async(value)=>{
    select.value=value;
    select.change();
    await new Promise(resolve=>setImmediate(resolve));
    assert.equal(select.disabled,false);
  };
  await change('firefox');
  assert.ok(!shown(),'never duplicate the palette in settings');
  assert.equal(select.value,'firefox');
  await change('ios');
  assert.equal(select.value,'firefox');
  assert.equal(feedback.dataset.error,'true');
  await change('');
  assert.equal(select.value,'');
  assert.equal(data.mode,'inject_hosts');
  assert.deepEqual(writes,[{fingerprint:'firefox'},{fingerprint:'ios'},{fingerprint:''}]);
});

test('one click applies a whole preset, saving and deleting do not publish or reload',async()=>{
  const requests=[];
  let reloads=0;
  const data={can_edit:true,modes:[{id:'server_balancer',title:'Server'},{id:'inject_hosts',title:'Direct'}],mode:'server_balancer',fingerprint:'',presets:[],recommended:{
    mode:'inject_hosts',fingerprint:'firefox',
    balancer_settings:{strategy:{type:'leastPing'},
      pingConfig:{httpMethod:'HEAD',sampling:3,timeout:'5s',interval:'15s',destination:'https://test.example/path'}}
  }};
  function element(tag,text=''){
    return {tag,value:'',textContent:text,dataset:{},children:[],
      append(...children){this.children.push(...children)},
      replaceChildren(){this.children=[]},setAttribute(){},addEventListener(key,fn){this[key]=fn}
    };
  }
  const ui=vm.createContext({flowText:ru=>ru,
    project:()=>'project',opsScope:()=>()=>true,element,flowButton:text=>element('button',text),
    flowConfirm:async()=>true,window:{location:{reload(){reloads++}}},
    fetch:async(url,opt)=>{
      assert.equal(url,'/api/v1/connection-units/f/configurator');
      if(opt.method==='PUT'){
        const {preset:p}=JSON.parse(opt.body);
        requests.push(p);
        if(p.action==='least_ping')data.balancer_settings={strategy:{type:'leastPing'}};
        if(p.action==='create')data.presets.push({...data.recommended,name:p.name});
        if(p.action==='delete')data.presets=[];
        if(['recommend','apply'].includes(p.action))Object.assign(data,data.recommended);
      }
      return {ok:true,json:async()=>({...data})};
    }
  });
  vm.runInContext(readFileSync(join(__dirname,'configurator.js'),'utf8'),ui);
  const root=element('section');
  await ui.configuratorEditor(root,'f');
  const all=el=>[el,...el.children.flatMap(all)];
  const click=async key=>{
    const button=all(root).find(e=>e.dataset.preset===key);
    assert.ok(button && !button.disabled);
    button.click();
    await new Promise(resolve=>setImmediate(resolve));
  };
  const input=all(root).find(e=>e.tag==='input');
  input.value='  Мой набор  ';
  input.input();
  await click('create');
  assert.equal(reloads,0);
  assert.equal(input.value,'');
  assert.ok(all(root).some(n=>n.textContent.includes('leastPing')&&n.textContent.includes('15s')&&n.textContent.includes('firefox')));
  await click('least_ping');
  assert.equal(all(root).find(e=>e.dataset.preset==='least_ping').hidden,true);
  assert.deepEqual(requests.splice(1),[{action:'least_ping'}]);
  await click('apply');
  await click('update');
  await click('delete');
  assert.equal(reloads,2);
  await click('recommend');
  assert.equal(reloads,3);
  assert.deepEqual(requests,['create','apply','update','delete'].map(action=>({action,name:'Мой набор'})).concat({action:'recommend'}));
});

test('XHTTP PING defaults on and restores the previous selection when a save fails',async()=>{
  const data={can_edit:true,modes:[{id:'inject_hosts',title:'A'}],mode:'inject_hosts',fingerprint:'firefox',disable_xhttp_ping:false};
  const writes=[];
  function element(tag,text='',classes=''){
    return {tag,textContent:text,classes,children:[],dataset:{},
      append(...nodes){this.children.push(...nodes)},replaceChildren(){this.children=[]},
      setAttribute(){},addEventListener(event,fn){this[event]=fn}};
  }
  const ui=vm.createContext({flowText:ru=>ru,project:()=>'project',opsScope:()=>()=>true,element,
    fetch:async(url,opt)=>{
      if(opt.method==='PUT'){
        const patch=JSON.parse(opt.body);
        writes.push(patch);
        if(writes.length!==2) Object.assign(data,patch);
      }
      return {ok:true,json:async()=>({...data})};
    }});
  vm.runInContext(readFileSync(join(__dirname,'configurator.js'),'utf8'),ui);
  const box=element('section');
  await ui.configuratorEditor(box,'flow');
  const field=box.children.find(el=>el.classes.includes('axo-cfg-xhttp'));
  assert.equal(field.hidden,false);
  const select=field.children.find(el=>el.tag==='select');
  const change=async value=>{select.value=value;select.change();await new Promise(r=>setImmediate(r));};
  assert.equal(select.value,'on');
  await change('off');
  assert.equal(select.value,'off');
  await change('on');
  assert.equal(select.value,'off');
  assert.equal(box.children.at(-1).dataset.error,'true');
  await change('on');
  assert.equal(select.value,'on');
  assert.deepEqual(writes,[{disable_xhttp_ping:true},{disable_xhttp_ping:false},{disable_xhttp_ping:false}]);
});

test('the mobile XHTTP example saves the advertised reuse and keepalive values',()=>{
  let saved;
  const element=(tag,text='')=>({tag,text,children:[],
    set value(v){this.textValue=String(v)},get value(){return this.textValue??''},
    append(...items){this.children.push(...items)},
    addEventListener(event,fn){this[event]=fn}
  });
  const ui=vm.createContext({element,flowButton:text=>element('button',text)});
  vm.runInContext(readFileSync(join(__dirname,'configurator.js'),'utf8'),ui);
  const root=element('div');
  ui.transportEditor(root,data=>{saved=data.xhttp},assert.fail);
  const inputs=root.children.at(-2).children.map(label=>label.children[1]);
  const [example,,save]=root.children.at(-1).children;
  example.click();
  save.click();
  assert.equal(saved.hKeepAlivePeriod,30);
  assert.equal(saved.hMaxReusableSecs,'180-300');
  assert.equal(inputs.at(-1).placeholder,'30');
  assert.equal(inputs.at(-2).placeholder,'180-300');
});
