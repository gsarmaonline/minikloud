package awsscan

import (
	"encoding/json"
	"fmt"
)

// arn builds an ARN for a resource in the collector's region and account.
// sep is the separator between resource type and id ("/" or ":").
func (e env) arn(service, resourceType, sep, id string) string {
	return fmt.Sprintf("arn:%s:%s:%s:%s:%s%s%s", e.partition, service, e.region, e.account, resourceType, sep, id)
}

func (e env) vpcARN(id string) string    { return e.arn("ec2", "vpc", "/", id) }
func (e env) subnetARN(id string) string { return e.arn("ec2", "subnet", "/", id) }
func (e env) sgARN(id string) string     { return e.arn("ec2", "security-group", "/", id) }

func (e env) eksClusterARN(name string) string { return e.arn("eks", "cluster", "/", name) }

func (e env) rdsClusterARN(id string) string { return e.arn("rds", "cluster", ":", id) }

func (e env) replicationGroupARN(id string) string {
	return e.arn("elasticache", "replicationgroup", ":", id)
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		// SDK output shapes are plain data; a failure here is a programming error.
		panic(fmt.Sprintf("marshal %T: %v", v, err))
	}
	return b
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
