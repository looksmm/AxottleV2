// The JSON document is the editor model. Visual edits touch only the selected
// rule or pool; extension fields, DNS and transport settings survive round trips.
function xjRoute(doc) { return doc.routing ??= {}; }
function xjDirect(doc) {
  const exits=doc.outbounds??=[];
  let tag=exits.find(o=>o.protocol==='freedom' && o.tag)?.tag;
  if(!tag){tag='direct';while(exits.some(o=>o.tag===tag))tag+='-local';exits.push({tag,protocol:'freedom'});}
  return tag;
}
function xjInsert(doc,rules) {
  const list=xjRoute(doc).rules??=[];
  // Insert before a catch-all. Keep existing specific blocks and their priority.
  const catchAll=list.findIndex(r=>['tcp,udp','udp,tcp'].includes(r.network)&&
    Object.keys(r).every(k=>['type','network','outboundTag','balancerTag','ruleTag'].includes(k)));
  list.splice(catchAll<0?list.length:catchAll,0,...rules);
}
function xjTargets(doc) {
  const out=[['direct',flowText('DIRECT · с устройства','DIRECT · from device')]];
  const direct=(doc.outbounds||[]).find(o=>o.protocol==='freedom'&&o.tag)?.tag;
  if(!doc.remnawave?.injectHosts?.length||doc.remnawave.addVirtualHostAsOutbound)out.push(['out:proxy',flowText('Каскад точки · proxy','Host cascade · proxy')]);
  for(const o of doc.outbounds||[])if(o.tag&&o.tag!==direct&&!out.some(x=>x[0]==='out:'+o.tag))out.push(['out:'+o.tag,o.tag]);
  for(const b of doc.routing?.balancers||[])if(b.tag)out.push(['pool:'+b.tag,flowText('Пул · ','Pool · ')+b.tag]);
  return out;
}
function xjPool(doc,name,selectors,hostIDs){
  const tag=name.trim();
  if(!tag||!selectors.length&&!hostIDs.length)throw Error(flowText('Введите название пула и выберите хотя бы один выход.','Enter a pool name and select at least one outbound.'));
  if((doc.routing?.balancers||[]).some(b=>b.tag===tag))throw Error(flowText('Пул с таким именем уже есть.','This pool name is already in use.'));
  if(hostIDs.length){
    const rw=doc.remnawave??={},groups=rw.injectHosts??=[];
    if(!groups.length && rw.addVirtualHostAsOutbound===undefined)rw.addVirtualHostAsOutbound=true;
    let prefix='pool-'+tag+'-';
    const used=[...(doc.outbounds||[]).map(o=>o.tag),...groups.map(g=>g.tagPrefix)].filter(Boolean);
    // Xray selectors match by prefix. A unique namespace avoids pulling in another pool.
    if(used.some(s=>s.startsWith(prefix)||prefix.startsWith(s)))throw Error(flowText('Префикс выходов этого пула пересекается с существующим. Измените имя.','The outbound prefix overlaps with another pool. Choose a different name.'));
    groups.push({selector:{type:'uuids',values:hostIDs},selectFrom:'NOT_HIDDEN',tagPrefix:prefix});
    selectors=[...selectors,prefix];
  }
  (xjRoute(doc).balancers??=[]).push({tag,selector:selectors,strategy:{type:'random'}});
}
function xjTransit(doc,group,own){
  if(!group?.points?.length)throw Error(flowText('У пула нет опубликованных входов.','This pool has no published entries.'));
  const self=group.points.includes(own),others=group.points.filter(id=>id!==own);
  if(self&&doc.remnawave?.injectHosts?.length&&!doc.remnawave.addVirtualHostAsOutbound)throw Error(flowText('Этот шаблон исключает текущую точку из выходов. Для её использования включите remnawave.addVirtualHostAsOutbound в JSON.','This template excludes the current host. Enable remnawave.addVirtualHostAsOutbound in JSON to use it.'));
  if(!others.length)return {outboundTag:'proxy'};
  const tag='flow-'+group.id,prefix='pool-'+tag+'-';
  const old=doc.routing?.balancers?.find(b=>b.tag===tag);
  if(self&&[...(doc.remnawave?.injectHosts||[]).map(g=>g.tagPrefix||'proxy'),...(doc.outbounds||[]).map(o=>o.tag)].some(t=>t&&t!=='proxy'&&t.startsWith('proxy')) ||
      self&&doc.remnawave?.injectHosts?.some(g=>(g.tagPrefix||'proxy')==='proxy'))
    throw Error(flowText('Селектор proxy уже включает другие выходы. Укажите точные теги в JSON.','The proxy selector already includes other outbounds. Specify exact tags in JSON.'));
  if(old){
    const injection=doc.remnawave?.injectHosts?.find(x=>x.tagPrefix===prefix&&x.selectFrom==='NOT_HIDDEN'&&x.selector?.type==='uuids');
    if(!injection||!old.selector?.includes(prefix))throw Error(flowText('Этот тег пула уже используется в JSON.','This pool tag is already in use in JSON.'));
    injection.selector.values=others;old.selector=self?['proxy',prefix]:[prefix];
  }else xjPool(doc,tag,self?['proxy']:[],others);
  return {balancerTag:tag};
}
const xjButton=(parent,label,handler,kind='outline')=>{
  // Tabs and editable rule names are inline controls, not action buttons.
  const b = kind === 'xj-tab' || kind === 'xj-match xj-edit'
    ? element('button',label,'axo-focus-ring '+kind)
    : kind === 'icon' ? flowButton(label,'ghost','icon') : flowButton(label,kind);
  b.type='button';b.addEventListener('click',handler);parent.append(b);return b;
};
const xjSelect=(parent,label,entries)=>{
  const el=element('select','','xj-input');el.setAttribute('aria-label',label);
  for(const [value,title] of entries)el.add(new Option(title,value));parent.append(el);return el;
};
function xjField(parent,title) { const wrap=element('label','','xj-field');wrap.append(element('span',title));parent.append(wrap);return wrap; }
async function xjApi(path,body) {
  const opt={headers:{'X-Axottle-Project':project()},cache:'no-store'};
  if(body){opt.method='PUT';opt.headers['Content-Type']='application/json';opt.headers['X-Axottle-Action']='flow-tools';opt.body=JSON.stringify(body);}
  const slash=String(path).indexOf('/');
  const url=slash<0?'/api/v1/connection-units/'+encodeURIComponent(path)+'/xray-json':'/api/v1/connection-units/'+encodeURIComponent(path.slice(0,slash))+'/xray-json/'+path.slice(slash+1);
  const r=await fetch(url,opt),d=await r.json().catch(()=>({}));
  if(!r.ok){
    const reason={
      401:flowText('Войдите в панель заново.','Sign in again.'),
      403:flowText('Недостаточно прав для управления шаблонами.','You do not have permission to manage templates.'),
      404:flowText('Точка или шаблон не найдены.','Host or template not found.'),
      409:flowText('Данные изменились. Обновите шаблон.','The data changed. Refresh the template.')
    }[r.status];
    throw Error(reason||flowText(d?.error,'')||flowText('Панель вернула HTTP ','The panel returned HTTP ')+r.status+'.');
  }
  if(body&&d?.saved!==true)throw Error(flowText('Сохранение не подтверждено. Сверьте шаблон перед повтором.','Save not confirmed. Check the template before trying again.'));
  return d;
}
function mountPointJSON(flow) {
  const tabs=[...document.querySelectorAll('main [role=tab][aria-selected=true]')];
  const settings=tabs.find(t=>['Настройки','Settings'].includes(t.textContent.trim()));
  const nested=tabs.find(t=>t!==settings&&['Конфигурация','Configuration','Выдача подписки','Subscription delivery'].includes(t.textContent.trim()));
  if(!settings||!nested){document.querySelector('[data-ops-kind=xrayjson]')?.remove();return;}
  const tablist=nested.closest('[role=tablist]');
  if(!tablist)return;
  opsMount(tablist.parentElement,'xrayjson:'+flow,box=>{tablist.after(box);box.className='xj-card';void pointEditor(box,flow);});
}
async function pointEditor(box,flow){
  const live=opsScope(box),top=element('div','','xj-top'),heading=element('div','','xj-title'),title=element('h3','Xray JSON');
  const summary=element('p',flowText('Читаем шаблон точки…','Loading the host template…'),'xj-muted');
  heading.append(title,summary);top.append(heading);box.append(top);
  const controls=element('div','','xj-tools'),panel=element('div','','xj-panel'),feedback=element('p','','xj-feedback');
  feedback.setAttribute('role','status');top.append(controls);box.append(panel,feedback);
  let gen=0,point='',ed=null,doc=null,raw='',open=false,mode='rules',dirty=false,busy=false,hosts=null,groups=[],points=[],editing=-1,choicesRequest;
  const base=()=>flow+'/'+encodeURIComponent(point);
  const say=(s,bad=false)=>{feedback.textContent=s;feedback.dataset.error=String(bad);};
  const guarded=fn=>async event=>{if(busy||!live())return;try{await fn(event?.currentTarget||document.activeElement);}catch(e){if(live())say(e.message,true);}};
  const okayToLeave=trigger=>!dirty||flowConfirm(trigger,flowText('Сбросить правки','Discard changes'),flowText('Несохранённые изменения Xray JSON будут потеряны.','Unsaved Xray JSON changes will be lost.'),flowText('Сбросить','Discard'));
  const current=n=>live()&&gen===n;
  const name=id=>(id&&id===ed?.owned)?flowText('Свой шаблон','Custom template'):ed?.templates?.find(t=>t.uuid===id)?.name;
  function setDirty(){dirty=true;say(flowText('Есть несохранённые изменения.','You have unsaved changes.'));}
  function parseRaw(){
    if(mode!=='json')return;
    let value;
    try{value=JSON.parse(raw);}catch{throw Error(flowText('Проверьте синтаксис JSON.','Check the JSON syntax.'));}
    if(!value||Array.isArray(value)||typeof value!=='object')throw Error(flowText('Ожидается объект JSON.','Enter a JSON object.'));
    doc=value;
  }
  function draftChange(fn){
    try{const next=structuredClone(doc);fn(next);doc=next;raw=JSON.stringify(doc,null,2);setDirty();draw();}
    catch(e){say(e.message,true);}
  }
  async function load(id,source='',detailed=open,afterSave=null){
    const n=++gen;busy=true;panel.inert=true;controls.inert=true;
    try{
      const data=await xjApi(flow+'/'+encodeURIComponent(id)+(source?'?template='+encodeURIComponent(source):(detailed?'':'?summary=1')));
      if(!current(n))return;
      if(!data || typeof data!=='object' || Array.isArray(data) || (data.point?.id && data.point.id!==id) ||
        ((source||detailed)&&(!Array.isArray(data.templates)||!data.revision||!data.source||
          !data.document||Array.isArray(data.document)||typeof data.document!=='object'))){
        throw Error(flowText('Панель вернула неполный шаблон.','The panel returned an incomplete template.'));
      }
      if(afterSave){
        const expected=afterSave.mode==='edit'?data.owned:afterSave.template;
        const confirmed=afterSave.mode==='release'
          ? data.pinned==='inherit'&&data.actual===''
          : expected&&data.pinned===expected&&data.actual===expected;
        if(!confirmed||data.issue)throw Error(flowText(
          'Назначение шаблона не подтверждено. Сверьте данные перед повтором.',
          'Template assignment not confirmed. Check the data before trying again.'));
      }
      if(id!==point){hosts=null;groups=[];choicesRequest=null;}
      point=id;ed=data;doc=data.document||null;raw=doc?JSON.stringify(doc,null,2):'';dirty=false;editing=-1;
      say(ed.issue?flowText(ed.issue,'Check the template link in Remnawave.'):'',!!ed.issue);draw();
    }finally{if(current(n)){busy=false;panel.inert=false;controls.inert=false;}}
  }
  async function getChoices(){
    if(hosts)return;
    const id=point;
    if(!choicesRequest)choicesRequest=xjApi(base()+'?choices=hosts').then(d=>{
      if(live()&&point===id){hosts=(d.hosts||[]).filter(h=>h.id!==id);groups=d.groups||[];}
    }).finally(()=>{if(point===id)choicesRequest=null;});
    await choicesRequest;
  }
  async function save(intent){
    if(intent==='edit')parseRaw();
    const n=gen;
    const body={mode:intent,revision:ed.revision,template:ed.source};if(intent==='edit')body.document=doc;
    busy=true;panel.inert=true;controls.inert=true;say(flowText('Сохраняем в Remnawave…','Saving to Remnawave…'));
    try{
      await xjApi(base(),body);if(!current(n))return;
      await load(point,'',true,body);
      if(!live())return;
      say(intent==='release'
        ? flowText('Привязка снята. Точка наследует шаблон подписки.','Template unlinked. The host now uses the subscription template.')
        : flowText('Сохранено. Remnawave подтвердил привязку к точке.','Saved. Remnawave confirmed the host template.'));
    }finally{if(live()){busy=false;panel.inert=false;controls.inert=false;}}
  }
  function draw(){
    controls.replaceChildren();panel.replaceChildren();panel.hidden=!open;
    summary.textContent=(points.length===1?points[0].name+' · ':'')+(ed.actual?(name(ed.actual)||flowText('Назначенный шаблон','Assigned template')):flowText('По умолчанию','Default'))+(ed.pinned===ed.actual&&ed.pinned?flowText(' · закреплён',' · pinned'):'');
    if(points.length>1){
      const ps=xjSelect(controls,flowText('Точка','Host'),points.map(p=>[p.id,p.name]));ps.value=point;ps.onchange=guarded(async()=>{if(!await okayToLeave(ps)||!live()){ps.value=point;return;}try{await load(ps.value);}catch(e){ps.value=point;throw e;}});
    }
    const toggle=xjButton(controls,open?flowText('Свернуть','Collapse'):flowText('Настроить','Configure'),guarded(async()=>{
      if(!open&&!doc)await load(point,'',true);
      if(live()){open=!open;draw();}
    }));
    toggle.setAttribute('aria-expanded',String(open));
    toggle.dataset.xjToggle='';
    if(!open)return;
    const chooser=element('div','','xj-row');
    const select=xjSelect(xjField(chooser,flowText('Шаблон точки','Host template')),flowText('Шаблон точки','Host template'),ed.templates.map(t=>[t.uuid,name(t.uuid)]));select.value=ed.source;
    select.onchange=guarded(async()=>{if(!await okayToLeave(select)||!live()){select.value=ed.source;return;}try{await load(point,select.value);}catch(e){select.value=ed.source;throw e;}});
    xjButton(chooser,flowText('Обновить','Refresh'),guarded(async trigger=>{if(await okayToLeave(trigger)&&live())await load(point);})).dataset.xjRefresh='';
    if(ed.pinned&&ed.pinned!==ed.actual&&ed.pinned!=='inherit')chooser.append(element('p',flowText('Закреплён шаблон ','Pinned template · ')+(name(ed.pinned)||flowText('удалён из Remnawave','removed from Remnawave'))+'.','xj-muted'));
    panel.append(chooser);
    const tabs=element('div','','xj-tabs');panel.append(tabs);
    for(const [id,label] of [['rules',flowText('Правила','Rules')],['pools',flowText('Пулы','Pools')],['json','JSON']]){
      const b=xjButton(tabs,label,guarded(()=>{parseRaw();raw=JSON.stringify(doc,null,2);mode=id;draw();}),'xj-tab');
      b.setAttribute('aria-pressed',String(id===mode));b.dataset.xjTab=id;
    }
    if(mode==='json'){
      const input=element('textarea','','xj-input xj-code');input.value=raw;input.spellcheck=false;input.setAttribute('aria-label',flowText('Полный Xray JSON','Full Xray JSON'));
      input.oninput=()=>{raw=input.value;setDirty();refreshSave();};panel.append(input);
    }else if(mode==='rules'){drawRules();}else{drawPools();}
    const foot=element('div','','xj-foot'),note=element('span','','xj-muted');panel.append(foot);foot.append(note);
    if((ed.pinned&&ed.pinned!=='inherit')||ed.actual){
      const release=xjButton(foot,flowText('По умолчанию','Use default'),guarded(async trigger=>{
        const confirmed=await flowConfirm(trigger,
          flowText('Вернуть шаблон по умолчанию','Restore the default template'),
          flowText('Точка унаследует шаблон подписки.','The host will use the subscription template.')+
            (dirty?flowText(' Несохранённые изменения будут потеряны.',' Unsaved changes will be lost.'):''),
          flowText('Снять привязку','Unlink template'));
        if(confirmed&&live())await save('release');
      }));
      release.dataset.xjRelease='';
    }
    const commit=xjButton(foot,'',guarded(()=>save(dirty?'edit':'bind')),'primary');
    function refreshSave(){commit.textContent=dirty?flowText('Сохранить для точки','Save for this host'):flowText('Привязать шаблон','Link template');commit.disabled=!dirty && ed.pinned===ed.source && ed.actual===ed.source;
      note.textContent=dirty?flowText('Изменения сохранятся в копии для этой точки.','Changes will be saved in a copy for this host.'):flowText('Шаблон применяется при обновлении подписки.','The template takes effect on subscription refresh.');}
    refreshSave();
  }
  function drawRules(){
    const rules=doc.routing?.rules||[], list=element('div','','xj-list');panel.append(list);
    rules.forEach((rule,i)=>{
      const row=element('div','','xj-rule');
      const key=['domain','ip','protocol','network','port','inboundTag','ruleTag'].find(k=>rule[k]!=null);
      const full=key?[rule[key]].flat().join(', '):flowText('Условие в JSON','Condition in JSON');
      const simple=['domain','ip'].includes(key)&&Array.isArray(rule[key])&&Object.keys(rule).every(k=>['type','ruleTag','outboundTag','balancerTag',key].includes(k));
      const text=simple?xjButton(row,full,()=>{editing=i;draw();},'xj-match xj-edit'):element('span',full,'xj-match');
      text.title=simple?flowText('Редактировать правило · ','Edit rule · ')+full:full;if(!simple)row.append(text);
      row.append(element('span',rule.balancerTag?flowText('Пул · ','Pool · ')+rule.balancerTag:(rule.outboundTag||'—'),'xj-target'));
      for(const [icon,label,to] of [['↑',flowText('Поднять правило','Move rule up'),i-1],['↓',flowText('Опустить правило','Move rule down'),i+1],['×',flowText('Удалить правило','Delete rule'),-1]]){
        const b=xjButton(row,icon,()=>draftChange(d=>{editing=-1;const a=d.routing.rules;a.splice(i,1);if(icon!=='×')a.splice(to,0,rule);}), 'icon');
        b.setAttribute('aria-label',label+' '+(i+1));b.title=label;b.disabled=icon!=='×'&&(to<0||to>=rules.length);
      }
      list.append(row);
    });
    if(!rules.length)list.append(element('p',flowText('Правил пока нет.','No rules yet.'),'xj-muted'));
    const form=element('div','','xj-rule-form');panel.append(form);
    const kind=xjSelect(xjField(form,flowText('Условие','Condition')),flowText('Условие','Condition'),[['domain',flowText('Домены','Domains')],['ip','IP / CIDR']]);
    const val=element('input','','xj-input');val.placeholder='domain:example.org';xjField(form,flowText('Значения через запятую','Comma-separated values')).append(val);
    kind.onchange=()=>val.placeholder=kind.value==='domain'?'domain:example.org':'192.0.2.0/24';
    const target=xjSelect(xjField(form,flowText('Куда направлять','Destination')),flowText('Куда направлять','Destination'),xjTargets(doc));
    const attachGroups=()=>{if(target.isConnected)for(const g of groups)target.add(new Option(flowText('Транзитный пул · ','Transit pool · ')+g.name,'transit:'+g.id));};
    if(hosts)attachGroups();else void getChoices().then(attachGroups).catch(()=>{if(target.isConnected)say(flowText('Не удалось загрузить список транзитных пулов. Нажмите «Обновить».','Could not load transit pools. Select Refresh.'),true);});
    const old=rules[editing];
    if(old){kind.value=old.ip?'ip':'domain';val.value=old[kind.value].join(', ');
      const freedom=(doc.outbounds||[]).find(o=>o.protocol==='freedom'&&o.tag)?.tag;
      const key=old.balancerTag?'pool:'+old.balancerTag:old.outboundTag===freedom?'direct':'out:'+old.outboundTag;
      if(![...target.options].some(o=>o.value===key))target.add(new Option(old.outboundTag||old.balancerTag,key));target.value=key;}
    xjButton(form,old?flowText('Изменить','Update'):flowText('Добавить','Add'),()=>draftChange(d=>{const v=val.value.split(/[,\n]+/).map(x=>x.trim()).filter(Boolean);if(!v.length)throw Error(flowText('Введите домен или IP.','Enter a domain or IP address.'));
      const t=target.value;const field=t.startsWith('pool:')?'balancerTag':'outboundTag';const tag=t==='direct'?xjDirect(d):t.slice(t.indexOf(':')+1);
      const rule={type:'field',[kind.value]:v,...(t.startsWith('transit:')?xjTransit(d,groups.find(g=>g.id===tag),point):{[field]:tag})};
      if(old){if(old.ruleTag)rule.ruleTag=old.ruleTag;d.routing.rules[editing]=rule;editing=-1;}else xjInsert(d,[rule]);}));
    if(old)xjButton(form,flowText('Отмена','Cancel'),()=>{editing=-1;draw();},'ghost');
  }
  function drawPools(){
    const pools=doc.routing?.balancers||[];
    const list=element('div','','xj-list');panel.append(list);
    for(const b of pools){const row=element('div','','xj-rule');row.append(element('strong',b.tag),element('span',(b.selector||[]).join(', '),'xj-match'),element('span',b.strategy?.type||'random','xj-target'));list.append(row);}
    panel.append(element('p',flowText('Пул клиента выбирает выход из шаблона или доступную точку подписки. Серверный каскад настраивается на холсте.','The client pool selects an outbound from the template or a subscription host. Configure server routing on the canvas.'),'xj-muted'));
    const form=element('div','','xj-pool-form');panel.append(form);
    const input=element('input','','xj-input');input.placeholder='video';xjField(form,flowText('Название пула','Pool name')).append(input);
    const choices=element('div','','xj-choices'),hostBox=element('div','','xj-choices');form.append(choices,hostBox);
    const pick=(parent,text,id)=>{const label=element('label','','xj-option'),check=element('input','',nativeButtonTheme.checkbox+' axo-panel-check');check.type='checkbox';check.value=id;label.append(check,document.createTextNode(text));parent.append(label);};
    const selectors=new Set((doc.outbounds||[]).filter(o=>o.tag && !['freedom','blackhole','loopback'].includes(o.protocol)).map(o=>o.tag));
    if(xjTargets(doc).some(t=>t[0]==='out:proxy'))selectors.add('proxy');
    for(const g of doc.remnawave?.injectHosts||[])if(g.tagPrefix)selectors.add(g.tagPrefix);
    for(const tag of selectors)pick(choices,flowText('Выход · ','Outbound · ')+tag,tag);
    const showHosts=()=>{hostBox.replaceChildren();if(!hosts.length){hostBox.append(element('span',flowText('Других открытых точек нет.','No other hosts are available.'),'xj-muted'));return;}
      const search=element('input','','xj-input');search.type='search';search.placeholder=flowText('Найти точку','Find host');search.setAttribute('aria-label',flowText('Найти точку подписки','Find subscription host'));hostBox.append(search);
      for(const h of hosts)pick(hostBox,h.name,h.id);
      search.oninput=()=>{const q=search.value.trim().toLowerCase();for(const el of hostBox.querySelectorAll('label'))el.hidden=!el.textContent.toLowerCase().includes(q);};};
    if(hosts)showHosts();else xjButton(hostBox,flowText('Выбрать точки подписки','Choose subscription hosts'),guarded(async()=>{const n=gen;await getChoices();if(current(n)&&hostBox.isConnected)showHosts();}));
    const selected=box=>[...box.querySelectorAll('input:checked')].map(i=>i.value);
    xjButton(form,flowText('Добавить пул','Add pool'),()=>draftChange(d=>xjPool(d,input.value,selected(choices),selected(hostBox))));
  }
  async function start(){
    try{
      const d=await xjApi(flow);if(!live())return;
      if(!Array.isArray(d?.points)||d.points.some(p=>!p||typeof p.id!=='string'||!p.id))throw Error(flowText('Панель вернула некорректный список точек.','The panel returned an invalid host list.'));
      points=d.points;controls.replaceChildren();panel.replaceChildren();say('');
      if(!points.length){summary.textContent=flowText('После публикации Flow здесь появятся его точки подписки.','Subscription hosts appear here once this flow is published.');return;}
      await load(points[0].id);
    }catch(e){if(live()){summary.textContent=e.message;controls.replaceChildren();xjButton(controls,flowText('Обновить','Refresh'),start);}}
  }
  await start();
}
