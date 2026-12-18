// The embedded engine can read an imported backup ledger without connecting
// to the archive store. Never offer restore or mutation controls in this mode.
export function createBackupHistory({React,Button}) {
  const format = new Intl.DateTimeFormat('ru-RU',{dateStyle:'medium',timeStyle:'short'});
  const statuses = {pending:'В очереди',running:'В работе',success:'Успешно',succeeded:'Успешно',failed:'Ошибка',cancelled:'Отменено'};
  return function BackupHistory() {
    const [attempt,refresh] = React.useReducer(n=>n+1,0);
    const [state,update] = React.useState({});
    React.useEffect(()=>{
      const controller = new AbortController();
      update({});
      fetch('/api/v1/engine/backups',{cache:'no-store',signal:controller.signal})
        .then(async r=>{
          if (!r.ok) throw Error(r.status===403 ? 'Для просмотра нужна роль с доступом к резервным копиям всей панели.' : 'Не удалось прочитать журнал копий.');
          const data = await r.json();
          if (!Array.isArray(data.runs) || !Array.isArray(data.profiles)) throw Error('Некорректный формат журнала.');
          if (!controller.signal.aborted) update({data});
        }).catch(e=>{ if (!controller.signal.aborted) update({error:e.message}); });
      return ()=>controller.abort();
    },[attempt]);
    const d = state.data;
    const profiles = new Map(d?.profiles.map(p=>[p.id,p.name]));
    return <section className="space-y-4" data-engine-screen="backup-history">
      <div className="axo-studio-bar"><h1 className="text-xl font-semibold">Резервные копии</h1>
        <Button variant="outline" disabled={!d && !state.error} onClick={refresh}>Обновить</Button></div>
      <p>Журнал хранится в базе панели. Встроенный Engine показывает историю. Создание и восстановление архивов из панели недоступны.</p>
      {state.error ? <p role="alert">{state.error}</p> : !d ? <p role="status">Загружаем журнал…</p> : <>
        <section className="axo-ext-card"><h2>Профили · {d.profiles.length}</h2>
          {d.profiles.length===0 ? <p>Нет сохранённых профилей.</p> : <ul>{d.profiles.map(p=>
            <li className="axo-studio-bar" key={p.id}><strong>{p.name}</strong><span>{p.target_type}</span>
            <span>{p.encrypted?'С шифрованием':'Без шифрования'}</span></li>)}</ul>}</section>
        <section className="axo-ext-card"><h2>Последние операции · {d.runs.length}</h2>
          {d.runs.length===0 ? <p>В журнале пока нет операций.</p> : <ul>{d.runs.map(r=>
            <li className="axo-studio-bar" key={r.id}><strong>{profiles.get(r.profile_id)||'Профиль удалён'}</strong>
              <time dateTime={r.created_at}>{format.format(new Date(r.created_at))}</time>
              <span>{statuses[r.status]||r.status}</span>
              {r.size_bytes!=null && <span>{(r.size_bytes/1048576).toLocaleString('ru-RU',{maximumFractionDigits:2})} МБ</span>}
            </li>)}</ul>}
        </section></>}
    </section>;
  };
}
