'use client';
import React, { useState } from 'react';
import { Button } from '../button';
import { Input, FormField as Field } from '../input';
import { Select } from '../select';
import { WizardDialog } from '../wizard-dialog';
import { Wizard } from './wizard.cjs';
import { useResource } from '@/lib/state';
import { useProjectAPI } from './host';
import { useI18n } from '@/lib/i18n';
const defaults = {
  name: '',
  ip: '',
  country: '',
  description: '',
  city: '',
  provider: '',
  ssh_port: '22',
  ssh_user: 'root',
  ssh_auth_mode: 'password',
  ssh_password: '',
  ssh_key: '',
  connection_id: '',
  remnawave_attach_mode: 'create_new',
  node_port: '3000',
  config_profile_uuid: '@primary',
  remnawave_node_id: '',
  use_domain: true,
  domain: '',
  cert_mode: 'auto_issue',
  dns_mode: 'manual',
  standby: false,
  setup_ufw: true,
  allow_ufw_inbounds: false,
  publish_inkdown: true,
  relay_port: '443',
  relay_backend: 'nginx',
  relay_limit: '1024',
  ssh_sources: '',
};
const field = ({ form, setForm }, k, title, type = 'text') => (
  <Field label={title}>
    <Input
      autoComplete={type === 'password' ? 'new-password' : 'off'}
      type={type}
      value={form[k] || ''}
      onChange={(e) => setForm({ ...form, [k]: e.target.value })}
    />
  </Field>
);
const option = (value, label) => ({ value, label });
const pick = ({ form, setForm }, k, title, options) => (
  <Field label={title}>
    <Select
      ariaLabel={title}
      options={options}
      value={form[k] || ''}
      onChange={(v) => setForm({ ...form, [k]: v })}
    />
  </Field>
);
function Name(props) {
  return (
    <div className="space-y-3">
      {field(props, 'name', 'Название')}
      {field(props, 'description', 'Описание')}
      <div className="grid gap-3 sm:grid-cols-3">
        {field(props, 'country', 'Код страны')}
        {field(props, 'city', 'Город')}
        {field(props, 'provider', 'Хостер')}
      </div>
    </div>
  );
}
function Access(props) {
  const { form } = props;
  return (
    <div className="space-y-3">
      {field(props, 'ip', 'IP-адрес')}
      <div className="grid gap-3 grid-cols-2">
        {field(props, 'ssh_user', 'Пользователь')}
        {field(props, 'ssh_port', 'Порт SSH', 'number')}
      </div>
      {pick(props, 'ssh_auth_mode', 'Доступ', [option('password', 'Пароль'), option('key', 'SSH-ключ')])}
      {form.ssh_auth_mode === 'password' ? (
        field(props, 'ssh_password', 'Пароль', 'password')
      ) : (
        <Field label="Приватный SSH-ключ">
          <textarea
            className="w-full border rounded-xl p-3"
            autoComplete="off"
            rows={6}
            value={form.ssh_key}
            onChange={(e) => props.setForm({ ...form, ssh_key: e.target.value })}
          />
        </Field>
      )}
    </div>
  );
}
function Panel(props) {
  const { form, connections, remnawaveNodes, configProfiles } = props;
  if (form.cdn)
    return (
      <div className="space-y-3">
        {connections.length === 1 && <p>{connections[0].name} · Primary config</p>}
        {field(props, 'node_port', 'Порт Remnanode', 'number')}
        <p className="text-sm">
          Для входа нужен отдельный сервер. Мастер зарегистрирует ноду с Primary. При применении Flow Xray
          получит локальный порт 9003, Nginx продолжит обслуживать HTTPS на 443.
        </p>
      </div>
    );
  return (
    <div className="space-y-3">
      {pick(
        props,
        'connection_id',
        'Remnawave',
        connections.map((n) => option(n.id, n.name)),
      )}
      {pick(props, 'remnawave_attach_mode', 'Регистрация', [
        option('create_new', 'Новая нода'),
        option('attach_existing', 'Связать существующую'),
      ])}
      {form.remnawave_attach_mode === 'attach_existing' ? (
        pick(
          props,
          'remnawave_node_id',
          'Нода',
          remnawaveNodes.map((n) => option(n.uuid, n.name)),
        )
      ) : (
        <>
          {field(props, 'node_port', 'Порт Remnanode', 'number')}
          {pick(
            props,
            'config_profile_uuid',
            'Профиль',
            configProfiles.map((n) => option(n.uuid, n.name)),
          )}
        </>
      )}
    </div>
  );
}
function Domain(props) {
  const { form, setForm } = props;
  if (form.cdn)
    return (
      <div className="space-y-3">
        {field(props, 'domain', 'Домен источника (A на IP ноды)')}
        {field(props, 'cdn_domain', 'Публичный домен CDN для клиентов')}
        {props.sites === null ? (
          <p role="status">Загружаем шаблоны сайта…</p>
        ) : props.sites.length ? (
          <>
            {pick(props, 'cdn_site', 'Шаблон сайта', props.sites)}
            <p className="text-sm">Сайт откроется на обоих доменах. Сменить шаблон можно в карточке ноды.</p>
          </>
        ) : (
          <div role="alert">
            Нет доступных шаблонов. Проверьте права на управление сайтами.{' '}
            <Button variant="outline" onClick={props.retrySites}>
              Повторить
            </Button>
          </div>
        )}
        <p className="text-sm">
          Укажите два разных домена без https://. Мастер выпустит сертификат источника. В Yandex Cloud
          создайте ресурс HTTPS с именем источника в Host и SNI, отключите кеширование и добавьте CNAME для
          публичного домена.
        </p>
        <p className="text-sm">
          После установки выберите эту ноду в блоке входа и подключите пул. При сборке плана проверим CDN.
        </p>
      </div>
    );
  return (
    <div className="space-y-3">
      <label>
        <input
          type="checkbox"
          checked={form.use_domain}
          onChange={(e) => setForm({ ...form, use_domain: e.target.checked })}
        />{' '}
        Использовать домен
      </label>
      {form.use_domain && (
        <>
          {field(props, 'domain', 'Домен')}
          {pick(props, 'cert_mode', 'Сертификат', [
            option('auto_issue', 'Выпустить автоматически'),
            option('none', 'Без выпуска'),
          ])}
        </>
      )}
    </div>
  );
}
const Choice = ({ title, selected, hint, onSelect, disabled }) => (
  <Button
    type="button"
    variant={selected ? 'primary' : 'outline'}
    disabled={disabled}
    onClick={onSelect}
    className="!h-auto whitespace-normal !py-3"
  >
    <span>
      {title}
      <small className="block font-normal">{hint}</small>
    </span>
  </Button>
);
const Summary = ({ rows }) => (
  <dl className="space-y-2">
    {rows.map((r, i) => (
      <div key={i} className="flex flex-wrap justify-between gap-2">
        <dt>{r.label}</dt>
        <dd className="break-all">{r.value}</dd>
      </div>
    ))}
  </dl>
);
const controls = {
  React,
  Frame: WizardDialog,
  Select,
  Choice,
  Button,
  Summary,
  Name,
  Access,
  Panel,
  Domain,
  defaults,
  domainTools: { NV: (d) => d.trim().toLowerCase(), Es: (d) => /^[\w.-]+\.[a-z]{2,}$/i.test(d.trim()) },
  nameOK: (n) => !!n.trim(),
  ipOK: (n) => n.includes(':') || /^\d{1,3}(\.\d{1,3}){3}$/.test(n),
  portOK: (n) => /^\d+$/.test(n) && +n > 0 && +n <= 65535,
};
export function Installation({ project }) {
  const [open, show] = useState(false);
  const { data } = useResource('engine/capabilities');
  const { lang } = useI18n();
  const api = useProjectAPI(project);
  if (!data?.node_wizard) return null;
  return (
    <>
      <Button onClick={() => show(true)}>Установить по SSH</Button>
      {open && (
        <Wizard
          ui={{ ...controls, translate: lang, api }}
          onClose={() => show(false)}
          onCreated={(id) => {
            show(false);
            location.assign('/new/nodes/' + encodeURIComponent(id));
          }}
        />
      )}
    </>
  );
}
