// The Engine owns the canvas and its edge actions. Extend only the mounted menu.
const flowPath = /^\/new\/connection-units\/([\w-]+)\/?$/;
function flowText(ru,en) {
  return typeof document!=='undefined' && /^en(?:-|$)/i.test(document.documentElement?.lang||'') ? en : ru;
}
const project = () => sessionStorage.getItem('axo.workspace') || '';
const element = (tag, text, classes = '') => {
  const el = document.createElement(tag);
  el.textContent = text;
  if (tag === 'select' || tag === 'textarea' || (tag === 'input' && classes === 'xj-input')) {
    const field = tag === 'textarea' ? nativeButtonTheme.textarea : nativeButtonTheme.input;
    classes = [classes, nativeButtonTheme.field, field, tag === 'select' ? 'axo-panel-select' : ''].join(' ').trim();
  }
  el.className = classes;
  return el;
};
// The React Button and canvas actions share the same size, color and focus tokens.
function flowButtonClasses(variant, size) {
  return [nativeButtonTheme.base,nativeButtonTheme.variants[variant],nativeButtonTheme.sizes[size]].join(' ');
}
function flowButton(title,variant='outline',size='sm') {
  const b=element('button',title,flowButtonClasses(variant,size));
  b.dataset.flowButton = '';
  b.type='button';
  return b;
}
function flowBusy(button,busy) {
  button.disabled=busy;button.toggleAttribute('data-flow-pending',busy);
  if(busy)button.setAttribute('aria-busy','true');else button.removeAttribute('aria-busy');
}
function flowDialog(title,trigger) {
  const dialog=element('dialog','','axo-transit');
  const head=element('div','','axo-transit-head'),heading=element('h2',title);
  const close=flowButton('×','ghost','icon');
  close.type='button';close.setAttribute('aria-label',flowText('Закрыть','Close'));
  dialog.setAttribute('aria-label',title);
  head.append(heading,close);dialog.append(head);(trigger.closest('[data-axo-new]')||document.body).append(dialog);
  trigger.setAttribute('aria-haspopup','dialog');trigger.setAttribute('aria-expanded','true');
  // Let the browser handle the native modal, not the editor behind it.
  dialog.addEventListener('keydown',e=>{
    if(e.key==='Escape'||e.key==='Tab')e.stopPropagation();
  });
  dialog.addEventListener('close',()=>{
    dialog.remove();
    if(!document.querySelector('dialog[open]'))trigger.setAttribute('aria-expanded','false');
    requestAnimationFrame(()=>{if(trigger.isConnected&&!document.querySelector('dialog[open]'))trigger.focus();});
  },{once:true});
  close.onclick=()=>dialog.close();
  dialog.showModal();
  return {dialog,close};
}
// All destructive actions in the standalone Flow tools use the same dialog
// as their parent screen. Close, Escape and stale project state all cancel.
function flowConfirm(trigger,title,message,action,danger=true) {
  const live=opsScope(trigger);
  if(!live())return Promise.resolve(false);
  const {dialog}=flowDialog(title,trigger);
  dialog.classList.add('axo-confirm');
  const text=element('p',message,'axo-transit-status');
  const actions=element('div','','axo-confirm-actions');
  const cancel=flowButton(flowText('Отмена','Cancel'),'outline','md');
  const accept=flowButton(action,danger?'danger':'primary','md');
  cancel.dataset.flowCancel=accept.dataset.flowAccept='';
  actions.append(cancel,accept);
  dialog.append(text,actions);
  cancel.onclick=()=>dialog.close();
  accept.onclick=()=>dialog.close('confirmed');
  cancel.focus();
  return new Promise(resolve=>dialog.addEventListener('close',()=>{
    resolve(dialog.returnValue==='confirmed'&&live());
  },{once:true}));
}
const errors = {
  source_not_enrolled: 'Для исходной ноды ещё не настроен замер.',
  source_unreachable: 'Не удалось связаться с исходной нодой.',
  target_not_enrolled: 'Адрес выхода изменился или ещё не разрешён на исходной ноде.',
  tcp_unreachable: 'TCP-соединение не установлено.',
  tls_unreachable: 'Истекло время ожидания TLS.',
  certificate: 'Сертификат не прошёл проверку.',
  tls: 'Не удалось согласовать TLS.'
};
async function api(path, body) {
  const options = {headers: {'X-Axottle-Project': project()}, cache: 'no-store'};
  if (body !== undefined) {
    options.method = 'POST';
    Object.assign(options.headers, {'Content-Type': 'application/json', 'X-Axottle-Action': 'flow-tools'});
    options.body = JSON.stringify(body);
  }
  const resp = await fetch(path, options);
  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) throw Error(errors[data.error] || ({
    401:flowText('Войдите в панель заново.','Sign in again.'),403:flowText('Недостаточно прав.','Insufficient permissions.'),404:flowText('Связь изменилась. Откройте её заново.','The connection changed. Open it again.'),
    422:flowText('Выберите две разные ноды этого соединения.','Choose two different nodes for this connection.'),429:flowText('Уже выполняются другие замеры.','Other checks are in progress.')
  })[resp.status] || flowText('Не удалось получить ответ панели.','Could not get a response from the panel.'));
  return data;
}
function picker(box, label, rows) {
  if(rows.length===1){
    const value=element('div',label+' · '+rows[0][1],'text-[12px] text-[var(--axo-text-muted)]');
    value.value=rows[0][0];box.append(value);return value;
  }
  const wrap = element('label',label,'grid gap-1 text-[12px] text-[var(--axo-text-muted)]');
  const select = element('select','','xj-select');
  for (const [id,name] of rows) select.add(new Option(name,id));
  wrap.append(select);box.append(wrap);return select;
}
const ms = value => new Intl.NumberFormat('ru', {maximumFractionDigits:2}).format(value)+' мс';
async function openProbe(menu, button, flow, edge) {
  const existing = menu.querySelector('[data-flow-tools-form]');
  if (existing) {existing.remove();button.setAttribute('aria-expanded','false');return;}
  const box = element('div','','grid gap-2 px-2.5 py-2 text-[12px] text-[var(--axo-text)]');
  box.dataset.flowToolsForm = '';
  for (const event of ['pointerdown','click','keydown']) box.addEventListener(event,e=>{if(e.key!=='Escape')e.stopPropagation();});
  const status=element('div','Загрузка нод…','text-[12px] text-[var(--axo-text-muted)]');
  status.setAttribute('role','status');box.append(status);button.after(box);button.setAttribute('aria-expanded','true');
  const path='/api/v1/flow-tools/links/'+encodeURIComponent(flow)+'/'+encodeURIComponent(edge);
  try {
    const {sources,targets}=await api(path);
    if (!box.isConnected) return;
    if (!sources.length || !targets.length) {status.textContent='У этой связи нет двух нод с настроенным портом.';return;}
    status.remove();
    const pairs = list => list.map(n=>[n.id,n.name]);
    const source=picker(box,'Откуда',pairs(sources));
    const target=picker(box,'Куда',pairs(targets));
    const mode=picker(box,'Проверка',[['tcp','TCP · соединение'],['tls','TLS · рукопожатие']]);
    const run=element('button','Измерить',button.className);
    run.type='button';box.append(run,status);status.textContent='';
    run.onclick=async()=>{
      run.disabled=true;source.disabled=target.disabled=mode.disabled=true;status.textContent='Выполняется замер…';
      try {
        const {result,address}=await api(path,{source:source.value,target:target.value,mode:mode.value});
        const lines=[];
        if (typeof result.tcp_ms==='number') lines.push('TCP '+ms(result.tcp_ms));
        if (typeof result.tls_ms==='number') lines.push('TLS '+ms(result.tls_ms));
        if (result.error) lines.push(errors[result.error]||'Замер не выполнен.');
        status.textContent=lines.join(' · ');status.title=address;
      } catch(e) {status.textContent=e.message;} finally {run.disabled=source.disabled=target.disabled=mode.disabled=false;}
    };
  } catch(e) {status.textContent=e.message;}
}
let lastEdge;
function track(e){
  const g=e.target.closest?.('.react-flow__edge[data-id]');
  if(g) lastEdge={id:g.dataset.id,canvas:g.closest('.react-flow'),url:location.pathname};
}
if(typeof document==='undefined'||document.querySelector?.('meta[name="axottle-studio"]')?.content!=='source'){document.addEventListener('pointerover',track,true);}
if(typeof document==='undefined'||document.querySelector?.('meta[name="axottle-studio"]')?.content!=='source'){document.addEventListener('focusin',track,true);}
function addEdgeAction(menu){
  const flow=location.pathname.match(flowPath)?.[1];
  if(!flowLinksEnabled || !flow || !lastEdge || lastEdge.url!==location.pathname || !lastEdge.canvas?.contains(menu)) return;
  if(menu.querySelector('[data-flow-tools-action]'))return;
  const native=[...menu.children].filter(e=>e.tagName==='BUTTON');
  if(!native.length)return;
  const edge=lastEdge.id;
  const action=element('button','Проверить пинг',native[0].className);
  action.style.color='var(--axo-text)';action.type='button';action.dataset.flowToolsAction=edge;action.setAttribute('aria-expanded','false');
  action.onclick=e=>{e.stopPropagation();openProbe(menu,action,flow,edge);};native.at(-1).before(action);
  const ipv6=element('button','Каскад по IPv6',action.className);
  ipv6.type='button';ipv6.style.color=action.style.color;ipv6.dataset.flowIpv6=edge;
  ipv6.onclick=e=>{e.stopPropagation();openTransitEditor(ipv6,flow,edge);};action.after(ipv6);
}
// Engine chrome includes a static project link. Only canonical repository home
// links are changed; third-party links and links to specific issues stay intact.
function repositoryLink(link){
  if(link.origin!=='https://github.com'||link.pathname.replace(/\/$/,'').toLowerCase()!=='/axottle/axottle')return;
  if(link.closest('article,[contenteditable=true],.prose'))return;
  link.href='https://github.com/looksmm/AxottleV2';
  for(const node of link.childNodes){
    if(node.nodeType===Node.TEXT_NODE&&node.textContent.trim().toLowerCase()==='axottle/axottle')node.textContent='looksmm/AxottleV2';
  }
}
// Engine v2.0.5 has no translation for node-side REALITY errors. Its issue
// card exposes the structured result under details > dl even when collapsed.
function nodeRealityCopy(fields) {
  if(fields.code!=='flow.node_reality_check_failed')return;
  let p;
  try {p=JSON.parse(fields.params);} catch {return;}
  if(!p || typeof p.message!=='string' || !p.message || typeof p.target!=='string')return;
  const place=[p.node_name,p.server_name,p.target,p.fingerprint].filter(Boolean).join(' · ');
  let action='Проверьте параметры REALITY и пересоберите план.';
  if(p.status==='listener_missing')action='Проверьте адрес и порт входа в активном профиле ноды и пересоберите план.';
  if(p.status==='node_check_required')action='Пересоберите план, чтобы получить результат от агента.';
  if(p.status==='agent_unavailable'||p.status==='node_timeout')action='Проверьте связь с агентом и пересоберите план.';
  const original=p.configured_target && p.configured_target!==p.target?' В графе указан '+p.configured_target+'.':'';
  return ['Не удалось проверить цель REALITY на ноде',place+' — '+p.message+original,action];
}
const realityLabels=new WeakMap();
function describeNodeIssue(list) {
  const details=list.parentElement, card=details?.parentElement;
  if(!card?.matches('div.min-w-0') || card.lastElementChild!==details)return;
  const [title,description,action]=card.children;
  if(!action?.matches('div') || !action.firstElementChild?.matches('span'))return;
  // Keep the native button, details, and React text nodes intact. If React
  // reuses the card for another error, restore only text that we replaced.
  const nodes=[title.firstChild,description.firstChild,action.lastChild];
  if(nodes.some(n=>n?.nodeType!==Node.TEXT_NODE))return;
  const fields=Object.fromEntries([...list.querySelectorAll('dt')].map(dt=>[dt.textContent.trim(),dt.nextElementSibling?.textContent]));
  const copy=fields.code==='flow.client_geo_selector'
    ? ['Правило требует геобазу',fields.message || 'Клиенты получают конфигурации без геофайлов.','Укажите явные домены или подсети в условии маршрута и пересоберите план.']
    : fields.code==='flow.entry_transport'
    ? ['Не удалось собрать выбранный протокол',fields.message || 'Проверьте транспорт и защиту входа.','Исправьте настройки блока и пересоберите план.']
    : fields.code==='flow.relay_path'
    ? ['Проверьте TCP-ретранслятор',fields.message,'Откройте блок, проверьте пару и связи от шлюза до входа. Затем пересоберите план.']
    : fields.code==='flow.node_role'
    ? ['Проверьте роль ноды',fields.message,'Проверьте назначение блока или измените роль в разделе «Безопасность → Готовность».']
    : fields.code==='flow.site_moved'
    ? ['Домен сайта изменился',fields.message,'Проверьте новое имя в плане. Сохранённые настройки внутренней точки пока содержат прежнее имя.']
    : fields.code==='flow.entry_port_conflict'
    ? ['Вход несовместим с действующим профилем',fields.message,'Откройте блок входа, проверьте транспорт и защиту, затем пересоберите план.']
    : fields.code==='flow.profile_conflict'
    ? ['Не удалось подтвердить профиль ноды',fields.message,'Проверьте назначение ноды и активные входы в Remnawave. Сохраните используемые профили.']
    : fields.code==='flow.first_entry'
    ? ['Первое подключение ноды',fields.message,'Проверьте замену тестового входа. Порты переключатся только при применении.']
    : fields.code==='flow.first_entry_conflict'
    ? ['Проверьте стартовый профиль и SelfSteal',fields.message,'Сверьте назначения на ноде и пересоберите план.']
    : fields.code==='flow.selfsteal_missing'
    ? ['SelfSteal не подтверждён',fields.message || 'Для входа REALITY выбран собственный домен ноды.','Установите шаблон в разделе SelfSteal или проверьте привязку своего сайта. Затем пересоберите план.']
    : fields.code==='flow.cascade_ipv6_unavailable'
    ? ['IPv6 для каскада недоступен',fields.message || 'Для выбранного маршрута нужен публичный IPv6 на обеих нодах.','Обновите адреса в карточке ноды и пересоберите план.']
    : nodeRealityCopy(fields);
  observer.observe(list,{childList:true,subtree:true,characterData:true});
  if(!copy && !realityLabels.has(nodes[0]))return;
  nodes.forEach((n,i)=>{
    const saved=realityLabels.get(n);
    const original=saved?.value===n.data?saved.original:n.data;
    const value=copy?.[i]??original;
    if(n.data!==value)n.data=value;
    if(copy)realityLabels.set(n,{original,value});
    else realityLabels.delete(n);
  });
}
function visit(root){
  if(!(root instanceof Element)||!root.isConnected)return;
  const onFlow=flowPath.test(location.pathname);
  if(onFlow){
    if(root.matches('.axo-edge-menu'))addEdgeAction(root);
    if(root.childElementCount)root.querySelectorAll('.axo-edge-menu').forEach(addEdgeAction);
    if(root.matches('details > dl'))describeNodeIssue(root);
    if(root.childElementCount)root.querySelectorAll('details > dl').forEach(describeNodeIssue);
  }
  if(root.tagName==='A'&&root.hasAttribute('href')) repositoryLink(root);
  if(root.childElementCount)root.querySelectorAll('a[href]').forEach(repositoryLink);
}
const pendingNodes=new Set(),pendingLinks=new Set();
let canvasFrame=0;
function flushCanvasObserver(){
  canvasFrame=0;
  for(const link of pendingLinks){if(link.isConnected)repositoryLink(link);}
  pendingLinks.clear();
  // React may add a complete subtree and mutate it in the same commit.
  // Visit the outermost connected roots only.
  for(const node of pendingNodes){
    let parent=node.parentElement;
    while(parent&&!pendingNodes.has(parent))parent=parent.parentElement;
    if(!parent)visit(node);
  }
  pendingNodes.clear();
}
const observer=new MutationObserver(records=>{
  if(typeof opsSchedule==='function')opsSchedule();
  if(typeof scheduleDiagnostics==='function')scheduleDiagnostics();
  for(const record of records){
    if(record.type==='attributes'){
      if(record.target.tagName==='A'&&record.target.hasAttribute('href'))pendingLinks.add(record.target);
    }else{
      const target=record.type==='characterData'?record.target.parentElement:record.target;
      if(target?.tagName==='DD'||target?.tagName==='DL'){
        const list=target.closest('details > dl');
        if(list)pendingNodes.add(list);
      }
      for(const node of record.addedNodes)if(node instanceof Element)pendingNodes.add(node);
    }
  }
  if(!canvasFrame&&(pendingNodes.size||pendingLinks.size)){
    canvasFrame=requestAnimationFrame(flushCanvasObserver);
  }
});


if(typeof document==='undefined'||document.querySelector?.('meta[name="axottle-studio"]')?.content!=='source'){observer.observe(document.body,{childList:true,subtree:true,attributes:true,attributeFilter:['href','aria-selected']});visit(document.body);}
