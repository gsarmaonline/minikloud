package cloud

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
	"minikloud/internal/tfstate"
)

func TestAWSHCL(t *testing.T) {
	d := Desired{Cluster: "prod", Location: "eu-west-1", Rules: rules, Servers: []Machine{
		{Name: "prod-2", Size: "t4g.medium", Location: "eu-west-1", UserData: "#cloud-config\n"},
		{Name: "prod-1", ID: "eu-west-1/i-0abc", Size: "t4g.medium", Location: "eu-west-1"},
	}}
	hcl, err := awsHCL(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`region = "eu-west-1"`, `owners      = ["099720109477"]`,
		`ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-${each.key}-server-*`,
		`volume_size           = 40`, `http_tokens = "required"`,
		`public_ports   = [22, 80, 443]`, `peer_tcp_ports = [6443, 10250]`, `peer_udp_ports = [8472]`,
		`name        = "minikloud-${local.cluster}"`, `"minikloud-cluster" = local.cluster`,
		`ignore_changes = [ami, user_data, user_data_base64, user_data_replace_on_change, root_block_device]`,
		`aws_vpc_security_group_egress_rule" "all"`,
	} {
		if !strings.Contains(hcl, want) {
			t.Errorf("the HCL lacks %q", want)
		}
	}
	if strings.Index(hcl, `"prod-1" = {`) > strings.Index(hcl, `"prod-2" = {`) {
		t.Error("servers are not in a stable order")
	}

	// No servers: nothing declared, so nothing is kept.
	if empty, err := awsHCL(Desired{Cluster: "prod", Location: "eu-west-1"}); err != nil || strings.Contains(empty, "aws_security_group") || strings.Contains(empty, "aws_instance") {
		t.Errorf("an empty cluster: %v\n%s", err, empty)
	}

	// A cluster is in one region.
	d.Servers[0].Location = "us-east-1"
	if _, err := awsHCL(d); err == nil || !strings.Contains(err.Error(), "one region") {
		t.Errorf("two regions: %v", err)
	}
	// Servers at AWS are not taken over.
	d.Servers[0].Location = "eu-west-1"
	d.Import = &Import{}
	if _, err := awsHCL(d); err == nil {
		t.Error("an import at AWS")
	}
	if got := credentialEnv(AWS, "AKIAX:s3cret"); got[0] != "AWS_ACCESS_KEY_ID=AKIAX" || got[1] != "AWS_SECRET_ACCESS_KEY=s3cret" {
		t.Errorf("credentials: %v", got)
	}
}

// TestTerraformAWSAgainstMoto runs Terraform's AWS provider against moto.
//
//	MOTO_AMIS_PATH=amis.json moto_server -p 5599
//	MK_E2E_TERRAFORM=1 MK_E2E_AWS_ENDPOINT=http://127.0.0.1:5599 go test ./internal/cloud -run TerraformAWS
func TestTerraformAWSAgainstMoto(t *testing.T) {
	endpoint := os.Getenv("MK_E2E_AWS_ENDPOINT")
	if endpoint == "" || os.Getenv("MK_E2E_TERRAFORM") == "" {
		t.Skip("set MK_E2E_TERRAFORM=1 and MK_E2E_AWS_ENDPOINT to run Terraform against moto")
	}
	bin, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("no terraform")
	}
	t.Setenv("MINIKLOUD_AWS_ENDPOINT", endpoint)
	ctx := context.Background()
	const region = "eu-west-1"

	st, err := store.Open(filepath.Join(t.TempDir(), "mk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _ := secrets.New(make([]byte, 32))
	states := tfstate.New(st, box)
	p := NewProvisioner(st, &fakeNodes{st: st, checks: map[int64]int{}}, box)
	dir := os.Getenv("MK_E2E_TERRAFORM_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	p.WithTerraform(&Terraform{Bin: bin, Dir: dir, States: states})
	p.poll = time.Millisecond
	acct, err := p.AddAccount(ctx, "aws", AWS, "AKIAEXAMPLE:secret")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := st.CreateCluster(ctx, "prod", "tok")

	job, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "t4g.medium", Location: region})
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJobLong(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("job: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	cn, _ := st.CloudNodesOf(ctx, c.ID)
	if len(cn) != 2 || cn[0].Name != "prod-1" || cn[0].Host == "" {
		t.Fatalf("nodes: %+v", cn)
	}
	cs, _ := st.CloudServerOf(ctx, cn[0].ID)
	if cs.Driver != DriverTerraform || !strings.HasPrefix(cs.ProviderID, region+"/i-") || cs.Size != "t4g.medium" || cs.Location != region {
		t.Fatalf("cloud server: %+v", cs)
	}

	// What Terraform made is checked from EC2's side, against what the native
	// driver makes.
	a, _ := NewAWS("AKIAEXAMPLE:secret", endpoint)
	ec := a.client(region)
	servers := func() []types.Instance {
		out, err := ec.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: []types.Filter{
			{Name: aws.String("tag:minikloud-cluster"), Values: []string{"prod"}},
			{Name: aws.String("instance-state-name"), Values: []string{"pending", "running"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		var is []types.Instance
		for _, r := range out.Reservations {
			is = append(is, r.Instances...)
		}
		return is
	}
	is := servers()
	if len(is) != 2 {
		t.Fatalf("instances: %d", len(is))
	}
	group, ok, err := findGroup(ctx, ec, "prod")
	if err != nil || !ok {
		t.Fatalf("the security group: %v %v", ok, err)
	}
	for _, i := range is {
		if i.InstanceType != "t4g.medium" || i.MetadataOptions == nil || i.MetadataOptions.HttpTokens != types.HttpTokensStateRequired {
			t.Errorf("instance: %s %+v", i.InstanceType, i.MetadataOptions)
		}
		if len(i.SecurityGroups) != 1 || aws.ToString(i.SecurityGroups[0].GroupId) != aws.ToString(group.GroupId) {
			t.Errorf("security groups: %+v", i.SecurityGroups)
		}
		img, _ := ec.DescribeImages(ctx, &ec2.DescribeImagesInput{ImageIds: []string{aws.ToString(i.ImageId)}})
		if len(img.Images) != 1 || !strings.Contains(aws.ToString(img.Images[0].Name), "ubuntu-noble-24.04-arm64-server") {
			t.Errorf("image: %v", img.Images)
		}
		tg := map[string]string{}
		for _, x := range i.Tags {
			tg[aws.ToString(x.Key)] = aws.ToString(x.Value)
		}
		if tg["minikloud-cluster"] != "prod" || tg["managed-by"] != "minikloud" || !strings.HasPrefix(tg["Name"], "prod-") {
			t.Errorf("tags: %v", tg)
		}
	}
	keys := ruleKeys(group.IpPermissions)
	for _, want := range []string{"tcp/22-22/cidr:0.0.0.0/0", "tcp/443-443/cidr:0.0.0.0/0", "icmp/-1--1/cidr:0.0.0.0/0",
		"tcp/6443-6443/group:" + aws.ToString(group.GroupId), "udp/8472-8472/group:" + aws.ToString(group.GroupId)} {
		if _, ok := keys[want]; !ok {
			t.Errorf("the group lacks the rule %s (has %v)", want, mapKeys(keys))
		}
	}
	for _, n := range cn {
		if _, ok := keys["tcp/6443-6443/cidr:"+n.Host+"/32"]; !ok {
			t.Errorf("%s is not a peer of the group", n.Host)
		}
	}

	// Looking at it changes nothing; Terraform sees nothing to do.
	p.Observe(ctx, c.ID)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("a look: %+v", s)
	}

	// The export, with the state, plans no change.
	files, err := p.Export(ctx, c.ID, "http://minikloud.example/api/tfstate/cluster-prod")
	if err != nil {
		t.Fatal(err)
	}
	plan := t.TempDir()
	os.WriteFile(filepath.Join(plan, "main.tf"), []byte(files["main.tf"]), 0o600)
	stored, _ := states.Read(ctx, StateName("prod"))
	os.WriteFile(filepath.Join(plan, "terraform.tfstate"), stored, 0o600)
	for _, args := range [][]string{{"init", "-no-color", "-input=false"}, {"plan", "-no-color", "-input=false", "-detailed-exitcode"}} {
		cmd := exec.Command(bin, args...)
		cmd.Dir = plan
		cmd.Env = append(append(os.Environ(), credentialEnv(AWS, "AKIAEXAMPLE:secret")...), "AWS_ENDPOINT_URL="+endpoint, "TF_PLUGIN_CACHE_DIR="+filepath.Join(p.tf.Dir, "plugins"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("terraform %s on the exported files: %v\n%s", args[0], err, out)
		}
	}

	// One more server; the others stay. Another region is refused.
	before := map[string]bool{}
	for _, i := range is {
		before[aws.ToString(i.InstanceId)] = true
	}
	if _, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "t4g.medium", Location: "us-east-1"}); err == nil || !strings.Contains(err.Error(), "one region") {
		t.Fatalf("a second region: %v", err)
	}
	job, _ = p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "t4g.medium", Location: region})
	if j := waitJobLong(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("second job: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	now := servers()
	if len(now) != 3 {
		t.Fatalf("instances: %d", len(now))
	}
	for id := range before {
		found := false
		for _, i := range now {
			found = found || aws.ToString(i.InstanceId) == id
		}
		if !found {
			t.Fatalf("instance %s was replaced", id)
		}
	}

	// Destroying them all takes the group too.
	cn, _ = st.CloudNodesOf(ctx, c.ID)
	for _, n := range cn {
		if err := p.Destroy(ctx, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	if left := servers(); len(left) != 0 {
		t.Fatalf("instances left: %d", len(left))
	}
	if _, ok, _ := findGroup(ctx, ec, "prod"); ok {
		t.Fatal("the security group is left")
	}
}

func mapKeys(m map[string]types.IpPermission) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
