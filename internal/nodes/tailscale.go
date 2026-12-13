package nodes

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/netip"
	"strings"

	"minikloud/internal/store"
)

// tailnet is the range Tailscale gives its machines.
var tailnet = netip.MustParsePrefix("100.64.0.0/10")

// OnTailnet reports whether host is a tailnet address.
func OnTailnet(host string) bool {
	a, err := netip.ParseAddr(host)
	return err == nil && tailnet.Contains(a)
}

// JoinTailnet installs Tailscale on a node and joins the tailnet with the
// auth key, and returns the node's tailnet address. It logs in at the node's
// current address, and does not change it. The key goes over SSH, and is not
// written to the log: it is not in the cloud-init user data, which every
// process on the server can read.
func (m *Manager) JoinTailnet(ctx context.Context, nodeID int64, authKey string, log io.Writer) (string, error) {
	node, err := m.store.Node(ctx, nodeID)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(log, "==> Connecting to %s@%s:%d\n", node.Username, node.Host, node.Port)
	client, _, err := m.connect(ctx, node)
	if err != nil {
		return "", err
	}
	defer client.Close()

	if err := m.runScript(ctx, client, node, tailscaleScript(node.Name, authKey), log); err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := m.rootExec(ctx, client, node, "tailscale ip -4\n", commandTimeout, &out, nil); err != nil {
		return "", sudoHint(err)
	}
	ip := strings.TrimSpace(strings.SplitN(out.String(), "\n", 2)[0])
	if !OnTailnet(ip) {
		return "", fmt.Errorf("tailscale gave %q, which is not a tailnet address", ip)
	}
	fmt.Fprintf(log, "==> %s is %s on the tailnet\n", node.Name, ip)
	return ip, nil
}

func tailscaleScript(name, authKey string) string {
	return `set -eu
exec 2>&1
export DEBIAN_FRONTEND=noninteractive
log() { echo "==> $*"; }

if ! command -v tailscale >/dev/null 2>&1; then
  log "Installing Tailscale"
  curl -fsSL https://tailscale.com/install.sh | sh >/dev/null
fi
systemctl enable --now tailscaled >/dev/null 2>&1 || true

log "Joining the tailnet"
tailscale up --auth-key=` + shellQuote(authKey) + ` --hostname=` + shellQuote(name) + ` --accept-dns=false >/dev/null \
  || { echo "error: tailscale could not join the tailnet: is the auth key valid, reusable and not expired?" >&2; exit 1; }
i=0
until tailscale ip -4 >/dev/null 2>&1; do
  i=$((i+1)); [ "$i" -ge 30 ] && { echo "error: tailscale has no address after joining" >&2; exit 1; }
  sleep 1
done
if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then
  ufw allow in on tailscale0 >/dev/null
fi
`
}

// tailnetFlags make k3s use the tailnet between nodes: the node's address is
// its tailnet address, and flannel's traffic goes over the tailnet interface.
func tailnetFlags(node store.Node) string {
	return " --node-ip " + shellQuote(node.Host) + " --flannel-iface tailscale0"
}
