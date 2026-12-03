// Package inventory defines the resource model shared by the scanner, the
// store, and the API.
package inventory

import (
	"encoding/json"
	"time"
)

// Resource types produced by the collectors. The prefix is the service.
const (
	TypeVPC              = "ec2:vpc"
	TypeSubnet           = "ec2:subnet"
	TypeSecurityGroup    = "ec2:security-group"
	TypeInstance         = "ec2:instance"
	TypeEKSCluster       = "eks:cluster"
	TypeEKSNodegroup     = "eks:nodegroup"
	TypeK8sNamespace     = "k8s:namespace"
	TypeK8sDeployment    = "k8s:deployment"
	TypeDBInstance       = "rds:db-instance"
	TypeDBCluster        = "rds:db-cluster"
	TypeCacheCluster     = "elasticache:cache-cluster"
	TypeReplicationGroup = "elasticache:replication-group"
	TypeServerlessCache  = "elasticache:serverless-cache"
	TypeBucket           = "s3:bucket"
)

// Relationship kinds. Edges point from the dependent resource to the one it
// depends on, e.g. instance --in-subnet--> subnet.
const (
	RelInVPC         = "in-vpc"
	RelInSubnet      = "in-subnet"
	RelSecurityGroup = "uses-security-group"
	RelMemberOf      = "member-of"
)

// GlobalRegion is used for resources that are not tied to a region listing,
// and as the collector region for account-wide listings such as S3.
const GlobalRegion = "global"

// Relation is an outgoing edge from a resource to another resource's ARN.
type Relation struct {
	Target string `json:"target"`
	Kind   string `json:"kind"`
}

// Resource is one discovered cloud resource.
type Resource struct {
	ARN        string            `json:"arn"`
	AccountID  string            `json:"accountId"`
	Region     string            `json:"region"`
	Service    string            `json:"service"`
	Type       string            `json:"type"`
	ResourceID string            `json:"resourceId"`
	Name       string            `json:"name"`
	State      string            `json:"state"`
	Tags       map[string]string `json:"tags"`
	// Collector and CollectorRegion identify the listing call that produced
	// this resource; deletion is only inferred when that listing succeeded.
	Collector       string          `json:"collector"`
	CollectorRegion string          `json:"-"`
	Data            json.RawMessage `json:"data,omitempty"`
	Relations       []Relation      `json:"-"`

	FirstSeen time.Time  `json:"firstSeen"`
	LastSeen  time.Time  `json:"lastSeen"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

// CollectorKey identifies one collector run in one region.
type CollectorKey struct {
	Collector string `json:"collector"`
	Region    string `json:"region"`
}

// CollectorError records a failed collector run.
type CollectorError struct {
	CollectorKey
	Error string `json:"error"`
}

// ScanResult is what a scanner returns for one account.
type ScanResult struct {
	AccountID string
	Resources []Resource
	Succeeded []CollectorKey
	Errors    []CollectorError
}
