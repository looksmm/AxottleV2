#!/usr/bin/env bash
# Only for the disposable Ubuntu VM in .github/workflows/rehearsal.yml.
set -euo pipefail
umask 077
[[ ${GITHUB_ACTIONS:-} = true && ${RUNNER_ENVIRONMENT:-} = github-hosted ]]
[[ ${GITHUB_REPOSITORY:-} = looksmm/AxottleV2 && $(uname -m) = x86_64 ]]
[[ $PWD = "$GITHUB_WORKSPACE/candidate" && $(git rev-parse HEAD) = "$GITHUB_SHA" ]]
[[ $(git -C ../baseline rev-parse HEAD) = "$BASELINE" ]]
for path in /etc/axottlev2 /var/lib/axottlev2-core /usr/local/lib/axottlev2 /run/axottle-test-pg; do
  [[ ! -e $path && ! -L $path ]]
done

lab=$(mktemp -d)
trap 'rm -rf -- "$lab"' EXIT
before=../baseline/bin/dev/AxottleV2-dev-linux-amd64.tar.gz
after=bin/dev/AxottleV2-dev-linux-amd64.tar.gz
bundle=scripts/open-core/release_bundle.py
openssl genrsa -out "$lab/key" 3072
openssl rsa -in "$lab/key" -pubout -out "$lab/public"
python3 -I "$bundle" sign --key "$lab/key" --archive "$before" --signature "$before.sig"
python3 -I "$bundle" prepare --key "$lab/key" --archives bin/dev --output "$lab/index" \
  --commit "$GITHUB_SHA" --sequence 2
rm -- "$lab/key"
for arch in arm64 amd64; do
  archive="bin/dev/AxottleV2-dev-linux-$arch.tar.gz"
  python3 -I "$bundle" verify-set --key "$lab/public" --archive "$archive" --index "$lab/index" \
    --installed-sequence 1 --arch "$arch" --commit "$GITHUB_SHA" --output "$lab/$arch"
done

# Run the application and all fixture traffic without an external interface.
pg=/usr/lib/postgresql/16/bin
sudo unshare --net -- sh -ec '
  ip link set lo up
  user=$1
  shift
  exec runuser -u "$user" -- env PATH=/usr/lib/postgresql/16/bin:/usr/bin:/bin \
    python3 -I scripts/open-core/rehearsal/run.py "$@"
' rehearsal "$(id -un)" --key "$lab/public" --index "$lab/index" --installed-sequence 1 --sequence 2 \
  --before "$before" --before-commit "$BASELINE" --after "$after" --after-commit "$GITHUB_SHA"

# The systemd installation uses a separate, socket-only cluster with peer auth.
socket=/run/axottle-test-pg
sudo install -d -o postgres -g postgres -m 0755 "$socket"
sudo -u postgres "$pg/initdb" -D "$socket/db" --auth-local=peer --auth-host=reject \
  -E UTF8 --no-locale >/dev/null
sudo -u postgres "$pg/pg_ctl" -D "$socket/db" -l "$socket/server.log" \
  -o "-h '' -k $socket" -w start
sudo -u postgres "$pg/createuser" -h "$socket" --no-superuser --no-createdb --no-createrole axottlev2
sudo -u postgres "$pg/createdb" -h "$socket" --owner axottlev2 panel
sudo install -d -m 0700 /etc/axottlev2
printf '%s\n' "AXOTTLE_DB_URL=postgresql://axottlev2@/panel?host=$socket&sslmode=disable" \
  'AXOTTLE_HOST=127.0.0.1' 'AXOTTLE_PORT=18080' > "$lab/core.env"
sudo install -m 0600 "$lab/core.env" /etc/axottlev2/core.env
sudo install -d -m 0755 /etc/systemd/system/axottlev2.service.d
printf '[Service]\nPrivateNetwork=yes\n' | sudo tee /etc/systemd/system/axottlev2.service.d/test.conf >/dev/null

check_install() {
  for unit in axottlev2.service axottle-ssh.timer axottlev2-guard.timer; do
    systemctl is-active --quiet "$unit"
    systemctl is-enabled --quiet "$unit"
  done
  local pid
  pid=$(systemctl show axottlev2.service -p MainPID --value)
  [[ $pid -gt 1 && $(systemctl show axottlev2.service -p PrivateNetwork --value) = yes ]]
  sudo nsenter --net -t "$pid" curl -q --noproxy '*' -fsS --retry 20 --retry-connrefused \
    --retry-delay 1 --max-time 3 http://127.0.0.1:18080/health >/dev/null
  sudo cmp "$lab/amd64/axottle" /usr/local/lib/axottlev2/axottle
  sudo cmp "$lab/core.env" /etc/axottlev2/core.env
  [[ $(sudo stat -c '%a:%U' /var/lib/axottlev2-core/secret.key) = 600:axottlev2 ]]
  [[ $(sudo stat -c '%a:%U' /etc/axottlev2/core.env) = 600:root ]]
}

installer=(/usr/bin/python3 -I "$bundle" install-set --key "$lab/public" --archive "$after"
           --index "$lab/index" --arch amd64 --commit "$GITHUB_SHA" --sequence 2)
"${installer[@]}"
[[ ! -e /usr/local/lib/axottlev2 && ! -e /var/lib/axottlev2-core ]]
fixture_sql=(sudo -u postgres "$pg/psql" -XwqAt -v ON_ERROR_STOP=1 -h "$socket" -d panel -c)
"${fixture_sql[@]}" 'CREATE TABLE previous_installation (id int)'
if sudo "${installer[@]}" --apply > "$lab/occupied.log" 2>&1; then
  echo "Unexpected setup with a nonempty database" >&2
  exit 1
fi
grep -q 'cannot confirm an empty PostgreSQL database' "$lab/occupied.log"
[[ ! -e /usr/local/lib/axottlev2 && ! -e /var/lib/axottlev2-core ]]
"${fixture_sql[@]}" 'DROP TABLE previous_installation'
sudo "${installer[@]}" --apply
check_install
sudo cp -- /var/lib/axottlev2-core/secret.key "$lab/first-key"
if sudo "${installer[@]}" --apply > "$lab/repeat.log" 2>&1; then
  echo "Unexpected second installation" >&2
  exit 1
fi
grep -q 'existing installation or service' "$lab/repeat.log"
check_install
echo 'Signed setup verified. Nonempty database and repeated installation refused.'
# The original local setup has a separate idempotency contract.
sudo bash "$lab/amd64/install.sh" --local
sudo systemctl restart axottlev2.service
check_install
sudo cmp "$lab/first-key" /var/lib/axottlev2-core/secret.key
sudo systemctl stop axottlev2-guard.timer axottle-ssh.timer axottlev2.service
sudo -u postgres "$pg/pg_ctl" -D "$socket/db" -m fast -w stop
echo 'Linux AMD64 clean installation, repeated setup and service restart passed'
