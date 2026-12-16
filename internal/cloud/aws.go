package cloud

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
)

// ubuntuOwner is Canonical's AWS account, which publishes the Ubuntu images.
const ubuntuOwner = "099720109477"

// awsDiskGB is the root volume of a server. The Ubuntu image's own 8 GB is
// too small for k3s and the platform, which pull about 9 GB of images.
const awsDiskGB = 40

// AWSCloud creates servers as EC2 instances in the default VPC of a region.
// The token is "ACCESS_KEY_ID:SECRET_ACCESS_KEY" of an IAM user that may use
// EC2. A server's ID is "<region>/<instance id>", since every call needs the
// region and the provisioner stores one ID.
type AWSCloud struct {
	keyID, secret string
	endpoint      string

	mu      sync.Mutex
	clients map[string]*ec2.Client
}

// NewAWS returns a client. An empty endpoint is AWS itself; tests give theirs.
func NewAWS(token, endpoint string) (*AWSCloud, error) {
	id, secret, ok := strings.Cut(token, ":")
	if !ok || id == "" || secret == "" {
		return nil, errors.New(`the AWS token is "ACCESS_KEY_ID:SECRET_ACCESS_KEY" of an IAM user`)
	}
	return &AWSCloud{keyID: id, secret: secret, endpoint: endpoint, clients: map[string]*ec2.Client{}}, nil
}

func (a *AWSCloud) client(region string) *ec2.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.clients[region]; ok {
		return c
	}
	opts := ec2.Options{
		Region:           region,
		Credentials:      credentials.NewStaticCredentialsProvider(a.keyID, a.secret, ""),
		RetryMaxAttempts: 3,
	}
	if a.endpoint != "" {
		opts.BaseEndpoint = aws.String(a.endpoint)
	}
	c := ec2.New(opts)
	a.clients[region] = c
	return c
}

// wrap turns an AWS error into the error of every provider, so a server or
// group that is gone is recognized, and the message is AWS's own.
func wrap(err error) error {
	var api smithy.APIError
	if !errors.As(err, &api) {
		return err
	}
	status := 400
	switch {
	case strings.HasSuffix(api.ErrorCode(), ".NotFound"):
		status = 404
	case api.ErrorCode() == "AuthFailure" || api.ErrorCode() == "UnauthorizedOperation" || api.ErrorCode() == "InvalidClientTokenId":
		status = 401
	}
	return &APIError{Status: status, Code: api.ErrorCode(), Message: api.ErrorMessage()}
}

// SSHUser implements Provider: Ubuntu's default user, which cloud-init gives
// the key, and which has passwordless sudo.
func (a *AWSCloud) SSHUser() string { return "ubuntu" }

// Check implements Provider. It asks STS who the key belongs to, which every
// valid key may ask: what the key is allowed to do differs with what the
// account is used for, and one that can only read buckets is a good key.
func (a *AWSCloud) Check(ctx context.Context) error {
	opts := sts.Options{
		Region:           "us-east-1",
		Credentials:      credentials.NewStaticCredentialsProvider(a.keyID, a.secret, ""),
		RetryMaxAttempts: 3,
	}
	if a.endpoint != "" {
		opts.BaseEndpoint = aws.String(a.endpoint)
	}
	_, err := sts.New(opts).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	return wrap(err)
}

// sizes are offered because they have the 4 GB or more that k3s with the
// platform needs; any EC2 type can be used through the API.
var awsSizes = []Size{
	{Name: "t4g.medium", Description: "Graviton, burstable", CPUs: 2, MemoryGB: 4, Arch: "arm64"},
	{Name: "t4g.large", Description: "Graviton, burstable", CPUs: 2, MemoryGB: 8, Arch: "arm64"},
	{Name: "t4g.xlarge", Description: "Graviton, burstable", CPUs: 4, MemoryGB: 16, Arch: "arm64"},
	{Name: "t3.medium", Description: "x86, burstable", CPUs: 2, MemoryGB: 4, Arch: "x86_64"},
	{Name: "t3.large", Description: "x86, burstable", CPUs: 2, MemoryGB: 8, Arch: "x86_64"},
	{Name: "t3.xlarge", Description: "x86, burstable", CPUs: 4, MemoryGB: 16, Arch: "x86_64"},
}

// Options implements Provider.
func (a *AWSCloud) Options(ctx context.Context) (Options, error) {
	out, err := a.client("us-east-1").DescribeRegions(ctx, &ec2.DescribeRegionsInput{})
	if err != nil {
		return Options{}, wrap(err)
	}
	var o Options
	for _, r := range out.Regions {
		o.Locations = append(o.Locations, Location{Name: aws.ToString(r.RegionName), Description: aws.ToString(r.Endpoint)})
	}
	sort.Slice(o.Locations, func(i, j int) bool { return o.Locations[i].Name < o.Locations[j].Name })
	for _, s := range awsSizes {
		s.DiskGB = awsDiskGB
		o.Sizes = append(o.Sizes, s)
	}
	return o, nil
}

func splitID(id string) (region, instance string, err error) {
	region, instance, ok := strings.Cut(id, "/")
	if !ok || region == "" || instance == "" {
		return "", "", fmt.Errorf("%q is not an AWS server id", id)
	}
	return region, instance, nil
}

// imageFor finds the newest Ubuntu 24.04 image of the architecture of an
// instance type.
func (a *AWSCloud) imageFor(ctx context.Context, c *ec2.Client, instanceType string) (string, error) {
	types1, err := c.DescribeInstanceTypes(ctx, &ec2.DescribeInstanceTypesInput{InstanceTypes: []types.InstanceType{types.InstanceType(instanceType)}})
	if err != nil {
		return "", wrap(err)
	}
	if len(types1.InstanceTypes) == 0 || types1.InstanceTypes[0].ProcessorInfo == nil {
		return "", fmt.Errorf("AWS does not know the instance type %s here", instanceType)
	}
	arch := ""
	for _, ar := range types1.InstanceTypes[0].ProcessorInfo.SupportedArchitectures {
		switch ar {
		case types.ArchitectureTypeArm64:
			arch = "arm64"
		case types.ArchitectureTypeX8664:
			if arch == "" {
				arch = "amd64"
			}
		}
	}
	if arch == "" {
		return "", fmt.Errorf("%s is neither x86_64 nor arm64", instanceType)
	}
	imgs, err := c.DescribeImages(ctx, &ec2.DescribeImagesInput{
		Owners: []string{ubuntuOwner},
		Filters: []types.Filter{
			{Name: aws.String("name"), Values: []string{"ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-" + arch + "-server-*"}},
			{Name: aws.String("state"), Values: []string{"available"}},
		},
	})
	if err != nil {
		return "", wrap(err)
	}
	if len(imgs.Images) == 0 {
		return "", fmt.Errorf("no Ubuntu 24.04 %s image in this region", arch)
	}
	return aws.ToString(newestImage(imgs.Images).ImageId), nil
}

// newestImage picks the image created last. Creation dates are ISO 8601 text,
// which sorts the way time does.
func newestImage(images []types.Image) types.Image {
	best := images[0]
	for _, i := range images[1:] {
		if aws.ToString(i.CreationDate) > aws.ToString(best.CreationDate) {
			best = i
		}
	}
	return best
}

func tags(kind types.ResourceType, name, cluster string) types.TagSpecification {
	return types.TagSpecification{ResourceType: kind, Tags: []types.Tag{
		{Key: aws.String("Name"), Value: aws.String(name)},
		{Key: aws.String(clusterTag), Value: aws.String(cluster)},
		{Key: aws.String("managed-by"), Value: aws.String("minikloud")},
	}}
}

// clusterTag is the tag every server of a cluster carries; the firewall is
// attached to the servers that have it.
const clusterTag = "minikloud-cluster"

// CreateServer implements Provider. The server starts in the VPC's default
// group, which lets nobody in; SetFirewall moves it to the cluster's group.
func (a *AWSCloud) CreateServer(ctx context.Context, s ServerSpec) (Server, error) {
	c := a.client(s.Location)
	image, err := a.imageFor(ctx, c, s.Size)
	if err != nil {
		return Server{}, err
	}
	out, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId:      aws.String(image),
		InstanceType: types.InstanceType(s.Size),
		MinCount:     aws.Int32(1),
		MaxCount:     aws.Int32(1),
		UserData:     aws.String(base64.StdEncoding.EncodeToString([]byte(s.UserData))),
		BlockDeviceMappings: []types.BlockDeviceMapping{{
			DeviceName: aws.String("/dev/sda1"),
			Ebs:        &types.EbsBlockDevice{VolumeSize: aws.Int32(awsDiskGB), VolumeType: types.VolumeTypeGp3, DeleteOnTermination: aws.Bool(true)},
		}},
		// IMDSv2 only: a request that is forwarded to the metadata address by
		// a vulnerable app cannot get the instance's credentials.
		MetadataOptions:   &types.InstanceMetadataOptionsRequest{HttpTokens: types.HttpTokensStateRequired},
		TagSpecifications: []types.TagSpecification{tags(types.ResourceTypeInstance, s.Name, s.Cluster), tags(types.ResourceTypeVolume, s.Name, s.Cluster)},
	})
	if err != nil {
		return Server{}, wrap(err)
	}
	if len(out.Instances) != 1 {
		return Server{}, errors.New("AWS created no instance")
	}
	return Server{ID: s.Location + "/" + aws.ToString(out.Instances[0].InstanceId)}, nil
}

func describe(ctx context.Context, c *ec2.Client, instance string) (types.Instance, error) {
	out, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{instance}})
	if err != nil {
		return types.Instance{}, wrap(err)
	}
	for _, r := range out.Reservations {
		for _, i := range r.Instances {
			return i, nil
		}
	}
	return types.Instance{}, &APIError{Status: 404, Code: "InvalidInstanceID.NotFound", Message: "the instance does not exist"}
}

// GetServer implements Provider.
func (a *AWSCloud) GetServer(ctx context.Context, id string) (Server, error) {
	region, instance, err := splitID(id)
	if err != nil {
		return Server{}, err
	}
	i, err := describe(ctx, a.client(region), instance)
	if err != nil {
		return Server{}, err
	}
	return Server{ID: id, IP: aws.ToString(i.PublicIpAddress), Running: i.State != nil && i.State.Name == types.InstanceStateNameRunning,
		Size: string(i.InstanceType), Location: region}, nil
}

// DeleteServer implements Provider.
func (a *AWSCloud) DeleteServer(ctx context.Context, id string) error {
	region, instance, err := splitID(id)
	if err != nil {
		return err
	}
	_, err = a.client(region).TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: []string{instance}})
	if err = wrap(err); IsNotFound(err) {
		return nil
	}
	return err
}

func groupName(cluster string) string { return "minikloud-" + cluster }

// findGroup returns the cluster's security group in the default VPC, or "".
func findGroup(ctx context.Context, c *ec2.Client, cluster string) (types.SecurityGroup, bool, error) {
	out, err := c.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{
		Filters: []types.Filter{{Name: aws.String("group-name"), Values: []string{groupName(cluster)}}},
	})
	if err != nil {
		return types.SecurityGroup{}, false, wrap(err)
	}
	if len(out.SecurityGroups) == 0 {
		return types.SecurityGroup{}, false, nil
	}
	return out.SecurityGroups[0], true, nil
}

func perm(proto string, from, to int32) types.IpPermission {
	return types.IpPermission{IpProtocol: aws.String(proto), FromPort: aws.Int32(from), ToPort: aws.Int32(to)}
}

// desiredPermissions is what the group lets in: the public ports to everyone,
// and the k3s ports to the group itself (the servers talk over their private
// addresses) and to each other's public addresses (an agent joins the server
// through the public address it was given).
func desiredPermissions(f Firewall, group string) []types.IpPermission {
	var out []types.IpPermission
	world := []types.IpRange{{CidrIp: aws.String("0.0.0.0/0")}}
	icmp := perm("icmp", -1, -1)
	icmp.IpRanges = world
	out = append(out, icmp)
	for _, p := range f.Public {
		pp := perm("tcp", int32(p), int32(p))
		pp.IpRanges = world
		out = append(out, pp)
	}
	var peers []types.IpRange
	for _, ip := range f.Peers {
		peers = append(peers, types.IpRange{CidrIp: aws.String(ip + "/32")})
	}
	self := []types.UserIdGroupPair{{GroupId: aws.String(group)}}
	add := func(proto string, ports []int) {
		for _, p := range ports {
			pp := perm(proto, int32(p), int32(p))
			pp.UserIdGroupPairs = self
			pp.IpRanges = peers
			out = append(out, pp)
		}
	}
	add("tcp", f.PeerTCP)
	add("udp", f.PeerUDP)
	return out
}

// ruleKeys flattens permissions to one string per source, to tell which
// already exist: AWS refuses a request that repeats one.
func ruleKeys(perms []types.IpPermission) map[string]types.IpPermission {
	out := map[string]types.IpPermission{}
	for _, p := range perms {
		key := func(src string) string {
			return fmt.Sprintf("%s/%d-%d/%s", aws.ToString(p.IpProtocol), aws.ToInt32(p.FromPort), aws.ToInt32(p.ToPort), src)
		}
		for _, r := range p.IpRanges {
			one := p
			one.IpRanges, one.UserIdGroupPairs, one.Ipv6Ranges, one.PrefixListIds = []types.IpRange{{CidrIp: r.CidrIp}}, nil, nil, nil
			out[key("cidr:"+aws.ToString(r.CidrIp))] = one
		}
		for _, g := range p.UserIdGroupPairs {
			one := p
			one.IpRanges, one.Ipv6Ranges, one.PrefixListIds = nil, nil, nil
			one.UserIdGroupPairs = []types.UserIdGroupPair{{GroupId: g.GroupId}}
			out[key("group:"+aws.ToString(g.GroupId))] = one
		}
	}
	return out
}

// SetFirewall implements Provider: it creates the cluster's security group in
// the region's default VPC, makes its rules match, and puts it on every
// server of the cluster in place of the default group.
func (a *AWSCloud) SetFirewall(ctx context.Context, f Firewall) error {
	c := a.client(f.Location)
	group, ok, err := findGroup(ctx, c, f.Cluster)
	if err != nil {
		return err
	}
	if !ok {
		vpcs, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{Filters: []types.Filter{{Name: aws.String("is-default"), Values: []string{"true"}}}})
		if err != nil {
			return wrap(err)
		}
		if len(vpcs.Vpcs) == 0 {
			return fmt.Errorf("%s has no default VPC; create one with `aws ec2 create-default-vpc --region %s`", f.Location, f.Location)
		}
		created, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
			GroupName:         aws.String(groupName(f.Cluster)),
			Description:       aws.String("minikloud cluster " + f.Cluster),
			VpcId:             vpcs.Vpcs[0].VpcId,
			TagSpecifications: []types.TagSpecification{tags(types.ResourceTypeSecurityGroup, groupName(f.Cluster), f.Cluster)},
		})
		if err != nil {
			return wrap(err)
		}
		group = types.SecurityGroup{GroupId: created.GroupId}
	}
	id := aws.ToString(group.GroupId)

	have := ruleKeys(group.IpPermissions)
	want := ruleKeys(desiredPermissions(f, id))
	var add, remove []types.IpPermission
	for k, p := range want {
		if _, ok := have[k]; !ok {
			add = append(add, p)
		}
	}
	for k, p := range have {
		if _, ok := want[k]; !ok {
			remove = append(remove, p)
		}
	}
	if len(add) > 0 {
		if _, err := c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{GroupId: aws.String(id), IpPermissions: add}); err != nil {
			return wrap(err)
		}
	}
	if len(remove) > 0 {
		if _, err := c.RevokeSecurityGroupIngress(ctx, &ec2.RevokeSecurityGroupIngressInput{GroupId: aws.String(id), IpPermissions: remove}); err != nil {
			return wrap(err)
		}
	}

	servers, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: []types.Filter{
		{Name: aws.String("tag:" + clusterTag), Values: []string{f.Cluster}},
		{Name: aws.String("instance-state-name"), Values: []string{"pending", "running", "stopped"}},
	}})
	if err != nil {
		return wrap(err)
	}
	for _, r := range servers.Reservations {
		for _, i := range r.Instances {
			if len(i.SecurityGroups) == 1 && aws.ToString(i.SecurityGroups[0].GroupId) == id {
				continue
			}
			if _, err := c.ModifyInstanceAttribute(ctx, &ec2.ModifyInstanceAttributeInput{InstanceId: i.InstanceId, Groups: []string{id}}); err != nil {
				return wrap(err)
			}
		}
	}
	return nil
}

// DeleteFirewall implements Provider. AWS refuses while an instance that is
// shutting down still uses the group, so the caller retries.
func (a *AWSCloud) DeleteFirewall(ctx context.Context, cluster, location string) error {
	c := a.client(location)
	group, ok, err := findGroup(ctx, c, cluster)
	if err != nil || !ok {
		return err
	}
	_, err = c.DeleteSecurityGroup(ctx, &ec2.DeleteSecurityGroupInput{GroupId: group.GroupId})
	return wrap(err)
}

// FirewallID implements FirewallFinder: the security group of the cluster.
func (a *AWSCloud) FirewallID(ctx context.Context, cluster, location string) (string, bool, error) {
	g, ok, err := findGroup(ctx, a.client(location), cluster)
	if err != nil || !ok {
		return "", false, wrap(err)
	}
	return aws.ToString(g.GroupId), true, nil
}
