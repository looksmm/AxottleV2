export const xhttpFields = [
    ['xPaddingBytes','Padding, байт','100-1000'], ['maxConnections','Соединений','Например, 2-6'],
    ['maxConcurrency','Потоков на соединение','Например, 16-32'], ['cMaxReuseTimes','Повторных использований','300-600'],
    ['hMaxRequestTimes','Запросов','1000-2000'], ['hMaxReusableSecs','Время использования, с','1200-2400'],
    ['hKeepAlivePeriod','Keepalive, с','600']
  ];

const limits = ['maxConnections', 'maxConcurrency'];
const bounds = {
  xPaddingBytes: [100, 1000], maxConnections: [1, 64], maxConcurrency: [1, 1024],
  cMaxReuseTimes: [1, 100000], hMaxRequestTimes: [1, 100000], hMaxReusableSecs: [1, 86400],
};
function validRange(key, value) {
  const [min, max] = bounds[key];
  const [lo, hi = lo] = value.split('-').map(Number);
  return /^[1-9][0-9]*(?:-[1-9][0-9]*)?$/.test(value) && lo >= min && hi <= max && lo <= hi;
}

// Only an explicit edit can replace the other limit. Do not silently repair
// conflicting values from an imported JSON object or a saved configuration.
export function changeXHTTPField(values, key, value) {
  const next = { ...values, [key]: value };
  const peer = key === 'maxConnections' ? 'maxConcurrency' : key === 'maxConcurrency' ? 'maxConnections' : null;
  if (peer && validRange(key, String(value).trim())) delete next[peer];
  return next;
}

// Only the selected limit belongs to the Flow. Remember the inactive value
// locally, scoped to this project, Flow and block, including across reloads.
export function xmuxMemory(raw) {
  const values = {};
  for (const key of limits) {
    const v = String(raw?.[key] ?? '').trim();
    if (validRange(key, v)) values[key] = v;
  }
  return values;
}

export function selectXMUX(values, key, memory) {
  const next = { ...values };
  for (const k of limits) delete next[k];
  if (limits.includes(key)) next[key] = memory[key] ?? '';
  return next;
}

export function XMUXLimits({ React, Button, Field, Input, locked, values, onChange, scope, technical }) {
  const storage = 'axo.xmux.v1.' + JSON.stringify(scope);
  const [memory, remember] = React.useState(() => {
    try { return xmuxMemory(JSON.parse(window.localStorage.getItem(storage))); }
    catch { return {}; }
  });
  const [choice, choose] = React.useState('');
  const active = limits.find(k => values[k] && String(values[k]) !== '0') || choice;
  const select = key => {
    if (key && key === active) return;
    const cache = { ...memory, ...xmuxMemory(values) };
    remember(cache);
    try { window.localStorage.setItem(storage, JSON.stringify(cache)); } catch { /* private browsing */ }
    choose(key);
    onChange(selectXMUX(values, key, cache));
  };
  return <section className="space-y-2 sm:col-span-2" style={{ gridColumn: '1 / -1' }}>
    <strong>Лимит XMUX</strong>
    <div role="group" aria-label="Лимит XMUX" className="flex flex-wrap gap-2">
      {[['','По умолчанию'], ['maxConnections','Соединения'], ['maxConcurrency','Потоки']].map(([key,title]) =>
        <Button type="button" key={key} size="sm" variant={active===key?'primary':'outline'}
          disabled={locked} aria-pressed={active===key} onClick={()=>select(key)}>{title}</Button>)}
    </div>
    <div className="grid gap-3 sm:grid-cols-2">
      {xhttpFields.slice(1,3).map(([key,label,ph]) => {
        const selected = key === active;
        return <Field key={key} label={label} hint={technical ? key : undefined}>
          <Input aria-label={technical ? key : label} placeholder={ph} maxLength={14}
            disabled={locked || !selected}
            value={(selected ? values[key] : memory[key]) ?? ''}
            onChange={e => {
              choose(key);
              onChange(changeXHTTPField(values,key,e.target.value));
            }}/>
        </Field>;
      })}
    </div>
    <p className="text-sm text-[var(--axo-text-muted)]">
      {active && values[active] && String(values[active])!=='0'
        ? 'В конфиг попадёт только выбранный лимит.'
        : 'Пустое поле или 0 оставляет лимиты по умолчанию.'}{' '}
      Второе значение запоминается в этом браузере.
    </p>
  </section>;
}

// The Flow form uses flat fields, while a graph entry and Xray use extra.xmux.
export function clientOptions(values) {
  const x = {managed:true};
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
    if(!validRange(k,v))
      throw Error(label+' · введите число или диапазон от '+min+' до '+max+'.');
    x[k]=v;
  }
  if(x.maxConnections && x.maxConcurrency) throw Error('В XMUX указаны два лимита. Очистите maxConnections или maxConcurrency либо задайте одному из них 0.');
  return x;
}

export function flowTransport(values) {
  const x = clientOptions(values);
  if (values.mode) x.mode = values.mode;
  return x;
}

export function sameTransport(a, b) {
  return !!a && !!b && ['managed','mode',...xhttpFields.map(([k])=>k)].every(k=>(a[k]??'')===(b[k]??''));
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
  function Transport({ current, save, locked, draft, setDraft, scope }) {
    const values = draft ?? current;
    const set = next => {
      // Preserve an explicit reset even when the previous Flow was unmanaged.
      try {
        if (sameTransport(flowTransport(next), current)) {
          setDraft(null);
          return;
        }
      } catch {
        // Partial ranges stay editable until validation on save.
      }
      setDraft(next);
    };
    const [error, warn] = React.useState('');
    const change = (k,v) => {set(changeXHTTPField(values,k,v)); warn('');};
    const apply = () => {
      let xhttp;
      try {
        xhttp=flowTransport(values);
      } catch(e) { warn(e.message); return; }
      warn('');
      save({xhttp});
    };
    return <details className="axo-cfg-presets"><summary>XHTTP и XMUX</summary>
      <p className="xj-muted">Задайте число или диапазон через дефис. Пустое поле при сохранении возвращает параметр Xray по умолчанию.</p>
      <div className="axo-studio-fields">
        <Field label="Режим нового входа"><Select options={options(modes,'Из блока')} disabled={locked} value={values.mode || ''} onChange={v=>change('mode',v)}/></Field>
        {inputs.map(([k,label,ph])=>k==='maxConcurrency' ? null : k==='maxConnections'
          ? <XMUXLimits key={k} {...{React,Button,Field,Input,locked,scope,values}} onChange={next=>{warn('');set(next);}}/>
          : <Field key={k} label={label}>
          <Input disabled={locked} placeholder={ph} maxLength={14} value={values[k]??''} onChange={e=>change(k,e.target.value)}/>
        </Field>)}
      </div>
      <div className="axo-studio-bar">
        <Button variant="outline" disabled={locked} onClick={()=>{warn('');set({mode:'auto',xPaddingBytes:'100-1000',maxConnections:'2-6',cMaxReuseTimes:'300-600',hMaxRequestTimes:'1000-2000',hMaxReusableSecs:'1200-2400',hKeepAlivePeriod:600});}}>Пример · 2–6 соединений</Button>
        <Button variant="outline" disabled={locked} onClick={()=>{warn('');set({});}}>Вернуть параметры Xray</Button>
        <Button disabled={locked} onClick={apply}>Сохранить XHTTP</Button>
      </div>
      {draft && <p className="xj-muted" role="status">Изменения XHTTP ещё не сохранены. Нажмите «Сохранить XHTTP» или «Сохранить параметры Flow».</p>}
      {error && <p role="alert">{error}</p>}
    </details>;
  }
  function Configurator({ id, project, api, onSaved, revision, transport }) {
    const [doc, update] = React.useState(null);
    const [state, report] = React.useState({busy:true});
    const [name, rename] = React.useState('');
    const [chosen, select] = React.useState('');
    const [confirm, ask] = React.useState(null);
    const [version, bump] = React.useReducer(n=>n+1, 0);
    const operation = React.useRef(null);
    async function request(change) {
      if (operation.current || snapshot()!==project || (change && !doc?.can_edit)) return;
      if (change?.preset && transport.draft) {
        report({error:'Перед работой с шаблоном сохраните изменения XHTTP.'});
        return;
      }
      if (change) transport.saving(true);
      const controller = operation.current = new AbortController();
      const alive = () => !controller.signal.aborted && snapshot()===project && operation.current===controller;
      report({busy:true});
      try {
        const d=await api.config(id,change && { ...change, expected_flow_updated_at: revision },project,controller.signal);
        if (!alive()) return;
        if (!Array.isArray(d.modes) || !d.modes.some(m=>m.id===d.mode)
          || ['mode','fingerprint','disable_xhttp_ping'].some(k=>change && k in change && d[k]!==change[k])
          || (change?.xhttp && !sameTransport(change.xhttp, d.xhttp))) throw Error('Панель не подтвердила параметры Flow.');
        const action=change?.preset?.action;
        update(d);
        if(action==='create'){select(change.preset.name);rename('');}
        if(change?.xhttp || ['apply','recommend','least_ping'].includes(action)) bump();
        if (change && (!action || ['apply','recommend','least_ping'].includes(action))) {
          if (!d.flow_updated_at || d.flow_id!==id) throw Error('Обновите схему для проверки версии Flow.');
          if (change.xhttp) transport.setDraft(null);
          onSaved?.(d);
        }
        if (alive()) report({message: change ? ({create:'Шаблон сохранён.',update:'Шаблон обновлён.',delete:'Шаблон удалён.'}[action] || 'Сохранено. Перед применением пересоберите план.') : ''});
      } catch(e) { if (alive()) report({error:e.message || 'Ошибка загрузки параметров.'}); }
      finally {
        if (operation.current===controller) {
          operation.current=null;
          if (change) transport.saving(false);
        }
      }
    }
    React.useEffect(()=>{
      request();
      return ()=>{operation.current?.abort();operation.current=null;};
    },[project,id]);
    const locked=state.busy || transport.busy || !doc?.can_edit;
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
        {doc.xhttp && <Transport key={version} current={doc.xhttp} scope={[project,id]} save={request} locked={locked}
          draft={transport.draft} setDraft={transport.setDraft}/>}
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
  function Settings({ unit,onSaved,active,transport }) {
    return <div hidden={!active}><Scope id={unit.id} owner={unit.project_id} render={scope=><>
      <Configurator {...scope} transport={transport} onSaved={onSaved} revision={unit.updated_at}/>
      <Editor {...scope} kind="xrayjson"/>
    </>}/></div>;
  }
  return { Settings, Pool, Delivery };
}
