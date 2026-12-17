// Configuration on the node changes only its own systemd service. Client
// delivery always requires a separate, reviewed Flow plan.
function mountTCPRelay(container,node) {
  opsMount(container,'tcp-relay:'+node,box=>{
    const live=opsScope(box);
    box.hidden=true;
    box.className='axo-ext-card axo-region';
    const status=element('p','','xj-muted');
    status.setAttribute('role','status');
    const body=element('div','','axo-cfg-presets');
    const buttons=element('div','','flex flex-wrap items-center gap-2');
    box.append(element('h3','TCP-ретранслятор'),body,status,buttons);
    const backends=[['nginx','Nginx Stream'],['systemd','systemd-socket-proxyd']];
    let busy=false;
    async function request(action,payload={}){
      if(!live())throw Error('Карточка закрыта.');
      const r=await fetch('/api/v1/nodes/install/relay-'+action,{
        method:'POST',headers:{'X-Axottle-Project':project(),'Content-Type':'application/json','X-Axottle-Action':'flow-tools'},
        body:JSON.stringify({node_id:node,...payload}),cache:'no-store'
      });
      const d=await r.json().catch(()=>({}));
      if(!r.ok)throw Error(d.error||'Ошибка управления Relay · HTTP '+r.status);
      return d;
    }
    function action(text,run,kind='outline'){
      const button=flowButton(text,kind,'md');
      button.type='button';
      button.onclick=async()=>{
        if(busy||!live())return;
        busy=true;
        const controls=box.querySelectorAll('button:not(:disabled),select:not(:disabled),input:not(:disabled)');
        for(const b of controls)b.disabled=true;
        try{await run();}
        catch(e){if(live()){try{await load();}catch{}status.textContent=e.message;}}
        finally{busy=false;for(const b of controls)b.disabled=false;}
      };
      buttons.append(button);
      return button;
    }
    function input(text,value,options){
      const label=element('label','','xj-field');
      const el=element(options?'select':'input','',options?'xj-select':'axo-input');
      if(options){
        for(const [id,title] of options){
          const opt=element('option',title);
          opt.value=id;
          el.append(opt);
        }
      }else el.type='number';
      el.value=String(value);
      label.append(element('span',text),el);
      body.append(label);
      return el;
    }
    async function load(){
      const d=await request('status');
      if(!live())return;
      buttons.replaceChildren();body.replaceChildren();
      const labels={pending:'Ожидает проверки',verified:'Проверка TLS пройдена',disabled:'Отключён',removing:'Отключение не подтверждено'};
      status.textContent=(labels[d.state]||'Нет данных')+' · '+opsDate(d.updated_at);
      if(d.checked_at){
        const label=d.healthy?'TLS через мост подтверждён':'Проверка службы или TLS не пройдена';
        body.append(element('p','Watch · '+label+' · '+opsDate(d.checked_at),'xj-muted'));
      }
      if(d.site){
        body.append(element('strong','Локальная страница · '+d.site.domain),
          element('p',d.site.template+' · '+(d.site.unknown==='reject'?'Неизвестный SNI отклоняется':'Прочие запросы остаются на ноде')+' · '+(d.site_healthy==null?'Ожидаем Watch':d.site_healthy?'HTTP и HTTPS работают':'Ошибка страницы'),'xj-muted'));
      }
      if(d.site_pending)body.append(element('p','Настройка страницы не подтверждена. Нажмите «Проверить и восстановить».','xj-muted'));
      const current=d.backend||'systemd';
      const service=input('Служба TCP',current,backends);
      if(d.state==='disabled'){
        const data=await request('targets',{connection_id:d.connection_id});
        if(!live())return;
        if(!data.targets?.length){status.textContent='Нет доступных входов VLESS XHTTP + REALITY на 443.';action('Обновить',load);return;}
        const target=input('Мост',d.target_id,[['','Выберите мост'],...data.targets.map(n=>[n.id,n.name+' · '+n.domain+':443'])]);
        const port=input('Входной порт TCP',d.port);
        const limit=input('Лимит соединений',d.limit);
        action('Включить и проверить',async()=>{
          if(!target.value)throw Error('Выберите действующий мост.');
          status.textContent='Проверяем подключение…';
          await request('verify',{backend:service.value,target_id:target.value,port:Number(port.value),limit:Number(limit.value)});
          await load();
        },'primary');
        return;
      }
      body.append(element('strong',(d.client_address||d.listen_ip)+':'+d.port+' → '+d.server_name+':443'),
        element('p','Слушает '+d.listen_ip+' · мост '+d.target_ip+' · до '+d.limit+' соединений · TCP NoDelay','xj-muted'),
        element('p','Для изменения моста или порта сначала отключите службу. Действующие привязки Flow защищены.','xj-muted'));
      if(d.state!=='removing'){
        const hint=element('p','','xj-muted');
        body.append(hint);
        const switcher=action('Переключить службу',async()=>{
          if(service.value===current || !window.confirm('Переключить все соединения этой ноды на '+service.selectedOptions[0].textContent+'? Клиентам потребуется переподключение.'))return;
          status.textContent='Подготавливаем службу и проверяем TLS. Установка пакетов может занять несколько минут…';
          await request('switch',{backend:service.value});
          await load();
        },'primary');
        service.onchange=()=>{
          switcher.hidden=service.value===current;
          hint.textContent=switcher.hidden?'':(service.value==='nginx'?'Если нужно, агент установит nginx и libnginx-mod-stream через APT. ':'')+'Соединения прервутся на время переключения. Адрес клиента, мост и настройки Flow сохранятся.';
        };
        service.onchange();
        if(d.site||d.site_pending)service.disabled=true;
        if(d.can_site&&!d.site_pending&&d.site)action('Отключить страницу',async()=>{
          if(!window.confirm('Отключить страницу для всех Flow? Все TCP-соединения снова пойдут на мост.'))return;
          await request('site',{page:{enabled:false,expected_updated_at:d.updated_at,site:null}});await load();
        });
        if(d.can_site)body.append(element('p','Домен и шаблон можно выбрать в свойствах блока Nginx Stream на холсте Flow.','xj-muted'));
      }else service.disabled=true;
      if(d.state!=='removing')action('Проверить и восстановить',async()=>{
        status.textContent='Агент проверяет службу и подключение к мосту…';
        await request('verify');await load();
      });
      if(!d.site&&!d.site_pending)action('Отключить',async()=>{
        if(!window.confirm('Остановить TCP-ретранслятор и удалить его файлы службы? Агент останется на ноде.'))return;
        status.textContent='Проверяем привязки и отключаем службу…';
        await request('remove');await load();
      });
    }
    void (async()=>{
      try{
        const info=await opsGet('nodes/'+encodeURIComponent(node));
        if(!live()||info?.node_type!=='relay')return;
        box.hidden=false;
        await load();
      }catch(e){if(live()&&!box.hidden){status.textContent=e.message;action('Повторить',load);}}
    })();
  },true);
}
