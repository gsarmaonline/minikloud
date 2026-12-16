#!/usr/bin/env bash
# Installs, upgrades, backs up and removes minikloud on a Debian or Ubuntu
# server (Hetzner, or any other) that runs systemd. Run it as root.
#
#   curl -fsSL https://github.com/gsarmaonline/minikloud/releases/latest/download/install.sh | sudo bash -s -- install --domain minikloud.example.com
#
# Commands:
#   install    set minikloud up (the default); running it again changes the options
#   upgrade    install a newer binary, after a backup, and go back if it does not start
#   backup     take a backup now
#   restore F  put a backup back (F is a file made by backup)
#   status     version, state and address
#   uninstall  remove minikloud; --purge also removes its data
#
# How people reach it (pick one; with neither it listens on 127.0.0.1 only and
# you use an SSH tunnel: ssh -N -L 8080:localhost:8080 root@SERVER):
#   --domain HOST        https://HOST through Caddy, with a certificate from Let's
#                        Encrypt. DNS for HOST must already point at this server.
#   --tailscale KEY      join your tailnet with the auth key KEY and serve minikloud
#                        at https://NAME.TAILNET.ts.net, with no public port.
#                        HTTPS must be enabled for the tailnet (admin console, DNS).
#   --tailscale-hostname NAME   the machine's name on the tailnet (default minikloud)
#   --tailscale-join KEY   only join the tailnet (no address of minikloud's own on it).
#                        Needed to manage cloud servers that are on the tailnet, since
#                        minikloud reaches them there; works together with --domain.
#
# Other options:
#   --version vX.Y.Z     release to install (default: the latest)
#   --binary PATH|URL    a minikloud binary, or a release .tar.gz, to use instead
#   --repo OWNER/NAME    where releases are downloaded from (default gsarmaonline/minikloud)
#   --admin-password P   password of the first admin (default: generated)
#   --backup-to DEST     also copy each daily backup to DEST by rsync over SSH, for
#                        example u123@u123.your-storagebox.de:minikloud. The install
#                        prints a public key to add there. A Hetzner Storage Box uses
#                        SSH port 23: set BACKUP_SSH_PORT=23 in /etc/minikloud-backup.conf.
#   --no-firewall        do not touch ufw
#   --purge              with uninstall: delete /var/lib/minikloud and the backups too
#
# kubectl is installed too, unless the server already has one.
#
# Files: /usr/local/bin/minikloud, /etc/minikloud.env (settings, mode 0600),
# /var/lib/minikloud (data: database, SSH key, secret key), /var/backups/minikloud.
set -euo pipefail

REPO=gsarmaonline/minikloud
CMD=install
VERSION=latest
BINARY=
DOMAIN=
TS_KEY=
TS_SERVE=0
TS_HOST=minikloud
ADMIN_PASSWORD=
BACKUP_TO=
FIREWALL=1
PURGE=0
ARG=

BIN=/usr/local/bin/minikloud
ENV_FILE=/etc/minikloud.env
DATA=/var/lib/minikloud
BACKUPS=/var/backups/minikloud
BACKUP_CONF=/etc/minikloud-backup.conf
UNIT=/etc/systemd/system/minikloud.service
CADDY_MARK="# managed by the minikloud installer"

say() { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die() { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

# ---------------------------------------------------------------- arguments
if [ $# -gt 0 ] && [[ "$1" != -* ]]; then
  CMD=$1
  shift
fi
if [ "$CMD" = restore ]; then
  [ $# -gt 0 ] || die "restore needs a backup file"
  ARG=$1
  shift
fi
while [ $# -gt 0 ]; do
  case $1 in
    --version) VERSION=${2:?}; shift 2 ;;
    --binary) BINARY=${2:?}; shift 2 ;;
    --repo) REPO=${2:?}; shift 2 ;;
    --domain) DOMAIN=${2:?}; shift 2 ;;
    --tailscale) TS_KEY=${2:?}; TS_SERVE=1; shift 2 ;;
    --tailscale-join) TS_KEY=${2:?}; TS_SERVE=0; shift 2 ;;
    --tailscale-hostname) TS_HOST=${2:?}; shift 2 ;;
    --admin-password) ADMIN_PASSWORD=${2:?}; shift 2 ;;
    --backup-to) BACKUP_TO=${2:?}; shift 2 ;;
    --no-firewall) FIREWALL=0; shift ;;
    --purge) PURGE=1; shift ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown option $1 (see --help)" ;;
  esac
done
[ -z "$DOMAIN" ] || [ "$TS_SERVE" = 0 ] || die "choose --domain or --tailscale, not both (--tailscale-join works with --domain)"

[ "$(id -u)" = 0 ] || die "run as root (sudo)"

# ---------------------------------------------------------------- helpers
arch() {
  case $(uname -m) in
    x86_64|amd64) echo amd64 ;;
    aarch64|arm64) echo arm64 ;;
    *) die "unsupported CPU: $(uname -m)" ;;
  esac
}

need_apt() {
  command -v apt-get >/dev/null || die "this installer needs apt (Debian or Ubuntu)"
  command -v systemctl >/dev/null || die "this installer needs systemd"
}

apt_install() {
  local out
  out=$(NEEDRESTART_MODE=a DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@" 2>&1) || { echo "$out" >&2; die "apt-get install $* failed"; }
}

# set_env KEY VALUE writes KEY=VALUE in the settings file, replacing a line.
set_env() {
  touch "$ENV_FILE"
  chmod 600 "$ENV_FILE"
  grep -v "^$1=" "$ENV_FILE" >"$ENV_FILE.tmp" || true
  printf '%s=%s\n' "$1" "$2" >>"$ENV_FILE.tmp"
  mv "$ENV_FILE.tmp" "$ENV_FILE"
  chmod 600 "$ENV_FILE"
}
get_env() { sed -n "s/^$1=//p" "$ENV_FILE" 2>/dev/null | tail -1; }
unset_env() { [ ! -f "$ENV_FILE" ] || { grep -v "^$1=" "$ENV_FILE" >"$ENV_FILE.tmp" || true; mv "$ENV_FILE.tmp" "$ENV_FILE"; chmod 600 "$ENV_FILE"; }; }

random() { head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c "${1:-24}"; }

# local_addr is where minikloud answers on this server: MINIKLOUD_ADDR from the
# settings file if it is set there, else the unit's default. An address that
# means every interface is reached over loopback.
local_addr() {
  local a host port
  a=$(get_env MINIKLOUD_ADDR || true)
  a=${a:-127.0.0.1:8080}
  host=${a%:*} port=${a##*:}
  case $host in
    ''|0.0.0.0|'[::]') host=127.0.0.1 ;;
  esac
  echo "$host:$port"
}
local_port() { local a; a=$(local_addr); echo "${a##*:}"; }

healthy() {
  local i code
  for i in $(seq 1 30); do
    code=$(curl -s -o /dev/null -w '%{http_code}' "http://$(local_addr)/api/auth/me" || true)
    [ "$code" != 000 ] && [ -n "$code" ] && return 0
    sleep 1
  done
  return 1
}

# fetch URL FILE
fetch() { curl -fsSL --retry 3 -o "$2" "$1"; }

# get_binary DIR puts the new binary at DIR/minikloud.
get_binary() {
  local dir=$1 src=$BINARY
  if [ -z "$src" ]; then
    local name="minikloud-linux-$(arch).tar.gz" base
    if [ "$VERSION" = latest ]; then
      base="https://github.com/$REPO/releases/latest/download"
    else
      base="https://github.com/$REPO/releases/download/$VERSION"
    fi
    say "downloading $name ($VERSION)"
    fetch "$base/$name" "$dir/$name" || die "could not download $base/$name; is the release published? Or pass --binary"
    if fetch "$base/SHA256SUMS" "$dir/SHA256SUMS" 2>/dev/null; then
      (cd "$dir" && grep " $name\$" SHA256SUMS | sha256sum -c - >/dev/null) || die "checksum of $name does not match SHA256SUMS"
    else
      warn "no SHA256SUMS next to the release; the download is not verified"
    fi
    src=$dir/$name
  elif [[ "$src" =~ ^https?:// ]]; then
    fetch "$src" "$dir/download" || die "could not download $src"
    src=$dir/download
  fi
  [ -f "$src" ] || die "no such file: $src"
  if tar -tzf "$src" >/dev/null 2>&1; then
    tar -xzf "$src" -C "$dir"
    local found
    found=$(find "$dir" -type f -name minikloud ! -path "$dir/minikloud" | head -1)
    [ -z "$found" ] || mv "$found" "$dir/minikloud"
  else
    [ "$src" = "$dir/minikloud" ] || cp "$src" "$dir/minikloud"
  fi
  chmod 755 "$dir/minikloud"
  "$dir/minikloud" --version >/dev/null 2>&1 || die "$src is not a minikloud binary for this machine"
}

install_binary() {
  local tmp; tmp=$(mktemp -d)
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp'" RETURN
  get_binary "$tmp"
  [ ! -f "$BIN" ] || cp -p "$BIN" "$BIN.prev"
  install -m 755 "$tmp/minikloud" "$BIN.new"
  mv "$BIN.new" "$BIN"
  say "installed $("$BIN" --version)"
}

# ---------------------------------------------------------------- pieces
# minikloud runs kubectl for clusters that are added by kubeconfig (EKS, GKE).
# One that is already on the server is left alone. Without it minikloud still
# works for its own k3s clusters, so a failed download is only a warning.
install_kubectl() {
  command -v kubectl >/dev/null && return 0
  say "installing kubectl"
  local tmp v url
  tmp=$(mktemp -d)
  if v=$(curl -fsSL --retry 3 https://dl.k8s.io/release/stable.txt) &&
    [[ "$v" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] &&
    url="https://dl.k8s.io/release/$v/bin/linux/$(arch)/kubectl" &&
    fetch "$url" "$tmp/kubectl" && fetch "$url.sha256" "$tmp/sha256" &&
    echo "$(cat "$tmp/sha256")  $tmp/kubectl" | sha256sum -c - >/dev/null 2>&1 &&
    install -m 755 "$tmp/kubectl" /usr/local/bin/kubectl; then
    say "installed kubectl $v"
  else
    warn "could not install kubectl; clusters added by kubeconfig (EKS, GKE) need it. Run install again to retry"
  fi
  rm -rf "$tmp"
}

write_unit() {
  cat >"$UNIT" <<'EOF'
[Unit]
Description=minikloud
After=network-online.target
Wants=network-online.target

[Service]
User=minikloud
Environment=MINIKLOUD_ADDR=127.0.0.1:8080
Environment=MINIKLOUD_DATA_DIR=/var/lib/minikloud
EnvironmentFile=-/etc/minikloud.env
ExecStart=/usr/local/bin/minikloud
Restart=on-failure
RestartSec=3
# The data directory holds the database, the SSH key and the key that seals secrets.
StateDirectory=minikloud
StateDirectoryMode=0700
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/minikloud

[Install]
WantedBy=multi-user.target
EOF
}

setup_caddy() {
  say "setting up Caddy for https://$DOMAIN"
  command -v caddy >/dev/null || apt_install caddy
  if [ -f /etc/caddy/Caddyfile ] && ! grep -q "$CADDY_MARK" /etc/caddy/Caddyfile; then
    cp /etc/caddy/Caddyfile "/etc/caddy/Caddyfile.bak.$(date +%s)"
  fi
  cat >/etc/caddy/Caddyfile <<EOF
$CADDY_MARK
$DOMAIN {
	reverse_proxy $(local_addr) {
		# Log and event streams must not be buffered.
		flush_interval -1
	}
}
EOF
  systemctl enable --now caddy >/dev/null 2>&1 || true
  systemctl reload caddy 2>/dev/null || systemctl restart caddy
  set_env MINIKLOUD_SECURE_COOKIES true
}

setup_tailscale() {
  say "joining the tailnet as $TS_HOST"
  command -v tailscale >/dev/null || curl -fsSL https://tailscale.com/install.sh | sh >/dev/null
  systemctl enable --now tailscaled >/dev/null 2>&1 || true
  tailscale up --auth-key="$TS_KEY" --hostname="$TS_HOST" >/dev/null || die "tailscale up failed; is the auth key valid and unused?"
  [ "$TS_SERVE" = 1 ] || return 0
  tailscale serve --bg --https=443 "http://$(local_addr)" >/dev/null ||
    die "tailscale serve failed; turn on HTTPS certificates for the tailnet in the admin console (DNS page)"
  set_env MINIKLOUD_SECURE_COOKIES true
}

# The modes are alternatives: installing without one removes what it set up.
teardown_caddy() {
  if [ -f /etc/caddy/Caddyfile ] && grep -q "$CADDY_MARK" /etc/caddy/Caddyfile; then
    say "removing the Caddy site (no --domain)"
    rm -f /etc/caddy/Caddyfile
    systemctl stop caddy 2>/dev/null || true
  fi
}

teardown_tailscale_serve() {
  if command -v tailscale >/dev/null && tailscale serve status 2>/dev/null | grep -qw "$(local_port)"; then
    say "turning off the Tailscale address (no --tailscale); this server stays on the tailnet, 'tailscale down' leaves it"
    tailscale serve reset >/dev/null 2>&1 || true
  fi
}

ts_name() { tailscale status --json 2>/dev/null | sed -n 's/.*"DNSName": *"\([^"]*\)\.".*/\1/p' | head -1; }

setup_firewall() {
  [ "$FIREWALL" = 1 ] || return 0
  say "configuring the firewall (ufw)"
  command -v ufw >/dev/null || apt_install ufw
  ufw default deny incoming >/dev/null
  ufw default allow outgoing >/dev/null
  ufw allow 22/tcp >/dev/null
  # Rules of another mode, from an earlier run, go.
  if [ -n "$DOMAIN" ]; then
    ufw allow 80/tcp >/dev/null
    ufw allow 443/tcp >/dev/null
  else
    ufw delete allow 80/tcp >/dev/null 2>&1 || true
    ufw delete allow 443/tcp >/dev/null 2>&1 || true
  fi
  if [ -n "$TS_KEY" ]; then
    ufw allow in on tailscale0 >/dev/null
  else
    ufw delete allow in on tailscale0 >/dev/null 2>&1 || true
  fi
  ufw --force enable >/dev/null
}

setup_backups() {
  say "scheduling daily backups to $BACKUPS"
  mkdir -p "$BACKUPS"
  chmod 700 "$BACKUPS"
  [ -f "$BACKUP_CONF" ] || printf 'KEEP=14\nBACKUP_TO=\nBACKUP_SSH_PORT=22\n' >"$BACKUP_CONF"
  if [ -n "$BACKUP_TO" ]; then
    sed -i "s|^BACKUP_TO=.*|BACKUP_TO=$BACKUP_TO|" "$BACKUP_CONF"
    if [ ! -f /root/.ssh/minikloud-backup ]; then
      mkdir -p /root/.ssh
      ssh-keygen -q -t ed25519 -N '' -C minikloud-backup -f /root/.ssh/minikloud-backup
    fi
    say "add this public key to ${BACKUP_TO%%:*} so backups can be copied there:"
    cat /root/.ssh/minikloud-backup.pub
  fi
  cat >/usr/local/sbin/minikloud-backup <<'EOF'
#!/usr/bin/env bash
# A consistent copy of minikloud's data: the database (through sqlite's own
# backup, so it is whole while minikloud runs), the SSH key and the secret key.
# The archive holds the keys that open every node and secret: keep it private.
set -euo pipefail
DATA=/var/lib/minikloud
OUT=/var/backups/minikloud
KEEP=14
BACKUP_TO=
BACKUP_SSH_PORT=22
# shellcheck disable=SC1091
[ ! -f /etc/minikloud-backup.conf ] || . /etc/minikloud-backup.conf
umask 077
mkdir -p "$OUT"
stamp=$(date -u +%Y%m%dT%H%M%SZ)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sqlite3 "$DATA/minikloud.db" ".backup '$tmp/minikloud.db'"
rsync -a --exclude 'minikloud.db*' --exclude 'terraform/' --exclude '.*' "$DATA"/ "$tmp"/
file="$OUT/minikloud-$stamp.tar.gz"
tar -czf "$file" -C "$tmp" .
echo "$file"
# Keep the newest $KEEP.
ls -1t "$OUT"/minikloud-*.tar.gz | tail -n +"$((KEEP + 1))" | xargs -r rm -f
if [ -n "$BACKUP_TO" ]; then
  rsync -a -e "ssh -p $BACKUP_SSH_PORT -i /root/.ssh/minikloud-backup -o StrictHostKeyChecking=accept-new" "$OUT"/ "$BACKUP_TO"/
fi
EOF
  chmod 755 /usr/local/sbin/minikloud-backup
  cat >/etc/systemd/system/minikloud-backup.service <<'EOF'
[Unit]
Description=minikloud backup

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/minikloud-backup
EOF
  cat >/etc/systemd/system/minikloud-backup.timer <<'EOF'
[Unit]
Description=minikloud backup, daily

[Timer]
OnCalendar=*-*-* 03:15:00
RandomizedDelaySec=15min
Persistent=true

[Install]
WantedBy=timers.target
EOF
  systemctl daemon-reload
  systemctl enable --now minikloud-backup.timer >/dev/null 2>&1
}

address() {
  local ts
  if [ -n "$DOMAIN" ] || { [ -f /etc/caddy/Caddyfile ] && grep -q "$CADDY_MARK" /etc/caddy/Caddyfile; }; then
    echo "https://${DOMAIN:-$(sed -n 's/ {$//p' /etc/caddy/Caddyfile | head -1)}"
  elif command -v tailscale >/dev/null && ts=$(ts_name) && [ -n "$ts" ] && tailscale serve status 2>/dev/null | grep -qw "$(local_port)"; then
    echo "https://$ts"
  else
    echo "http://$(local_addr)  (reach it with: ssh -N -L 8080:$(local_addr) root@$(hostname -f 2>/dev/null || hostname))"
  fi
}

# ---------------------------------------------------------------- commands
cmd_install() {
  need_apt
  say "installing packages"
  apt-get update -qq >/dev/null
  apt_install curl ca-certificates sqlite3 rsync tar openssh-client

  id minikloud >/dev/null 2>&1 || useradd --system --create-home --home-dir "$DATA" --shell /usr/sbin/nologin minikloud
  install_binary
  install_kubectl

  local first=0
  if [ ! -f "$ENV_FILE" ] || [ -z "$(get_env MINIKLOUD_ADMIN_PASSWORD)" ]; then
    first=1
    [ -n "$ADMIN_PASSWORD" ] || ADMIN_PASSWORD=$(random 24)
    set_env MINIKLOUD_ADMIN_PASSWORD "$ADMIN_PASSWORD"
  elif [ -n "$ADMIN_PASSWORD" ]; then
    set_env MINIKLOUD_ADMIN_PASSWORD "$ADMIN_PASSWORD"
  fi
  # Re-running with other options must not leave the old ones behind.
  unset_env MINIKLOUD_SECURE_COOKIES
  write_unit
  systemctl daemon-reload
  systemctl enable minikloud >/dev/null 2>&1

  if [ -n "$DOMAIN" ]; then setup_caddy; else teardown_caddy; fi
  if [ -n "$TS_KEY" ]; then setup_tailscale; fi
  if [ "$TS_SERVE" = 0 ]; then teardown_tailscale_serve; fi
  systemctl restart minikloud
  healthy || { journalctl -u minikloud -n 30 --no-pager >&2; die "minikloud did not start"; }
  setup_firewall
  setup_backups

  say "minikloud is running"
  echo
  echo "  address   $(address)"
  echo "  username  admin"
  if [ "$first" = 1 ]; then
    echo "  password  $(get_env MINIKLOUD_ADMIN_PASSWORD)    (kept in $ENV_FILE; used only to create the first admin)"
  fi
  echo
  echo "  upgrade   install.sh upgrade     backup now  minikloud-backup     logs  journalctl -u minikloud -f"
  echo "  The data directory holds the keys to your nodes: keep the backups private."
}

cmd_upgrade() {
  [ -x "$BIN" ] || die "minikloud is not installed; run install"
  local before; before=$("$BIN" --version || true)
  say "backing up first"
  /usr/local/sbin/minikloud-backup
  install_binary
  systemctl restart minikloud
  if ! healthy; then
    warn "the new version did not start; going back to $before"
    journalctl -u minikloud -n 20 --no-pager >&2 || true
    mv "$BIN.prev" "$BIN"
    systemctl restart minikloud
    die "upgrade failed; $before is running again"
  fi
  say "$before -> $("$BIN" --version)"
  install_kubectl
}

cmd_backup() { /usr/local/sbin/minikloud-backup; }

cmd_restore() {
  [ -f "$ARG" ] || die "no such file: $ARG"
  tar -tzf "$ARG" ./minikloud.db >/dev/null 2>&1 || tar -tzf "$ARG" minikloud.db >/dev/null 2>&1 || die "$ARG is not a minikloud backup"
  say "stopping minikloud and keeping the current data in $DATA.before-restore"
  systemctl stop minikloud 2>/dev/null || true
  rm -rf "$DATA.before-restore"
  [ ! -d "$DATA" ] || mv "$DATA" "$DATA.before-restore"
  mkdir -p "$DATA"
  tar -xzf "$ARG" -C "$DATA"
  chown -R minikloud:minikloud "$DATA"
  chmod 700 "$DATA"
  systemctl start minikloud
  healthy || die "minikloud did not start after the restore; the old data is in $DATA.before-restore"
  say "restored from $ARG"
}

cmd_status() {
  if [ -x "$BIN" ]; then echo "version  $("$BIN" --version)"; else echo "not installed"; return 0; fi
  echo "service  $(systemctl is-active minikloud 2>/dev/null || true)"
  echo "address  $(address)"
  echo "backups  $(ls -1 "$BACKUPS"/minikloud-*.tar.gz 2>/dev/null | wc -l) in $BACKUPS, newest: $(ls -1t "$BACKUPS"/minikloud-*.tar.gz 2>/dev/null | head -1)"
}

cmd_uninstall() {
  say "removing minikloud"
  systemctl disable --now minikloud minikloud-backup.timer >/dev/null 2>&1 || true
  rm -f "$UNIT" /etc/systemd/system/minikloud-backup.service /etc/systemd/system/minikloud-backup.timer \
    "$BIN" "$BIN.prev" /usr/local/sbin/minikloud-backup
  systemctl daemon-reload
  if [ -f /etc/caddy/Caddyfile ] && grep -q "$CADDY_MARK" /etc/caddy/Caddyfile; then
    rm -f /etc/caddy/Caddyfile
    systemctl reload caddy 2>/dev/null || true
  fi
  command -v tailscale >/dev/null && tailscale serve reset >/dev/null 2>&1 || true
  if [ "$PURGE" = 1 ]; then
    rm -rf "$DATA" "$BACKUPS" "$ENV_FILE" "$BACKUP_CONF"
    say "the data and backups are deleted"
  else
    say "kept $DATA, $BACKUPS and $ENV_FILE; add --purge to delete them"
  fi
}

case $CMD in
  install) cmd_install ;;
  upgrade) cmd_upgrade ;;
  backup) cmd_backup ;;
  restore) cmd_restore ;;
  status) cmd_status ;;
  uninstall) cmd_uninstall ;;
  *) die "unknown command $CMD (install, upgrade, backup, restore, status, uninstall)" ;;
esac
