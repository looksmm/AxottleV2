// Saving an editor updates only the pool. Publication is an explicit, reviewed action.
const poolFlowStates={
  ready:'Есть изменения пула',current:'Уже обновлён',draft:'Есть отдельные изменения в редакторе',
  unpublished:'Ещё не опубликован',pending:'Не завершена предыдущая операция',
  other_pool:'Изменён ещё один пул. Проверьте план отдельно.',
  invalid:'Ошибка сборки. Проверьте план отдельно.',review:'Требуется проверка в редакторе'
};
function poolRowsReady(doc){
  return doc.can_apply ? doc.flows.filter(f=>f.state==='ready'&&f.update?.pool_id===doc.pool_id) : [];
}
async function publishPoolRows(doc,live,report,write=opsWrite){
  let applied=0,stopped=false;
  for(const row of poolRowsReady(doc)){
    if(!live()||stopped)break;
    const path='connection-units/'+encodeURIComponent(row.id);
    report(row,'Проверяем план…');
    try{
      const p=await write(path+'/compile','POST',{});
      if(!live())break;
      if(p.bundle_id!==row.id||p.pool_versions?.[doc.pool_id]!==row.update.digest){
        report(row,'Пул изменился. Обновите список.');stopped=true;break;
      }
      if(p.status!=='compiled'||!p.id||!p.revision||p.issues?.length){
        const issue=p.issues?.find(i=>i.severity==='error')||p.issues?.[0];
        report(row,'Пропущен · '+(issue?.message||issue?.code||'проверьте план в редакторе'));
        continue;
      }
      report(row,'Применяем…');
      const result=await write(path+'/apply','POST',{expected_compile_plan_id:p.id,expected_compile_revision:p.revision,pool_update:row.update});
      if(result.status!=='applied'||!result.apply_version_id)throw Error('Панель не подтвердила публикацию.');
      applied++;report(row,'Применён · версия '+result.version_number);
    }catch(error){
      // Unknown completion could leave shared profiles in reconciliation.
      report(row,error.message||'Проверьте результат в редакторе.');stopped=true;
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
  const btn=flowButton('Связанные Flow','outline');
  btn.dataset.poolRollout=key;
  btn.onclick=()=>loadPoolReview(id,btn,true);
  top.bar.append(btn);
  void loadPoolReview(id,btn,false);
}

async function loadPoolReview(id,btn,open){
  const seq=++poolReview.seq,key=btn.dataset.poolRollout;
  const live=()=>btn.isConnected&&poolReview.key===key&&key===project()+'/'+id&&seq===poolReview.seq;
  let ui;
  if(open){
    if(document.querySelector('dialog[open]'))return;
    ui=flowDialog('Связанные Flow',btn);
    ui.dialog.dataset.poolReview=id;
    ui.status=element('p','Проверяем опубликованные версии…','axo-transit-status');
    ui.status.setAttribute('role','status');ui.dialog.append(ui.status);
  }
  try{
    const doc=await api('/api/v1/node-groups/'+encodeURIComponent(id)+'/rollout');
    if(!live()||doc.pool_id!==id||!Array.isArray(doc.flows))return;
    const ready=poolRowsReady(doc);
    btn.className=flowButtonClasses(ready.length?'primary':'outline','sm');
    btn.textContent=ready.length?'Обновить Flow · '+ready.length:'Связанные Flow · '+doc.flows.length;
    if(!ui||!ui.dialog.open)return;
    const {dialog,close,status}=ui;
    const rows=new Map(),list=element('div','','axo-transit-list');
    for(const row of doc.flows){
      const line=element('div','','axo-transit-row-top');
      const name=element('a',row.name,'axo-transit-row-title');
      name.href='/new/connection-units/'+encodeURIComponent(row.id);
      const detail=element('span',poolFlowStates[row.state]||poolFlowStates.review,'axo-transit-status');
      line.append(name,detail);list.append(line);rows.set(row,detail);
    }
    const actions=element('div','','axo-transit-actions');
    const refresh=flowButton('Обновить список');
    refresh.onclick=()=>{dialog.close();void loadPoolReview(id,btn,true);};
    status.textContent=!doc.flows.length?'Этот пул пока не используется.':!doc.can_apply?'Для публикации нужно право применения Flow.':
      ready.length?'Будут проверены '+ready.length+' из '+doc.flows.length+' Flow. Применяется сохранённая версия пула. Возможны краткие переподключения клиентов.':'Нет Flow для группового применения.';
    dialog.append(list,actions);
    if(ready.length){
      const apply=flowButton('Применить ко всем','primary');actions.append(apply);
      let busy=false;
      dialog.addEventListener('cancel',e=>{if(busy)e.preventDefault();});
      apply.onclick=async()=>{
        if(busy||!live())return;
        busy=true;close.disabled=refresh.disabled=true;flowBusy(apply,true);
        const result=await publishPoolRows(doc,()=>live()&&dialog.open,(row,msg)=>{rows.get(row).textContent=msg;});
        busy=false;close.disabled=refresh.disabled=false;apply.remove();
        status.textContent='Применено '+result.applied+' из '+ready.length+'. '+(result.stopped?'Обновление остановлено. Сверьте результат и обновите список.':'');
        if(live())void loadPoolReview(id,btn,false);
      };
    }
    actions.append(refresh);
  }catch(e){if(ui)ui.status.textContent=e.message;else if(live())btn.textContent='Проверить связанные Flow';}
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
