package awsscan

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"minikloud/internal/inventory"
)

func ec2Tags(tags []types.Tag) map[string]string {
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return m
}

func collectEC2(ctx context.Context, cfg aws.Config, e env) ([]inventory.Resource, error) {
	client := ec2.NewFromConfig(cfg)
	var out []inventory.Resource

	vpcs := ec2.NewDescribeVpcsPaginator(client, &ec2.DescribeVpcsInput{})
	for vpcs.HasMorePages() {
		page, err := vpcs.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe vpcs: %w", err)
		}
		for _, v := range page.Vpcs {
			id := aws.ToString(v.VpcId)
			tags := ec2Tags(v.Tags)
			out = append(out, inventory.Resource{
				ARN: e.vpcARN(id), Service: "ec2", Type: inventory.TypeVPC,
				ResourceID: id, Name: firstNonEmpty(tags["Name"], id), State: string(v.State),
				Tags: tags, Data: mustJSON(v),
			})
		}
	}

	subnets := ec2.NewDescribeSubnetsPaginator(client, &ec2.DescribeSubnetsInput{})
	for subnets.HasMorePages() {
		page, err := subnets.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe subnets: %w", err)
		}
		for _, s := range page.Subnets {
			id := aws.ToString(s.SubnetId)
			tags := ec2Tags(s.Tags)
			out = append(out, inventory.Resource{
				ARN: firstNonEmpty(aws.ToString(s.SubnetArn), e.subnetARN(id)), Service: "ec2", Type: inventory.TypeSubnet,
				ResourceID: id, Name: firstNonEmpty(tags["Name"], id), State: string(s.State),
				Tags: tags, Data: mustJSON(s),
				Relations: []inventory.Relation{{Target: e.vpcARN(aws.ToString(s.VpcId)), Kind: inventory.RelInVPC}},
			})
		}
	}

	sgs := ec2.NewDescribeSecurityGroupsPaginator(client, &ec2.DescribeSecurityGroupsInput{})
	for sgs.HasMorePages() {
		page, err := sgs.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe security groups: %w", err)
		}
		for _, g := range page.SecurityGroups {
			id := aws.ToString(g.GroupId)
			tags := ec2Tags(g.Tags)
			r := inventory.Resource{
				ARN: firstNonEmpty(aws.ToString(g.SecurityGroupArn), e.sgARN(id)), Service: "ec2", Type: inventory.TypeSecurityGroup,
				ResourceID: id, Name: firstNonEmpty(tags["Name"], aws.ToString(g.GroupName), id),
				Tags: tags, Data: mustJSON(g),
			}
			if vpc := aws.ToString(g.VpcId); vpc != "" {
				r.Relations = append(r.Relations, inventory.Relation{Target: e.vpcARN(vpc), Kind: inventory.RelInVPC})
			}
			out = append(out, r)
		}
	}

	instances := ec2.NewDescribeInstancesPaginator(client, &ec2.DescribeInstancesInput{})
	for instances.HasMorePages() {
		page, err := instances.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe instances: %w", err)
		}
		for _, res := range page.Reservations {
			for _, i := range res.Instances {
				state := ""
				if i.State != nil {
					state = string(i.State.Name)
				}
				if state == string(types.InstanceStateNameTerminated) {
					continue
				}
				id := aws.ToString(i.InstanceId)
				tags := ec2Tags(i.Tags)
				r := inventory.Resource{
					ARN: e.arn("ec2", "instance", "/", id), Service: "ec2", Type: inventory.TypeInstance,
					ResourceID: id, Name: firstNonEmpty(tags["Name"], id), State: state,
					Tags: tags, Data: mustJSON(i),
				}
				if s := aws.ToString(i.SubnetId); s != "" {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.subnetARN(s), Kind: inventory.RelInSubnet})
				}
				if v := aws.ToString(i.VpcId); v != "" {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.vpcARN(v), Kind: inventory.RelInVPC})
				}
				for _, g := range i.SecurityGroups {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.sgARN(aws.ToString(g.GroupId)), Kind: inventory.RelSecurityGroup})
				}
				out = append(out, r)
			}
		}
	}
	return out, nil
}
