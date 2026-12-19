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
if [[ "$action" == prepare ]]; then
    command -v apt-get >/dev/null
    apt-get -o DPkg::Lock::Timeout=60 update
    command -v ss >/dev/null || apt-get -o DPkg::Lock::Timeout=60 -y --no-install-recommends --no-remove install iproute2
    # This role is for a new server. Never adopt another site's listeners.
    ports=$(ss -H -ltn 'sport = :80 or sport = :443 or sport = :9003')
    [[ -z "$ports" && ! -e "$conf" && ! -L "$conf" ]]
    apt-get -o DPkg::Lock::Timeout=60 -y --no-install-recommends --no-remove install nginx certbot python3-certbot-nginx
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
tmp=$(mktemp /etc/nginx/conf.d/.axottle-cdn.XXXXXX)
ok=0
undo() {
    if [[ "$ok" == 0 && "$tmp" -ef "$conf" ]]; then
        rm -f -- "$conf"
        nginx -t && systemctl reload nginx.service || true
    fi
    rm -f -- "$tmp"
}
trap undo EXIT
cat >"$tmp" <<NGINX
# Axottle Yandex Cloud CDN. TLS terminates here, Xray stays on loopback.
server {
    listen 80;
    server_name $origin;
    location / { return 301 https://$origin\$request_uri; }
}
server {
    $listen
    server_name $origin $edge;
    ssl_certificate $cert/fullchain.pem;
    ssl_certificate_key $cert/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_tickets off;
    large_client_header_buffers 4 64k;
    location = / {
        default_type text/html;
        return 200 '<!doctype html><meta charset="utf-8"><title>CDN</title><p>CDN origin is ready.</p>';
    }
    location = $endpoint/health {
        default_type text/plain;
        add_header Cache-Control "no-store, private" always;
        add_header CDN-Cache-Control "no-store" always;
        return 200 "$endpoint:\$arg_probe";
    }
    location ^~ $endpoint/ {
        client_max_body_size 64k;
        proxy_pass http://127.0.0.1:9003;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For "";
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header Connection "";
        proxy_buffering off;
        proxy_request_buffering off;
        proxy_cache off;
        add_header Cache-Control "no-store, no-cache, must-revalidate, private" always;
        add_header CDN-Cache-Control "no-store" always;
        add_header Pragma "no-cache" always;
        add_header X-Accel-Buffering no always;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        send_timeout 3600s;
    }
    location / { return 404; }
}
NGINX
ln -T "$tmp" "$conf"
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
