package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"
)

const hetznerAPI = "https://api.hetzner.cloud/v1"

// clusterLabel is the label every server of a cluster carries.
const clusterLabel = "minikloud-cluster"

// HetznerCloud is the Hetzner Cloud API (https://docs.hetzner.cloud).
type HetznerCloud struct {
	token string
	base  string
	http  *http.Client
}

// NewHetzner returns a client. An empty base is the real API; tests give
// theirs.
func NewHetzner(token, base string) *HetznerCloud {
	if base == "" {
		base = hetznerAPI
	}
	return &HetznerCloud{token: token, base: base, http: &http.Client{Timeout: 30 * time.Second}}
}

func (h *HetznerCloud) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = fmt.Sprintf("Hetzner answered %s", resp.Status)
		}
		return &APIError{Status: resp.StatusCode, Code: e.Error.Code, Message: msg}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// SSHUser implements Provider: Hetzner's images log in as root.
func (h *HetznerCloud) SSHUser() string { return "root" }

// Check implements Provider.
func (h *HetznerCloud) Check(ctx context.Context) error {
	return h.do(ctx, http.MethodGet, "/locations", nil, nil)
}

// Options implements Provider.
func (h *HetznerCloud) Options(ctx context.Context) (Options, error) {
	var locs struct {
		Locations []struct {
			Name, Description string
		} `json:"locations"`
	}
	if err := h.do(ctx, http.MethodGet, "/locations", nil, &locs); err != nil {
		return Options{}, err
	}
	var types struct {
		ServerTypes []struct {
			Name         string  `json:"name"`
			Description  string  `json:"description"`
			Cores        int     `json:"cores"`
			Memory       float64 `json:"memory"`
			Disk         int     `json:"disk"`
			Architecture string  `json:"architecture"`
			Deprecated   bool    `json:"deprecated"`
			Prices       []struct {
				Monthly struct {
					Gross string `json:"gross"`
				} `json:"price_monthly"`
			} `json:"prices"`
		} `json:"server_types"`
	}
	if err := h.do(ctx, http.MethodGet, "/server_types?per_page=50", nil, &types); err != nil {
		return Options{}, err
	}
	var out Options
	for _, l := range locs.Locations {
		out.Locations = append(out.Locations, Location{Name: l.Name, Description: l.Description})
	}
	for _, t := range types.ServerTypes {
		if t.Deprecated {
			continue
		}
		s := Size{Name: t.Name, Description: t.Description, CPUs: t.Cores, MemoryGB: t.Memory, DiskGB: t.Disk, Arch: t.Architecture}
		if len(t.Prices) > 0 {
			if f, err := strconv.ParseFloat(t.Prices[0].Monthly.Gross, 64); err == nil {
				s.MonthlyEUR = strconv.FormatFloat(f, 'f', 2, 64)
			}
		}
		out.Sizes = append(out.Sizes, s)
	}
	sort.Slice(out.Sizes, func(i, j int) bool {
		if out.Sizes[i].CPUs != out.Sizes[j].CPUs {
			return out.Sizes[i].CPUs < out.Sizes[j].CPUs
		}
		return out.Sizes[i].Name < out.Sizes[j].Name
	})
	return out, nil
}

type hetznerServer struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	ServerType struct {
		Name string `json:"name"`
	} `json:"server_type"`
	Datacenter struct {
		Location struct {
			Name string `json:"name"`
		} `json:"location"`
	} `json:"datacenter"`
	PublicNet struct {
		IPv4 struct {
			IP string `json:"ip"`
		} `json:"ipv4"`
	} `json:"public_net"`
}

func (s hetznerServer) server() Server {
	return Server{ID: strconv.FormatInt(s.ID, 10), IP: s.PublicNet.IPv4.IP, Running: s.Status == "running",
		Size: s.ServerType.Name, Location: s.Datacenter.Location.Name}
}

// CreateServer implements Provider.
func (h *HetznerCloud) CreateServer(ctx context.Context, s ServerSpec) (Server, error) {
	var out struct {
		Server hetznerServer `json:"server"`
	}
	err := h.do(ctx, http.MethodPost, "/servers", map[string]any{
		"name":               s.Name,
		"server_type":        s.Size,
		"location":           s.Location,
		"image":              s.Image,
		"user_data":          s.UserData,
		"start_after_create": true,
		"public_net":         map[string]bool{"enable_ipv4": true, "enable_ipv6": false},
		"labels":             map[string]string{clusterLabel: s.Cluster, "managed-by": "minikloud"},
	}, &out)
	if err != nil {
		return Server{}, err
	}
	return out.Server.server(), nil
}

// GetServer implements Provider.
func (h *HetznerCloud) GetServer(ctx context.Context, id string) (Server, error) {
	var out struct {
		Server hetznerServer `json:"server"`
	}
	if err := h.do(ctx, http.MethodGet, "/servers/"+url.PathEscape(id), nil, &out); err != nil {
		return Server{}, err
	}
	return out.Server.server(), nil
}

// DeleteServer implements Provider.
func (h *HetznerCloud) DeleteServer(ctx context.Context, id string) error {
	err := h.do(ctx, http.MethodDelete, "/servers/"+url.PathEscape(id), nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

func firewallName(cluster string) string { return "minikloud-" + cluster }

type hetznerRule struct {
	Direction string   `json:"direction"`
	Protocol  string   `json:"protocol"`
	Port      string   `json:"port,omitempty"`
	SourceIPs []string `json:"source_ips"`
}

func (f Firewall) rules() []hetznerRule {
	everyone := []string{"0.0.0.0/0", "::/0"}
	rules := []hetznerRule{{Direction: "in", Protocol: "icmp", SourceIPs: everyone}}
	for _, p := range f.Public {
		rules = append(rules, hetznerRule{Direction: "in", Protocol: "tcp", Port: strconv.Itoa(p), SourceIPs: everyone})
	}
	var peers []string
	for _, ip := range f.Peers {
		peers = append(peers, ip+"/32")
	}
	if len(peers) > 0 {
		for _, p := range f.PeerTCP {
			rules = append(rules, hetznerRule{Direction: "in", Protocol: "tcp", Port: strconv.Itoa(p), SourceIPs: peers})
		}
		for _, p := range f.PeerUDP {
			rules = append(rules, hetznerRule{Direction: "in", Protocol: "udp", Port: strconv.Itoa(p), SourceIPs: peers})
		}
	}
	return rules
}

func (h *HetznerCloud) findFirewall(ctx context.Context, cluster string) (int64, bool, error) {
	var out struct {
		Firewalls []struct {
			ID int64 `json:"id"`
		} `json:"firewalls"`
	}
	if err := h.do(ctx, http.MethodGet, "/firewalls?name="+url.QueryEscape(firewallName(cluster)), nil, &out); err != nil {
		return 0, false, err
	}
	if len(out.Firewalls) == 0 {
		return 0, false, nil
	}
	return out.Firewalls[0].ID, true, nil
}

// SetFirewall implements Provider.
func (h *HetznerCloud) SetFirewall(ctx context.Context, f Firewall) error {
	id, ok, err := h.findFirewall(ctx, f.Cluster)
	if err != nil {
		return err
	}
	if ok {
		return h.do(ctx, http.MethodPost, fmt.Sprintf("/firewalls/%d/actions/set_rules", id), map[string]any{"rules": f.rules()}, nil)
	}
	return h.do(ctx, http.MethodPost, "/firewalls", map[string]any{
		"name":   firewallName(f.Cluster),
		"rules":  f.rules(),
		"labels": map[string]string{"managed-by": "minikloud"},
		"apply_to": []map[string]any{{
			"type":           "label_selector",
			"label_selector": map[string]string{"selector": clusterLabel + "=" + f.Cluster},
		}},
	}, nil)
}

// DeleteFirewall implements Provider.
func (h *HetznerCloud) DeleteFirewall(ctx context.Context, cluster, _ string) error {
	id, ok, err := h.findFirewall(ctx, cluster)
	if err != nil || !ok {
		return err
	}
	// A firewall still applied to a server being deleted is refused for a
	// moment; the caller retries by deleting again.
	return h.do(ctx, http.MethodDelete, fmt.Sprintf("/firewalls/%d", id), nil, nil)
}

// FirewallID implements FirewallFinder.
func (h *HetznerCloud) FirewallID(ctx context.Context, cluster, _ string) (string, bool, error) {
	id, ok, err := h.findFirewall(ctx, cluster)
	return strconv.FormatInt(id, 10), ok, err
}
