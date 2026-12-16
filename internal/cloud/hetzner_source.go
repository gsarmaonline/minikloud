package cloud

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
)

// hetznerServers imports the servers of a Hetzner project.
type hetznerServers struct{ h *HetznerCloud }

func newHetznerServers(token string) *hetznerServers {
	return &hetznerServers{h: NewHetzner(token, os.Getenv("MINIKLOUD_HETZNER_API"))}
}

func (s *hetznerServers) discover(ctx context.Context) (Discovery, error) {
	var d Discovery
	for page := 1; page != 0; {
		var out struct {
			Servers []struct {
				ID         int64             `json:"id"`
				Name       string            `json:"name"`
				Status     string            `json:"status"`
				Labels     map[string]string `json:"labels"`
				ServerType struct {
					Name string `json:"name"`
				} `json:"server_type"`
				Location struct {
					Name string `json:"name"`
				} `json:"location"`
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
				PrivateNet []struct {
					IP string `json:"ip"`
				} `json:"private_net"`
			} `json:"servers"`
			Meta struct {
				Pagination struct {
					NextPage *int `json:"next_page"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		if err := s.h.do(ctx, http.MethodGet, fmt.Sprintf("/servers?per_page=50&page=%d", page), nil, &out); err != nil {
			return Discovery{}, err
		}
		for _, x := range out.Servers {
			region := x.Location.Name
			if region == "" {
				region = x.Datacenter.Location.Name
			}
			private := ""
			if len(x.PrivateNet) > 0 {
				private = x.PrivateNet[0].IP
			}
			tags := x.Labels
			if tags == nil {
				tags = map[string]string{}
			}
			d.Items = append(d.Items, Found{ID: strconv.FormatInt(x.ID, 10), Name: x.Name, Region: region, Tags: tags,
				Details: facts("type", x.ServerType.Name, "state", x.Status, "public_ip", x.PublicNet.IPv4.IP, "private_ip", private)})
		}
		next := out.Meta.Pagination.NextPage
		if next == nil || *next <= page {
			break
		}
		page = *next
	}
	return d, nil
}

func (s *hetznerServers) details(_ context.Context, f Found) (map[string]string, error) {
	return f.Details, nil
}
