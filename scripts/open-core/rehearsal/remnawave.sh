#!/usr/bin/env bash
# The runner is disposable. No public ports, production URLs, repository
# mounts, external credentials or Docker socket are passed to these services.
set -euo pipefail
umask 077
[[ ${GITHUB_ACTIONS:-} = true && ${RUNNER_ENVIRONMENT:-} = github-hosted ]]
[[ ${GITHUB_REPOSITORY:-} = looksmm/AxottleV2 && ${RUNNER_ARCH:-} = X64 && $EUID -ne 0 ]]
[[ $PWD = "$GITHUB_WORKSPACE" && $(git rev-parse HEAD) = "$GITHUB_SHA" ]]
lab=$(mktemp -d)
net=axo-$(openssl rand -hex 8)
db=$net-db
cache=$net-cache
panel=$net-panel
cleanup() {
  docker rm -fv "$panel" "$cache" "$db" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -rf -- "$lab"
}
trap cleanup EXIT
go test -c -mod=readonly -trimpath -o "$lab/issued.test" ./internal/flowtools
bash scripts/open-core/rehearsal/delivery-vm.sh "$lab"
export PATH=/usr/lib/postgresql/16/bin:$(dirname "$(command -v node)"):/usr/bin:/bin
# Remnawave 3.4.11, PostgreSQL 18.4 and Valkey 9 Alpine.
backend=remnawave/backend@sha256:a5b9f81fe2cfacec1c41bd2bb43fa1a5980228b81aa2e744be4adffa3a00135b
postgres=postgres@sha256:a02db8cac496f15b094798a38254f14d6e00741f709360e5e00bb6668ea31636
valkey=valkey/valkey@sha256:ae04a5023e8dcdcf6aee74542ca38e1e55769bad888e7b2fb99c232b6a63b21a
for image in "$backend" "$postgres" "$valkey"; do docker pull --quiet "$image"; done
docker network create --internal "$net" >/dev/null
password=$(openssl rand -hex 32)
printf 'POSTGRES_PASSWORD=%s\n' "$password" > "$lab/db.env"
cat > "$lab/backend.env" <<CONFIG
APP_PORT=3000
METRICS_PORT=3001
API_INSTANCES=1
APP_SECRET=$(openssl rand -hex 64)
DATABASE_URL=postgresql://postgres:$password@$db:5432/postgres
REDIS_HOST=$cache
REDIS_PORT=6379
PANEL_DOMAIN=panel.test
FRONT_END_DOMAIN=panel.test
SUB_PUBLIC_DOMAIN=panel.test/sub
METRICS_USER=metrics
METRICS_PASS=$(openssl rand -hex 40)
WEBHOOK_ENABLED=false
WEBHOOK_SECRET_HEADER=$(openssl rand -hex 64)
IS_TELEGRAM_NOTIFICATIONS_ENABLED=false
BANDWIDTH_USAGE_NOTIFICATIONS_ENABLED=false
NOT_CONNECTED_USERS_NOTIFICATIONS_ENABLED=false
EXPIRATION_NOTIFICATIONS_ENABLED=false
EXPORT_TO_STREAM_ENABLED=false
SHORT_UUID_METHOD=nanoid
SHORT_UUID_LENGTH=16
SERVICE_SNI_VERIFICATION=true
CONFIG
unset password
docker run -d --network "$net" --name "$db" --env-file "$lab/db.env" "$postgres" >/dev/null
docker run -d --network "$net" --name "$cache" "$valkey" valkey-server --save '' --appendonly no >/dev/null
for i in {1..40}; do
  if docker exec "$db" pg_isready -h 127.0.0.1 -U postgres >/dev/null; then break; fi
  sleep 1
done
docker exec "$db" pg_isready -h 127.0.0.1 -U postgres
docker exec "$cache" valkey-cli ping
docker run -d --network "$net" --name "$panel" --env-file "$lab/backend.env" "$backend" >/dev/null
for i in {1..80}; do
  if docker exec "$panel" curl -fsS http://localhost:3001/health >/dev/null 2>&1; then break; fi
  [[ $(docker inspect -f '{{.State.Running}}' "$panel") = true ]] || { echo "Backend stopped before readiness"; exit 1; }
  sleep 2
done
docker exec "$panel" curl -fsS http://localhost:3001/health >/dev/null
address=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$panel")
[[ $address =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]
echo 'Remnawave 3.4.11 ready on an internal Docker network'
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=panel.test' \
  -addext 'subjectAltName=IP:127.0.0.1,DNS:panel.test' -keyout "$lab/key" -out "$lab/cert" 2>/dev/null
cat > "$lab/nginx.conf" <<CONFIG
daemon off;
master_process off;
pid nginx.pid;
error_log stderr warn;
events {}
http {
  access_log off;
  client_body_temp_path body;
  proxy_temp_path proxy;
  fastcgi_temp_path fastcgi;
  uwsgi_temp_path uwsgi;
  scgi_temp_path scgi;
  server {
    listen 127.0.0.1:18443 ssl;
    ssl_certificate cert;
    ssl_certificate_key key;
    location = /start { default_type text/html; return 200 "<!doctype html><title>Test</title>"; }
    location /sub/ { rewrite ^/sub/(.*)$ /api/sub/\$1 last; }
    location /api/ {
      proxy_pass http://$address:3000;
      proxy_set_header Host panel.test;
      proxy_set_header X-Forwarded-Proto https;
      proxy_set_header X-Forwarded-For 127.0.0.1;
      proxy_set_header X-Real-IP 127.0.0.1;
    }
  }
}
CONFIG
python3 -I scripts/open-core/rehearsal/remnawave.py "$lab"
