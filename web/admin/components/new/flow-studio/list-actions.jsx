// Both the full editor and the embedded project directory use the same controls
// and permission checks. Each dialog belongs to one project and one revision.
export function createListActions({
  React,
  Button,
  Modal,
  Input,
  Field,
  Trash,
  useRights,
  useLanguage,
  api,
}) {
  function Actions({ item, refresh, point = false, children }) {
    const { can } = useRights();
    const { lang } = useLanguage();
    const t = (ru, en) => (lang === 'en' ? en : ru);
    const [mode, open] = React.useState('');
    const [value, setValue] = React.useState('');
    const [plan, setPlan] = React.useState(null);
    const [error, fail] = React.useState('');
    const [busy, wait] = React.useState(false);
    const serial = React.useRef(0);
    const saving = React.useRef(false);
    React.useEffect(
      () => () => {
        ++serial.current;
      },
      [],
    );
    const editing = mode === 'edit',
      name = item.name;
    const url = '/api/v1/' + (point ? 'node-groups/' : 'connection-units/') + encodeURIComponent(item.id);
    const rename = t('Переименовать', 'Rename'),
      remove = t('Удалить', 'Delete');
    const noun = point ? t('внутреннюю точку', 'internal point') : 'Flow';
    const canEdit = point && can('connection_units.edit');
    const canRemove =
      can('connection_units.delete') && (point || !item.active_version_id || can('connection_units.apply'));
    const locked =
      point && item.balancer_usage_count > 0
        ? t('Сначала отвяжите точку от балансировщика.', 'Unlink this point from the balancer first.')
        : point && item.flow_usage_count > 0
          ? t(
              'Уберите точку из связанных Flow и примените изменения.',
              'Remove this point from linked Flows and apply the changes.',
            )
          : point && !item.revision
            ? t('Обновите список.', 'Refresh the list.')
            : '';
    const close = () => {
      if (saving.current) return;
      ++serial.current;
      open('');
      setPlan(null);
      fail('');
    };
    function message(e) {
      const reason = [
        e?.code,
        e?.message,
        e?.data?.code,
        e?.error,
        e?.body?.code,
        e?.response?.data?.code,
        e?.status,
      ].join(' ');
      if (/in_use|pool in use/.test(reason))
        return t(
          'Точка используется в Flow или балансировщике. Обновите список.',
          'A Flow or balancer still uses this point. Refresh the list.',
        );
      if (/incomplete/.test(reason))
        return t(
          'Очистка прервана. Откройте удаление повторно, чтобы завершить его.',
          'Cleanup was interrupted. Reopen this dialog to resume.',
        );
      if (e?.code === 'pool.name_taken')
        return t(
          'В этом проекте уже есть пул с таким названием. Укажите другое название.',
          'This project already has a pool with that name. Choose another name.',
        );
      if (/changed|409/.test(reason))
        return t(
          'Данные изменились. Обновите список и проверьте ещё раз.',
          'Data changed. Refresh the list and review again.',
        );
      if (/unsafe/.test(reason))
        return t('Проверьте принадлежность ресурсов в Remnawave.', 'Check resource ownership in Remnawave.');
      if (/busy/.test(reason))
        return t('Дождитесь завершения другой операции.', 'Finish the previous operation first.');
      if (/apply_required|403/.test(reason))
        return t('Недостаточно прав для этой операции.', 'Insufficient permissions.');
      return t(
        'Не удалось завершить операцию. Проверьте доступ к панели и Remnawave.',
        'Check access to the panel and Remnawave.',
      );
    }
    async function start(action) {
      const n = ++serial.current;
      setValue(action === 'edit' ? name : '');
      fail('');
      setPlan(null);
      open(action);
      if (point) return;
      try {
        const data = await api.get(url + '/delete-preview');
        if (n !== serial.current) return;
        if (!data?.revision || data.name !== name || typeof data.applied !== 'boolean')
          throw Error('changed');
        if (data.applied && !can('connection_units.apply')) throw Error('apply_required');
        setPlan(data);
      } catch (e) {
        if (n === serial.current) fail(message(e));
      }
    }
    const needName = !!plan?.applied;
    const valid = editing
      ? canEdit && item.revision && value.trim() && value.trim() !== name
      : canRemove && !locked && (point || (!!plan && plan.name === name && (!needName || value === name)));
    async function submit() {
      if (!valid || saving.current) return;
      saving.current = true;
      const n = serial.current;
      wait(true);
      fail('');
      try {
        if (editing) await api.patch(url, { name: value.trim(), revision: item.revision });
        else await api.delete(url + '?revision=' + encodeURIComponent(point ? item.revision : plan.revision));
      } catch (e) {
        if (n === serial.current) {
          fail(message(e));
          if (!point) setPlan(null);
        }
        return;
      } finally {
        saving.current = false;
        if (n === serial.current) wait(false);
      }
      if (n === serial.current) {
        close();
        await refresh();
      }
    }
    const list = (label, items) =>
      items?.length ? (
        <details>
          <summary className="cursor-pointer">
            {label} · {items.length}
          </summary>
          <ul className="mt-2 space-y-1 text-sm">
            {items.map((row) => (
              <li key={row.id} className="break-words">
                {row.name}
              </li>
            ))}
          </ul>
        </details>
      ) : null;
    const title = editing ? rename + ' ' + noun : remove + ' ' + noun + ' «' + name + '»?';
    const text = remove + ' ' + noun + ' ' + name;
    return (
      <>
        <div
          className="flex items-center gap-2"
          style={point ? undefined : { position: 'relative', zIndex: 2, marginLeft: 'auto' }}
        >
          {children}
          {canEdit && (
            <Button
              size="sm"
              variant="ghost"
              disabled={!item.revision}
              onClick={() => start('edit')}
              aria-label={rename + ' ' + name}
            >
              {rename}
            </Button>
          )}
          {canRemove && (
            <span title={locked || text}>
              <Button
                size="sm"
                variant="ghost"
                disabled={!!locked}
                onClick={() => start('delete')}
                aria-label={text}
                title={locked || text}
              >
                <Trash className="h-4 w-4" />
              </Button>
            </span>
          )}
        </div>
        {mode && (
          <Modal
            open
            onClose={close}
            title={title}
            footer={
              <div className="flex items-center gap-2">
                <Button variant="ghost" disabled={busy} onClick={close}>
                  {t('Отмена', 'Cancel')}
                </Button>
                <Button
                  variant={editing ? 'primary' : 'danger'}
                  disabled={busy || !valid}
                  loading={busy}
                  onClick={submit}
                >
                  {editing
                    ? t('Сохранить', 'Save')
                    : plan?.resuming
                      ? t('Завершить удаление', 'Finish removal')
                      : remove}
                </Button>
              </div>
            }
          >
            <div className="space-y-4 text-sm">
              {!editing && point && (
                <p>
                  {t(
                    'Удалятся холст и список серверов точки. Серверы и одноимённые Flow сохранятся.',
                    'The point and its canvas will be deleted. Servers and Flows with the same name will remain.',
                  )}
                </p>
              )}
              {!point && !plan && !error && (
                <p role="status">{t('Проверяем связи Flow…', 'Checking Flow dependencies…')}</p>
              )}
              {plan && !plan.applied && (
                <p>
                  {t(
                    'Удалятся черновик и история этого Flow. Внутренние точки сохранятся.',
                    'This draft and Flow history will be removed. Internal points will remain.',
                  )}
                </p>
              )}
              {needName && (
                <>
                  {plan.resuming && (
                    <p>
                      {t(
                        'Удаление началось ранее. Показаны оставшиеся действия.',
                        'Removal has already started. Only remaining actions are listed.',
                      )}
                    </p>
                  )}
                  <p>
                    {t(
                      'Клиенты потеряют этот маршрут. Удалятся Flow, черновик, история и перечисленные ресурсы Remnawave.',
                      'Clients will lose this route. The Flow, draft, history and listed Remnawave resources will be deleted.',
                    )}
                  </p>
                  {list(t('Хосты', 'Hosts'), plan.hosts)}
                  {list(t('Шаблоны', 'Templates'), plan.templates)}
                  {plan.account && (
                    <p>
                      {t('Служебный аккаунт · ', 'Service account · ')}
                      {plan.account}
                    </p>
                  )}
                  {list(
                    t(
                      'Профили, из которых уберём маршруты Flow',
                      'Profiles where Flow routes will be removed',
                    ),
                    plan.profiles,
                  )}
                  <p>
                    {t(
                      'Ноды, профили, сквады и внутренние точки сохранятся. При обновлении профиля возможны переподключения.',
                      'Nodes, profiles, squads and internal points will remain. Profile updates may briefly reconnect clients.',
                    )}
                  </p>
                  {plan.preserved?.length > 0 && (
                    <p>
                      {t('Сторонние и общие шаблоны сохранятся.', 'Custom and shared templates will remain.')}
                    </p>
                  )}
                </>
              )}
              {(editing || needName) && (
                <Field
                  label={
                    editing
                      ? t('Название', 'Name')
                      : t('Для подтверждения введите ', 'To confirm, type ') + name
                  }
                  required
                >
                  <Input
                    autoFocus
                    aria-label={editing ? t('Название', 'Name') : t('Название Flow', 'Flow name')}
                    maxLength={editing ? 120 : undefined}
                    value={value}
                    disabled={busy}
                    onChange={(e) => setValue(e.target.value)}
                    onKeyDown={(e) => {
                      if (editing && e.key === 'Enter' && !e.nativeEvent.isComposing) {
                        e.preventDefault();
                        submit();
                      }
                    }}
                  />
                </Field>
              )}
              {error && <p role="alert">{error}</p>}
            </div>
          </Modal>
        )}
      </>
    );
  }
  return function ListActions(props) {
    const { item } = props;
    return (
      <Actions
        key={[item.project_id, item.id, item.revision || item.updated_at, item.name].join('/')}
        {...props}
      />
    );
  };
}
