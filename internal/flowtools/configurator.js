// Per-Flow Remnawave configurator mode selector — backed natively by
// GET/PUT /api/v1/connection-units/{id}/configurator and styled with native --axo-* tokens.
async function cfgApi(flow, body, workspace = project(), signal) {
  if (!workspace || workspace !== project()) throw Error(flowText('Проект изменился.','The project changed.'));
  const opt = {headers: {'X-Axottle-Project': workspace}, cache: 'no-store', signal};
  if (body) {
    opt.method = 'PUT';
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  const r = await fetch('/api/v1/connection-units/' + encodeURIComponent(flow) + '/configurator', opt);
  const d = await r.json().catch(() => ({}));
  if (!r.ok) {
    const message = {
      401: flowText('Войдите в панель заново.','Sign in again.'),
      403: flowText('Недостаточно прав для смены конфигуратора.','You do not have permission to change the configurator.'),
      409: flowText('Параметры изменились. Обновите редактор.','Settings changed. Refresh the editor.')
    }[r.status];
    throw Error(message || flowText(d?.error,'') || flowText('Панель вернула HTTP ','The panel returned HTTP ') + r.status + '.');
  }
  return d;
}

function mountConfiguratorMode(flow) {
  const tabs = [...document.querySelectorAll('main [role=tab][aria-selected=true]')];
  const settings = tabs.find(t => ['Настройки', 'Settings'].includes(t.textContent.trim()));
  if (!settings) {
    document.querySelector('[data-ops-kind=configurator]')?.remove();
    return;
  }
  const nested = tabs.find(t => t !== settings && t.closest('[role=tablist]'));
  const tablist = nested?.closest('[role=tablist]');
  const host = tablist?.parentElement || document.querySelector('main [role=tabpanel]:not([hidden])');
  if (!host) return;
  opsMount(host, 'configurator:' + flow, box => {
    if (tablist) tablist.after(box);
    box.className = 'axo-ext-card';
    void configuratorEditor(box, flow);
  }, !tablist);
}

function cfgPresetSummary(preset, modes, translate = flowText) {
  const b=preset.balancer_settings||{}, st=b.strategy||{}, settings=st.type==='leastLoad'?(st.settings||{}):{}, ping=b.pingConfig||{};
  return [
    modes.find(m=>m.id===preset.mode)?.title||preset.mode,
    preset.fingerprint||translate('отпечаток блоков','block fingerprint'),st.type||translate('стратегия пула','pool strategy'),
    preset.xhttp?.managed && ('XHTTP '+(preset.xhttp.mode||translate('из блока','from block'))+' · XMUX '+(preset.xhttp.maxConnections||preset.xhttp.maxConcurrency||translate('штатный','default'))),
    typeof preset.disable_xhttp_ping==='boolean' && (preset.disable_xhttp_ping?translate('XHTTP PING выключен','XHTTP PING off'):translate('XHTTP PING 60/30 с','XHTTP PING 60/30 s')),
    settings.expected!=null && translate('выходов ','outbounds ')+settings.expected,
    settings.maxRTT && translate('RTT до ','RTT up to ')+settings.maxRTT,
    settings.tolerance!=null && translate('допуск ','tolerance ')+Math.round(settings.tolerance*100)+'%',
    ping.destination && (ping.httpMethod||'HEAD')+' '+ping.destination,
    ping.sampling && translate('замеров ','samples ')+ping.sampling,
    ping.interval && translate('интервал ','interval ')+ping.interval,
    ping.timeout && translate('таймаут ','timeout ')+ping.timeout,
    ping.connectivity && translate('проверка сети ','connectivity ')+ping.connectivity
  ].filter(Boolean).join(' · ');
}

function cfgPresetEditor(root,save) {
  const rec=element('div','','axo-cfg-preset-row');
  const heading=element('div','','xj-field');
  const recommend=flowButton('Использовать рекомендации','primary');
  recommend.dataset.preset='recommend';
  recommend.addEventListener('click',()=>save({preset:{action:'recommend'}}));
  const suggested=element('p','','xj-muted');
  heading.append(element('strong','Рекомендованные настройки'),suggested);
  const pingOnly=flowButton('Сменить только стратегию на leastPing','outline','md');
  pingOnly.dataset.preset='least_ping';
  pingOnly.addEventListener('click',()=>save({preset:{action:'least_ping'}}));
  rec.append(heading,recommend,pingOnly);
  const current=element('p','','xj-muted');
  const prompt=element('p','Шаблон запоминает сохранённые настройки сборки этого Flow. Сначала сохраните изменения на вкладках. При смене стратегии, выборе рекомендаций или шаблона редактор перезагрузится. Для публикации пересоберите и примените план.','xj-muted');
  const createRow=element('div','','axo-cfg-preset-row');
  const createLabel=element('label','','xj-field'), name=element('input','','xj-input');
  name.placeholder='Название шаблона';
  name.maxLength=64;
  name.addEventListener('keydown',e=>{if(e.key==='Enter'){e.preventDefault();if(!create.disabled)create.click();}});
  const create=flowButton('Сохранить как шаблон','outline','md');
  create.dataset.preset='create';
  create.addEventListener('click',()=>save({preset:{action:'create',name:name.value.trim()}}));
  createLabel.append(element('span','Новый шаблон проекта'),name);
  createRow.append(createLabel,create);
  const row=element('div','','axo-cfg-preset-row');
  const label=element('label','','xj-field'),select=element('select','','xj-select');
  label.append(element('span','Шаблоны проекта'),select);
  const preview=element('p','','xj-muted');
  let list=[],modes=[],busy=false;
  const actions=[];
  row.append(label);
  for(const [action,title] of [['apply','Использовать'],['update','Обновить'],['delete','Удалить']]){
    const button=flowButton(title,action==='delete'?'danger':'outline','md');
    button.dataset.preset=action;
    actions.push(button);
    button.addEventListener('click',async()=>{
      const name=select.value;
      if(!name || busy)return;
      if(action==='delete' && !await flowConfirm(button,'Удалить шаблон','Шаблон «'+name+'» исчезнет из проекта. Настройки Flow сохранятся.','Удалить'))return;
      if(action==='update' && !await flowConfirm(button,'Обновить шаблон','Заменить шаблон «'+name+'» сохранёнными настройками этого Flow?','Обновить',false))return;
      if(!busy && select.value===name)save({preset:{action,name}});
    });
    row.append(button);
  }
  function refresh(){
    const preset=list.find(p=>p.name===select.value);
    preview.textContent=preset?cfgPresetSummary(preset,modes):'';
    recommend.disabled=pingOnly.disabled=name.disabled=busy;
    create.disabled=busy||!name.value.trim();
    select.disabled=busy||!list.length;
    row.hidden=!list.length;
    for(const action of actions)action.disabled=busy||!preset;
  }
  name.addEventListener('input',refresh);
  select.addEventListener('change',refresh);
  root.append(rec,current,prompt,createRow,row,preview);
  return {
    lock(value){busy=value;refresh();},
    render(d,request){
      const selected=request?.action==='create'?request.name:select.value;
      if(request?.action==='create')name.value='';
      list=d.presets||[];
      modes=d.modes||[];
      pingOnly.hidden=d.balancer_settings?.strategy?.type==='leastPing';
      suggested.textContent=cfgPresetSummary(d.recommended,modes);
      current.textContent='Сохранено в Flow · '+cfgPresetSummary(d,modes);
      select.replaceChildren();
      for(const p of list){
        const option=element('option',p.name);
        option.value=p.name;
        select.append(option);
      }
      select.value=list.find(p=>p.name===selected)?.name||list[0]?.name||'';
      refresh();
    }
  };
}

function transportEditor(advanced,save,say) {
  const transport=element('div','','axo-cfg-preset-row'),fields={};
  const transportButtons=element('div','','axo-cfg-preset-row');
  const applyTransport=flowButton('Сохранить XHTTP','primary');
  const example=flowButton('Пример · 2–6 соединений','outline');
  const reset=flowButton('Вернуть параметры Xray','outline');
  const inputs=[
    ['mode','Режим нового входа'],['xPaddingBytes','Padding, байт','100-1000'],
    ['maxConnections','Соединений','2-6'],['maxConcurrency','Потоков на соединение','16-32'],
    ['cMaxReuseTimes','Повторных использований','300-600'],['hMaxRequestTimes','Запросов','1000-2000'],
    ['hMaxReusableSecs','Время использования, с','1200-2400'],['hKeepAlivePeriod','Keepalive, с','600']
  ];
  for(const [key,title,placeholder] of inputs){
    const l=element('label','','xj-field');
    const field=key==='mode'?element('select','','xj-select'):element('input','','xj-input');
    if(key==='mode'){
      for(const value of ['','auto','stream-one','stream-up','packet-up']){
        const opt=element('option',value||'Из блока');opt.value=value;field.append(opt);
      }
    }else{field.placeholder=placeholder;field.maxLength=14;}
    fields[key]=field;l.append(element('span',title),field);transport.append(l);
  }
  function fill(settings){for(const [k,f] of Object.entries(fields))f.value=settings[k]||'';}
  example.addEventListener('click',()=>fill({mode:'stream-one',xPaddingBytes:'100-1000',maxConnections:'2-6',cMaxReuseTimes:'300-600',hMaxRequestTimes:'1000-2000',hMaxReusableSecs:'1200-2400',hKeepAlivePeriod:600}));
  reset.addEventListener('click',()=>fill({}));
  applyTransport.addEventListener('click',()=>{
    const xhttp={managed:true};
    for(const [k,f] of Object.entries(fields))if(f.value.trim())xhttp[k]=f.value.trim();
    if(xhttp.maxConnections && xhttp.maxConcurrency){say('Выберите один лимит — соединения или потоки.',true);return;}
    if(xhttp.hKeepAlivePeriod){
      const seconds=Number(xhttp.hKeepAlivePeriod);
      if(!Number.isInteger(seconds)||seconds < -1||seconds>3600){say('Keepalive должен быть целым числом от −1 до 3600.',true);return;}
      xhttp.hKeepAlivePeriod=seconds;
    }
    void save({xhttp});
  });
  transportButtons.append(example,reset,applyTransport);
  advanced.append(element('summary','XHTTP и XMUX · настройки клиента'),element('p','Число или диапазон через дефис. Выберите один лимит — соединения или потоки. Padding от 100 до 1000 байт. Пустые поля при сохранении сбрасывают эти параметры. Общие слушатели сохраняют свой режим. После сохранения пересоберите и примените Flow.','xj-muted'),transport,transportButtons);
  return {fill,lock(busy){for(const i of [...Object.values(fields),example,reset,applyTransport])i.disabled=busy;}};
}

async function configuratorEditor(box, flow) {
  const live = opsScope(box);
  const top = element('div', '', 'xj-top');
  const heading = element('div', '', 'xj-title');
  const title = element('h3', 'Конфигуратор Remnawave');
  const summary = element('p', 'Читаем режим сборки…', 'xj-muted');
  heading.append(title, summary);
  const badge = element('span', '', 'axo-geo-pill axo-geo-pill-accent');
  top.append(heading, badge);
  const grid = element('div', '', 'axo-cfg-grid');
  const feedback = element('p', '', 'xj-feedback');
  feedback.setAttribute('role', 'status');
  const field = element('label', '', 'xj-field axo-cfg-fingerprint');
  const fp = element('select', '', 'xj-select');
  field.append(element('span', 'Единый fingerprint для Flow'), fp);
  const hint = element('p', 'Выбранный TLS-профиль применяется к публичному хосту, скрытым хостам и транзитным подключениям этого Flow. Настройки блоков сохраняются.', 'xj-muted');
  field.hidden = true;
  hint.hidden = true;
  const pingField = element('label', '', 'xj-field axo-cfg-xhttp');
  const ping = element('select', '', 'xj-select');
  for (const [value, text] of [['on','Включена · 60 с / 30 с (рекомендуется)'], ['off','Выключена']]) {
    const option = element('option', text);
    option.value = value;
    ping.append(option);
  }
  pingField.append(element('span', 'Проверка соединений XHTTP'), ping);
  const pingHint = element('p', 'После 60 секунд без входящих данных сервер отправляет HTTP/2 PING. Если ответа нет ещё 30 секунд, сервер закрывает соединение. На общем входе действует настройка последнего применённого Flow.', 'xj-muted');
  pingField.hidden = pingHint.hidden = true;
  let pingDisabled = false;
  const advanced=element('details','','axo-cfg-presets');
  advanced.hidden=true;
  let transportUI;
  function readPing(data) {
    if(data.xhttp&&data.recommended){
      transportUI??=transportEditor(advanced,save,say);
      transportUI.fill(data.xhttp);
      advanced.hidden=false;
    }
    if (typeof data.disable_xhttp_ping === 'boolean') {
      pingDisabled = data.disable_xhttp_ping;
      pingField.hidden = pingHint.hidden = false;
    }
  }
  ping.addEventListener('change', () => {
    const disabled = ping.value === 'off';
    if (!busy && disabled !== pingDisabled) void save({disable_xhttp_ping: disabled});
  });
  const presets=element('section','','axo-cfg-presets');
  presets.hidden=true;
  let presetUI;
  const service = element('section', '', 'axo-cfg-presets');
  service.hidden = true;
  box.append(top, grid, field, hint, pingField, pingHint, advanced, service, presets, feedback);

  let canEdit = false;
  let currentMode = '', fingerprint = '', modes = [], busy = false;
  const labels = {chrome: 'Chrome', firefox: 'Firefox', safari: 'Safari', ios: 'iOS', edge: 'Edge', android: 'Android'};
  fp.addEventListener('change', () => {
    if (!busy && fp.value !== fingerprint) void save({fingerprint: fp.value});
  });
  const say = (msg, bad = false) => {
    feedback.textContent = msg;
    feedback.dataset.error = String(bad);
  };

  function draw() {
    fp.value = fingerprint;
    fp.disabled = busy || !canEdit;
    ping.value = pingDisabled ? 'off' : 'on';
    ping.disabled = busy || !canEdit;
    transportUI?.lock(busy || !canEdit);
    presetUI?.lock(busy || !canEdit);
    grid.replaceChildren();
    const active = modes.find(m => m.id === currentMode);
    badge.textContent = active ? active.title : currentMode;
    summary.textContent = 'Определяет, как движок собирает клиентский Xray JSON и серверные профили при применении Flow.';
    for (const opt of modes) {
      const card = element('button', '', 'axo-cfg-opt axo-focus-ring');
      card.type = 'button';
      card.disabled = busy || !canEdit;
      card.setAttribute('aria-pressed', String(opt.id === currentMode));
      card.dataset.mode = opt.id;
      const head = element('span', '', 'axo-cfg-opt-head');
      head.append(element('strong', opt.title));
      if (opt.recommended) head.append(element('span', 'Рекомендуется', 'axo-geo-pill axo-geo-pill-ok'));
      card.append(head, element('span', opt.description, 'axo-cfg-desc'));
      card.addEventListener('click', () => {
        if (opt.id !== currentMode) void save({mode: opt.id});
      });
      grid.append(card);
    }
  }

  async function save(change) {
    if (busy || !canEdit) return;
    busy = true;
    draw();
    say('Сохраняем настройки…');
    try {
      const d = await cfgApi(flow, change);
      if (!live()) return;
      if ((change.xhttp&&!d.xhttp?.managed)||('disable_xhttp_ping' in change && d.disable_xhttp_ping !== change.disable_xhttp_ping) ||
          ('fingerprint' in change && d.fingerprint !== change.fingerprint) ||
          ('mode' in change && d.mode !== change.mode)) {
        throw Error('Панель не подтвердила изменение. Обновите страницу.');
      }
      readPing(d);
      currentMode = d.mode;
      fingerprint = d.fingerprint || '';
      if (Array.isArray(d.modes) && d.modes.length) modes = d.modes;
      if(d.recommended)presetUI?.render(d,change.preset);
      const action=change.preset?.action;
      if(action==='apply'||action==='recommend'||action==='least_ping'){
        // The native React form owns its own copy of balancer_settings.
        // Re-read it before the next manual save can undo this selection.
        say('Настройки сохранены. Обновляем редактор…');
        window.location.reload();
        return;
      }
      say(({create:'Шаблон сохранён в проекте.',update:'Шаблон обновлён.',delete:'Шаблон удалён.'})[action]||'Настройки сохранены. Пересоберите план и нажмите «Применить изменения».');
    } catch (e) {
      if (live()) say(e.message, true);
    } finally {
      if (live()) { busy = false; draw(); }
    }
  }

  try {
    const d = await cfgApi(flow);
    canEdit = d.can_edit === true;
    if (!live()) return;
    readPing(d);
    const account = d.transit_service;
    if (account && account.squad === 'System') {
      service.append(
        element('strong', 'Служебный доступ · System'),
        element('span', account.username, 'xj-muted'),
        element('p', 'Транзитных входов в этом Flow — ' + account.inbounds +
          '. Сквад общий для транзитных аккаунтов проекта. Клиентский сквад задаётся отдельно.', 'xj-muted'),
        element('small', 'Последняя сверка · ' + new Date(account.checked_at).toLocaleString('ru-RU'), 'xj-muted')
      );
      service.hidden = false;
    }
    currentMode = d.mode || '';
    if(d.recommended && Array.isArray(d.presets)){
      presetUI=cfgPresetEditor(presets,save);
      presetUI.render(d);
      presets.hidden=false;
    }
    if (Array.isArray(d.fingerprints) && d.fingerprints.length) {
      fingerprint = d.fingerprint || '';
      for (const id of ['', ...d.fingerprints]) {
        const option = element('option', id ? (labels[id] || id) : 'По настройкам блоков');
        option.value = id;
        fp.append(option);
      }
      field.hidden = false;
      hint.hidden = false;
    }
    if (!Array.isArray(d.modes) || !d.modes.some(item => item.id === currentMode)) {
      canEdit = false;
      draw();
      throw Error('Не удалось подтвердить режим сборки. Обновите редактор.');
    }
    modes = d.modes;
    draw();
  } catch (e) {
    if (live()) {
      summary.textContent = 'Не удалось загрузить настройки конфигуратора.';
      say(e.message, true);
    }
  }
}
