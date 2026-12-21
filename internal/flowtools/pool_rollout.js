// Saving an editor updates only the pool. Publication is an explicit, reviewed action.
function poolFlowLabel(state) {
  const labels = {
    ready:flowText('Есть изменения пула','Pool changes ready'),
    current:flowText('Уже обновлён','Up to date'),
    draft:flowText('Есть отдельные изменения в редакторе','Separate edits in the editor'),
    unpublished:flowText('Ещё не опубликован','Not published yet'),
    pending:flowText('Не завершена предыдущая операция','Previous operation pending'),
    other_pool:flowText('Изменён ещё один пул. Проверьте план отдельно.','Another pool changed. Review the plan separately.'),
    invalid:flowText('Ошибка сборки. Проверьте план отдельно.','Build failed. Review the plan separately.')
  };
  return Object.hasOwn(labels,state) ? labels[state] : flowText('Требуется проверка в редакторе','Review in the editor');
}
function poolRowsReady(doc){
  return doc.can_apply === true ? doc.flows.filter(f=>f.state==='ready'&&f.update?.pool_id===doc.pool_id &&
    f.update?.digest && f.update.active_version_id) : [];
}
async function publishPoolRows(doc,live,report,write=opsWrite){
  let applied=0,stopped=false;
  for(const row of poolRowsReady(doc)){
    if(!live()||stopped)break;
    const path='connection-units/'+encodeURIComponent(row.id);
    report(row,flowText('Проверяем план…','Checking plan…'));
    try{
      const p=await write(path+'/compile','POST',{});
      if(!live())break;
      if(p.bundle_id!==row.id||p.pool_versions?.[doc.pool_id]!==row.update.digest){
        report(row,flowText('Пул изменился. Обновите список.','Pool changed. Refresh the list.'));stopped=true;break;
      }
      if(p.status!=='compiled'||!p.id||!p.revision||p.issues?.length){
        const issue=p.issues?.find(i=>i.severity==='error')||p.issues?.[0];
        const detail=flowText(issue?.message,issue?.code)||flowText('проверьте план в редакторе','review the plan in the editor');
        report(row,flowText('Пропущен · ','Skipped · ')+detail);
        continue;
      }
      report(row,flowText('Применяем…','Applying…'));
      const result=await write(path+'/apply','POST',{expected_compile_plan_id:p.id,expected_compile_revision:p.revision,pool_update:row.update});
      if(result.status!=='applied'||!result.apply_version_id)throw Error(flowText('Панель не подтвердила публикацию.','The panel did not confirm publication.'));
      applied++;report(row,flowText('Применён · версия ','Applied · version ')+result.version_number);
    }catch(error){
      // Unknown completion could leave shared profiles in reconciliation.
      report(row,flowText(error.message||'Проверьте результат в редакторе.','Check the result in the editor.'));stopped=true;
    }
  }
  return {applied,stopped};
}

const poolReview={key:'',seq:0,timer:null,manual:''};
// The native editor also autosaves while blocks are dragged. Refresh the
// counter silently for those writes, and open the list on explicit Save.
if(typeof document!=='undefined'&&(typeof document==='undefined'||document.querySelector?.('meta[name="axottle-studio"]')?.content!=='source'))document.addEventListener('click',event=>{
  if (document.querySelector?.('meta[name="axottle-studio"]')) return;
  const save=event.target.closest?.('main button');
  if(!save||save.closest('dialog,[role=dialog]')||!isTransitPoolView()||!/^Сохранить(?: пул| изменения)?$|^Save(?: pool| changes)?$/i.test(save.textContent.trim()))return;
  poolReview.manual=poolReview.key;
  clearTimeout(poolReview.expire);
  poolReview.expire=setTimeout(()=>{poolReview.manual='';},2500);
},true);
function mountPoolRollout(id){
  const key=id?project()+'/'+id:'';
  const previous=document.querySelector('[data-pool-rollout]');
  if(previous&&previous.dataset.poolRollout!==key)previous.remove();
  if(!id){poolReview.key=poolReview.manual='';return;}
  const top=findPoolTopBar();
  if(!top||top.bar.querySelector('[data-pool-rollout]'))return;
  poolReview.key=key;
  const btn=flowButton(flowText('Связанные Flow','Linked flows'),'outline');
  btn.dataset.poolRollout=key;
  btn.onclick=()=>loadPoolReview(id,btn,true);
  top.bar.append(btn);
  void loadPoolReview(id,btn,false);
}

async function loadPoolReview(id,btn,open){
  if(open&&document.querySelector('dialog[open]'))return;
  const seq=++poolReview.seq,key=btn.dataset.poolRollout;
  const live=()=>btn.isConnected&&poolReview.key===key&&key===project()+'/'+id&&seq===poolReview.seq;
  if(!live())return;
  let ui;
  if(open){
    ui=flowDialog(flowText('Связанные Flow','Linked flows'),btn);
    ui.dialog.dataset.poolReview=id;
    ui.status=element('p',flowText('Проверяем опубликованные версии…','Checking published versions…'),'axo-transit-status');
    ui.status.setAttribute('role','status');ui.dialog.append(ui.status);
    ui.actions=element('div','','axo-transit-actions');
    ui.refresh=flowButton(flowText('Обновить список','Refresh list'));
    ui.refresh.dataset.poolRefresh='';
    ui.refresh.onclick=()=>{
      if(!ui.dialog.open||ui.refresh.disabled)return;
      ui.dialog.close();
      if(btn.isConnected)void loadPoolReview(id,btn,true);
    };
    ui.actions.append(ui.refresh);
  }
  try{
    const doc=await api('/api/v1/node-groups/'+encodeURIComponent(id)+'/rollout');
    if(!live())return;
    if(doc?.pool_id!==id||!Array.isArray(doc.flows)||doc.flows.some(f=>!f?.id))throw Error();
    const ready=poolRowsReady(doc);
    btn.className=flowButtonClasses(ready.length?'primary':'outline','sm');
    btn.textContent=ready.length?flowText('Обновить Flow · ','Update flows · ')+ready.length:flowText('Связанные Flow · ','Linked flows · ')+doc.flows.length;
    if(!ui||!ui.dialog.open)return;
    const {dialog,close,status,actions,refresh}=ui;
    const rows=new Map(),list=element('div','','axo-transit-list');
    for(const row of doc.flows){
      const line=element('div','','axo-transit-row-top');
      const name=element('a',row.name||row.id,'axo-transit-row-title');
      name.href='/new/connection-units/'+encodeURIComponent(row.id);
      const detail=element('span',poolFlowLabel(row.state),'axo-transit-status');
      line.append(name,detail);list.append(line);rows.set(row,detail);
    }
    status.textContent=!doc.flows.length?flowText('Этот пул пока не используется.','This pool is not in use yet.'):doc.can_apply!==true?flowText('Для публикации нужно право применения Flow.','You need permission to apply flows to publish these changes.'):
      ready.length?flowText('Будут проверены ','Flows to check · ')+ready.length+flowText(' из ',' of ')+doc.flows.length+flowText(' Flow. Применяется сохранённая версия пула. Возможны краткие переподключения клиентов.','. The saved pool version will be applied. Clients may reconnect briefly.'):flowText('Нет Flow для группового применения.','No flows are eligible for a batch update.');
    dialog.append(list,actions);
    if(ready.length){
      const apply=flowButton(flowText('Применить ко всем','Apply to all'),'primary');
      apply.dataset.poolApply='';
      actions.prepend(apply);
      let busy=false;
      dialog.addEventListener('cancel',e=>{if(busy)e.preventDefault();});
      apply.onclick=async()=>{
        if(busy||!live()||!dialog.open)return;
        busy=true;close.disabled=refresh.disabled=true;flowBusy(apply,true);
        const result=await publishPoolRows(doc,()=>live()&&dialog.open,(row,msg)=>{rows.get(row).textContent=msg;});
        busy=false;close.disabled=refresh.disabled=false;apply.remove();
        status.textContent=flowText('Применено ','Applied ')+result.applied+flowText(' из ',' of ')+ready.length+'. '+(result.stopped?flowText('Обновление остановлено. Сверьте результат и обновите список.','Update stopped. Check the result and refresh the list.'):'');
        if(live())void loadPoolReview(id,btn,false);
      };
    }
  }catch(e){
    if(!live())return;
    btn.textContent=flowText('Проверить связанные Flow','Check linked flows');
    btn.className=flowButtonClasses('outline','sm');
    if(ui?.dialog.open){
      ui.status.dataset.state='error';
      ui.status.textContent=e.message||flowText('Не удалось получить список Flow.','Could not load linked flows.');
      ui.dialog.append(ui.actions);
    }
  }
}

function poolSaveNotification(input,init){
  const method=(init.method||input?.method||'GET').toUpperCase();
  if(!['POST','PATCH','PUT','DELETE'].includes(method)||!isTransitPoolView())return;
  const u=new URL(typeof input==='string'||input instanceof URL?input:input.url,location.href);
  const id=u.pathname.match(/^\/api\/v1\/node-groups\/([\w-]+)(?:\/graph|\/members(?:\/[\w-]+)?)?$/)?.[1];
  if(!id||u.origin!==location.origin||id!==location.pathname.match(flowPath)?.[1])return;
  const key=project()+'/'+id,manual=key===poolReview.manual;
  return result=>{
    if(!result.ok||poolReview.key!==key)return;
    clearTimeout(poolReview.timer);
    poolReview.timer=setTimeout(()=>{
      const btn=poolReview.button || document.querySelector('[data-pool-rollout]');
      if(!btn||btn.dataset.poolRollout!==key||document.querySelector('dialog[open]'))return;
      poolReview.manual='';
      void loadPoolReview(id,btn,manual);
    },450);
  };
}
