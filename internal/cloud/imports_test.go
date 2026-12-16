package cloud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smtypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"

	"minikloud/internal/store"
)

type fakeSource struct {
	found      Discovery
	err        error
	detailsErr error
}

func (f *fakeSource) discover(context.Context) (Discovery, error) {
	d := f.found
	d.Items = append([]Found(nil), f.found.Items...)
	return d, f.err
}
func (f *fakeSource) details(context.Context, Found) (map[string]string, error) {
	return map[string]string{"public_access": "blocked"}, f.detailsErr
}

func TestImportOnlyWhatWasPicked(t *testing.T) {
	p, _, st, _, acct := newProvisioner(t, &fakeProvider{})
	ctx := context.Background()
	src := &fakeSource{found: Discovery{Items: []Found{
		{ID: "uploads", Name: "uploads", Region: "ap-southeast-1", Tags: map[string]string{"env": "prod"}},
		{ID: "invoices", Name: "invoices", Region: "ap-southeast-1"},
		{ID: "scratch", Name: "scratch", Region: "us-east-1"},
	}}}
	p.sources = func(string, string, string) (source, error) { return src, nil }

	if n, err := p.Import(ctx, acct.ID, KindBucket, []string{"uploads", "invoices"}); err != nil || n != 2 {
		t.Fatalf("import: %d %v", n, err)
	}
	got, _ := st.CloudImports(ctx, KindBucket)
	if len(got) != 2 || got[0].Name != "invoices" || got[1].Name != "uploads" || got[1].Tags["env"] != "prod" ||
		got[1].Status != store.ImportOK || got[1].Details["public_access"] != "blocked" || got[1].Account != "hz" {
		t.Fatalf("imported: %+v", got)
	}
	list, _, err := p.Discover(ctx, acct.ID, KindBucket)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Imported != (c.ID != "scratch") {
			t.Errorf("%s: imported = %v", c.ID, c.Imported)
		}
	}

	// Something that is not in the account is not imported, and neither is the rest of that request.
	if _, err := p.Import(ctx, acct.ID, KindBucket, []string{"scratch", "made-up"}); err == nil {
		t.Fatal("a bucket that does not exist was imported")
	}
	if got, _ := st.CloudImports(ctx, KindBucket); len(got) != 2 {
		t.Fatalf("a refused import left %d rows", len(got))
	}
	if _, err := p.Import(ctx, acct.ID, KindBucket, nil); err == nil {
		t.Fatal("an empty pick was accepted")
	}
}

func TestRefreshTellsGoneFromUnreachable(t *testing.T) {
	p, _, st, _, acct := newProvisioner(t, &fakeProvider{})
	ctx := context.Background()
	src := &fakeSource{found: Discovery{Items: []Found{
		{ID: "a", Name: "a", Tags: map[string]string{"env": "prod"}}, {ID: "b", Name: "b"},
	}}}
	p.sources = func(string, string, string) (source, error) { return src, nil }
	if _, err := p.Import(ctx, acct.ID, KindBucket, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	statuses := func() string {
		t.Helper()
		if err := p.RefreshImports(ctx, KindBucket); err != nil {
			t.Fatal(err)
		}
		all, _ := st.CloudImports(ctx, KindBucket)
		var out []string
		for _, c := range all {
			out = append(out, c.Name+"="+c.Status)
		}
		return strings.Join(out, " ")
	}
	src.found.Items = src.found.Items[:1]
	if got := statuses(); got != "a=ok b=missing" {
		t.Fatalf("after b was deleted: %s", got)
	}
	src.err = errors.New("expired key")
	if got := statuses(); got != "a=error b=error" {
		t.Fatalf("when the account cannot be read: %s", got)
	}
	// Losing permission to read tags does not wipe the tags that are known.
	src.err = nil
	src.found = Discovery{Items: []Found{{ID: "a", Name: "a"}, {ID: "b", Name: "b"}}, TagsError: "denied"}
	if got := statuses(); got != "a=ok b=ok" {
		t.Fatalf("when it is back: %s", got)
	}
	if all, _ := st.CloudImports(ctx, KindBucket); all[0].Tags["env"] != "prod" {
		t.Fatalf("tags were lost: %+v", all[0])
	}
}

func TestImportsWorkWithAReadOnlyAccount(t *testing.T) {
	p, _, _, _, acct := newProvisioner(t, &fakeProvider{})
	ctx := context.Background()
	p.sources = func(string, string, string) (source, error) {
		return &fakeSource{found: Discovery{Items: []Found{{ID: "a", Name: "a"}}}}, nil
	}
	if _, err := p.SetReadOnly(ctx, acct.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Import(ctx, acct.ID, KindBucket, []string{"a"}); err != nil {
		t.Fatalf("importing only reads, and was refused: %v", err)
	}
}

func TestARegionThatDoesNotAnswerIsNotTakenForGone(t *testing.T) {
	p, _, st, _, acct := newProvisioner(t, &fakeProvider{})
	ctx := context.Background()
	both := map[string]bool{"eu-west-1": true, "us-east-1": true}
	src := &fakeSource{found: Discovery{Scanned: both, Items: []Found{
		{ID: "eu-west-1/a", Name: "a", Region: "eu-west-1"}, {ID: "us-east-1/b", Name: "b", Region: "us-east-1"},
	}}}
	p.sources = func(string, string, string) (source, error) { return src, nil }
	if _, err := p.Import(ctx, acct.ID, KindDatabase, []string{"eu-west-1/a", "us-east-1/b"}); err != nil {
		t.Fatal(err)
	}
	src.found = Discovery{Scanned: map[string]bool{"eu-west-1": true}, RegionsError: "could not look in us-east-1"}
	if err := p.RefreshImports(ctx, KindDatabase); err != nil {
		t.Fatal(err)
	}
	all, _ := st.CloudImports(ctx, KindDatabase)
	if all[0].Status != store.ImportMissing || all[1].Status != store.ImportError {
		t.Fatalf("a: %s (want missing), b: %s (want error)", all[0].Status, all[1].Status)
	}
}

func TestImportingCannotReadASecretValue(t *testing.T) {
	cfg, err := importConfig("AKIAEXAMPLE:secret")
	if err != nil {
		t.Fatal(err)
	}
	cfg.BaseEndpoint = aws.String("http://127.0.0.1:1") // nothing is sent
	_, err = secretsmanager.NewFromConfig(cfg).GetSecretValue(context.Background(), &secretsmanager.GetSecretValueInput{SecretId: aws.String("prod/db")})
	if err == nil || !strings.Contains(err.Error(), "refusing to call GetSecretValue") {
		t.Fatalf("got %v", err)
	}
}

// Against moto, like the other AWS tests: MK_E2E_AWS_ENDPOINT=http://127.0.0.1:5599
func TestS3ImportAgainstMoto(t *testing.T) {
	endpoint := os.Getenv("MK_E2E_AWS_ENDPOINT")
	if endpoint == "" {
		t.Skip("set MK_E2E_AWS_ENDPOINT to a moto server to run this")
	}
	t.Setenv("MINIKLOUD_AWS_ENDPOINT", endpoint)
	ctx := context.Background()
	admin := func(region string) *s3.Client {
		return s3.New(s3.Options{Region: region, BaseEndpoint: aws.String(endpoint), UsePathStyle: true,
			Credentials: credentials.NewStaticCredentialsProvider("AKIAEXAMPLE", "secret", "")})
	}
	make := func(name, region string, tags map[string]string) {
		t.Helper()
		in := &s3.CreateBucketInput{Bucket: &name}
		if region != "us-east-1" {
			in.CreateBucketConfiguration = &types.CreateBucketConfiguration{LocationConstraint: types.BucketLocationConstraint(region)}
		}
		if _, err := admin(region).CreateBucket(ctx, in); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { admin(region).DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: &name}) })
		var set []types.Tag
		for k, v := range tags {
			set = append(set, types.Tag{Key: aws.String(k), Value: aws.String(v)})
		}
		if _, err := admin(region).PutBucketTagging(ctx, &s3.PutBucketTaggingInput{Bucket: &name, Tagging: &types.Tagging{TagSet: set}}); err != nil {
			t.Fatal(err)
		}
	}
	make("mk-test-uploads", "ap-southeast-1", map[string]string{"env": "prod"})
	make("mk-test-scratch", "us-east-1", map[string]string{"env": "dev"})
	yes := aws.Bool(true)
	if _, err := admin("ap-southeast-1").PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{Bucket: aws.String("mk-test-uploads"),
		PublicAccessBlockConfiguration: &types.PublicAccessBlockConfiguration{BlockPublicAcls: yes, IgnorePublicAcls: yes, BlockPublicPolicy: yes, RestrictPublicBuckets: yes}}); err != nil {
		t.Fatal(err)
	}

	cfg, err := importConfig("AKIAEXAMPLE:secret")
	if err != nil {
		t.Fatal(err)
	}
	src := newS3Source(cfg)
	d, err := src.discover(ctx)
	if err != nil || d.TagsError != "" {
		t.Fatalf("discover: %v %s", err, d.TagsError)
	}
	found := map[string]Found{}
	for _, f := range d.Items {
		found[f.ID] = f
	}
	if f := found["mk-test-uploads"]; f.Region != "ap-southeast-1" || f.Tags["env"] != "prod" {
		t.Errorf("uploads: %+v", f)
	}
	if f := found["mk-test-scratch"]; f.Region != "us-east-1" || f.Tags["env"] != "dev" {
		t.Errorf("scratch: %+v", f)
	}
	det, err := src.details(ctx, found["mk-test-uploads"])
	if err != nil || det["public_access"] != accessBlocked {
		t.Errorf("uploads details: %v %v", det, err)
	}

	// The client that imports cannot write, though the key could.
	name := "mk-test-scratch"
	if _, err := src.s3("us-east-1").DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &name}); err == nil || !strings.Contains(err.Error(), "refusing to call DeleteBucket") {
		t.Fatalf("a delete through the import client: %v", err)
	}
	if _, err := admin("us-east-1").HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &name}); err != nil {
		t.Fatalf("the bucket is gone: %v", err)
	}

	// And the key check that adding an account makes.
	a, err := NewAWS("AKIAEXAMPLE:secret", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ctx); err != nil {
		t.Fatalf("check: %v", err)
	}
}

func TestRegionalImportsAgainstMoto(t *testing.T) {
	endpoint := os.Getenv("MK_E2E_AWS_ENDPOINT")
	if endpoint == "" {
		t.Skip("set MK_E2E_AWS_ENDPOINT to a moto server to run this")
	}
	t.Setenv("MINIKLOUD_AWS_ENDPOINT", endpoint)
	ctx := context.Background()
	const region = "ap-southeast-1"
	admin := aws.Config{Region: region, BaseEndpoint: aws.String(endpoint), Credentials: credentials.NewStaticCredentialsProvider("AKIAEXAMPLE", "secret", "")}
	name := "mk-test-" + strconv.FormatInt(time.Now().UnixNano(), 36)

	db := rds.NewFromConfig(admin)
	if _, err := db.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{DBInstanceIdentifier: &name, DBInstanceClass: aws.String("db.t3.micro"), Engine: aws.String("postgres"),
		MasterUsername: aws.String("app"), MasterUserPassword: aws.String("not-a-real-password"), AllocatedStorage: aws.Int32(20),
		Tags: []rdstypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.DeleteDBInstance(context.Background(), &rds.DeleteDBInstanceInput{DBInstanceIdentifier: &name, SkipFinalSnapshot: aws.Bool(true)})
	})
	ec := elasticache.NewFromConfig(admin)
	if _, err := ec.CreateCacheCluster(ctx, &elasticache.CreateCacheClusterInput{CacheClusterId: &name, Engine: aws.String("redis"), CacheNodeType: aws.String("cache.t3.micro"), NumCacheNodes: aws.Int32(1),
		Tags: []ectypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ec.DeleteCacheCluster(context.Background(), &elasticache.DeleteCacheClusterInput{CacheClusterId: &name})
	})
	sm := secretsmanager.NewFromConfig(admin)
	if _, err := sm.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: &name, SecretString: aws.String("hunter2"),
		Tags: []smtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sm.DeleteSecret(context.Background(), &secretsmanager.DeleteSecretInput{SecretId: &name, ForceDeleteWithoutRecovery: aws.Bool(true)})
	})
	vm := ec2.NewFromConfig(admin)
	run, err := vm.RunInstances(ctx, &ec2.RunInstancesInput{ImageId: aws.String("ami-12345678"), MinCount: aws.Int32(1), MaxCount: aws.Int32(1), InstanceType: ec2types.InstanceTypeT3Micro,
		TagSpecifications: []ec2types.TagSpecification{{ResourceType: ec2types.ResourceTypeInstance, Tags: []ec2types.Tag{{Key: aws.String("Name"), Value: &name}, {Key: aws.String("env"), Value: aws.String("prod")}}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		vm.TerminateInstances(context.Background(), &ec2.TerminateInstancesInput{InstanceIds: []string{*run.Instances[0].InstanceId}})
	})

	for _, kind := range []string{KindDatabase, KindCache, KindSecret, KindServer} {
		src, err := newSource(AWS, kind, "AKIAEXAMPLE:secret")
		if err != nil {
			t.Fatal(err)
		}
		d, err := src.discover(ctx)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		var got *Found
		for i := range d.Items {
			if d.Items[i].Name == name {
				got = &d.Items[i]
			}
		}
		if got == nil || got.Region != region || got.Tags["env"] != "prod" {
			t.Errorf("%s: %+v (warnings: %s %s)", kind, got, d.RegionsError, d.TagsError)
			continue
		}
		for _, v := range got.Details {
			if strings.Contains(v, "hunter2") || strings.Contains(v, "not-a-real-password") {
				t.Errorf("%s: a secret value was read: %v", kind, got.Details)
			}
		}
		t.Logf("%s: %v", kind, got.Details)
	}
}

func TestHetznerServerImportOnlySendsGETs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/servers" {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		if r.URL.Query().Get("page") == "1" {
			w.Write([]byte(`{"servers":[{"id":7,"name":"web-1","status":"running","labels":{"env":"prod"},"server_type":{"name":"cx22"},"location":{"name":"fsn1"},"public_net":{"ipv4":{"ip":"203.0.113.7"}}}],"meta":{"pagination":{"next_page":2}}}`))
			return
		}
		w.Write([]byte(`{"servers":[{"id":8,"name":"web-2","status":"off","datacenter":{"location":{"name":"nbg1"}}}],"meta":{"pagination":{"next_page":null}}}`))
	}))
	defer srv.Close()
	t.Setenv("MINIKLOUD_HETZNER_API", srv.URL)
	src, err := newSource(Hetzner, KindServer, "token")
	if err != nil {
		t.Fatal(err)
	}
	d, err := src.discover(context.Background())
	if err != nil || len(d.Items) != 2 {
		t.Fatalf("%+v %v", d, err)
	}
	if a := d.Items[0]; a.ID != "7" || a.Region != "fsn1" || a.Tags["env"] != "prod" || a.Details["public_ip"] != "203.0.113.7" {
		t.Errorf("web-1: %+v", a)
	}
	if b := d.Items[1]; b.Region != "nbg1" || b.Details["state"] != "off" {
		t.Errorf("web-2: %+v", b)
	}
}

// A stand-in for EKS and for the Kubernetes API of one cluster in it.
func TestEKSImportReadsNodesAppsAndLogs(t *testing.T) {
	var allow atomic.Bool
	allow.Store(true)
	kube := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("the cluster was sent %s %s", r.Method, r.URL)
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer k8s-aws-v1."))
		if err != nil || !strings.Contains(string(raw), "GetCallerIdentity") || !strings.Contains(strings.ToLower(string(raw)), "x-k8s-aws-id") {
			t.Errorf("not an EKS token: %q %v", raw, err)
		}
		if !allow.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		answers := map[string]string{
			"/api/v1/nodes": `{"items":[{"metadata":{"name":"ip-10-0-1-5","labels":{"node.kubernetes.io/instance-type":"m5.large","eks.amazonaws.com/nodegroup":"general"}},
				"status":{"capacity":{"cpu":"2","memory":"8388608Ki"},"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.1.5"}],"nodeInfo":{"kubeletVersion":"v1.31.2"}}}]}`,
			"/apis/apps/v1/deployments": `{"items":[
				{"metadata":{"name":"shop-web","namespace":"prod","labels":{"app.kubernetes.io/instance":"shop"}},"spec":{"replicas":2,"template":{"spec":{"containers":[{"image":"shop:1"}]}}},"status":{"readyReplicas":2}},
				{"metadata":{"name":"shop-worker","namespace":"prod","labels":{"app.kubernetes.io/instance":"shop"}},"spec":{"replicas":1},"status":{}}]}`,
			"/apis/apps/v1/statefulsets": `{"items":[]}`,
			"/apis/apps/v1/daemonsets":   `{"items":[]}`,
			"/api/v1/pods": `{"items":[{"metadata":{"name":"shop-web-abc12-x1","namespace":"prod","labels":{"pod-template-hash":"abc12"},"ownerReferences":[{"kind":"ReplicaSet","name":"shop-web-abc12"}]},
				"spec":{"nodeName":"ip-10-0-1-5","containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"restartCount":3}]}}]}`,
			"/api/v1/namespaces/prod/pods/shop-web-abc12-x1/log": "listening on :3000",
		}
		body, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(body))
	}))
	defer kube.Close()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: kube.Certificate().Raw}))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/clusters":
			w.Write([]byte(`{"clusters":["acme-prod"]}`))
		case "/clusters/acme-prod":
			json.NewEncoder(w).Encode(map[string]any{"cluster": map[string]any{"name": "acme-prod", "version": "1.31", "status": "ACTIVE",
				"endpoint": kube.URL, "certificateAuthority": map[string]string{"data": ca}, "tags": map[string]string{"env": "prod"}}})
		default: // DescribeRegions: refused, so the default regions are used
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer api.Close()
	t.Setenv("MINIKLOUD_AWS_ENDPOINT", api.URL)

	p, _, st, _, acct := newProvisioner(t, &fakeProvider{})
	ctx := context.Background()
	cfg, err := importConfig("AKIAEXAMPLE:secret")
	if err != nil {
		t.Fatal(err)
	}
	src := newEKSSource(cfg)
	p.sources = func(string, string, string) (source, error) { return src, nil }

	if _, err := p.Import(ctx, acct.ID, KindCluster, []string{"eu-west-1/acme-prod"}); err != nil {
		t.Fatal(err)
	}
	all, _ := st.CloudImports(ctx, KindCluster)
	if len(all) != 1 || all[0].Status != store.ImportOK || all[0].Details["version"] != "1.31" || len(all[0].Nodes) != 1 {
		t.Fatalf("imported: %+v", all)
	}
	want := store.ImportNode{Name: "ip-10-0-1-5", Ready: true, Version: "v1.31.2", InstanceType: "m5.large", Group: "general", IP: "10.0.1.5", CPU: "2", Memory: "8.0 GiB"}
	if all[0].Nodes[0] != want {
		t.Fatalf("node: %+v", all[0].Nodes[0])
	}

	apps, err := p.ClusterApps(ctx, all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].Name != "shop" || len(apps[0].Workloads) != 2 || len(apps[0].Pods) != 1 || apps[0].Pods[0].Restarts != 3 {
		t.Fatalf("apps: %+v", apps)
	}
	if logs, err := p.ClusterLogs(ctx, all[0].ID, "prod", "shop-web-abc12-x1", "web"); err != nil || logs != "listening on :3000" {
		t.Fatalf("logs: %q %v", logs, err)
	}
	if _, err := p.ClusterLogs(ctx, all[0].ID, "../../secrets", "x", "web"); err == nil {
		t.Fatal("a path was accepted as a namespace")
	}

	// Without access to the cluster it says what to do, and keeps the nodes last seen.
	allow.Store(false)
	if err := p.RefreshImports(ctx, KindCluster); err != nil {
		t.Fatal(err)
	}
	all, _ = st.CloudImports(ctx, KindCluster)
	if all[0].Status != store.ImportError || !strings.Contains(all[0].Message, "AmazonEKSAdminViewPolicy") || len(all[0].Nodes) != 1 {
		t.Fatalf("without access: %+v", all[0])
	}
}
