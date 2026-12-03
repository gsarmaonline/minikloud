// Package access decides which instances and clusters can reach an RDS
// instance, using the security-group rules and subnet CIDRs captured by a scan.
package access

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"

	"minikloud/internal/inventory"
)

// Record is one live resource. Data is the raw AWS payload; only security
// groups, subnets, instances, and RDS instances are read.
type Record struct {
	ARN    string
	Name   string
	Type   string
	Region string
	ID     string
	Data   json.RawMessage
}

// Link is a stored relationship. Source depends on Target.
type Link struct {
	Source string
	Target string
	Kind   string
}

// Accessor is a resource allowed to connect to a database.
type Accessor struct {
	ARN    string   `json:"arn"`
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	Region string   `json:"region"`
	Via    []string `json:"via"`
}

// Database is one RDS instance and the resources allowed to reach its port.
type Database struct {
	ARN    string     `json:"arn"`
	Name   string     `json:"name"`
	Region string     `json:"region"`
	Engine string     `json:"engine,omitempty"`
	Port   int        `json:"port"`
	Access []Accessor `json:"accessors"`
}

// rule is one ingress permission that can grant access to a database port.
type rule struct {
	allPorts bool
	from     int
	to       int
	cidrs    []namedPrefix
	groups   []string // security group ids referenced by the rule
}

type namedPrefix struct {
	text   string
	prefix netip.Prefix
}

// Compute returns one entry per RDS instance. A resource has access when a
// security group on the database allows its port from that resource's
// security group, its private IP, or a subnet CIDR that contains it.
func Compute(records []Record, links []Link) []Database {
	byARN := map[string]Record{}
	for _, r := range records {
		byARN[r.ARN] = r
	}
	sgRules := map[string][]rule{}
	sgName := map[string]string{} // group id -> name
	subnetCIDR := map[string]namedPrefix{}
	for _, r := range records {
		switch r.Type {
		case inventory.TypeSecurityGroup:
			sgName[r.ID] = firstNonEmpty(r.Name, r.ID)
			sgRules[r.ARN] = parseSG(r.Data)
		case inventory.TypeSubnet:
			if p, ok := parsePrefix(cidrOf(r.Data)); ok {
				subnetCIDR[r.ARN] = p
			}
		}
	}

	sgsOf := map[string][]string{}
	subnetsOf := map[string][]string{}
	for _, l := range links {
		switch l.Kind {
		case inventory.RelSecurityGroup:
			if id := byARN[l.Target].ID; id != "" {
				sgsOf[l.Source] = append(sgsOf[l.Source], id)
			}
		case inventory.RelInSubnet:
			subnetsOf[l.Source] = append(subnetsOf[l.Source], l.Target)
		}
	}

	var databases []Record
	var candidates []Record
	for _, r := range records {
		switch r.Type {
		case inventory.TypeDBInstance:
			databases = append(databases, r)
		case inventory.TypeInstance, inventory.TypeEKSCluster:
			candidates = append(candidates, r)
		}
	}
	slices.SortFunc(databases, func(a, b Record) int { return strings.Compare(a.ARN, b.ARN) })
	slices.SortFunc(candidates, func(a, b Record) int {
		if c := strings.Compare(a.Type, b.Type); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})

	out := make([]Database, 0, len(databases))
	for _, db := range databases {
		port, engine := dbPort(db.Data)
		var allowed []namedPrefix
		allowedSG := map[string]string{}
		for _, sgARN := range targets(db.ARN, inventory.RelSecurityGroup, links) {
			for _, rl := range sgRules[sgARN] {
				if !covers(rl, port) {
					continue
				}
				allowed = append(allowed, rl.cidrs...)
				for _, id := range rl.groups {
					allowedSG[id] = firstNonEmpty(sgName[id], id)
				}
			}
		}
		entry := Database{
			ARN: db.ARN, Name: db.Name, Region: db.Region, Engine: engine, Port: port,
			Access: []Accessor{},
		}
		for _, c := range candidates {
			vias := match(c, allowed, allowedSG, sgsOf[c.ARN], subnetsOf[c.ARN], subnetCIDR)
			if len(vias) == 0 {
				continue
			}
			slices.Sort(vias)
			entry.Access = append(entry.Access, Accessor{
				ARN: c.ARN, Name: c.Name, Type: c.Type, Region: c.Region, Via: vias,
			})
		}
		out = append(out, entry)
	}
	return out
}

func targets(source, kind string, links []Link) []string {
	var out []string
	for _, l := range links {
		if l.Source == source && l.Kind == kind {
			out = append(out, l.Target)
		}
	}
	return out
}

func match(c Record, cidrs []namedPrefix, groups map[string]string, sgIDs, subnetARNs []string, subnetCIDR map[string]namedPrefix) []string {
	seen := map[string]bool{}
	var vias []string
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			vias = append(vias, v)
		}
	}
	for _, id := range sgIDs {
		if name, ok := groups[id]; ok {
			add("sg " + name)
		}
	}
	ip, ipErr := netip.ParseAddr(privateIP(c.Data))
	ipOK := ipErr == nil
	for _, allow := range cidrs {
		if ipOK && allow.prefix.Contains(ip) {
			add(allow.text)
			continue
		}
		for _, arn := range subnetARNs {
			sn, ok := subnetCIDR[arn]
			if ok && containsPrefix(allow.prefix, sn.prefix) {
				add(allow.text)
				break
			}
		}
	}
	return vias
}

func containsPrefix(outer, inner netip.Prefix) bool {
	return outer.Contains(inner.Addr()) && inner.Bits() >= outer.Bits()
}

// covers reports whether an ingress rule includes port. port 0 means the
// database port is unknown, so only rules that allow every port match.
func covers(rl rule, port int) bool {
	if rl.allPorts {
		return true
	}
	if port == 0 {
		return false
	}
	return rl.from <= port && port <= rl.to
}

func parseSG(data json.RawMessage) []rule {
	var body struct {
		IpPermissions []struct {
			IpProtocol       string                     `json:"IpProtocol"`
			FromPort         *int                       `json:"FromPort"`
			ToPort           *int                       `json:"ToPort"`
			IpRanges         []struct{ CidrIp string }  `json:"IpRanges"`
			UserIdGroupPairs []struct{ GroupId string } `json:"UserIdGroupPairs"`
		} `json:"IpPermissions"`
	}
	if len(data) == 0 || json.Unmarshal(data, &body) != nil {
		return nil
	}
	var out []rule
	for _, p := range body.IpPermissions {
		if p.IpProtocol != "-1" && p.IpProtocol != "tcp" && p.IpProtocol != "6" {
			continue
		}
		rl := rule{allPorts: p.IpProtocol == "-1" || (p.FromPort == nil && p.ToPort == nil)}
		if !rl.allPorts {
			if p.FromPort != nil {
				rl.from = *p.FromPort
			}
			if p.ToPort != nil {
				rl.to = *p.ToPort
			}
		}
		for _, cidr := range p.IpRanges {
			if prefix, ok := parsePrefix(cidr.CidrIp); ok {
				rl.cidrs = append(rl.cidrs, prefix)
			}
		}
		for _, g := range p.UserIdGroupPairs {
			if g.GroupId != "" {
				rl.groups = append(rl.groups, g.GroupId)
			}
		}
		if len(rl.cidrs) == 0 && len(rl.groups) == 0 {
			continue
		}
		out = append(out, rl)
	}
	return out
}

func parsePrefix(s string) (namedPrefix, bool) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return namedPrefix{}, false
	}
	return namedPrefix{text: s, prefix: p.Masked()}, true
}

func cidrOf(data json.RawMessage) string {
	var body struct {
		CidrBlock string `json:"CidrBlock"`
	}
	_ = json.Unmarshal(data, &body)
	return body.CidrBlock
}

func privateIP(data json.RawMessage) string {
	var body struct {
		PrivateIpAddress string `json:"PrivateIpAddress"`
	}
	_ = json.Unmarshal(data, &body)
	return body.PrivateIpAddress
}

func dbPort(data json.RawMessage) (int, string) {
	var body struct {
		Engine   string `json:"Engine"`
		Endpoint struct {
			Port int `json:"Port"`
		} `json:"Endpoint"`
	}
	_ = json.Unmarshal(data, &body)
	if body.Endpoint.Port > 0 {
		return body.Endpoint.Port, body.Engine
	}
	engine := strings.ToLower(body.Engine)
	switch {
	case strings.Contains(engine, "postgres"):
		return 5432, body.Engine
	case strings.Contains(engine, "mysql"), strings.Contains(engine, "maria"):
		return 3306, body.Engine
	case strings.Contains(engine, "oracle"):
		return 1521, body.Engine
	case strings.Contains(engine, "sqlserver"):
		return 1433, body.Engine
	default:
		return 0, body.Engine
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
