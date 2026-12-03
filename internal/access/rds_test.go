package access

import (
	"encoding/json"
	"testing"

	"minikloud/internal/inventory"
)

func js(s string) json.RawMessage { return json.RawMessage(s) }

func TestComputeCIDRAndPort(t *testing.T) {
	records := []Record{
		{ARN: "sg", Name: "db-sg", Type: inventory.TypeSecurityGroup, ID: "sg-db", Data: js(`{
			"IpPermissions": [
				{"IpProtocol": "tcp", "FromPort": 5432, "ToPort": 5432, "IpRanges": [{"CidrIp": "192.0.2.0/24"}]},
				{"IpProtocol": "tcp", "FromPort": 3306, "ToPort": 3306, "IpRanges": [{"CidrIp": "203.0.113.0/24"}]}
			]}`)},
		{ARN: "subnet", Type: inventory.TypeSubnet, ID: "subnet-a", Data: js(`{"CidrBlock": "192.0.2.0/25"}`)},
		{ARN: "other-subnet", Type: inventory.TypeSubnet, ID: "subnet-b", Data: js(`{"CidrBlock": "198.51.100.0/24"}`)},
		{ARN: "db", Name: "app-pg", Type: inventory.TypeDBInstance, Region: "us-west-2", Data: js(`{"Engine": "postgres", "Endpoint": {"Port": 5432}}`)},
		{ARN: "i-in", Name: "worker", Type: inventory.TypeInstance, Region: "us-west-2", Data: js(`{"PrivateIpAddress": "192.0.2.10"}`)},
		{ARN: "i-out", Name: "vpn", Type: inventory.TypeInstance, Region: "eu-west-1", Data: js(`{"PrivateIpAddress": "198.51.100.10"}`)},
		{ARN: "eks", Name: "prod", Type: inventory.TypeEKSCluster, Region: "us-west-2"},
	}
	links := []Link{
		{Source: "db", Target: "sg", Kind: inventory.RelSecurityGroup},
		{Source: "i-in", Target: "subnet", Kind: inventory.RelInSubnet},
		{Source: "i-out", Target: "other-subnet", Kind: inventory.RelInSubnet},
		{Source: "eks", Target: "subnet", Kind: inventory.RelInSubnet},
	}

	got := Compute(records, links)
	if len(got) != 1 || got[0].Port != 5432 || got[0].Engine != "postgres" {
		t.Fatalf("database = %+v", got)
	}
	if len(got[0].Access) != 2 {
		t.Fatalf("accessors = %+v, want worker and prod", got[0].Access)
	}
	names := map[string][]string{}
	for _, a := range got[0].Access {
		names[a.Name] = a.Via
	}
	if len(names["worker"]) != 1 || names["worker"][0] != "192.0.2.0/24" {
		t.Fatalf("worker via = %v", names["worker"])
	}
	if len(names["prod"]) != 1 || names["prod"][0] != "192.0.2.0/24" {
		t.Fatalf("prod via = %v", names["prod"])
	}
	if _, ok := names["vpn"]; ok {
		t.Fatal("vpn should not have access")
	}
}

func TestComputeSecurityGroupAndHost(t *testing.T) {
	records := []Record{
		{ARN: "sg-db", Name: "db-sg", Type: inventory.TypeSecurityGroup, ID: "sg-db", Data: js(`{
			"IpPermissions": [
				{"IpProtocol": "-1", "UserIdGroupPairs": [{"GroupId": "sg-app"}]},
				{"IpProtocol": "tcp", "FromPort": 5432, "ToPort": 5432, "IpRanges": [{"CidrIp": "192.0.2.44/32"}]}
			]}`)},
		{ARN: "sg-app", Name: "app", Type: inventory.TypeSecurityGroup, ID: "sg-app"},
		{ARN: "subnet", Type: inventory.TypeSubnet, ID: "subnet-a", Data: js(`{"CidrBlock": "198.51.100.0/24"}`)},
		{ARN: "db", Name: "app-pg", Type: inventory.TypeDBInstance, Data: js(`{"Engine": "postgres", "Endpoint": {"Port": 5432}}`)},
		{ARN: "i-sg", Name: "app-node", Type: inventory.TypeInstance, Data: js(`{"PrivateIpAddress": "198.51.100.4"}`)},
		{ARN: "i-vpn", Name: "bastion", Type: inventory.TypeInstance, Data: js(`{"PrivateIpAddress": "192.0.2.44"}`)},
		{ARN: "i-no", Name: "other", Type: inventory.TypeInstance, Data: js(`{"PrivateIpAddress": "198.51.100.5"}`)},
	}
	links := []Link{
		{Source: "db", Target: "sg-db", Kind: inventory.RelSecurityGroup},
		{Source: "i-sg", Target: "sg-app", Kind: inventory.RelSecurityGroup},
		{Source: "i-sg", Target: "subnet", Kind: inventory.RelInSubnet},
		{Source: "i-vpn", Target: "subnet", Kind: inventory.RelInSubnet},
		{Source: "i-no", Target: "subnet", Kind: inventory.RelInSubnet},
	}

	got := Compute(records, links)
	names := map[string][]string{}
	for _, a := range got[0].Access {
		names[a.Name] = a.Via
	}
	if len(names["app-node"]) != 1 || names["app-node"][0] != "sg app" {
		t.Fatalf("app-node via = %v", names["app-node"])
	}
	if len(names["bastion"]) != 1 || names["bastion"][0] != "192.0.2.44/32" {
		t.Fatalf("bastion via = %v", names["bastion"])
	}
	if _, ok := names["other"]; ok {
		t.Fatalf("other should not match a /32 or the app security group, got %v", names["other"])
	}
}
