package awsscan

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	"github.com/aws/aws-sdk-go-v2/service/elasticache/types"

	"minikloud/internal/inventory"
)

// Tags are not collected for ElastiCache: they need one ListTagsForResource
// call per resource.
func collectElastiCache(ctx context.Context, cfg aws.Config, e env) ([]inventory.Resource, error) {
	client := elasticache.NewFromConfig(cfg)
	var out []inventory.Resource

	// Subnet groups resolve a cache cluster's VPC and subnets.
	subnetGroups := map[string]types.CacheSubnetGroup{}
	sgPages := elasticache.NewDescribeCacheSubnetGroupsPaginator(client, &elasticache.DescribeCacheSubnetGroupsInput{})
	for sgPages.HasMorePages() {
		page, err := sgPages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe cache subnet groups: %w", err)
		}
		for _, g := range page.CacheSubnetGroups {
			subnetGroups[aws.ToString(g.CacheSubnetGroupName)] = g
		}
	}

	groups := elasticache.NewDescribeReplicationGroupsPaginator(client, &elasticache.DescribeReplicationGroupsInput{})
	for groups.HasMorePages() {
		page, err := groups.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe replication groups: %w", err)
		}
		for _, g := range page.ReplicationGroups {
			id := aws.ToString(g.ReplicationGroupId)
			out = append(out, inventory.Resource{
				ARN: firstNonEmpty(aws.ToString(g.ARN), e.replicationGroupARN(id)), Service: "elasticache", Type: inventory.TypeReplicationGroup,
				ResourceID: id, Name: id, State: aws.ToString(g.Status), Data: mustJSON(g),
			})
		}
	}

	clusters := elasticache.NewDescribeCacheClustersPaginator(client, &elasticache.DescribeCacheClustersInput{})
	for clusters.HasMorePages() {
		page, err := clusters.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe cache clusters: %w", err)
		}
		for _, c := range page.CacheClusters {
			id := aws.ToString(c.CacheClusterId)
			r := inventory.Resource{
				ARN: firstNonEmpty(aws.ToString(c.ARN), e.arn("elasticache", "cluster", ":", id)), Service: "elasticache", Type: inventory.TypeCacheCluster,
				ResourceID: id, Name: id, State: aws.ToString(c.CacheClusterStatus), Data: mustJSON(c),
			}
			if rg := aws.ToString(c.ReplicationGroupId); rg != "" {
				r.Relations = append(r.Relations, inventory.Relation{Target: e.replicationGroupARN(rg), Kind: inventory.RelMemberOf})
			}
			for _, g := range c.SecurityGroups {
				r.Relations = append(r.Relations, inventory.Relation{Target: e.sgARN(aws.ToString(g.SecurityGroupId)), Kind: inventory.RelSecurityGroup})
			}
			if sg, ok := subnetGroups[aws.ToString(c.CacheSubnetGroupName)]; ok {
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

	serverless := elasticache.NewDescribeServerlessCachesPaginator(client, &elasticache.DescribeServerlessCachesInput{})
	for serverless.HasMorePages() {
		page, err := serverless.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe serverless caches: %w", err)
		}
		for _, c := range page.ServerlessCaches {
			name := aws.ToString(c.ServerlessCacheName)
			r := inventory.Resource{
				ARN: firstNonEmpty(aws.ToString(c.ARN), e.arn("elasticache", "serverlesscache", ":", name)), Service: "elasticache", Type: inventory.TypeServerlessCache,
				ResourceID: name, Name: name, State: aws.ToString(c.Status), Data: mustJSON(c),
			}
			for _, g := range c.SecurityGroupIds {
				r.Relations = append(r.Relations, inventory.Relation{Target: e.sgARN(g), Kind: inventory.RelSecurityGroup})
			}
			for _, s := range c.SubnetIds {
				r.Relations = append(r.Relations, inventory.Relation{Target: e.subnetARN(s), Kind: inventory.RelInSubnet})
			}
			out = append(out, r)
		}
	}
	return out, nil
}
