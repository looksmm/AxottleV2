#!/usr/bin/env bash
# Only for the disposable GitHub runner after hosted.sh has updated Core.
set -euo pipefail
umask 077
[[ ${GITHUB_ACTIONS:-} = true && ${RUNNER_ENVIRONMENT:-} = github-hosted ]]
[[ ${GITHUB_REPOSITORY:-} = looksmm/AxottleV2 && ${RUNNER_ARCH:-} = X64 ]]
[[ $EUID -ne 0 && $(uname -m) = x86_64 ]]

if [[ $# = 0 ]]; then
  [[ $PWD = "$GITHUB_WORKSPACE/candidate" ]]
  service=axottlev2.service
  systemctl is-active --quiet "$service"
  [[ $(systemctl show "$service" -p PrivateNetwork --value) = yes ]]
  pid=$(systemctl show "$service" -p MainPID --value)
  [[ $pid =~ ^[0-9]+$ && $pid -gt 1 ]]
  # Only nsenter needs privileges. Start a clean unprivileged shell inside the
  # existing namespace. No host nginx commands, certificate store or DNS edits.
  sudo -n /usr/bin/nsenter --net --target "$pid" -- /usr/bin/setpriv \
    --reuid="$(id -u)" --regid="$(id -g)" --clear-groups --no-new-privs -- \
    /usr/bin/env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C \
    GITHUB_ACTIONS="$GITHUB_ACTIONS" RUNNER_ENVIRONMENT="$RUNNER_ENVIRONMENT" \
    GITHUB_REPOSITORY="$GITHUB_REPOSITORY" RUNNER_ARCH="$RUNNER_ARCH" \
    RUNNER_TEMP="$RUNNER_TEMP" \
    /bin/bash "$PWD/scripts/open-core/rehearsal/proxy.sh" --inside
  [[ $(systemctl show "$service" -p MainPID --value) = "$pid" ]]
  echo 'Isolated nginx HTTPS, redirect, TLS trust, Core headers and static assets passed.'
  exit 0
fi

[[ $# = 1 && $1 = --inside && $(ip -o link show | awk -F': ' '{print $2}') = lo ]]
trap 'echo "Isolated nginx check failed at line $LINENO" >&2' ERR
work=$(mktemp -d)
proxy_pid=
cleanup() {
  if [[ -n $proxy_pid ]]; then
    kill -QUIT "$proxy_pid" 2>/dev/null || true
    wait "$proxy_pid" || true
  fi
  rm -rf -- "$work"
}
trap cleanup EXIT
cd "$work"

# A throwaway CA and a single-name leaf. Trust is scoped to these curl calls.
openssl req -new -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=Axottle CI' \
  -addext 'basicConstraints=critical,CA:TRUE,pathlen:0' -addext 'keyUsage=critical,keyCertSign' \
  -keyout ca.key -out ca.pem 2>tls.log
openssl req -new -newkey rsa:2048 -nodes -subj '/CN=panel.test' \
  -keyout panel.key -out panel.csr 2>>tls.log
printf '%s\n' 'subjectAltName=DNS:panel.test' 'basicConstraints=critical,CA:FALSE' \
  'extendedKeyUsage=serverAuth' > leaf.conf
openssl x509 -req -in panel.csr -days 1 -CA ca.pem -CAkey ca.key -set_serial 1 \
  -extfile leaf.conf -out panel.pem 2>>tls.log
rm -- ca.key

cat > nginx.conf <<'NGINX'
daemon off;
master_process off;
pid nginx.pid;
error_log stderr warn;
events { worker_connections 64; }
http {
    access_log off;
    client_body_temp_path body;
    proxy_temp_path proxy;
    fastcgi_temp_path fastcgi;
    uwsgi_temp_path uwsgi;
    scgi_temp_path scgi;
    server {
        listen 127.0.0.1:18081;
        server_name panel.test;
        return 308 https://panel.test:18443$request_uri;
    }
    server {
        listen 127.0.0.1:18443 ssl;
        server_name panel.test;
        ssl_certificate panel.pem;
        ssl_certificate_key panel.key;
        if ($host != panel.test) { return 421; }
        location / {
            proxy_pass http://127.0.0.1:18080;
            proxy_set_header Host $http_host;
            proxy_set_header X-Forwarded-Proto $scheme;
            proxy_set_header X-Forwarded-For $remote_addr;
            proxy_set_header X-Real-IP $remote_addr;
            proxy_set_header Forwarded "";
            proxy_set_header X-Forwarded-Host "";
        }
    }
}
NGINX
nginx=("$RUNNER_TEMP/nginx-fixture/usr/sbin/nginx" -e stderr -p "$work/" -c "$work/nginx.conf")
"${nginx[@]}" -t
"${nginx[@]}" &
proxy_pid=$!

client=(curl -q --noproxy '*' --silent --show-error --connect-timeout 2 --max-time 5
        --resolve panel.test:18081:127.0.0.1 --resolve panel.test:18443:127.0.0.1
        --resolve wrong.test:18443:127.0.0.1)
direct=http://127.0.0.1:18080
panel=https://panel.test:18443
redirect=$("${client[@]}" --retry 5 --retry-connrefused --retry-delay 1 -o /dev/null \
  -w '%{http_code} %{redirect_url}' 'http://panel.test:18081/login/?next=home')
[[ $redirect = "308 $panel/login/?next=home" ]]
[[ $(<nginx.pid) = "$proxy_pid" ]]

expect_tls_rejection() {
  local result=0
  "${client[@]}" -o /dev/null "$@" 2>/dev/null || result=$?
  [[ $result = 60 ]]
}
expect_tls_rejection "$panel/health"
expect_tls_rejection --cacert ca.pem https://wrong.test:18443/health
client+=(--cacert ca.pem)
[[ $("${client[@]}" -H 'Host: wrong.test' -w '%{http_code}' -o /dev/null "$panel/health") = 421 ]]

# Only Core sets HSTS. A client-supplied scheme must not override nginx's.
"${client[@]}" -f -D direct.headers -o direct.json "$direct/health"
"${client[@]}" -f -H 'X-Forwarded-Proto: http' -D secure.headers -o secure.json "$panel/health"
"${client[@]}" -f -D page.headers -o index.html "$panel/"
asset=$(python3 -IB - <<'PY'
from pathlib import Path
import json
import re

direct = json.loads(Path("direct.json").read_bytes())
secure = json.loads(Path("secure.json").read_bytes())
assert direct == secure and secure["component"] == "axottle" and secure["status"] == "ok"
assert secure["native_engine"] is True and secure["engine_configured"] is False
assert b"strict-transport-security:" not in Path("direct.headers").read_bytes().lower()
for file in ("secure.headers", "page.headers"):
    headers = Path(file).read_text().lower().splitlines()
    assert "strict-transport-security: max-age=31536000" in headers
    assert "x-content-type-options: nosniff" in headers
    assert headers[0].split()[1] == "200"
page = Path("index.html").read_bytes()
assert b"<html" in page.lower()
print(re.search(rb'/_next/static/chunks/app/page-[a-z0-9]+\.js', page)[0].decode())
PY
)
"${client[@]}" -f -D asset.headers -o page.js "$panel$asset"
"${client[@]}" -f -o direct.js "$direct$asset"
[[ -s page.js ]]
cmp page.js direct.js
grep -Eiq '^Content-Type: (application|text)/javascript' asset.headers
grep -Eiq '^Cache-Control: .*immutable' asset.headers
[[ $("${client[@]}" -w '%{http_code}' -o /dev/null "$panel/_next/static/absent-test.js") = 404 ]]
