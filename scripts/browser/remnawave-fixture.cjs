'use strict';
// Bootstrap the isolated administrator from a real browser. Core receives
// only the short-lived API token and never shares the administrator session.
const { chromium } = require('playwright');
const { X509Certificate, createHash, randomBytes } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');

async function createFixture() {
  assert.equal(process.env.RUNNER_ENVIRONMENT, 'github-hosted');
  const root = process.argv[2];
  const cert = new X509Certificate(fs.readFileSync(path.join(root, 'cert')));
  const spki = cert.publicKey.export({ type: 'spki', format: 'der' });
  const fingerprint = createHash('sha256').update(spki).digest('base64');
  const origin = 'https://127.0.0.1:18443';
  const browser = await chromium.launch({
    channel: 'chrome',
    args: ['--ignore-certificate-errors-spki-list=' + fingerprint],
  });
  try {
    const page = await browser.newPage();
    await page.route('**/*', (route) =>
      new URL(route.request().url()).origin === origin ? route.continue() : route.abort(),
    );
    await page.goto(origin + '/start');
    const token = await page.evaluate(
      async (password) => {
        async function request(endpoint, data, session) {
          const headers = { 'Content-Type': 'application/json', 'X-Remnawave-Client-Type': 'browser' };
          if (session) headers.Authorization = 'Bearer ' + session;
          const reply = await fetch('/api/' + endpoint, {
            method: data === undefined ? 'GET' : 'POST',
            headers,
            body: JSON.stringify(data),
            redirect: 'error',
          });
          if (!reply.ok) throw new Error('Remnawave HTTP ' + reply.status + ' on ' + endpoint);
          return (await reply.json()).response;
        }
        const { accessToken } = await request('auth/register', { username: 'axottle', password });
        const squad = await request('internal-squads', { name: 'AxottleLab', inbounds: [] }, accessToken);
        if (squad.name !== 'AxottleLab') throw new Error('Missing test squad');
        const { configProfiles } = await request('config-profiles', undefined, accessToken);
        const profile = configProfiles[0];
        await request(
          'nodes',
          {
            name: 'AxottleLabNode',
            address: '192.0.2.33',
            port: 2222,
            countryCode: 'NL',
            configProfile: {
              activeConfigProfileUuid: profile.uuid,
              activeInbounds: profile.inbounds.map((item) => item.uuid),
            },
          },
          accessToken,
        );
        const key = await request('tokens', { name: 'AxottleLab', expiresInDays: 1 }, accessToken);
        return key.token;
      },
      'Ax9' + randomBytes(24).toString('hex'),
    );
    assert.ok(typeof token === 'string' && token.length > 12);
    fs.writeFileSync(path.join(root, 'api-key'), token, { flag: 'wx', mode: 0o600 });
  } finally {
    await browser.close();
  }
}

createFixture().catch((err) => {
  const match = /Remnawave HTTP [0-9]+ on [a-z/-]+/.exec(err.message);
  console.error(match ? match[0] : 'Cannot initialize the private Remnawave browser fixture');
  process.exitCode = 1;
});
