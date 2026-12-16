#!/usr/bin/env bash
# Installs (or upgrades) minikloud on a remote server over SSH. Run it from your
# own machine; the server only needs SSH access, Debian or Ubuntu, and systemd.
#
# Usage:
#   remote-install.sh [ssh options] [user@]host [install.sh options]
#   remote-install.sh [ssh options] [user@]host upgrade|status|backup|uninstall ...
#
# ssh options (before the host): -p PORT, -i KEYFILE, -o SSH_OPTION
# Everything after the host goes to install.sh (see deploy/install.sh --help):
#   --domain example.com          HTTPS on your domain (DNS must point at the server)
#   --tailscale tskey-auth-...    private, on your tailnet
#   --backup-to user@host:dir     copy each daily backup off the server
#   --binary ./bin/minikloud      install this local binary instead of the release
#   --build                       build this checkout for the server and install that;
#                                 needs no GitHub release, so it works with a private repo
#   (nothing)                     listen on 127.0.0.1:8080 only; use an SSH tunnel
#
# Examples:
#   remote-install.sh root@203.0.113.7 --domain minikloud.example.com
#   remote-install.sh -i ~/.ssh/hetzner ubuntu@203.0.113.7 --tailscale tskey-auth-XXXX
#   remote-install.sh root@203.0.113.7 upgrade
#
# A user other than root needs passwordless sudo.
set -euo pipefail

die() { echo "remote-install: $*" >&2; exit 1; }

ssh_opts=()
while [ $# -gt 0 ]; do
  case $1 in
    -p) ssh_opts+=(-p "${2:?}"); shift 2 ;;
    -o) ssh_opts+=(-o "${2:?}"); shift 2 ;;
    -i) ssh_opts+=(-i "${2:?}"); shift 2 ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) die "unknown option $1 (see --help)" ;;
    *) break ;;
  esac
done
[ $# -ge 1 ] || die "usage: remote-install.sh [-p PORT] [-i KEY] [user@]host [install.sh options]"
host=$1; shift

here=$(cd "$(dirname "$0")" && pwd)
installer=$here/install.sh
[ -f "$installer" ] || die "install.sh not found next to this script"

ssh_base=(ssh ${ssh_opts[@]+"${ssh_opts[@]}"} -o ServerAliveInterval=30 "$host")

# The command is install unless one of install.sh's commands comes first.
# --build and --binary may be written before it: "--build upgrade".
front=()
while [ $# -gt 0 ]; do
  case $1 in
    --build) front+=(--build); shift ;;
    --binary) front+=(--binary "${2:?}"); shift 2 ;;
    *) break ;;
  esac
done
case ${1:-} in
  install|upgrade|backup|restore|status|uninstall) command=$1; shift ;;
  *) command=install ;;
esac
set -- "$command" ${front[@]+"${front[@]}"} "$@"

# --build compiles this checkout for the server's CPU, with the web app inside.
build=
for a in "$@"; do [ "$a" = --build ] && build=1; done
if [ -n "$build" ]; then
  root=$(cd "$here/.." && pwd)
  case $("${ssh_base[@]}" 'uname -m') in
    x86_64|amd64) goarch=amd64 ;;
    aarch64|arm64) goarch=arm64 ;;
    *) die "unsupported server CPU" ;;
  esac
  echo "==> Building minikloud for linux/$goarch"
  command -v go >/dev/null && command -v pnpm >/dev/null || die "--build needs go and pnpm on this machine"
  (cd "$root/web" && pnpm install --frozen-lockfile >/dev/null && pnpm build >/dev/null)
  out=$(mktemp -d)/minikloud
  (cd "$root" && GOOS=linux GOARCH=$goarch CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$out" ./cmd/minikloud)
  new=()
  for a in "$@"; do [ "$a" = --build ] || new+=("$a"); done
  set -- "${new[@]}" --binary "$out"
fi

# A local --binary is copied over first; the server gets the path it was put at.
args=()
copied=
while [ $# -gt 0 ]; do
  if [ "$1" = --binary ]; then
    bin=${2:?}; [ -f "$bin" ] || die "$bin: no such file"
    echo "==> Copying $bin to $host"
    "${ssh_base[@]}" 'cat > /tmp/minikloud.new' < "$bin"
    copied=1
    args+=(--binary /tmp/minikloud.new); shift 2
  else
    args+=("$1"); shift
  fi
done

echo "==> Checking SSH access to $host"
user=$("${ssh_base[@]}" 'id -un') || die "cannot ssh to $host"
sudo=
if [ "$user" != root ]; then
  "${ssh_base[@]}" 'sudo -n true' 2>/dev/null || die "$user cannot use sudo without a password; log in as root or enable passwordless sudo"
  sudo='sudo -n'
fi

echo "==> Running install.sh ${args[0]} on $host"
quoted=$(printf ' %q' "${args[@]}")
"${ssh_base[@]}" "$sudo bash -s --$quoted" < "$installer"
[ -z "$copied" ] || "${ssh_base[@]}" 'rm -f /tmp/minikloud.new' || true

case ${args[0]} in
  install)
    echo
    echo "Done. Open the address printed above and log in as admin with the password shown."
    echo "From this machine:  mk login <that address> -u admin"
    ;;
esac
