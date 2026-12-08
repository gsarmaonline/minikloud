package cloud

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

func TestAWSTokenFormat(t *testing.T) {
	for _, bad := range []string{"", "nocolon", ":secret", "id:"} {
		if _, err := NewAWS(bad, ""); err == nil {
			t.Errorf("token %q was accepted", bad)
		}
	}
	if _, err := NewAWS("AKIAEXAMPLE:secret/with+chars", ""); err != nil {
		t.Fatal(err)
	}
	a, _ := NewAWS("AKIAEXAMPLE:secret", "")
	if a.SSHUser() != "ubuntu" {
		t.Errorf("ssh user = %q", a.SSHUser())
	}
	if _, _, err := splitID("no-region"); err == nil {
		t.Error("an id with no region was accepted")
	}
}

func TestAWSRulesHaveEachSourceOnce(t *testing.T) {
	f := Firewall{Cluster: "prod", Location: "eu-west-1", Public: []int{22, 80}, PeerTCP: []int{6443}, PeerUDP: []int{8472}, Peers: []string{"203.0.113.1", "203.0.113.2"}}
	keys := ruleKeys(desiredPermissions(f, "sg-1"))
	for _, want := range []string{
		"icmp/-1--1/cidr:0.0.0.0/0",
		"tcp/22-22/cidr:0.0.0.0/0",
		"tcp/6443-6443/cidr:203.0.113.2/32", // an agent joins through the server's public address
		"tcp/6443-6443/group:sg-1",          // nodes talk over their private addresses
		"udp/8472-8472/group:sg-1",
	} {
		if _, ok := keys[want]; !ok {
			t.Errorf("missing rule %s in %v", want, keys)
		}
	}
	if _, open := keys["tcp/6443-6443/cidr:0.0.0.0/0"]; open {
		t.Error("the Kubernetes API is open to the world")
	}
	// Same input, same keys: re-applying changes nothing.
	again := ruleKeys(desiredPermissions(f, "sg-1"))
	if len(again) != len(keys) {
		t.Errorf("rule keys are not stable: %d vs %d", len(again), len(keys))
	}
}

// TestAWSAgainstMoto runs the provider against a moto server, which speaks the
// EC2 API. Set MK_E2E_AWS_ENDPOINT to its address to run it:
//
//	pip install 'moto[server]'
//	MOTO_AMIS_PATH=amis.json moto_server -p 5599
//	MK_E2E_AWS_ENDPOINT=http://127.0.0.1:5599 go test ./internal/cloud -run AWS
//
// amis.json is a list of moto image records (see moto's own amis.json.gz) whose
// names are ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-{amd64,arm64}-server-*
// and whose owner_id is 099720109477, the account the provider looks for.
func TestAWSAgainstMoto(t *testing.T) {
	endpoint := os.Getenv("MK_E2E_AWS_ENDPOINT")
	if endpoint == "" {
		t.Skip("set MK_E2E_AWS_ENDPOINT to a moto server to run this")
	}
	ctx := context.Background()
	a, err := NewAWS("AKIAEXAMPLE:secret", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ctx); err != nil {
		t.Fatalf("check: %v", err)
	}
	opts, err := a.Options(ctx)
	if err != nil || len(opts.Locations) < 2 || len(opts.Sizes) != len(awsSizes) {
		t.Fatalf("options: %+v %v", opts, err)
	}

	const region = "eu-west-1"
	spec := ServerSpec{Name: "prod-1", Size: "t4g.medium", Location: region, UserData: "#cloud-config\nssh_authorized_keys:\n  - ssh-ed25519 AAAA key\n", Cluster: "prod"}
	srv, err := a.CreateServer(ctx, spec)
	if err != nil || !strings.HasPrefix(srv.ID, region+"/i-") {
		t.Fatalf("create: %+v %v", srv, err)
	}

	// What was asked of EC2 is checked from the other side.
	c := a.client(region)
	_, instance, _ := splitID(srv.ID)
	i, err := describe(ctx, c, instance)
	if err != nil {
		t.Fatal(err)
	}
	if i.InstanceType != "t4g.medium" || i.Architecture != types.ArchitectureValuesArm64 {
		t.Errorf("instance: %s %s", i.InstanceType, i.Architecture)
	}
	img, _ := c.DescribeImages(ctx, &ec2.DescribeImagesInput{ImageIds: []string{aws.ToString(i.ImageId)}})
	if len(img.Images) != 1 || !strings.Contains(aws.ToString(img.Images[0].Name), "ubuntu-noble-24.04-arm64-server") {
		t.Errorf("the image is not Ubuntu 24.04 for arm64: %v", img.Images)
	}
	tagsOf := map[string]string{}
	for _, tg := range i.Tags {
		tagsOf[aws.ToString(tg.Key)] = aws.ToString(tg.Value)
	}
	if tagsOf["minikloud-cluster"] != "prod" || tagsOf["Name"] != "prod-1" || tagsOf["managed-by"] != "minikloud" {
		t.Errorf("tags: %v", tagsOf)
	}
	attr, err := c.DescribeInstanceAttribute(ctx, &ec2.DescribeInstanceAttributeInput{InstanceId: aws.String(instance), Attribute: types.InstanceAttributeNameUserData})
	if err != nil || attr.UserData == nil {
		t.Fatalf("user data: %v", err)
	}
	if raw, err := base64.StdEncoding.DecodeString(aws.ToString(attr.UserData.Value)); err != nil || string(raw) != spec.UserData {
		t.Errorf("user data is not the cloud-config: %q %v", raw, err)
	}

	got, err := a.GetServer(ctx, srv.ID)
	if err != nil || got.ID != srv.ID {
		t.Fatalf("get: %+v %v", got, err)
	}

	// The firewall: created once, rules added without repeats, and moved
	// onto the server.
	fw := Firewall{Cluster: "prod", Location: region, Public: []int{22, 80, 443}, PeerTCP: []int{6443, 10250}, PeerUDP: []int{8472}, Peers: []string{"203.0.113.1"}}
	if err := a.SetFirewall(ctx, fw); err != nil {
		t.Fatalf("set firewall: %v", err)
	}
	if err := a.SetFirewall(ctx, fw); err != nil {
		t.Fatalf("set the same firewall again: %v", err)
	}
	fw.Peers = []string{"203.0.113.1", "203.0.113.2"}
	if err := a.SetFirewall(ctx, fw); err != nil {
		t.Fatalf("add a peer: %v", err)
	}
	group, ok, err := findGroup(ctx, c, "prod")
	if err != nil || !ok {
		t.Fatalf("group: %v %v", ok, err)
	}
	have := ruleKeys(group.IpPermissions)
	if _, ok := have["tcp/6443-6443/cidr:203.0.113.2/32"]; !ok {
		t.Errorf("the new peer is not in the group: %v", have)
	}
	if _, ok := have["tcp/443-443/cidr:0.0.0.0/0"]; !ok {
		t.Errorf("443 is not open: %v", have)
	}
	fw.Peers = []string{"203.0.113.2"}
	if err := a.SetFirewall(ctx, fw); err != nil {
		t.Fatal(err)
	}
	group, _, _ = findGroup(ctx, c, "prod")
	if _, still := ruleKeys(group.IpPermissions)["tcp/6443-6443/cidr:203.0.113.1/32"]; still {
		t.Error("a peer that is gone still has access")
	}
	i, _ = describe(ctx, c, instance)
	if len(i.SecurityGroups) != 1 || aws.ToString(i.SecurityGroups[0].GroupId) != aws.ToString(group.GroupId) {
		t.Errorf("the server is not in the cluster's group: %+v", i.SecurityGroups)
	}

	// Gone means gone, and asking again is not an error.
	if err := a.DeleteServer(ctx, srv.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteServer(ctx, region+"/i-0000000000000dead"); err != nil {
		t.Fatalf("a server that does not exist: %v", err)
	}
	if err := a.DeleteFirewall(ctx, "prod", region); err != nil {
		// A terminating instance keeps the group for a while on AWS; moto
		// may or may not model that. Either answer must be the retryable kind.
		if !strings.Contains(err.Error(), "DependencyViolation") {
			t.Fatalf("delete firewall: %v", err)
		}
		t.Log("the group is still in use, as AWS says while an instance shuts down")
	}
	if err := a.DeleteFirewall(ctx, "nothing-here", region); err != nil {
		t.Fatalf("a firewall that does not exist: %v", err)
	}
}

func TestNewestImage(t *testing.T) {
	img := func(id, date string) types.Image {
		return types.Image{ImageId: aws.String(id), CreationDate: aws.String(date)}
	}
	got := newestImage([]types.Image{img("old", "2025-01-09T10:00:00.000Z"), img("new", "2025-06-01T08:30:00.000Z"), img("mid", "2025-03-15T00:00:00.000Z")})
	if aws.ToString(got.ImageId) != "new" {
		t.Errorf("picked %s", aws.ToString(got.ImageId))
	}
}
