package awsscan

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"

	"minikloud/internal/inventory"
)

func TestEKSTokenSignsClusterHeader(t *testing.T) {
	cfg := aws.Config{
		Region:      "us-west-2",
		Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", ""),
	}
	tok, err := eksToken(context.Background(), cfg, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, eksTokenPrefix) {
		t.Fatalf("token %q does not start with %s", tok, eksTokenPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok, eksTokenPrefix))
	if err != nil {
		t.Fatal(err)
	}
	url := string(raw)
	if !strings.Contains(url, "Action=GetCallerIdentity") {
		t.Fatalf("presigned URL = %s", url)
	}
	if !strings.Contains(strings.ToLower(url), "x-k8s-aws-id") {
		t.Fatalf("cluster header was not signed into the URL: %s", url)
	}
	if !strings.Contains(url, "X-Amz-Expires=60") {
		t.Fatalf("token is missing a 60s expiry: %s", url)
	}
}

func TestWorkloadsKeepReplicaAndImageOnly(t *testing.T) {
	cluster := inventory.Resource{
		ARN: "arn:aws:eks:us-west-2:123456789012:cluster/demo", AccountID: "123456789012",
		Region: "us-west-2", Name: "demo",
	}
	namespaces := []json.RawMessage{json.RawMessage(`{"metadata":{"name":"shop","labels":{"env":"test"}},"status":{"phase":"Active"}}`)}
	deployments := []json.RawMessage{json.RawMessage(`{
		"metadata":{"name":"api","namespace":"shop"},
		"spec":{"replicas":2,"template":{"spec":{"containers":[
			{"image":"example.com/api:1","env":[{"name":"TOKEN","value":"super-secret-value"}]},
			{"image":"example.com/api:1"}
		]}}},
		"status":{"readyReplicas":1}
	}`)}
	got, err := workloads(cluster, namespaces, deployments)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d resources", len(got))
	}
	ns, dep := got[0], got[1]
	if ns.Type != inventory.TypeK8sNamespace || ns.Name != "shop" || ns.State != "Active" {
		t.Fatalf("namespace = %+v", ns)
	}
	if ns.Relations[0].Target != cluster.ARN || ns.Relations[0].Kind != inventory.RelMemberOf {
		t.Fatalf("namespace relation = %+v", ns.Relations)
	}
	if dep.Type != inventory.TypeK8sDeployment || dep.State != "1/2" {
		t.Fatalf("deployment = %+v", dep)
	}
	if dep.ARN != cluster.ARN+"/namespace/shop/deployment/api" {
		t.Fatalf("deployment arn = %s", dep.ARN)
	}
	if dep.Relations[0].Target != cluster.ARN+"/namespace/shop" {
		t.Fatalf("deployment parent = %s", dep.Relations[0].Target)
	}
	if strings.Contains(string(dep.Data), "super-secret-value") || strings.Contains(string(dep.Data), "TOKEN") {
		t.Fatalf("deployment data kept container env: %s", dep.Data)
	}
	if !strings.Contains(string(dep.Data), "example.com/api:1") {
		t.Fatalf("deployment data = %s", dep.Data)
	}
	if dep.Collector != k8sCollector || dep.CollectorRegion != "us-west-2/demo" {
		t.Fatalf("collector = %s %s", dep.Collector, dep.CollectorRegion)
	}
}
