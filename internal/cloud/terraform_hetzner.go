package cloud

import (
	"fmt"
	"sort"
	"strings"
)

// hclString quotes s as an HCL string: a line break stays a \n, and ${ and %{
// are escaped so Terraform does not read them as templates.
func hclString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '$', '%':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteByte(c)
			}
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func hclStrings(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = hclString(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// hetznerHCL is the Terraform for a cluster's servers at Hetzner. It names its
// resources and labels the way the native driver does, so what one made the
// other can describe.
func hetznerHCL(d Desired) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }

	w("# Written by minikloud for the cluster %s. It is rewritten on every change.\n", hclString(d.Cluster))
	w("# The API token is read from the HCLOUD_TOKEN environment variable.\n\n")
	w("terraform {\n  required_providers {\n    hcloud = {\n      source  = \"hetznercloud/hcloud\"\n      version = \"~> 1.48\"\n    }\n  }\n}\n\n")
	w("provider \"hcloud\" {}\n\n")
	if d.Import != nil {
		w("# Servers and a firewall that exist already are taken over as they are.\n")
		for _, m := range sortedByName(d.Servers) {
			if m.ID != "" {
				w("import {\n  to = hcloud_server.node[%s]\n  id = %s\n}\n\n", hclString(m.Name), hclString(m.ID))
			}
		}
		if d.Import.Firewall != "" {
			w("import {\n  to = hcloud_firewall.cluster\n  id = %s\n}\n\n", hclString(d.Import.Firewall))
		}
	}

	servers := sortedByName(d.Servers)
	w("locals {\n  cluster = %s\n\n  servers = {\n", hclString(d.Cluster))
	for _, m := range servers {
		img := m.Image
		if img == "" {
			img = image // the default of provision.go
		}
		loc := m.Location
		if loc == "" {
			loc = d.Location
		}
		w("    %s = {\n      size      = %s\n      location  = %s\n      image     = %s\n      user_data = %s\n    }\n",
			hclString(m.Name), hclString(m.Size), hclString(loc), hclString(img), hclString(m.UserData))
	}
	w("  }\n}\n\n")

	w(`resource "hcloud_server" "node" {
  for_each    = local.servers
  name        = each.key
  server_type = each.value.size
  image       = each.value.image
  location    = each.value.location
  user_data   = each.value.user_data

  public_net {
    ipv4_enabled = true
    ipv6_enabled = false
  }

  labels = {
    "minikloud-cluster" = local.cluster
    "managed-by"        = "minikloud"
  }

  lifecycle {
    # Changing these would replace the server, and its data with it, or power
    # it off to change its address.
    ignore_changes = [user_data, image, ssh_keys, location, public_net]
  }
}

`)
	if len(servers) == 0 {
		return b.String()
	}

	w("locals {\n  everyone = [\"0.0.0.0/0\", \"::/0\"]\n  peers    = [for s in hcloud_server.node : \"${s.ipv4_address}/32\"]\n}\n\n")
	w("resource \"hcloud_firewall\" \"cluster\" {\n  name   = \"minikloud-${local.cluster}\"\n  labels = { \"managed-by\" = \"minikloud\" }\n\n")
	w("  rule {\n    direction  = \"in\"\n    protocol   = \"icmp\"\n    source_ips = local.everyone\n  }\n")
	rule := func(proto string, port int, sources string) {
		w("\n  rule {\n    direction  = \"in\"\n    protocol   = %q\n    port       = \"%d\"\n    source_ips = %s\n  }\n", proto, port, sources)
	}
	for _, p := range d.Rules.Public {
		rule("tcp", p, "local.everyone")
	}
	for _, p := range d.Rules.PeerTCP {
		rule("tcp", p, "local.peers")
	}
	for _, p := range d.Rules.PeerUDP {
		rule("udp", p, "local.peers")
	}
	w("\n  apply_to {\n    label_selector = \"minikloud-cluster=${local.cluster}\"\n  }\n}\n")
	return b.String()
}

func sortedByName(ms []Machine) []Machine {
	out := append([]Machine(nil), ms...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
