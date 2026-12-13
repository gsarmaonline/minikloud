#!/bin/sh
# Install the mk command line for minikloud.
#
#   curl -fsSL https://github.com/gsarmaonline/minikloud/releases/latest/download/install-mk.sh | sh
#
# Options (environment): MK_VERSION=v1.2.3 for a particular release,
# MK_BIN_DIR=/some/dir to install elsewhere (default /usr/local/bin, or
# ~/.local/bin when that is not writable).
set -eu

repo="gsarmaonline/minikloud"
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in linux | darwin) ;; *) echo "mk: $os is not supported; build it with: go install ./cmd/mk" >&2; exit 1 ;; esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "mk: unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac

if [ -n "${MK_VERSION:-}" ]; then
  base="https://github.com/$repo/releases/download/$MK_VERSION"
else
  base="https://github.com/$repo/releases/latest/download"
fi

dir="${MK_BIN_DIR:-/usr/local/bin}"
if [ ! -w "$dir" ] && [ -z "${MK_BIN_DIR:-}" ]; then
  dir="$HOME/.local/bin"
  mkdir -p "$dir"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
name="mk-$os-$arch"
echo "Downloading $name..."
curl -fsSL "$base/$name" -o "$tmp/$name"
curl -fsSL "$base/SHA256SUMS" -o "$tmp/SHA256SUMS"

want=$(grep " $name\$" "$tmp/SHA256SUMS" | awk '{print $1}')
if command -v sha256sum >/dev/null 2>&1; then have=$(sha256sum "$tmp/$name" | awk '{print $1}'); else have=$(shasum -a 256 "$tmp/$name" | awk '{print $1}'); fi
if [ -z "$want" ] || [ "$want" != "$have" ]; then
  echo "mk: the download does not match its checksum; not installing" >&2
  exit 1
fi

chmod +x "$tmp/$name"
mv "$tmp/$name" "$dir/mk"
echo "Installed $dir/mk"
case ":$PATH:" in *":$dir:"*) ;; *) echo "Add $dir to your PATH to run it." ;; esac
echo "Next: mk login <your minikloud address>"
