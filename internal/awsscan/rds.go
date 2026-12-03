package awsscan

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/rds/types"

	"minikloud/internal/inventory"
)

func rdsTags(tags []types.Tag) map[string]string {
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return m
}

func rdsSGRelations(e env, sgs []types.VpcSecurityGroupMembership) []inventory.Relation {
	var rels []inventory.Relation
	for _, g := range sgs {
		rels = append(rels, inventory.Relation{Target: e.sgARN(aws.ToString(g.VpcSecurityGroupId)), Kind: inventory.RelSecurityGroup})
	}
	return rels
}

func collectRDS(ctx context.Context, cfg aws.Config, e env) ([]inventory.Resource, error) {
	client := rds.NewFromConfig(cfg)
	var out []inventory.Resource

	clusters := rds.NewDescribeDBClustersPaginator(client, &rds.DescribeDBClustersInput{})
	for clusters.HasMorePages() {
		page, err := clusters.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe db clusters: %w", err)
		}
		for _, c := range page.DBClusters {
			id := aws.ToString(c.DBClusterIdentifier)
			out = append(out, inventory.Resource{
				ARN: firstNonEmpty(aws.ToString(c.DBClusterArn), e.rdsClusterARN(id)), Service: "rds", Type: inventory.TypeDBCluster,
				ResourceID: id, Name: id, State: aws.ToString(c.Status),
				Tags: rdsTags(c.TagList), Data: mustJSON(c),
				Relations: rdsSGRelations(e, c.VpcSecurityGroups),
			})
		}
	}

	instances := rds.NewDescribeDBInstancesPaginator(client, &rds.DescribeDBInstancesInput{})
	for instances.HasMorePages() {
		page, err := instances.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe db instances: %w", err)
		}
		for _, d := range page.DBInstances {
			id := aws.ToString(d.DBInstanceIdentifier)
			r := inventory.Resource{
				ARN: firstNonEmpty(aws.ToString(d.DBInstanceArn), e.arn("rds", "db", ":", id)), Service: "rds", Type: inventory.TypeDBInstance,
				ResourceID: id, Name: id, State: aws.ToString(d.DBInstanceStatus),
				Tags: rdsTags(d.TagList), Data: mustJSON(d),
				Relations: rdsSGRelations(e, d.VpcSecurityGroups),
			}
			if c := aws.ToString(d.DBClusterIdentifier); c != "" {
				r.Relations = append(r.Relations, inventory.Relation{Target: e.rdsClusterARN(c), Kind: inventory.RelMemberOf})
			}
			if sg := d.DBSubnetGroup; sg != nil {
				if v := aws.ToString(sg.VpcId); v != "" {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.vpcARN(v), Kind: inventory.RelInVPC})
				}
				for _, s := range sg.Subnets {
					r.Relations = append(r.Relations, inventory.Relation{Target: e.subnetARN(aws.ToString(s.SubnetIdentifier)), Kind: inventory.RelInSubnet})
				}
			}
			out = append(out, r)
		}
	}
	return out, nil
}
