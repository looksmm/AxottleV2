set -eu -o pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C DEBIAN_FRONTEND=noninteractive
umask 022
read -r action
read -r origin
read -r edge
read -r endpoint
[[ "$origin" =~ ^[a-z0-9.-]+$ && "$edge" =~ ^[a-z0-9.-]+$ && "$endpoint" =~ ^/xhttp/[a-f0-9]{24}$ ]]
exec 9>/run/axottle-cdn.lock
flock -w 10 9
conf="/etc/nginx/conf.d/axottle-cdn-$origin.conf"
main=/etc/nginx/nginx.conf

# Agent 229 checks the entire vhost before changing the site's root. Filter
# the inherited log at http scope, without changing that file or error_log.
# Only patch a pristine distro config, including on the second SSH connection.
stock_log_config() {
    local digest
    [[ -f "$main" && ! -L "$main" ]] || return 1
    digest=$(dpkg-query -W -f='${Conffiles}\n' nginx-common |
        awk -v file="$main" '$1 == file && NF == 2 { print $2 }') || return 1
    [[ "$digest" =~ ^[0-9a-f]{32}$ ]] || return 1
    printf '%s  %s\n' "$digest" "$main" | md5sum --check --status - || return 1
    [[ $(grep -cE '^[[:space:]]*access_log[[:space:]]' "$main") == 1 ]] &&
        grep -Eq '^[[:space:]]*access_log[[:space:]]+/var/log/nginx/access\.log([[:space:]]+combined)?;[[:space:]]*$' "$main"
}
require_stock_log_config() {
    stock_log_config || { echo AXO_CDN_LOG_CONFIG; exit 1; }
}
if [[ "$action" == prepare ]]; then
    command -v apt-get >/dev/null
    apt-get -o DPkg::Lock::Timeout=60 update
    command -v ss >/dev/null || apt-get -o DPkg::Lock::Timeout=60 -y --no-install-recommends --no-remove install iproute2
    # This role is for a new server. Never adopt another site's listeners.
    ports=$(ss -H -ltn 'sport = :80 or sport = :443 or sport = :9003')
    [[ -z "$ports" && ! -e "$conf" && ! -L "$conf" ]]
    apt-get -o DPkg::Lock::Timeout=60 -y --no-install-recommends --no-remove install nginx certbot python3-certbot-nginx
    require_stock_log_config
    nginx -t
    systemctl enable --now nginx.service certbot.timer
    echo AXO_CDN_OK
    exit 0
fi
cert="/etc/letsencrypt/live/$origin"
if [[ "$action" == issue ]]; then
    certbot certonly --nginx --non-interactive --agree-tos --keep-until-expiring \
        --preferred-challenges http-01 --cert-name "$origin" -d "$origin" \
        --register-unsafely-without-email --deploy-hook 'nginx -t && systemctl reload nginx.service'
    openssl verify -untrusted "$cert/chain.pem" -verify_hostname "$origin" "$cert/cert.pem" >/dev/null
    end=$(openssl x509 -in "$cert/cert.pem" -noout -enddate)
    date -u -d "${end#notAfter=}" +AXO_EXPIRY=%Y-%m-%dT%H:%M:%SZ
    echo AXO_CDN_OK
    exit 0
fi
[[ "$action" == publish ]]
[[ -d /etc/nginx/conf.d && ! -e "$conf" && ! -L "$conf" ]]
listen='listen 443 ssl http2;'
if dpkg --compare-versions "$(dpkg-query -W -f='${Version}' nginx)" ge 1.25.1; then
    listen='listen 443 ssl; http2 on;'
fi
openssl x509 -in "$cert/fullchain.pem" -noout -checkhost "$origin" -checkend 0 >/dev/null
require_stock_log_config
work=$(mktemp -d /etc/nginx/.axottle-cdn.XXXXXX)
tmp="$work/site"
ok=0
undo() {
    if [[ "$ok" == 0 ]]; then
        if [[ "$tmp" -ef "$conf" ]]; then rm -f -- "$conf"; fi
        if [[ "$work/filtered" -ef "$main" ]]; then
            mv -T "$work/original" "$main"
            nginx -t && systemctl reload nginx.service || true
        fi
    fi
    rm -f -- "$tmp" "$work/original" "$work/filtered" "$work/next"
    rmdir "$work"
}
trap undo EXIT
umask 077
cat >"$tmp" <<NGINX
@CDN_VHOST@
NGINX
# Both CDN servers declare the origin first. Use the selected server name,
# never the client-supplied Host header, to keep unrelated requests logged.
cp -p "$main" "$work/filtered"
awk -v origin="$origin" '
    $1 == "access_log" {
        print "    map $server_name $axottle_cdn_loggable {"
        print "        default 1;"
        print "        " origin " 0;"
        print "    }"
        print "    access_log /var/log/nginx/access.log combined if=$axottle_cdn_loggable;"
        next
    }
    { print }
' "$main" > "$work/filtered"
ln -T "$main" "$work/original"
ln -T "$work/filtered" "$work/next"
require_stock_log_config
ln -T "$tmp" "$conf"
mv -T "$work/next" "$main"
nginx -t
systemctl reload nginx.service
for i in {1..10}; do
    if [[ "$(curl -fsS --noproxy '*' --max-time 3 --resolve "$origin:443:127.0.0.1" "https://$origin$endpoint/health?probe=ready")" == "$endpoint:ready" ]]; then
        ok=1
        echo AXO_CDN_OK
        exit 0
    fi
    sleep 1
done
exit 1
