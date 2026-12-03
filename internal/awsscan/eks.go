package awsscan

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"

	"minikloud/internal/inventory"
)

func collectEKS(ctx context.Context, cfg aws.Config, e env) ([]inventory.Resource, error) {
	client := eks.NewFromConfig(cfg)
	var out []inventory.Resource

	clusters := eks.NewListClustersPaginator(client, &eks.ListClustersInput{})
	for clusters.HasMorePages() {
		page, err := clusters.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list clusters: %w", err)
		}
		for _, name := range page.Clusters {
			desc, err := client.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: aws.String(name)})
			if err != nil {
				return nil, fmt.Errorf("describe cluster %s: %w", name, err)
			}
			c := desc.Cluster
			clusterARN := firstNonEmpty(aws.ToString(c.Arn), e.eksClusterARN(name))
			r := inventory.Resource{
				ARN: clusterARN, Service: "eks", Type: inventory.TypeEKSCluster,
				ResourceID: name, Name: name, State: string(c.Status),
				Tags: c.Tags, Data: mustJSON(c),
			}
			if vc := c.ResourcesVpcConfig; vc != nil {
				if v := aws.ToString(vc.VpcId); v != "" {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.vpcARN(v), Kind: inventory.RelInVPC})
				}
				for _, s := range vc.SubnetIds {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.subnetARN(s), Kind: inventory.RelInSubnet})
				}
				sgs := vc.SecurityGroupIds
				if id := aws.ToString(vc.ClusterSecurityGroupId); id != "" {
					sgs = append(sgs, id)
				}
				for _, g := range sgs {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.sgARN(g), Kind: inventory.RelSecurityGroup})
				}
			}
			out = append(out, r)

			nodegroups, err := collectNodegroups(ctx, client, e, name, clusterARN)
			if err != nil {
				return nil, err
			}
			out = append(out, nodegroups...)
		}
	}
	return out, nil
}

func collectNodegroups(ctx context.Context, client *eks.Client, e env, cluster, clusterARN string) ([]inventory.Resource, error) {
	var out []inventory.Resource
	pages := eks.NewListNodegroupsPaginator(client, &eks.ListNodegroupsInput{ClusterName: aws.String(cluster)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list nodegroups %s: %w", cluster, err)
		}
		for _, name := range page.Nodegroups {
			desc, err := client.DescribeNodegroup(ctx, &eks.DescribeNodegroupInput{
				ClusterName: aws.String(cluster), NodegroupName: aws.String(name),
			})
			if err != nil {
				return nil, fmt.Errorf("describe nodegroup %s/%s: %w", cluster, name, err)
			}
			ng := desc.Nodegroup
			r := inventory.Resource{
				ARN: aws.ToString(ng.NodegroupArn), Service: "eks", Type: inventory.TypeEKSNodegroup,
				ResourceID: cluster + "/" + name, Name: name, State: string(ng.Status),
				Tags: ng.Tags, Data: mustJSON(ng),
				Relations: []inventory.Relation{{Target: clusterARN, Kind: inventory.RelMemberOf}},
			}
			for _, s := range ng.Subnets {
				r.Relations = append(r.Relations, inventory.Relation{Target: e.subnetARN(s), Kind: inventory.RelInSubnet})
			}
			out = append(out, r)
		}
	}
	return out, nil
}
