const {readFileSync}=require('node:fs');
const {join}=require('node:path');
const vm=require('node:vm');
const assert=require('node:assert/strict');
const test=require('node:test');
const ui=vm.createContext({flowText:ru=>ru,});
vm.runInContext(readFileSync(join(__dirname,'pool_rollout.js'),'utf8'),ui);
const row=id=>({id,state:'ready',update:{pool_id:'pool',digest:'saved',active_version_id:'current-'+id}});
const list={pool_id:'pool',can_apply:true,flows:[row('a'),{...row('edited'),state:'draft'},row('b'),row('c')]};
const plan=id=>({status:'compiled',id:'plan-'+id,bundle_id:id,revision:'checked',pool_versions:{pool:'saved'}});
test('pool updates run sequentially through ordinary checks, never publish drafts or warnings',async()=>{
 const log=[];
 const result=await ui.publishPoolRows(list,()=>true,()=>{},async(path,m,body)=>{
  const [,id,kind]=path.split('/');
  log.push(id+' '+kind);assert.equal(m,'POST');
  if(kind==='compile')return {...plan(id),issues:id==='b'?[{severity:'warning',code:'review'}]:[]};
  assert.equal(body.expected_compile_plan_id,'plan-'+id);
  assert.equal(body.expected_compile_revision,'checked');
  assert.equal(body.pool_update.active_version_id,'current-'+id);
  return {status:'applied',apply_version_id:'v',version_number:7};
 });
 assert.equal(result.applied,2);
 assert.deepEqual(log,['a compile','a apply','b compile','c compile','c apply']);
 assert.equal(ui.poolRowsReady({...list,can_apply:false}).length,0);
});
test('pool change, project switch and uncertain apply stop publication',async()=>{
 for(const mode of ['edit','switch','unknown']){
  let calls=0;
  const result=await ui.publishPoolRows(list,()=>mode!=='switch'||calls===0,()=>{},async()=>{
   if(++calls===1)return {...plan('a'),pool_versions:{pool:mode==='edit'?'new':'saved'}};
   throw Error('timeout');
  });
  assert.equal(calls,mode==='unknown'?2:1);
  assert.equal(result.applied,0);
 }
});
