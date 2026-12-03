package awsscan

import "minikloud/internal/inventory"

// EKS tags its worker instances; managed node groups add the node group name.
const (
	tagEKSCluster   = "eks:cluster-name"
	tagEKSNodegroup = "eks:nodegroup-name"
)

// linkEKSNodes adds member-of edges from EC2 instances to their EKS node group
// (or cluster, for self-managed nodes). This runs after all collectors since
// instances and node groups come from different collectors.
func linkEKSNodes(resources []inventory.Resource, base env) {
	type ngKey struct{ region, cluster, nodegroup string }
	nodegroups := map[ngKey]string{}
	for _, r := range resources {
		if r.Type != inventory.TypeEKSNodegroup {
			continue
		}
		cluster, name := splitNodegroupID(r.ResourceID)
		nodegroups[ngKey{r.Region, cluster, name}] = r.ARN
	}

	for i := range resources {
		r := &resources[i]
		if r.Type != inventory.TypeInstance {
			continue
		}
		cluster := eksClusterName(r.Tags)
		if cluster == "" {
			continue
		}
		target, ok := nodegroups[ngKey{r.Region, cluster, r.Tags[tagEKSNodegroup]}]
		if !ok {
			e := base
			e.region = r.Region
			target = e.eksClusterARN(cluster)
		}
		r.Relations = append(r.Relations, inventory.Relation{Target: target, Kind: inventory.RelMemberOf})
	}
}

// eksClusterName reads the cluster name EKS writes onto worker instances.
// Managed node groups set eks:cluster-name. Some workers only set
// aws:eks:cluster-name.
func eksClusterName(tags map[string]string) string {
	if tags == nil {
		return ""
	}
	if name := tags[tagEKSCluster]; name != "" {
		return name
	}
	return tags["aws:eks:cluster-name"]
}

// splitNodegroupID splits the "cluster/nodegroup" resource id.
func splitNodegroupID(id string) (cluster, nodegroup string) {
	for i := len(id) - 1; i >= 0; i-- {
		if id[i] == '/' {
			return id[:i], id[i+1:]
		}
	}
	return "", id
}
