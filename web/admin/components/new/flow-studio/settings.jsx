export const xhttpFields = [
    ['xPaddingBytes','Padding, байт','100-1000'], ['maxConnections','Соединений','2-6'],
    ['maxConcurrency','Потоков на соединение','16-32'], ['cMaxReuseTimes','Повторных использований','300-600'],
    ['hMaxRequestTimes','Запросов','1000-2000'], ['hMaxReusableSecs','Время использования, с','1200-2400'],
    ['hKeepAlivePeriod','Keepalive, с','600']
  ];

// The Flow form uses flat fields, while a graph entry and Xray use extra.xmux.
export function clientOptions(values) {
  const x = {managed:true};
  const bounds = {xPaddingBytes:[100,1000],maxConnections:[1,64],maxConcurrency:[1,1024],cMaxReuseTimes:[1,100000],hMaxRequestTimes:[1,100000],hMaxReusableSecs:[1,86400]};
  for (const [k,label] of xhttpFields) {
    const v=String(values[k]??'').trim();
    if (!v) continue;
    if (k==='hKeepAlivePeriod') {
      if (!/^(?:-1|0|[1-9][0-9]*)$/.test(v) || Number(v)>3600) throw Error('Keepalive должен быть целым числом от −1 до 3600.');
      if (Number(v)!==0) x[k]=Number(v);
      continue;
    }
    if(v==='0' && k!=='xPaddingBytes') continue;
    const [min,max]=bounds[k];
    const [lo,hi=lo]=v.split('-').map(Number);
    if(!/^[1-9][0-9]*(?:-[1-9][0-9]*)?$/.test(v)||lo<min||hi>max||lo>hi)
      throw Error(label+' · введите число или диапазон от '+min+' до '+max+'.');
    x[k]=v;
  }
  if(x.maxConnections && x.maxConcurrency) throw Error('Задайте один ненулевой лимит — соединения или потоки.');
  return x;
}

export function checkedEntryExtra(extra) {
  if(extra==null) return extra;
  const object = v=>v && typeof v==='object' && !Array.isArray(v);
  if(!object(extra) || Object.keys(extra).some(k=>!['xPaddingBytes','xmux'].includes(k)))
    throw Error('В extra доступны xPaddingBytes и xmux.');
  const mux=extra.xmux===undefined?{}:extra.xmux;
  if(!object(mux) || Object.keys(mux).some(k=>!xhttpFields.slice(1).some(([field])=>field===k)))
    throw Error('Проверьте поля extra.xmux.');
  if([...Object.values(mux), ...('xPaddingBytes' in extra?[extra.xPaddingBytes]:[])].some(v=>typeof v!=='number' && typeof v!=='string')) throw Error('Параметры extra должны быть числами или диапазонами.');
  const {managed,xPaddingBytes,...xmux}=clientOptions({...mux,xPaddingBytes:extra.xPaddingBytes});
  return {...(xPaddingBytes?{xPaddingBytes}:{}),...(Object.keys(xmux).length?{xmux}:{})};
}

// The exported application and the source build share this editor. The host
// supplies the same React and form components as the rest of the page.
export function createFlowPanels({ React, Button, Field, Select, Input, Modal, Tabs, current, client }) {
  const snapshot = () => current().id || '';
  function subscribe(notify) {
    let source = current().signal;
    let active = true;
    const change = () => queueMicrotask(() => {
      if (!active) return;
      source = current().signal;
      source.addEventListener('abort', change, { once: true });
      notify();
    });
    source.addEventListener('abort', change, { once: true });
    return () => {
      active = false;
      source.removeEventListener('abort', change);
    };
  }
  function Scope({ id, owner, render }) {
    const project = React.useSyncExternalStore(subscribe, snapshot, snapshot);
    const [api, setApi] = React.useState(null);
    const [error, fail] = React.useState(false);
    const [retry, refresh] = React.useReducer(n => n + 1, 0);
    React.useEffect(() => {
      let active = true;
      fail(false);
      client().then(m => {
        if (!m.studioPanels) throw Error();
        if (active) setApi(m.studioPanels);
      }).catch(() => active && fail(true));
      return () => {active = false;};
    }, [retry]);
    if (!project || !id || (owner && owner !== project)) return null;
    if (error) return <Button onClick={refresh}>Повторить загрузку редактора</Button>;
    return api ? <React.Fragment key={project + '/' + id}>{render({ project, id, api })}</React.Fragment>
      : <p role="status">Загружаем настройки…</p>;
  }
  // Existing editors receive only their own container. React controls its
  // lifetime and a workspace change invalidates every outstanding operation.
  function Editor({ api, kind, id, project }) {
    const root = React.useRef(null);
    React.useLayoutEffect(() => {
      const parent = root.current;
      const dispose = api.mount(parent, kind, id, project);
      return () => { dispose?.(); parent.replaceChildren(); };
    }, [api, kind, id, project]);
    return <div ref={root} data-flow-panel={kind}/>;
  }
  function Pool({ id, owner, value, onChange, items }) {
    return <Scope id={id} owner={owner} render={scope => <>
      <div className="axo-studio-bar">
        <Tabs value={value} onChange={onChange} items={[...items, { value:'geo', label:'Гео' }]}/>
        <Editor {...scope} kind="rollout"/>
      </div>
      {value === 'geo' && <Editor {...scope} kind="geo"/>}
    </>}/>;
  }
  const modes = ['','auto','stream-one','stream-up','packet-up'];
  const options = (values, placeholder) => values.map(value => ({ value, label:value || placeholder }));
  const inputs=xhttpFields;
  function Transport({ current, save, locked }) {
    const [values, set] = React.useState(current);
    const [error, warn] = React.useState('');
    const change = (k,v) => {set(prev=>({...prev,[k]:v})); warn('');};
    const apply = () => {
      let xhttp;
      try {
        xhttp=clientOptions(values);
        if(values.mode) xhttp.mode=values.mode;
      } catch(e) { warn(e.message); return; }
      warn('');
      save({xhttp});
    };
    return <details className="axo-cfg-presets"><summary>XHTTP и XMUX</summary>
      <p className="xj-muted">Задайте число или диапазон через дефис. Пустое поле при сохранении возвращает параметр Xray по умолчанию.</p>
      <div className="axo-studio-fields">
        <Field label="Режим нового входа"><Select options={options(modes,'Из блока')} disabled={locked} value={values.mode || ''} onChange={v=>change('mode',v)}/></Field>
        {inputs.map(([k,label,ph])=><Field key={k} label={label}>
          <Input disabled={locked} placeholder={ph} maxLength={14} value={values[k]??''} onChange={e=>change(k,e.target.value)}/>
        </Field>)}
      </div>
      <div className="axo-studio-bar">
        <Button variant="outline" disabled={locked} onClick={()=>set({mode:'auto',xPaddingBytes:'100-1000',maxConnections:'2-6',cMaxReuseTimes:'300-600',hMaxRequestTimes:'1000-2000',hMaxReusableSecs:'1200-2400',hKeepAlivePeriod:600})}>Пример · 2–6 соединений</Button>
        <Button variant="outline" disabled={locked} onClick={()=>set({})}>Вернуть параметры Xray</Button>
        <Button disabled={locked} onClick={apply}>Сохранить XHTTP</Button>
      </div>
      {error && <p role="alert">{error}</p>}
    </details>;
  }
  function Configurator({ id, project, api, onSaved, revision }) {
    const [doc, update] = React.useState(null);
    const [state, report] = React.useState({busy:true});
    const [name, rename] = React.useState('');
    const [chosen, select] = React.useState('');
    const [confirm, ask] = React.useState(null);
    const [version, bump] = React.useReducer(n=>n+1, 0);
    const operation = React.useRef(null);
    async function request(change) {
      if (operation.current || snapshot()!==project || (change && !doc?.can_edit)) return;
      const controller = operation.current = new AbortController();
      const alive = () => !controller.signal.aborted && snapshot()===project && operation.current===controller;
      report({busy:true});
      try {
        const d=await api.config(id,change && { ...change, expected_flow_updated_at: revision },project,controller.signal);
        if (!alive()) return;
        if (!Array.isArray(d.modes) || !d.modes.some(m=>m.id===d.mode)
          || ['mode','fingerprint','disable_xhttp_ping'].some(k=>change && k in change && d[k]!==change[k])
          || (change?.xhttp && (!d.xhttp?.managed || ['mode',...inputs.map(([k])=>k)].some(k=>(change.xhttp[k]??'')!==(d.xhttp[k]??''))))) throw Error('Панель не подтвердила параметры Flow.');
        const action=change?.preset?.action;
        update(d);
        if(action==='create'){select(change.preset.name);rename('');}
        if(change?.xhttp || ['apply','recommend','least_ping'].includes(action)) bump();
        if (change && (!action || ['apply','recommend','least_ping'].includes(action))) {
          if (!d.flow_updated_at || d.flow_id!==id) throw Error('Обновите схему для проверки версии Flow.');
          onSaved?.(d);
        }
        if (alive()) report({message: change ? ({create:'Шаблон сохранён.',update:'Шаблон обновлён.',delete:'Шаблон удалён.'}[action] || 'Сохранено. Перед применением пересоберите план.') : ''});
      } catch(e) { if (alive()) report({error:e.message || 'Ошибка загрузки параметров.'}); }
      finally {if (operation.current===controller) operation.current=null;}
    }
    React.useEffect(()=>{
      request();
      return ()=>{operation.current?.abort();operation.current=null;};
    },[project,id]);
    const locked=state.busy || !doc?.can_edit;
    const list=doc?.presets || [];
    const preset=list.find(p=>p.name===chosen) || list[0];
    const act=(action,name)=>request({preset:{action,name}});
    const service=doc?.transit_service;
    return <section className="axo-ext-card" data-flow-panel="configurator" aria-busy={!!state.busy}>
      <div className="xj-title"><h3>Конфигуратор Remnawave</h3></div>
      {state.error && <div role="alert" className="axo-studio-bar">{state.error}<Button variant="outline" onClick={()=>request()}>Обновить</Button></div>}
      {doc && <>
        <div className="axo-cfg-grid">
          {doc.modes.map(m=><button key={m.id} type="button" className="axo-cfg-opt axo-focus-ring" disabled={locked} data-mode={m.id}
            aria-pressed={doc.mode===m.id} onClick={()=>m.id!==doc.mode && request({mode:m.id})}>
            <strong>{m.title}</strong>{m.recommended && <span className="axo-geo-pill axo-geo-pill-ok">Рекомендуется</span>}
            <span className="axo-cfg-desc">{m.description}</span></button>)}
        </div>
        <div className="axo-studio-fields">
          {doc.fingerprints?.length>0 && <Field label="Единый fingerprint для Flow"><Select disabled={locked} value={doc.fingerprint||''} options={options(['',...doc.fingerprints],'По настройкам блоков')} onChange={fingerprint=>request({fingerprint})}/></Field>}
          {typeof doc.disable_xhttp_ping==='boolean' && <Field label="Проверка соединений XHTTP"><Select disabled={locked} value={doc.disable_xhttp_ping?'off':'on'} options={[{value:'on',label:'Включена · 60 с / 30 с'},{value:'off',label:'Выключена'}]} onChange={v=>request({disable_xhttp_ping:v==='off'})}/></Field>}
        </div>
        {doc.xhttp && <Transport key={version} current={doc.xhttp} save={request} locked={locked}/>}
        {service?.squad==='System' && <p className="xj-muted">Служебный доступ · System · {service.username} · Входов {service.inbounds} · {new Date(service.checked_at).toLocaleString('ru-RU')}</p>}
        {doc.recommended && <section className="axo-cfg-presets">
          <strong>Рекомендованные настройки</strong><p className="xj-muted">{api.summary(doc.recommended,doc.modes)}</p>
          <div className="axo-studio-bar">
            <Button disabled={locked} onClick={()=>act('recommend')}>Использовать рекомендации</Button>
            {doc.balancer_settings?.strategy?.type!=='leastPing' && <Button variant="outline" disabled={locked} onClick={()=>act('least_ping')}>Сменить только стратегию на leastPing</Button>}
          </div>
          <p className="xj-muted">Сохранено в Flow · {api.summary(doc,doc.modes)}</p>
          <p className="xj-muted">Шаблон запоминает сохранённые настройки. Сначала сохраните изменения на остальных вкладках.</p>
          <div className="axo-studio-bar">
            <Field label="Название нового шаблона"><Input disabled={locked} value={name} maxLength={64} onChange={e=>rename(e.target.value)}/></Field>
            <Button disabled={locked||!name.trim()} onClick={()=>act('create',name.trim())}>Создать шаблон</Button>
          </div>
          {preset && <>
            <div className="axo-studio-bar">
              <Field label="Шаблоны проекта"><Select disabled={locked} options={options(list.map(p=>p.name))} value={preset.name} onChange={select}/></Field>
              <Button disabled={locked} onClick={()=>act('apply',preset.name)}>Использовать</Button>
              <Button variant="outline" disabled={locked} onClick={()=>ask('update')}>Обновить</Button>
              <Button variant="danger" disabled={locked} onClick={()=>ask('delete')}>Удалить</Button>
            </div>
            <p className="xj-muted">{api.summary(preset,doc.modes)}</p>
            {confirm && <Modal open onClose={()=>ask(null)} size="sm" title={confirm==='delete'?'Удалить шаблон':'Обновить шаблон'}
              footer={<><Button variant="outline" onClick={()=>ask(null)}>Отмена</Button>
                <Button variant={confirm==='delete'?'danger':'primary'} disabled={locked} onClick={()=>{ask(null);act(confirm,preset.name);}}>Подтвердить</Button></>}>
              {confirm==='delete'?'Удалить из проекта шаблон «'+preset.name+'»? Настройки Flow сохранятся.':'Заменить шаблон «'+preset.name+'» сохранёнными настройками Flow?'}
            </Modal>}
          </>}
        </section>}
      </>}
      <p role="status" className="xj-feedback">{state.busy ? (doc?'Сохраняем…':'Загружаем…') : state.message}</p>
    </section>;
  }
  function Publication({ id, project, revision }) {
    const [state, update] = React.useState({});
    const [attempt, retry] = React.useReducer(n => n + 1, 0);
    React.useEffect(() => {
      const controller = new AbortController();
      update({});
      const alive = () => !controller.signal.aborted && snapshot() === project;
      fetch('/api/v1/connection-units/' + encodeURIComponent(id) + '/delivery', {
        headers:{'X-Axottle-Project':project}, cache:'no-store', signal:controller.signal,
      }).then(async r => {
        if (!r.ok) throw Error(r.status === 403 ? 'Нет доступа к выдаче этого Flow.' : 'Не удалось прочитать публикацию.');
        const data = await r.json();
        if (!Array.isArray(data.hosts) || typeof data.active !== 'boolean') throw Error('Некорректный ответ панели.');
        if (alive()) update({data});
      }).catch(e => { if (alive()) update({error:e.message}); });
      return () => controller.abort();
    }, [project, id, revision, attempt]);
    const d = state.data;
    const endpoint = host => {
      const address = host.address || '';
      if (!address || !host.port) return address || 'Адрес не записан';
      return (address.includes(':') && !address.startsWith('[') ? '['+address+']' : address) + ':' + host.port;
    };
    return <section className="axo-ext-card" data-flow-panel="delivery">
      <div className="xj-title"><h3>Последняя публикация{d?.version ? ' · №' + d.version : ''}</h3>
        <Button variant="outline" disabled={!d && !state.error} onClick={retry}>Обновить</Button></div>
      {state.error ? <p role="alert">{state.error}</p> : !d ? <p role="status">Загружаем выдачу…</p>
        : !d.active ? <p>У Flow ещё нет опубликованной версии.</p>
        : !d.hosts.length ? <p>В этой версии нет записей о клиентских хостах.</p>
        : <><p>Адреса на момент применения Flow. Изменения в черновике и ручные правки в Remnawave здесь не отображаются.</p>
          <ul>{d.hosts.map((host,i)=><li className="axo-studio-bar" key={i}>
            <strong>{host.name || 'Вход'}</strong><code>{endpoint(host)}</code>
          </li>)}</ul></>}
    </section>;
  }
  function Delivery({unit,active}) {
    return active ? <Scope id={unit.id} owner={unit.project_id} render={scope =>
      <Publication {...scope} revision={unit.active_version_id}/>}/> : null;
  }
  function Settings({ unit,onSaved,active }) {
    return <div hidden={!active}><Scope id={unit.id} owner={unit.project_id} render={scope=><>
      <Configurator {...scope} onSaved={onSaved} revision={unit.updated_at}/>
      <Editor {...scope} kind="xrayjson"/>
    </>}/></div>;
  }
  return { Settings, Pool, Delivery };
}
