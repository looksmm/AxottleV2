'use strict';
function installation(form, domain, fingerprint, active) {
  const attach = form.remnawave_attach_mode === 'attach_existing';
  const bot = form.remnawave_attach_mode === 'bot_runner';
  const relay = form.remnawave_attach_mode === 'relay';
  const location = {};
  for (const k of [
    'country',
    'country_name',
    'country_flag',
    'city',
    'provider',
    'provider_id',
    'provider_logo_url',
    'provider_logo_asset',
  ])
    location[k] = String(form[k] || '').trim();
  location.country_code = location.country;
  return {
    name: form.name.trim(),
    notes: (form.description || '').trim(),
    ip: form.ip.trim(),
    ssh_port: Number(form.ssh_port),
    ssh_user: form.ssh_user.trim(),
    ssh_auth_mode: form.ssh_auth_mode,
    ssh_fingerprint: fingerprint,
    ...(form.ssh_auth_mode === 'password' ? { ssh_password: form.ssh_password } : { ssh_key: form.ssh_key }),
    location,
    connection_id: bot ? '' : form.connection_id,
    remnawave_attach_mode: form.remnawave_attach_mode,
    ...(bot
      ? {}
      : relay
        ? {
            relay_backend: form.relay_backend || 'nginx',
            relay_target_id: form.relay_target_id,
            relay_limit: Number(form.relay_limit),
            node_port: Number(form.relay_port),
          }
        : attach
          ? { remnawave_node_id: form.remnawave_node_id }
          : {
              ...(form.config_profile_uuid === '@primary'
                ? { use_primary: true, standby: active.length === 0 }
                : { config_profile_uuid: form.config_profile_uuid, active_inbounds: active }),
              node_port: Number(form.node_port),
              setup_ufw: form.setup_ufw !== false,
              ...(form.setup_ufw === false
                ? {}
                : Object.fromEntries(
                    ['api_sources', 'ssh_sources']
                      .filter((k) => form[k]?.trim())
                      .map((k) => [k, form[k].trim().split(/[\s,]+/)]),
                  )),
              ...(form.cdn
                ? { yandex_cdn: form.cdn_domain.trim().toLowerCase(), cdn_site: form.cdn_site || 'huelab' }
                : {}),
              publish_inkdown: Boolean(
                !form.cdn && domain && form.cert_mode === 'auto_issue' && form.publish_inkdown,
              ),
            }),
    domain: bot ? '' : domain,
    dns_mode: !bot && !relay && domain ? form.dns_mode : 'manual',
    cert_mode: !bot && !relay && domain ? form.cert_mode : 'none',
  };
}

function dnsAllowsNext(domain, form, result) {
  if (!form.use_domain) return true;
  if (!domain) return false;
  if (form.cert_mode !== 'auto_issue' && form.dns_mode === 'manual') return true;
  return Boolean(result?.dns_ready && result.domain === domain && result.ip === form.ip.trim());
}

// Poll only the opaque ticket. A lost response must never replay the login.
async function waitForLogin(
  api,
  base,
  result,
  update,
  active,
  pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
) {
  const ticket = result?.ticket;
  if (!ticket || result.status !== 'connecting') return result;
  const started = Date.now();
  let errors = 0;
  while (active()) {
    update(result.stage, Math.floor((Date.now() - started) / 1000));
    await pause(2000);
    if (!active()) return null;
    try {
      result = await api.post(base + 'start-status', { ticket });
      if (result?.status !== 'connecting' || result.ticket !== ticket) return result;
      errors = 0;
    } catch (e) {
      if ((e.status && e.status < 500) || ++errors >= 3) throw e;
    }
  }
  return null;
}

function Wizard({ onClose, onCreated, ui }) {
  const {
    React,
    api,
    Frame,
    Button,
    Name,
    Access,
    Panel,
    Domain,
    Select,
    Choice,
    Summary,
    translate,
    domainTools,
  } = ui;
  const { useEffect, useState, useRef, createElement: h } = React;
  const t = (ru, en) => (translate === 'ru' ? ru : en);
  const [form, set] = useState({ ...ui.defaults }),
    [step, go] = useState('name'),
    [busy, lock] = useState(false),
    [error, fail] = useState('');
  const [dns, showDNS] = useState(null),
    [revision, refresh] = useState(0),
    [pin, showKey] = useState(null),
    [confirmed, confirm] = useState(false);
  const [manual, select] = useState([]),
    [again, reload] = useState(0),
    [catalog, save] = useState(null),
    [connections, saveConns] = useState(null);
  const [standby, setStandby] = useState([]),
    [resume, setResume] = useState(null),
    [unfinished, setUnfinished] = useState([]),
    [retryID, setRetryID] = useState(null),
    [listError, setListError] = useState(false);
  const sending = useRef(false);
  const [progress, setProgress] = useState('');
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const conn = form.connection_id,
    attach = form.remnawave_attach_mode === 'attach_existing';
  const bot = !resume && form.remnawave_attach_mode === 'bot_runner';
  const relay = !resume && form.remnawave_attach_mode === 'relay';
  const domain = form.use_domain ? domainTools.NV(form.domain) : '',
    ip = form.ip.trim(),
    port = Number(form.ssh_port),
    user = form.ssh_user.trim();
  const base = '/api/v1/nodes/install/';
  const rows = catalog?.id === conn ? catalog : null;
  const profiles = rows?.profiles || [],
    nodes = rows?.nodes || [];
  const profile = profiles.find((p) => p.uuid === form.config_profile_uuid),
    existing = nodes.find((n) => n.uuid === form.remnawave_node_id);
  const issue = form.use_domain && form.cert_mode === 'auto_issue';
  const create = !resume && !attach && !relay && !bot;
  const cdn = create && form.cdn;
  const [sites, setSites] = useState(null);
  const [siteAttempt, retrySites] = useState(0);
  useEffect(() => {
    if (!cdn) return;
    let live = true;
    setSites(null);
    api
      .get('/api/v1/decoy/templates')
      .then(({ templates }) => {
        if (!live) return;
        const available = (templates || [])
          .filter((s) => ['active', 'available'].includes(s.status))
          .map((s) => ({ value: s.slug, label: s.name }));
        setSites(available);
        set((f) => ({
          ...f,
          cdn_site: available.some((s) => s.value === f.cdn_site)
            ? f.cdn_site
            : available.find((s) => s.value === 'huelab')?.value || available[0]?.value || '',
        }));
      })
      .catch(() => {
        if (live) setSites([]);
      });
    return () => {
      live = false;
    };
  }, [cdn, siteAttempt, api]);
  const selectedSite = sites?.find((s) => s.value === form.cdn_site);
  const edge = (form.cdn_domain || '').trim().toLowerCase();
  const target = rows?.targets?.find((n) => n.id === form.relay_target_id);
  const relayReady =
    target &&
    ip !== target.ip &&
    Number(form.relay_port) !== port &&
    ui.portOK(String(form.relay_port)) &&
    (Number(form.relay_port) === 443 || Number(form.relay_port) >= 1024) &&
    Number.isInteger(Number(form.relay_limit)) &&
    Number(form.relay_limit) >= 16 &&
    Number(form.relay_limit) <= 4096;
  const automatic = !attach && profile?.uuid === '@primary';
  const active = automatic ? (resume || !form.standby ? ['@local'] : []) : manual;
  const starter =
    (automatic && active.length > 0) ||
    (create &&
      profile?.name === 'Primary config' &&
      profile.inbounds?.length === 1 &&
      active.length === 1 &&
      active[0] === profile.inbounds[0].uuid &&
      Number(profile.inbounds[0].port) === 1234 &&
      /^Shadowsocks_[0-9]+$/.test(profile.inbounds[0].tag) &&
      String(profile.inbounds[0].type).toLowerCase() === 'shadowsocks');
  const siteAvailable =
    create &&
    !cdn &&
    issue &&
    port !== 443 &&
    Number(form.node_port) !== 443 &&
    !profile?.inbounds?.some(
      (i) =>
        active.includes(i.uuid) &&
        Number(i.port) === 443 &&
        !['hysteria', 'hysteria2', 'hy2', 'tuic', 'wireguard'].includes(String(i.type).toLowerCase()),
    );
  const message = (e) => e?.message || String(e || t('Не удалось выполнить запрос.', 'Request failed.'));
  const setForm = (value) => {
    let next = typeof value === 'function' ? value(form) : value;
    if (
      next.connection_id !== conn ||
      next.setup_ufw !== form.setup_ufw ||
      next.api_sources !== form.api_sources ||
      next.cdn !== form.cdn ||
      next.remnawave_attach_mode !== form.remnawave_attach_mode
    ) {
      next = { ...next, confirmOpenAPI: false };
    }
    if (
      next.connection_id !== conn ||
      next.config_profile_uuid !== form.config_profile_uuid ||
      next.remnawave_attach_mode !== form.remnawave_attach_mode
    ) {
      next = { ...next, standby: false, allow_ufw_inbounds: false };
      select([]);
    }
    if (next.ip !== form.ip || next.domain !== form.domain || next.use_domain !== form.use_domain)
      showDNS(null);
    if (next.ip !== form.ip || next.ssh_port !== form.ssh_port || next.ssh_user !== form.ssh_user) {
      confirm(false);
      showKey(null);
    }
    set(next);
    fail('');
  };
  useEffect(() => {
    let live = true;
    api
      .get('/api/v1/remnawave/connections')
      .then((data) => {
        if (!live) return;
        const list = data.connections || [];
        saveConns(list);
        if (list.length) set((f) => ({ ...f, connection_id: f.connection_id || list[0].id }));
      })
      .catch((e) => {
        if (live) {
          saveConns([]);
          fail(message(e));
        }
      });
    return () => {
      live = false;
    };
  }, [again]);
  const [sources, sourceState] = useState('idle'),
    [sourceTry, retrySources] = useState(0);
  useEffect(() => {
    if (!conn || !create) {
      sourceState('idle');
      return;
    }
    let live = true;
    sourceState('loading');
    api
      .post(base + 'sources', { connection_id: conn })
      .then((data) => {
        if (!live) return;
        const ips = data?.api_sources;
        if (!Array.isArray(ips) || !ips.length) {
          sourceState('empty');
          return;
        }
        sourceState('known');
        set((f) =>
          f.connection_id !== conn || f.api_sources !== undefined
            ? f
            : { ...f, api_sources: ips.join(', '), confirmOpenAPI: false },
        );
      })
      .catch(() => {
        if (live) sourceState('failed');
      });
    return () => {
      live = false;
    };
  }, [conn, create, again, sourceTry]);
  useEffect(() => {
    if (!conn || bot) return;
    let live = true;
    save(null);
    if (relay) {
      api
        .post(base + 'relay-targets', { connection_id: conn })
        .then((data) => {
          if (live) save({ id: conn, targets: data.targets || [] });
        })
        .catch((e) => {
          if (live) {
            save({ id: conn, targets: [] });
            fail(message(e));
          }
        });
      return () => {
        live = false;
      };
    }
    const suffix = '?connection_id=' + encodeURIComponent(conn);
    api
      .get('/api/v1/remnawave/' + (attach ? 'nodes' : 'config-profiles') + suffix)
      .then((data) => {
        if (!live) return;
        const profiles = attach
          ? []
          : [
              {
                uuid: '@primary',
                name: 'Primary config · ' + t('автоматически', 'automatic'),
                inbounds: [{ uuid: '@local', tag: '127.0.0.1:1234', type: 'shadowsocks', port: 1234 }],
              },
              ...(data.config_profiles || []),
            ];
        const nodes = (data.nodes || []).map((n) => ({ ...n, remnawave_node_id: n.uuid }));
        save({ id: conn, nodes, profiles });
        if (!attach && profiles.length)
          set((f) => ({
            ...f,
            config_profile_uuid: profiles.find((p) => p.uuid === f.config_profile_uuid)?.uuid || '@primary',
          }));
      })
      .catch((e) => {
        if (live) {
          save({ id: conn });
          fail(message(e));
        }
      });
    return () => {
      live = false;
    };
  }, [conn, attach, relay, bot, again]);
  useEffect(() => {
    if (step !== 'dns' || !domain || !ip) return;
    let live = true;
    showDNS(null);
    api
      .post(base + 'dns', { domain, ip })
      .then((r) => {
        if (live) showDNS({ ...r, domain, ip });
      })
      .catch((e) => {
        if (live) showDNS({ domain, ip, message: message(e) });
      });
    return () => {
      live = false;
    };
  }, [step, domain, ip, revision]);
  useEffect(() => {
    let live = true;
    setListError(false);
    api
      .post(base + 'standby', {})
      .then((r) => {
        if (live) {
          setStandby(r.nodes || []);
          setUnfinished(r.resumable || []);
          setRetryID(null);
        }
      })
      .catch((e) => {
        if (live && e?.status !== 403) setListError(true);
      });
    return () => {
      live = false;
    };
  }, [again]);
  async function retryInstall(n) {
    if (!n.online || sending.current || busy || retryID !== n.failed_task_id) return;
    sending.current = true;
    lock(true);
    fail('');
    try {
      const result = await api.post(base + 'resume', {
        recipe_id: n.recipe_id,
        failed_task_id: n.failed_task_id,
      });
      if (result?.id !== n.id || result.recipe_id !== n.recipe_id)
        throw Error(t('Проверьте журнал ноды.', 'Check the node log.'));
      onCreated(n.id);
      onClose();
    } catch (e) {
      fail(message(e));
      lock(false);
      sending.current = false;
      reload((v) => v + 1);
    }
  }
  function register(n) {
    if (!n.online || busy) return;
    setResume(n);
    setForm({
      ...ui.defaults,
      name: n.name,
      ip: n.ip,
      connection_id: n.connection_id,
      config_profile_uuid: '@primary',
      node_port: String(n.node_port),
      remnawave_attach_mode: 'create_new',
      use_domain: false,
    });
    select([]);
    go('profile');
  }
  const sshReady =
    pin?.ip === ip && pin?.port === port && pin?.user === user && !!pin?.fingerprint && confirmed;
  async function checkKey() {
    if (sending.current) return;
    sending.current = true;
    lock(true);
    fail('');
    confirm(false);
    showKey(null);
    try {
      const r = await api.post(base + 'host-key', { ip, ssh_port: port, ssh_user: user });
      if (!r?.fingerprint) throw Error(t('Сервер не предоставил ключ.', 'No host key.'));
      showKey({ fingerprint: r.fingerprint, ip, port, user });
    } catch (e) {
      fail(message(e));
    } finally {
      sending.current = false;
      lock(false);
    }
  }
  const steps = [
    [
      'name',
      t('Как назовём ноду?', 'Name your node'),
      t('От 3 до 30 символов.', '3 to 30 characters.'),
      ui.nameOK(form.name) && form.name.trim().length >= 3 && form.name.trim().length <= 30,
    ],
    [
      'access',
      t('Как подключиться к серверу?', 'Server access'),
      t('Вход по SSH понадобится только для установки.', 'SSH is used for installation only.'),
      ui.ipOK(ip) &&
        (!cdn || (!ip.includes(':') && ![80, 443, 9003, 1234].includes(port))) &&
        user &&
        ui.portOK(form.ssh_port) &&
        (form.ssh_auth_mode === 'key' ? form.ssh_key.trim() : form.ssh_password),
    ],
    [
      'panel',
      relay
        ? t('Куда направлять TCP?', 'TCP destination')
        : t('К какой панели привяжем ноду?', 'Select a panel'),
      relay
        ? t(
            'Один порт ведёт к одному действующему мосту проекта.',
            'One port connects to a single active bridge.',
          )
        : t(
            'Выберите профиль или существующую ноду Remnawave.',
            'Select a profile or existing Remnawave node.',
          ),
      conn &&
        (relay
          ? relayReady
          : attach
            ? existing
            : profile &&
              ui.portOK(form.node_port) &&
              Number(form.node_port) !== port &&
              (!cdn || (automatic && ![80, 443, 9003, 1234].includes(Number(form.node_port))))),
    ],
    [
      'domain',
      cdn
        ? t('Домены Yandex Cloud CDN', 'Yandex Cloud CDN domains')
        : t('Привяжем домен к ноде?', 'Add a domain?'),
      t(
        'Для автоматического выпуска сертификата нужен доступ к порту 80.',
        'Automatic TLS requires port 80.',
      ),
      cdn
        ? Boolean(selectedSite) &&
          issue &&
          domainTools.Es(form.domain) &&
          domainTools.Es(edge) &&
          edge !== domain
        : !form.use_domain || domainTools.Es(form.domain),
    ],
    ...(form.use_domain
      ? [
          [
            'dns',
            t('Кто настроит DNS?', 'Who will configure DNS?'),
            t(
              'Панель сверит опубликованные записи с IP сервера.',
              'The panel checks published records against the server IP.',
            ),
            dnsAllowsNext(domain, form, dns),
          ],
        ]
      : []),
    [
      'profile',
      t('Какие входы использовать?', 'Choose inbounds'),
      attach
        ? t(
            'Профиль и входы существующей ноды сохранятся.',
            'The existing profile and inbounds are preserved.',
          )
        : t('Выберите входы профиля Remnawave для новой ноды.', 'Choose the new node’s inbounds.'),
      attach ||
        (!!profile &&
          (!resume || active.length > 0) &&
          active.every((id) => profile.inbounds?.some((i) => i.uuid === id))),
    ],
    [
      'ssh',
      t('Проверим ключ сервера', 'Verify the host key'),
      t(
        'Сверьте отпечаток с консолью хостера. До подтверждения ключа данные входа не передаются.',
        'Compare the fingerprint with the hosting console. No credentials are sent before confirmation.',
      ),
      sshReady,
    ],
    [
      'review',
      t('Проверим перед запуском', 'Review installation'),
      t('Этапы установки появятся в журнале ноды.', 'Follow progress in the node log.'),
      !create ||
        !!form.api_sources?.trim() ||
        (!cdn && (form.setup_ufw === false || form.confirmOpenAPI === true)),
    ],
  ].filter(([id]) =>
    bot
      ? !['panel', 'domain', 'dns', 'profile'].includes(id)
      : relay
        ? !['domain', 'dns', 'profile'].includes(id)
        : !resume || id === 'profile' || id === 'review',
  );
  const index = steps.findIndex((s) => s[0] === step);
  const valid = steps.every((s) => s[3]);
  function move(i) {
    if (busy || i < 0 || i >= steps.length || (i > index && !steps.slice(0, i).every((s) => s[3]))) return;
    fail('');
    go(steps[i][0]);
  }
  async function start() {
    if (sending.current || step !== 'review' || !valid) return;
    sending.current = true;
    lock(true);
    fail('');
    try {
      const initial = resume
        ? await api.post(base + 'register', {
            id: resume.id,
            ...(automatic
              ? { use_primary: true }
              : {
                  ...(form.allow_ufw_inbounds ? { allow_ufw_inbounds: true } : {}),
                  config_profile_uuid: profile.uuid,
                  active_inbounds: active,
                }),
          })
        : await api.post(
            base + 'start?background=1',
            installation(
              { ...form, publish_inkdown: siteAvailable && form.publish_inkdown },
              domain,
              pin.fingerprint,
              active,
            ),
          );
      const response = await waitForLogin(
        api,
        base,
        initial,
        (phase, seconds) => {
          const label =
            phase === 'check'
              ? t('Вход выполнен. Проверяем сервер', 'Signed in. Checking the server')
              : phase === 'register'
                ? t('Создаём карточку ноды', 'Creating the node')
                : t('Ожидаем вход по SSH', 'Waiting for SSH login');
          setProgress(label + ' · ' + seconds + t(' с', ' s'));
        },
        () => mounted.current,
      );
      if (!mounted.current) return;
      if (!response?.id || !response.recipe_id)
        throw Error(t('Проверьте журнал ноды.', 'Check the installation log.'));
      onCreated(response.id);
      onClose();
    } catch (e) {
      if (!mounted.current) return;
      setProgress('');
      fail(
        e.status
          ? message(e)
          : t(
              'Ответ панели не получен. Перед повторным запуском проверьте список нод.',
              'No response from the panel. Check the node list before starting again.',
            ),
      );
      lock(false);
      sending.current = false;
    }
  }
  const btn = (children, onClick, disabled = false, variant = 'outline') =>
    h(Button, { type: 'button', onClick, variant, disabled: !!(disabled || busy) }, children);
  const note = (text, role = 'status') =>
    h(
      'p',
      {
        role,
        className:
          role === 'alert' ? 'text-sm text-[var(--axo-status-crit)]' : 'text-sm text-[var(--axo-text-muted)]',
      },
      text,
    );
  const stack = (...parts) => h('div', { className: 'space-y-4' }, ...parts);
  const mono = (text) =>
    h(
      'div',
      {
        className:
          'rounded-[16px] border border-[var(--axo-border)] bg-[var(--axo-surface-2)] p-4 font-mono text-sm break-all',
      },
      text,
    );
  const check = (title, checked, change, key) =>
    h(
      'label',
      { key, className: 'flex items-center gap-2 text-sm' },
      h('input', { type: 'checkbox', checked, onChange: (e) => change(e.target.checked) }),
      title,
    );
  const input = { form, setForm };
  const retry = btn(t('Повторить', 'Retry'), () => {
    fail('');
    reload((v) => v + 1);
  });
  let body;
  switch (step) {
    case 'name':
      body = stack(
        !!unfinished.length &&
          stack(
            h('strong', null, t('Незавершённые установки', 'Incomplete installations')),
            note(
              t(
                'Агент уже установлен. Продолжим с незавершённого этапа. Пройденные шаги сохранятся.',
                'The agent is installed. Resume at the incomplete step, keeping completed steps.',
              ),
            ),
            ...unfinished.map((n) =>
              h(
                'div',
                { key: n.recipe_id, className: 'space-y-2' },
                n.failed_task_id &&
                  n.failed_task_id !== n.recipe_id &&
                  h(
                    'a',
                    {
                      className: 'block underline',
                      href:
                        '/new/nodes/' +
                        encodeURIComponent(n.id) +
                        '?tab=tasks&task=' +
                        encodeURIComponent(n.failed_task_id),
                    },
                    t('Задача', 'Task') + ' · ' + n.failed_task_id,
                  ),
                btn(
                  n.name + ' · ' + n.ip + (n.online ? '' : t(' · Агент не на связи', ' · Agent offline')),
                  () => setRetryID(retryID === n.failed_task_id ? null : n.failed_task_id),
                  !n.online,
                ),
                retryID === n.failed_task_id &&
                  stack(
                    note(
                      [
                        n.resume_step === 'cdn.site' &&
                          t('Сайт CDN', 'CDN site') + ' · ' + n.domain + ' · ' + n.cdn_site,
                        'Remnanode ' + n.node_port,
                        n.use_primary ? 'Primary config' : t('Сохранённый профиль', 'Saved profile'),
                        n.deferred_registration
                          ? t('Оставить в резерве', 'Keep in standby')
                          : t('Регистрация в Remnawave', 'Register in Remnawave'),
                        n.publish_inkdown && 'Inkdown · ' + n.domain,
                      ]
                        .filter(Boolean)
                        .join(' · '),
                    ),
                    btn(
                      t('Продолжить установку', 'Resume installation'),
                      () => retryInstall(n),
                      !n.online,
                      'primary',
                    ),
                  ),
              ),
            ),
            unfinished.some((n) => !n.online) && retry,
            !standby.length && h('strong', null, t('Новая нода', 'New node')),
          ),
        !!standby.length &&
          stack(
            h('strong', null, t('Завершить регистрацию в Remnawave', 'Complete Remnawave registration')),
            note(
              t(
                'Для нод в резерве достаточно выбрать профиль и входы. Повторный вход по SSH не нужен.',
                'Choose a profile and inbounds for a standby node. No SSH login is required.',
              ),
            ),
            ...standby.map((n) =>
              h(
                'div',
                { key: n.id },
                btn(
                  n.name + ' · ' + n.ip + (n.online ? '' : t(' · Агент не на связи', ' · Agent offline')),
                  () => register(n),
                  !n.online,
                ),
              ),
            ),
            standby.some((n) => !n.online) && retry,
            h('strong', null, t('Новая нода', 'New node')),
          ),
        listError &&
          stack(
            note(t('Не удалось получить резервные ноды.', 'Could not load standby nodes.'), 'alert'),
            retry,
          ),
        h(Name, input),
        h(Choice, {
          title: t('Обычная нода', 'Standard node'),
          selected: !relay && !cdn && !bot,
          hint: t('Remnanode и профили Remnawave', 'Remnanode and Remnawave profiles'),
          onSelect: () => {
            if (relay || cdn || bot)
              setForm({
                ...form,
                cdn: false,
                remnawave_attach_mode: 'create_new',
                use_domain: ui.defaults.use_domain,
                node_port: ui.defaults.node_port,
                publish_inkdown: ui.defaults.publish_inkdown,
              });
          },
        }),
        h(Choice, {
          title: t('Только боты', 'Bots only'),
          selected: bot,
          hint: t(
            'Агент Axottle и боты франшиз. Без Docker, Remnanode и настройки VPN.',
            'Franchise bots and Axottle agent only.',
          ),
          onSelect: () =>
            setForm({ ...form, remnawave_attach_mode: 'bot_runner', cdn: false, use_domain: false }),
        }),
        h(Choice, {
          title: 'Yandex Cloud CDN',
          selected: !!cdn,
          hint: t(
            'Nginx с HTTPS и локальный XHTTP. Выходы выберете в Flow.',
            'HTTPS origin and local XHTTP. Choose pools in Flow.',
          ),
          onSelect: () =>
            setForm({
              ...form,
              cdn: true,
              use_domain: true,
              cert_mode: 'auto_issue',
              dns_mode: 'manual',
              standby: false,
              setup_ufw: true,
              publish_inkdown: false,
              remnawave_attach_mode: 'create_new',
              config_profile_uuid: '@primary',
              node_port: '2222',
            }),
        }),
        h(Choice, {
          title: t('TCP-ретранслятор', 'TCP relay'),
          selected: relay,
          hint: t(
            'Nginx Stream или systemd. Без Docker и Remnanode.',
            'Nginx Stream or systemd. No Docker or Remnanode.',
          ),
          onSelect: () =>
            setForm({
              ...form,
              remnawave_attach_mode: 'relay',
              cdn: false,
              use_domain: false,
              relay_backend: form.relay_backend || 'nginx',
              relay_port: form.relay_port || 443,
              relay_limit: form.relay_limit || 256,
            }),
        }),
      );
      break;
    case 'access':
      body = cdn
        ? stack(
            h(Access, input),
            note(
              t(
                'Нужны чистая Ubuntu или Debian, публичный IPv4 и свободные TCP/80, 443 и 9003.',
                'Use Debian or Ubuntu with public IPv4 and free TCP ports 80, 443 and 9003.',
              ),
            ),
          )
        : h(Access, input);
      break;
    case 'panel':
      if (relay) {
        body = stack(
          connections?.length > 1 &&
            h(Select, {
              ariaLabel: 'Remnawave',
              value: conn,
              options: connections.map((c) => ({ value: c.id, label: c.name })),
              onChange: (id) => setForm({ ...form, connection_id: id, relay_target_id: '' }),
            }),
          h(Choice, {
            title: 'Nginx Stream',
            selected: form.relay_backend !== 'systemd',
            hint: t(
              'По умолчанию. Отдельная служба TCP. Пакеты nginx и libnginx-mod-stream установятся через APT.',
              'Default. Dedicated TCP service. APT installs nginx and libnginx-mod-stream.',
            ),
            onSelect: () => setForm({ ...form, relay_backend: 'nginx' }),
          }),
          h(Choice, {
            title: 'systemd-socket-proxyd',
            selected: form.relay_backend === 'systemd',
            hint: t(
              'Штатный TCP-ретранслятор systemd без установки Nginx.',
              'Built-in systemd forwarding without installing Nginx.',
            ),
            onSelect: () => setForm({ ...form, relay_backend: 'systemd' }),
          }),
          h('strong', null, t('Мост назначения', 'Destination bridge')),
          !rows && note(t('Ищем действующие входы…', 'Loading active entries…')),
          rows &&
            !rows.targets?.length &&
            stack(
              note(
                t(
                  'Нет действующих мостов VLESS XHTTP + REALITY на 443.',
                  'No active VLESS XHTTP + REALITY bridges on 443.',
                ),
                'alert',
              ),
              retry,
            ),
          ...(rows?.targets || []).map((n) =>
            h(Choice, {
              key: n.id,
              title: n.name,
              selected: target?.id === n.id,
              hint: n.domain + ' · ' + n.ip + ':443',
              onSelect: () => setForm({ ...form, relay_target_id: n.id }),
            }),
          ),
          ...[
            ['relay_port', t('Входной порт TCP', 'Listening TCP port')],
            ['relay_limit', t('Лимит соединений · 16–4096', 'Connection limit · 16–4096')],
          ].map(([k, label]) =>
            h(
              'label',
              { key: k, className: 'flex flex-col gap-2' },
              label,
              h('input', {
                type: 'number',
                className: 'axo-input',
                value: form[k],
                onChange: (e) => setForm({ ...form, [k]: e.target.value }),
              }),
            ),
          ),
          note(
            t(
              'Порт 443 или 1024–65535. Клиенты получат проверенный домен ретранслятора или его IP. Проверьте доступность порта извне. Правила фаервола сохранятся.',
              'Use 443 or 1024–65535. Clients use the verified relay domain or its IP address. The port must be reachable. Firewall rules stay unchanged.',
            ),
          ),
          target &&
            !relayReady &&
            note(
              t(
                'Проверьте порт, лимит и адрес моста. Порт SSH занимать нельзя.',
                'Check port, connection limit and bridge IP. Do not select SSH port.',
              ),
              'alert',
            ),
        );
        break;
      }
      body = stack(
        connections?.length > 1 &&
          h(Select, {
            ariaLabel: 'Remnawave',
            value: conn,
            options: connections.map((c) => ({ value: c.id, label: c.name })),
            onChange: (id) =>
              setForm({
                ...form,
                connection_id: id,
                api_sources: undefined,
                config_profile_uuid: cdn ? '@primary' : '',
                remnawave_node_id: '',
              }),
          }),
        h(Panel, {
          ...input,
          connections: connections || [],
          remnawaveNodes: nodes,
          configProfiles: profiles,
          loading: !rows,
        }),
        !!connections &&
          (!connections.length || (rows && !(attach ? nodes : profiles).length)) &&
          stack(
            note(
              t(
                'Список пуст. Проверьте подключение к Remnawave.',
                'Empty list. Check the Remnawave connection.',
              ),
              'alert',
            ),
            retry,
          ),
        !attach &&
          Number(form.node_port) === port &&
          note(
            t('Порты SSH и Remnanode должны различаться.', 'Use different ports for SSH and Remnanode.'),
            'alert',
          ),
      );
      break;
    case 'domain':
      body = h(Domain, { ...input, sites, retrySites: () => retrySites((i) => i + 1) });
      break;
    case 'dns':
      body = stack(
        h(Choice, {
          title: t('Да, домен в Cloudflare', 'My domain is on Cloudflare'),
          selected: form.dns_mode === 'cloudflare_auto',
          hint: t(
            'Проверить существующую запись DNS only. Панель не меняет зону.',
            'Check an existing DNS-only record. No zone edits.',
          ),
          onSelect: () => setForm({ ...form, dns_mode: 'cloudflare_auto' }),
        }),
        h(Choice, {
          title: t('Нет, пропишу сам', 'Configure manually'),
          selected: form.dns_mode === 'manual',
          hint: t('Можно использовать любого DNS-провайдера.', 'Use any DNS provider.'),
          onSelect: () => setForm({ ...form, dns_mode: 'manual' }),
        }),
        mono([domain, ip.includes(':') ? 'AAAA' : 'A', ip].join('   ')),
        !dns
          ? note(t('Проверяем DNS…', 'Checking DNS…'))
          : dns.dns_ready
            ? note(t('Запись подтверждена сервером панели.', 'Record verified by the panel.'))
            : stack(
                note(dns.message, 'alert'),
                dns.dns_addresses?.length ? mono(dns.dns_addresses.join(', ')) : null,
              ),
        btn(t('Проверить DNS ещё раз', 'Recheck DNS'), () => refresh((v) => v + 1), !dns),
        issue &&
          note(
            t(
              'После подключения агента сертификат будет выпущен через HTTP-01.',
              'TLS will use HTTP-01 after agent enrollment.',
            ),
          ),
      );
      break;
    case 'profile':
      body = stack(
        resume
          ? stack(
              h('strong', null, resume.name + ' · ' + resume.ip),
              !rows
                ? note(t('Загрузка профилей…', 'Loading profiles…'))
                : profiles.length
                  ? h(Select, {
                      ariaLabel: t('Профиль', 'Profile'),
                      value: form.config_profile_uuid,
                      options: profiles.map((p) => ({ value: p.uuid, label: p.name })),
                      onChange: (id) => setForm({ ...form, config_profile_uuid: id }),
                    })
                  : stack(note(t('Нет доступных профилей.', 'No profiles available.'), 'alert'), retry),
            )
          : h('strong', null, attach ? existing?.name : profile?.name),
        automatic &&
          note(
            t(
              'Панель проверит Primary config и при необходимости создаст его. Тестовый вход доступен только на ноде по 127.0.0.1:1234. Клиентских подписок у него нет.',
              'The panel checks Primary config and creates it if missing. The starter only listens on 127.0.0.1:1234 and has no customer subscriptions.',
            ),
          ),
        automatic &&
          !resume &&
          !cdn &&
          check(
            t('Зарегистрировать ноду в Remnawave сразу', 'Register in Remnawave now'),
            !form.standby,
            (on) => setForm({ ...form, standby: !on }),
          ),
        ...(!attach && !automatic
          ? (profile?.inbounds || []).map((i) =>
              check(
                i.tag + (i.port ? ' · ' + i.port : ''),
                active.includes(i.uuid),
                (on) => select((prev) => (on ? [...prev, i.uuid] : prev.filter((x) => x !== i.uuid))),
                i.uuid,
              ),
            )
          : []),
        starter &&
          note(
            t(
              'Тестовый вход на 1234 нужен для регистрации. При первом подключении Flow предложит заменить его на VLESS, если у входа нет клиентов, хостов и сквадов.',
              'Port 1234 is for registration. The first Flow can replace this test inbound with VLESS if it has no clients, hosts or squads.',
            ),
          ),
        !attach &&
          !active.length &&
          note(
            resume
              ? t('Для регистрации выберите хотя бы один вход.', 'Choose at least one inbound to register.')
              : t(
                  'Нода останется в резерве AxottleV2. Чтобы зарегистрировать её в Remnawave, откройте «Добавить ноду» и выберите её в списке резерва.',
                  'The node will stay in AxottleV2 standby. Open Add node and select the standby node to register it in Remnawave.',
                ),
          ),

        note(
          t(
            'Дополнительные службы, защита и оптимизация настраиваются отдельно в карточке ноды.',
            'Configure optional services, security and tuning separately in the node card.',
          ),
        ),
      );
      break;
    case 'ssh':
      body = stack(
        mono(user + '@' + ip + ' · ' + port),
        btn(t('Проверить ключ SSH', 'Check SSH host key'), checkKey),
        pin &&
          stack(
            mono(pin.fingerprint),
            check(t('Отпечаток совпадает', 'Fingerprint matches'), confirmed, confirm),
          ),
      );
      break;
    case 'review': {
      if (bot) {
        body = stack(
          h(Summary, {
            rows: [
              [t('Имя', 'Name'), form.name],
              ['SSH', user + '@' + ip + ' · ' + port],
              [t('Ключ SSH', 'Host key'), pin?.fingerprint],
            ],
          }),
          note(
            t(
              'Установим агент и проверим связь с панелью. Назначьте ботов в разделе «Франшизы».',
              'Install and check the agent, then assign bots in Franchises.',
            ),
          ),
        );
        break;
      }
      if (relay) {
        body = stack(
          h(Summary, {
            rows: [
              [t('Имя', 'Name'), form.name],
              ['SSH', user + '@' + ip + ' · ' + port],
              [t('Ключ SSH', 'Host key'), pin?.fingerprint],
              [
                t('Служба', 'Service'),
                form.relay_backend === 'systemd' ? 'systemd-socket-proxyd' : 'Nginx Stream',
              ],
              ['TCP', ip + ':' + form.relay_port],
              [t('Мост', 'Bridge'), target?.name + ' · ' + target?.ip + ':443'],
              ['SNI', target?.domain],
              [t('Лимит соединений', 'Connection limit'), String(form.relay_limit)],
            ].map(([label, value], i) => ({ label, value, id: String(i) })),
          }),
          note(
            t(
              'Установим подписанный агент и выбранную службу TCP. Проверим TLS до моста и через ретранслятор.',
              'Install the signed agent and the selected TCP relay. Verify TLS directly and through the relay.',
            ),
          ),
          note(
            t(
              'Фаервол и подписки останутся без изменений. После проверки добавьте блок ретранслятора в Flow и соедините его с входной нодой.',
              'Firewall and subscriptions stay unchanged. After verification add a relay block in Flow and connect it to the entry node.',
            ),
          ),
        );
        break;
      }
      const values = [
        [t('Имя', 'Name'), form.name],
        ...(cdn
          ? [
              ['Yandex Cloud CDN', edge],
              [t('Шаблон сайта', 'Website template'), selectedSite?.label],
              ['XHTTP', 'packet-up · 127.0.0.1:9003'],
            ]
          : []),
        ...(resume
          ? [['IP', resume.ip]]
          : [
              ['SSH', user + '@' + ip + ' · ' + port],
              [t('Ключ SSH', 'SSH key'), pin?.fingerprint],
            ]),
        ['Remnawave', connections?.find((c) => c.id === conn)?.name],
        [
          t('Нода', 'Node'),
          resume
            ? t('Из резерва', 'Standby') + ' · ' + resume.node_port
            : attach
              ? existing?.name
              : t('Новая', 'New') + ' · ' + form.node_port,
        ],
        ...(!attach
          ? [
              [t('Профиль', 'Profile'), profile?.name],
              [
                t('Входы', 'Inbounds'),
                profile?.inbounds
                  ?.filter((i) => active.includes(i.uuid))
                  .map((i) => i.tag)
                  .join(', ') || '—',
              ],
            ]
          : []),
        ...(domain
          ? [
              [t('Домен', 'Domain'), domain],
              ['DNS', form.dns_mode === 'manual' ? t('Вручную', 'Manual') : 'Cloudflare'],
              [
                'TLS',
                {
                  auto_issue: t('Выпустить автоматически', 'Issue automatically'),
                  install_later: t('Позже', 'Later'),
                  existing: t('Существующий', 'Existing'),
                  none: t('Без TLS', 'No TLS'),
                }[form.cert_mode],
              ],
            ]
          : []),
      ];
      body = stack(
        h(Summary, { rows: values.map(([label, value], i) => ({ label, value, id: String(i) })) }),
        note(
          resume
            ? t(
                'Remnawave зарегистрирует ноду и запустит выбранные входы. Службы не переустанавливаются.',
                'Register the node and start the selected inbounds without reinstalling services.',
              )
            : !attach && !active.length
              ? t(
                  'Установим агент и Remnanode. Регистрацию в Remnawave отложим до выбора входов.',
                  'Install the agent and Remnanode. Remnawave registration waits for your inbound selection.',
                )
              : attach
                ? t(
                    'Установим только агент Axottle. Службу Remnanode не переустанавливаем.',
                    'Install Axottle Agent and keep the existing Remnanode service.',
                  )
                : t(
                    'Установим агент Axottle, Docker и Remnanode. Новая нода начнёт работу в резерве.',
                    'Install Axottle Agent, Docker and Remnanode. The node starts in standby.',
                  ),
        ),
        !resume &&
          note(
            t(
              'Перед запуском агента проверим системные утилиты и установим недостающие пакеты через APT или DNF.',
              'Before starting the agent, check system tools and install missing packages using APT or DNF.',
            ),
          ),
        resume &&
          !automatic &&
          check(
            t(
              'Разрешить порты выбранных входов в действующем UFW',
              'Allow selected inbounds in the active UFW firewall',
            ),
            !!form.allow_ufw_inbounds,
            (value) => setForm({ ...form, allow_ufw_inbounds: value }),
          ),
        create &&
          !cdn &&
          check(
            t('Настроить UFW при установке', 'Set up UFW during installation'),
            form.setup_ufw !== false,
            (value) => setForm({ ...form, setup_ufw: value }),
          ),
        create &&
          form.setup_ufw !== false &&
          note(
            t(
              'На чистой ноде разрешим входящие подключения к SSH, Remnanode, выбранным входам и портам сайта. Остальные входящие подключения закроем. Существующие правила сохраним.',
              'On a fresh node, allow inbound SSH, Remnanode, selected inbounds and site ports. Deny other incoming traffic. Preserve existing rules.',
            ),
          ),
        create &&
          form.setup_ufw !== false &&
          sources === 'loading' &&
          note(t('Ищем подтверждённые адреса API…', 'Looking up verified API sources…')),
        create &&
          form.setup_ufw !== false &&
          ['empty', 'failed'].includes(sources) &&
          stack(
            note(
              sources === 'failed'
                ? t('Не удалось получить подсказку адресов API.', 'Could not load API hints.')
                : t(
                    'Единого подтверждённого списка IP нет. Укажите адреса вручную.',
                    'No unique verified IP list. Enter sources manually.',
                  ),
            ),
            btn(t('Проверить адреса повторно', 'Retry address lookup'), () => retrySources((i) => i + 1)),
          ),
        create &&
          form.setup_ufw !== false &&
          note(
            cdn && !form.api_sources?.trim()
              ? t(
                  'Укажите IP Remnawave для доступа к API. Порт 9003 останется закрытым извне.',
                  'Enter the source IP of Remnawave. TCP/9003 stays local.',
                )
              : form.api_sources?.trim()
                ? 'Remnanode API · ' + form.api_sources.trim()
                : t(
                    'Remnanode API будет доступен со всех адресов. Укажите IP источника ниже для ограничения доступа.',
                    'Remnanode API will allow all sources. Enter a source IP below to restrict access.',
                  ),
          ),
        create &&
          !cdn &&
          form.setup_ufw !== false &&
          !form.api_sources?.trim() &&
          check(
            t('Разрешить доступ к API со всех адресов', 'Allow all source IPs for the API'),
            form.confirmOpenAPI === true,
            (value) => setForm({ ...form, confirmOpenAPI: value }),
          ),
        create &&
          form.setup_ufw !== false &&
          h(
            'details',
            cdn ? { open: true } : null,
            h('summary', null, t('Ограничить источники SSH и API', 'Limit SSH and API sources')),
            note(
              t(
                'Укажите отдельные IP через запятую. Для API нужен исходящий IP Remnawave, для SSH включите IP Core. Пустое поле оставляет порт открытым для всех.',
                'Supply comma-separated IP addresses. Include Remnawave for the API and Core for SSH. Empty fields allow any address.',
              ),
            ),
            ...['api_sources', 'ssh_sources'].map((k, i) =>
              h(
                'label',
                { key: k, className: 'flex flex-col gap-2' },
                i ? 'SSH' : 'Remnanode API',
                h('input', {
                  className: 'axo-input',
                  value: form[k] || '',
                  placeholder: 'IPv4, IPv6',
                  onChange: (e) => setForm({ ...form, [k]: e.target.value }),
                }),
              ),
            ),
          ),
        siteAvailable &&
          check(
            t('Опубликовать Inkdown по HTTPS на TCP/443', 'Publish Inkdown over HTTPS on TCP/443'),
            !!form.publish_inkdown,
            (value) => setForm({ ...form, publish_inkdown: value }),
          ),
        siteAvailable &&
          starter &&
          note(
            t(
              'Для VLESS REALITY с доменом этой ноды выберите Inkdown. До первого применения сайт отвечает на 80 и 443. Затем Xray получит TCP/443, Nginx оставит HTTP на 80 и локальный HTTPS на 127.0.0.1:8443.',
              'Choose Inkdown for VLESS REALITY with this node’s domain. The site uses 80 and 443 until first apply. Xray then takes TCP/443, with Nginx on 80 and local HTTPS on 127.0.0.1:8443.',
            ),
          ),
        siteAvailable &&
          !starter &&
          form.publish_inkdown &&
          note(
            t(
              'Nginx займёт свободный TCP/443. Если этот порт нужен Xray, оставьте флажок снятым.',
              'Nginx will use free TCP port 443. Leave this unchecked if Xray needs that port.',
            ),
          ),
        !resume &&
          note(
            t('Пароль и приватный ключ SSH не сохраняются.', 'SSH passwords and private keys are not saved.'),
          ),
      );
      break;
    }
  }
  return h(
    Frame,
    {
      open: true,
      onClose: () => {
        if (!busy) onClose();
      },
      busy,
      mascot: ui.mascot,
      title: resume ? t('Регистрация в Remnawave', 'Remnawave registration') : t('Добавить ноду', 'Add node'),
      steps: steps.map(([id, label, hint]) => ({ id, label, heading: label, hint })),
      step,
      onStep: (id) => move(steps.findIndex((s) => s[0] === id)),
      footer: h(
        'div',
        { className: 'flex w-full items-center justify-end gap-2' },
        btn(index ? t('Назад', 'Back') : t('Отмена', 'Cancel'), () => (index ? move(index - 1) : onClose())),
        step === 'review'
          ? btn(
              busy
                ? t('Подключаемся…', 'Connecting…')
                : resume
                  ? t('Зарегистрировать ноду', 'Register node')
                  : t('Запустить установку', 'Start installation'),
              start,
              !valid,
              'primary',
            )
          : btn(t('Продолжить', 'Continue'), () => move(index + 1), !steps[index][3], 'primary'),
      ),
    },
    h(
      'form',
      {
        onSubmit: (e) => {
          e.preventDefault();
          if (step !== 'review') move(index + 1);
        },
      },
      h(
        'fieldset',
        { disabled: busy, className: 'space-y-4' },
        body,
        progress && note(progress),
        error && note(error, 'alert'),
      ),
    ),
  );
}
module.exports = { installation, dnsAllowsNext, waitForLogin, Wizard };
