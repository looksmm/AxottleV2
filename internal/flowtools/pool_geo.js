// Transit Pool «Гео» tab — backed natively by GET /api/v1/node-groups/{id}/geo
// and POST /api/v1/node-groups/{id}/geo/check, using Axottle's native tab/card tokens.

const geminiBlockedCountries = new Set(['RU', 'BY', 'CN', 'HK', 'MO', 'IR', 'KP', 'SY', 'CU', 'SD', 'AF']);

function geminiStatusForRow(row) {
  if (row?.gemini?.label) {
    // Keep the result calculated by the server, including its confidence level.
    const labels = {
      'Доступен':'Available', 'Заблокирован':'Blocked', 'Вероятно блок':'Likely blocked',
      'По YouTube':'Based on YouTube', 'Риск блока':'Risk of blocking', 'Только CF':'Cloudflare only',
      'WARP не активен':'WARP inactive', 'Psiphon не активен':'Psiphon inactive', 'Нет данных':'No data'
    };
    const match = /^(.+?)( \([A-Z]{2}\))?$/.exec(row.gemini.label);
    if (match && Object.hasOwn(labels, match[1]) && flowText(false,true)) {
      return {...row.gemini, label: labels[match[1]] + (match[2] || '')};
    }
    return row.gemini;
  }
  const gCode = googleRegionCode(row.google);
  const ytCode = (row.youtube || '').toUpperCase();
  const cfCode = (row.cloudflare || '').toUpperCase();
  if (row.mode === 'warp' && row.warp !== 'on' && row.warp !== 'plus') {
    return {state: 'muted', label: flowText('WARP не активен','WARP inactive')};
  }
  if (!row.ip && !gCode && !ytCode && !cfCode) {
    if (row.mode === 'psiphon') return {state: 'muted', label: flowText('Psiphon не активен','Psiphon inactive')};
    return {state: 'muted', label: flowText('Нет данных','No data')};
  }
  if (gCode) {
    if (geminiBlockedCountries.has(gCode)) return {state: 'crit', label: flowText('Заблокирован (','Blocked (') + gCode + ')'};
    return {state: 'ok', label: flowText('Доступен (','Available (') + gCode + ')'};
  }
  if (ytCode) {
    if (geminiBlockedCountries.has(ytCode)) return {state: 'crit', label: flowText('Вероятно блок (','Likely blocked (') + ytCode + ')'};
    return {state: 'warn', label: flowText('По YouTube (','Based on YouTube (') + ytCode + ')'};
  }
  if (cfCode) {
    if (geminiBlockedCountries.has(cfCode)) return {state: 'crit', label: flowText('Риск блока (','Risk of blocking (') + cfCode + ')'};
    return {state: 'warn', label: flowText('Только CF (','Cloudflare only (') + cfCode + ')'};
  }
  return {state: 'muted', label: flowText('Нет данных','No data')};
}

function isTransitPoolView() {
  const params = new URLSearchParams(location.search);
  return params.get('kind') === 'transit_pool';
}

function findPoolTopBar() {
  const main = document.querySelector('main');
  if (!main) return null;
  const candidates = [...main.querySelectorAll('button, [role=tab]')].filter(el => {
    const t = el.textContent.trim();
    return /^(Холст|Canvas|Настройки|Settings)$/i.test(t) && !el.closest('[role=dialog],dialog');
  });
  for (const el of candidates) {
    const bar = el.parentElement;
    if (!bar) continue;
    const kids = [...bar.children];
    const canvasBtn = kids.find(c => /^(Холст|Canvas)$/i.test(c.textContent.trim()));
    const settingsBtn = kids.find(c => /^(Настройки|Settings)$/i.test(c.textContent.trim()));
    if (canvasBtn && settingsBtn) {
      return {bar, canvasBtn, settingsBtn};
    }
  }
  return null;
}

const poolGeoState = {poolID: '', active: false, hiddenNodes: [], savedClasses: null};

function findPoolGeoHost(bar) {
  const main = document.querySelector('main');
  if (!main || !bar) return null;
  let cur = bar;
  while (cur && cur.parentElement && cur.parentElement !== main) {
    const parent = cur.parentElement;
    if ([...parent.children].length >= 2 && cur.nextElementSibling) {
      return {container: parent, headerRow: cur};
    }
    cur = parent;
  }
  return {container: main, headerRow: bar};
}

function setGeoTabVisualState(tabBtn, topBar, active) {
  if (!tabBtn || !topBar) return;
  const {canvasBtn, settingsBtn} = topBar;
  const native=[canvasBtn,settingsBtn];
  const attrs=['aria-selected','aria-pressed','tabindex','data-state'];
  if(active){
    if(poolGeoState.savedClasses)return;
    const selected=native.find(btn=>btn.getAttribute('aria-selected')==='true'||btn.getAttribute('aria-pressed')==='true'||btn.dataset.state==='active')||canvasBtn;
    const inactive=native.find(btn=>btn!==selected);
    poolGeoState.savedClasses=native.map(btn=>({btn,cls:btn.className,attrs:attrs.map(name=>btn.getAttribute(name))}));
    tabBtn.className=selected.className;
    for(const btn of native){
      btn.className=inactive.className;btn.setAttribute('aria-selected','false');btn.tabIndex=-1;
      if(btn.hasAttribute('aria-pressed'))btn.setAttribute('aria-pressed','false');
      if(btn.hasAttribute('data-state'))btn.dataset.state='inactive';
    }
    topBar.bar.dataset.axoGeoActive='true';
  } else if(poolGeoState.savedClasses){
    tabBtn.className=canvasBtn.className;
    for(const {btn,cls,attrs:values} of poolGeoState.savedClasses){
      btn.className=cls;
      attrs.forEach((name,index)=>values[index]===null?btn.removeAttribute(name):btn.setAttribute(name,values[index]));
    }
    delete topBar.bar.dataset.axoGeoActive;
    poolGeoState.savedClasses=null;
  }
  tabBtn.setAttribute('aria-selected',String(active));tabBtn.tabIndex=active?0:-1;
}

function closePoolGeo(topBar) {
  poolGeoState.active = false;
  document.querySelector('[data-axo-pool-geo-panel]')?.remove();
  for (const el of poolGeoState.hiddenNodes) {
    if (el && el.isConnected) el.hidden = false;
  }
  poolGeoState.hiddenNodes = [];
  const btn = document.querySelector('[data-axo-pool-geo-tab]');
  if (btn && topBar) setGeoTabVisualState(btn, topBar, false);
}

function mountPoolGeoTab(poolID) {
  if (!poolID || !isTransitPoolView()) {
    closePoolGeo(findPoolTopBar());
    document.querySelector('[data-axo-pool-geo-tab]')?.remove();
    poolGeoState.poolID = '';
    return;
  }
  const topBar = findPoolTopBar();
  if (!topBar) return;
  const {bar, canvasBtn, settingsBtn} = topBar;

  if (poolGeoState.poolID !== poolID) {
    closePoolGeo(topBar);
    poolGeoState.poolID = poolID;
  }

  let tabBtn = bar.querySelector('[data-axo-pool-geo-tab]');
  if (!tabBtn) {
    tabBtn = document.createElement('button');
    tabBtn.type = 'button';
    tabBtn.dataset.axoPoolGeoTab = poolID;
    const inactiveSample = settingsBtn.getAttribute('aria-selected') === 'true' ? canvasBtn : settingsBtn;
    tabBtn.className = inactiveSample.className;
    if (canvasBtn.getAttribute('role') === 'tab') tabBtn.setAttribute('role', 'tab');
    tabBtn.setAttribute('aria-selected', 'false');
    tabBtn.textContent = flowText('Гео','Geo');
    tabBtn.id='axo-pool-geo-tab';
    tabBtn.tabIndex=-1;
    tabBtn.setAttribute('aria-controls','axo-pool-geo-panel');
    if(!bar.dataset.axoGeoKeys){
      bar.dataset.axoGeoKeys='1';
      bar.addEventListener('keydown',event=>{
        const tabs=[...bar.children].filter(el=>el.matches('button,[role=tab]'));
        const i=tabs.indexOf(event.target.closest('button,[role=tab]'));
        if(i<0||!bar.querySelector('[data-axo-pool-geo-tab]'))return;
        const next={ArrowLeft:(i+tabs.length-1)%tabs.length,ArrowRight:(i+1)%tabs.length,Home:0,End:tabs.length-1}[event.key];
        if(next===undefined)return;
        event.preventDefault();event.stopPropagation();tabs[next].click();tabs[next].focus();
      },true);
    }
    bar.append(tabBtn);

    const onNativeTab = () => {
      if (poolGeoState.active) closePoolGeo(findPoolTopBar());
    };
    if (!canvasBtn.dataset.axoPoolGeoBound) {
      canvasBtn.dataset.axoPoolGeoBound = '1';
      canvasBtn.addEventListener('click', onNativeTab, true);
    }
    if (!settingsBtn.dataset.axoPoolGeoBound) {
      settingsBtn.dataset.axoPoolGeoBound = '1';
      settingsBtn.addEventListener('click', onNativeTab, true);
    }
  }
  tabBtn.dataset.axoPoolGeoTab = poolID;
  tabBtn.onclick = e => {
    e.preventDefault();
    e.stopPropagation();
    if (poolGeoState.active) return;
    openPoolGeo(poolID, findPoolTopBar());
  };
}

async function poolGeoApi(path, method = 'GET', body) {
  const headers = {'X-Axottle-Project': project()};
  const opt = {method, headers, cache: 'no-store'};
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  const r = await fetch('/api/v1/' + path, opt);
  const d = await r.json().catch(() => ({}));
  if (!r.ok) {
    throw Error(({
      401: flowText('Войдите в панель заново.','Sign in again.'),
      403: flowText('Недостаточно прав для просмотра гео пула.','You do not have permission for this pool check.'),
      404: flowText('Пул не найден.','Pool not found.'),
      429: flowText('Слишком много проверок, повторите чуть позже.','Too many checks. Try again later.')
    })[r.status] || flowText('Панель вернула HTTP ','The panel returned HTTP ') + r.status + '.');
  }
  return d;
}

function openPoolGeo(poolID, topBar) {
  if (!topBar) return;
  const hostInfo = findPoolGeoHost(topBar.bar);
  if (!hostInfo) return;
  closePoolGeo(topBar);
  poolGeoState.active = true;

  const tabBtn = topBar.bar.querySelector('[data-axo-pool-geo-tab]');
  setGeoTabVisualState(tabBtn, topBar, true);

  const {container, headerRow} = hostInfo;
  const toHide = [];
  for (const child of container.children) {
    if (child === headerRow || child.contains(topBar.bar) || child.dataset?.axoPoolGeoPanel) continue;
    if (!child.hidden) {
      child.hidden = true;
      toHide.push(child);
    }
  }
  poolGeoState.hiddenNodes = toHide;

  const box = element('section', '', 'axo-ext-card axo-pool-geo-panel');
  box.dataset.axoPoolGeoPanel = poolID;
  box.id='axo-pool-geo-panel';box.setAttribute('role','tabpanel');box.setAttribute('aria-labelledby',tabBtn.id);
  const reference=toHide[0];
  if(reference){
    const style=getComputedStyle(reference);
    box.style.marginInline=style.marginInline;box.style.marginBlockStart=style.marginBlockStart;
    const title=reference.querySelector('h2,h3'),copy=reference.querySelector('p');
    if(title){const t=getComputedStyle(title);box.style.setProperty('--geo-heading-size',t.fontSize);box.style.setProperty('--geo-heading-weight',t.fontWeight);}
    if(copy)box.style.setProperty('--geo-copy-size',getComputedStyle(copy).fontSize);
  }
  if (headerRow.parentElement === container) headerRow.after(box);
  else container.append(box);

  const workspace = project();
  return renderPoolGeo(box,poolID,() => box.isConnected && poolGeoState.active && poolGeoState.poolID === poolID && project() === workspace);
}
function renderPoolGeo(box,poolID,live) {

  const head = element('div', '', 'xj-head');
  const titleBox = element('div', '', 'xj-title');
  const heading = element('h3', flowText('Гео и доступность Gemini в пуле','Pool regions and Gemini availability'));
  const subtitle = element('p', flowText('Загружаем ноды пула…','Loading pool nodes…'), 'xj-muted');
  titleBox.append(heading, subtitle);

  const actions = element('div', '', 'xj-tools');
  const checkAllBtn = flowButton(flowText('Проверить все ноды','Check all nodes'), 'primary');
  checkAllBtn.dataset.geoCheckAll = '';
  checkAllBtn.type = 'button';
  checkAllBtn.disabled = true;
  const refreshBtn = flowButton(flowText('Обновить','Refresh'));
  refreshBtn.dataset.geoRefresh = '';
  refreshBtn.type = 'button';
  actions.append(checkAllBtn, refreshBtn);
  head.append(titleBox, actions);

  const summaryBar = element('div', '', 'axo-pool-geo-summary');
  const status = element('p', '', 'xj-feedback');
  status.setAttribute('role', 'status');
  const listEl = element('div', '', 'axo-pool-geo-list');
  box.append(head, summaryBar, status, listEl);

  let pollTimer = 0;
  let loading = false;
  const controls = new Map();
  function setBusy(busy) {
    loading = busy;
    refreshBtn.disabled = busy;
    checkAllBtn.disabled = busy || !controls.size;
    for (const button of controls.values()) button.disabled = busy;
  }
  function resetResults() {
    clearTimeout(pollTimer);
    controls.clear();
    summaryBar.replaceChildren();
    listEl.replaceChildren();
  }

  function renderData(data) {
    resetResults();
    if (data?.pool_id !== poolID || !Array.isArray(data.members) || data.members.some(m=>!m?.node_id)) {
      throw Error(flowText('Получен неполный ответ. Обновите список.', 'Incomplete response. Refresh the list.'));
    }
    const members = data.members;
    const sum = data.summary || {};

    subtitle.textContent = (data.pool_name ? data.pool_name + ' · ' : '') +
      flowText('Нод в пуле: ','Nodes in pool: ') + members.length + flowText('. Проверка выполняется на нодах и сохраняется в движке панели.','. Checks run on the nodes and results are stored in the panel.');

    summaryBar.append(
      element('span', flowText('Активных: ','Active: ') + (sum.active_members || 0) + ' / ' + members.length, 'axo-geo-pill axo-geo-pill-muted'),
      element('span', flowText('Проверено: ','Checked: ') + (sum.checked_members || 0), 'axo-geo-pill axo-geo-pill-accent'),
      element('span', flowText('Gemini доступен: ','Gemini available: ') + (sum.gemini_ok_members || 0), 'axo-geo-pill ' + ((sum.gemini_ok_members || 0) > 0 ? 'axo-geo-pill-ok' : 'axo-geo-pill-muted'))
    );
    if ((sum.pending_members || 0) > 0) {
      summaryBar.append(element('span', flowText('В процессе: ','Pending: ') + sum.pending_members, 'axo-geo-pill axo-geo-pill-warn'));
    }

    if (!members.length) {
      listEl.append(element('p', flowText('В этом пуле пока нет подключённых нод. Добавьте ноды на холсте пула.','No nodes in this pool yet. Add nodes on the pool canvas.'), 'xj-muted'));
      checkAllBtn.disabled = true;
      return;
    }

    for (const m of members) {
      const card = element('div', '', 'axo-pool-geo-node');
      const top = element('div', '', 'axo-pool-geo-node-head');
      const meta = element('div', '', 'axo-pool-geo-meta');

      const link = element('a', '', 'axo-pool-geo-name');
      link.href = '/new/nodes/' + encodeURIComponent(m.node_id);
      if (m.country_code) {
        const img = document.createElement('img');
        img.src = '/assets/flags/' + m.country_code.toLowerCase() + '.svg';
        img.alt = m.country_code;
        img.className = 'axo-flag-sm';
        link.append(img);
      }
      link.append(document.createTextNode(m.name || m.node_id));
      meta.append(link);

      const pills = element('div', '', 'axo-pool-geo-pills');
      const stateLabel = m.drained ? flowText('Выведена из ротации','Drained') : (m.enabled ? flowText('В пуле','In pool') : flowText('Отключена','Disabled'));
      pills.append(element('span', stateLabel, 'axo-geo-pill ' + (m.enabled && !m.drained ? 'axo-geo-pill-ok' : 'axo-geo-pill-muted')));
      const direct = !m.egress_mode || m.egress_mode === 'Напрямую';
      pills.append(element('span', direct ? flowText('Напрямую','Direct') : m.egress_mode, 'axo-geo-pill ' + (direct ? 'axo-geo-pill-muted' : 'axo-geo-pill-accent')));
      const agentless = m.agent_status === 'agentless';
      if (agentless) {
        pills.append(element('span', flowText('Без агента','Agentless'), 'axo-geo-pill axo-geo-pill-muted'));
      } else if (m.agent_status && m.agent_status !== 'online') {
        pills.append(element('span', flowText('Агент: ','Agent: ') + m.agent_status, 'axo-geo-pill axo-geo-pill-crit'));
      }
      meta.append(pills);

      const job = m.region_check || {};
      const btn = flowButton(job.state === 'pending' ? flowText('Проверяется…','Checking…') : flowText('Проверить регион','Check region'));
      btn.type = 'button';
      btn.dataset.geoCheck = m.node_id;
      btn.disabled = true;
      const eligible = data.can_check === true && m.can_check === true && m.enabled === true &&
        !m.drained && m.agent_status === 'online' && (!job.agent_status || job.agent_status === 'online') &&
        ['idle','done','timeout'].includes(job.state);
      if (eligible) {
        controls.set(m.node_id,btn);
        btn.onclick = () => triggerCheck(m.node_id);
      }
      top.append(meta, btn);

      const note = element('p', '', 'xj-muted');
      note.setAttribute('role', 'status');
      const hasRows = !agentless && job.state !== 'no_agent' && Array.isArray(job.rows) && job.rows.length > 0;
      if (agentless) {
        note.textContent = flowText('Для этой ноды выбран режим «Без агента». Замер с ноды отключён.','Agentless mode is enabled. Checks from this node are off.');
      } else if (job.state === 'pending') {
        note.textContent = hasRows ? flowText('Обновляем замер с ноды… (ниже показан предыдущий результат)','Updating the check… Previous result shown below.') : flowText('Ожидаем замер с ноды…','Waiting for the node…');
      } else if (job.state === 'no_agent') {
        note.textContent = flowText('Нет подключённого агента для замера.', 'No agent is connected for this check.');
      } else if (job.state === 'timeout') {
        note.textContent = flowText('Нода не вернула результат. Проверьте связь с агентом и таймер axottle-region.timer.','No response from the node. Check the agent connection and axottle-region.timer.');
        if (hasRows) note.textContent += flowText(' Ниже показан предыдущий результат.', ' Previous result shown below.');
      } else if (job.state === 'done' && hasRows) {
        const stamp = Date.parse(job.finished_at);
        note.textContent = Number.isFinite(stamp) ? flowText('Проверено ','Checked ') + new Date(stamp).toLocaleString(flowText('ru-RU','en-GB')) + '.' : flowText('Последний результат','Last result');
      } else if (!eligible) {
        note.textContent = flowText('Нет результатов.', 'No results.');
      } else {
        note.textContent = flowText('Проверка ещё не запускалась. Нажмите «Проверить регион».','No checks yet. Select Check region to start.');
      }

      card.append(top, note);
      if (hasRows) {
        const wrap = element('div', '', 'axo-region-results');
        wrap.append(renderRegionTable(job.rows, true));
        card.append(wrap);
      }
      listEl.append(card);
    }

    if (data.can_check !== true) {
      subtitle.textContent += flowText(' Для запуска нужно право управления нодами.', ' Node operation permission is required to run checks.');
    } else if (!controls.size) {
      subtitle.textContent += flowText(' Сейчас нет доступных нод для запуска.', ' No nodes are available to check right now.');
    }
    if ((sum.pending_members || 0) > 0 && live()) {
      pollTimer = setTimeout(() => { if (live()) void loadPool(true); }, 3200);
    }
  }

  async function loadPool(silent = false) {
    if (loading || !live()) return;
    setBusy(true);
    if (!silent) {
      status.textContent = '';
      status.dataset.error = 'false';
    }
    try {
      const data = await poolGeoApi('node-groups/' + encodeURIComponent(poolID) + '/geo', 'GET');
      if (!live()) return;
      renderData(data);
    } catch (e) {
      if (live()) {
        resetResults();
        subtitle.textContent = flowText('Не удалось загрузить ноды пула.','Could not load the pool nodes.');
        status.textContent = e.message;
        status.dataset.error = 'true';
      }
    } finally {
      if (live()) setBusy(false);
    }
  }

  async function triggerCheck(nodeID = '') {
    if (loading || !live() || !controls.size || (nodeID && !controls.has(nodeID))) return;
    setBusy(true);
    status.dataset.error = 'false';
    status.textContent = nodeID ? flowText('Отправляем запрос проверки на ноду…','Requesting a check from the node…') : flowText('Запускаем проверку региона на нодах пула…','Starting region checks on pool nodes…');
    try {
      const data = await poolGeoApi('node-groups/' + encodeURIComponent(poolID) + '/geo/check', 'POST', nodeID ? {node_id: nodeID} : {});
      if (!live()) return;
      renderData(data);
      status.textContent = data.started
        ? flowText('Запросы отправлены (','Checks requested (') + data.started + flowText('). Результаты обновляются автоматически.','). Results refresh automatically.')
        : flowText('Новых проверок нет. Обновите список через несколько секунд.','No new checks were started. Refresh the list in a few seconds.');
    } catch (e) {
      if (live()) {
        resetResults();
        subtitle.textContent = flowText('Обновите список перед повтором.', 'Refresh the list before trying again.');
        status.textContent = e.message;
        status.dataset.error = 'true';
      }
    } finally {
      if (live()) setBusy(false);
    }
  }

  checkAllBtn.onclick = () => triggerCheck('');
  refreshBtn.onclick = () => loadPool(false);
  void loadPool(false);
  return () => clearTimeout(pollTimer);
}
