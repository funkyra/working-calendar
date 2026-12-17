#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "$0")"
test -r .env

# Use the host specified by ~/ssh/my.sh.
host=195.208.172.233
remote="root@$host"
ssh_opts=(-o BatchMode=yes -o ConnectTimeout=10)

case "$(ssh "${ssh_opts[@]}" "$remote" uname -m)" in
    x86_64) arch=amd64 ;;
    aarch64) arch=arm64 ;;
    *) echo 'Неподдерживаемая архитектура сервера' >&2; exit 1 ;;
esac

build=$(mktemp -d)
trap 'rm -rf -- "$build"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -buildvcs=false -o "$build/smena" .
install -m 0600 .env "$build/.env"

cat > "$build/smena.service" <<'UNIT'
[Unit]
Description=Smena shift calendar
After=network-online.target
Wants=network-online.target

[Service]
User=smena
Group=smena
WorkingDirectory=/opt/smena
ExecStart=/opt/smena/smena -addr 127.0.0.1:8080 -data /var/lib/smena/smena.json
StateDirectory=smena
StateDirectoryMode=0700
UMask=0077
Restart=on-failure
RestartSec=3s

[Install]
WantedBy=multi-user.target
UNIT

cat > "$build/smena.conf" <<NGINX
server {
    listen 80;
    server_name $host;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
    }
}
NGINX

cat > "$build/install.sh" <<'REMOTE'
#!/usr/bin/env bash
set -euo pipefail
host=$1

if ! command -v nginx >/dev/null; then
    if command -v apt-get >/dev/null; then
        apt-get update
        DEBIAN_FRONTEND=noninteractive apt-get install -y nginx
    else
        echo 'Установите nginx через пакетный менеджер сервера и повторите запуск' >&2
        exit 1
    fi
fi
command -v curl >/dev/null
nginx -t

if ! id smena >/dev/null 2>&1; then
    useradd --system --user-group --home-dir /var/lib/smena --shell /usr/sbin/nologin smena
fi
install -d -o root -g smena -m 0750 /opt/smena
install -o root -g smena -m 0640 .env /opt/smena/.env.new
mv -f /opt/smena/.env.new /opt/smena/.env
install -o root -g root -m 0755 smena /opt/smena/smena.new
mv -f /opt/smena/smena.new /opt/smena/smena
install -m 0644 smena.service /etc/systemd/system/smena.service
systemctl daemon-reload
systemctl enable smena.service
systemctl restart smena.service
curl -fsS --noproxy '*' --retry 20 --retry-connrefused --retry-delay 1 --max-time 3 \
    http://127.0.0.1:8080/ -o direct.html

config=/etc/nginx/conf.d/smena.conf
install -d -m 0755 /etc/nginx/conf.d
if [[ -f $config ]]; then
    cp -p -- "$config" previous.conf
fi
install -m 0644 smena.conf "$config"
if ! nginx -T > nginx-config.txt || ! grep -Fxq "# configuration file $config:" nginx-config.txt; then
    if [[ -f previous.conf ]]; then
        cp -p -- previous.conf "$config"
    else
        rm -- "$config"
    fi
    echo "Не удалось подключить $config" >&2
    exit 1
fi
systemctl enable --now nginx.service
systemctl reload nginx.service
curl -fsS --noproxy '*' --max-time 5 -H "Host: $host" http://127.0.0.1/ -o proxy.html
cmp direct.html proxy.html
systemctl is-active smena.service nginx.service
REMOTE

tar -C "$build" -cf - smena .env smena.service smena.conf install.sh |
    ssh "${ssh_opts[@]}" "$remote" 'bash -c '\''set -e; umask 077; stage=$(mktemp -d); trap "rm -rf -- \"$stage\"" EXIT; cd "$stage"; tar -xf -; bash install.sh "$1"'\'' bash' "$host"

printf 'Приложение доступно через nginx на http://%s/\n.env на сервере: /opt/smena/.env\n' "$host"
