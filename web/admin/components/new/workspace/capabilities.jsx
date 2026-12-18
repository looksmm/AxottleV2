// Display only capabilities confirmed by this server. These pages must not
// prompt for bot tokens or grant credentials on a build that cannot use them.
export function createCapabilities({React,Button,mode}) {
  return function Capabilities(){
    const [state, report] = React.useState({});
    const [attempt,retry] = React.useReducer(n=>n+1,0);
    React.useEffect(()=>{
      const controller = new AbortController();
      report({});
      const path=mode==='auth'?'/api/v1/auth/providers':'/api/v1/engine/capabilities';
      fetch(path,{signal:controller.signal,cache:'no-store'}).then(async response=>{
        if (!response.ok) throw Error();
        const data = await response.json();
        if (!controller.signal.aborted) report({data});
      }).catch(()=>{if(!controller.signal.aborted) report({error:true});});
      return ()=>controller.abort();
    },[attempt]);
    const d = state.data;
    const methods = d?.providers?.filter(p=>p.enabled).map(p=>p.id==='password'?'Пароль':p.id);
    return <section className="axo-ext-card" data-engine-screen={mode}>
      <h2>{mode==='auth'?'Способы входа':'Подключение MCP'}</h2>
      {state.error ? <div role="alert">Не удалось проверить возможности панели. <Button variant="outline" onClick={retry}>Повторить</Button></div>
        : !d ? <p role="status">Проверяем возможности панели…</p>
        : mode==='auth' ? <>
          <p>{methods?.join(', ') || 'Нет активных способов входа'}</p>
          {!d.telegram_enabled && <p>Вход через Telegram отключён. Бот уведомлений работает отдельно.</p>}
          <div className="axo-studio-bar">
            <a className="axo-action" href="/new/settings?tab=accounts">Учётные записи и 2FA</a>
            <a className="axo-action" href="/new/settings?tab=telegram">Настроить уведомления</a>
          </div></>
        : d.mcp===false ? <p>В этой сборке Engine нет сервера MCP. Подключить клиент или выдать ему доступ здесь нельзя.</p>
        : <p>Проверьте совместимость сборки интерфейса с версией Core.</p>}
    </section>;
  };
}
