package awsscan

import (
	"testing"

	"minikloud/internal/inventory"
)

func TestLinkEKSNodes(t *testing.T) {
	base := env{partition: "aws", account: "123456789012"}
	resources := []inventory.Resource{
		{ARN: "ng-arn", Type: inventory.TypeEKSNodegroup, Region: "us-east-1", ResourceID: "prod/workers"},
		{ARN: "i-managed", Type: inventory.TypeInstance, Region: "us-east-1",
			Tags: map[string]string{tagEKSCluster: "prod", tagEKSNodegroup: "workers"}},
		{ARN: "i-self", Type: inventory.TypeInstance, Region: "eu-west-1",
			Tags: map[string]string{tagEKSCluster: "dev"}},
		{ARN: "i-plain", Type: inventory.TypeInstance, Region: "us-east-1"},
		{ARN: "i-aws-tag", Type: inventory.TypeInstance, Region: "us-east-1",
			Tags: map[string]string{"aws:eks:cluster-name": "prod"}},
	}
	linkEKSNodes(resources, base)

	want := map[string]string{
		"i-managed": "ng-arn",
		"i-self":    "arn:aws:eks:eu-west-1:123456789012:cluster/dev",
		"i-aws-tag": "arn:aws:eks:us-east-1:123456789012:cluster/prod",
	}
	for _, r := range resources {
		if r.Type != inventory.TypeInstance {
			continue
		}
		target, ok := want[r.ARN]
		if !ok {
			if len(r.Relations) != 0 {
				t.Errorf("%s: unexpected relations %+v", r.ARN, r.Relations)
			}
			continue
		}
		if len(r.Relations) != 1 || r.Relations[0].Target != target || r.Relations[0].Kind != inventory.RelMemberOf {
			t.Errorf("%s: relations = %+v, want member-of %s", r.ARN, r.Relations, target)
		}
	}
}

func TestEnvARNs(t *testing.T) {
	e := env{partition: "aws", account: "123456789012", region: "us-west-2"}
	cases := map[string]string{
		e.vpcARN("vpc-1"):              "arn:aws:ec2:us-west-2:123456789012:vpc/vpc-1",
		e.sgARN("sg-1"):                "arn:aws:ec2:us-west-2:123456789012:security-group/sg-1",
		e.rdsClusterARN("aurora"):      "arn:aws:rds:us-west-2:123456789012:cluster:aurora",
		e.replicationGroupARN("redis"): "arn:aws:elasticache:us-west-2:123456789012:replicationgroup:redis",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if p := partitionOf("arn:aws-cn:sts::1:assumed-role/x"); p != "aws-cn" {
		t.Errorf("partition = %s", p)
	}
}
