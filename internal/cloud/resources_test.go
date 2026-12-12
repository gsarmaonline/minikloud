package cloud

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"minikloud/internal/secrets"
	"minikloud/internal/spec"
	"minikloud/internal/store"
	"minikloud/internal/tfstate"
)

func TestDestroyedReadsAPlan(t *testing.T) {
	plan := `{"resource_changes":[
	 {"address":"aws_db_instance.this","change":{"actions":["delete","create"]}},
	 {"address":"aws_s3_bucket.this","change":{"actions":["update"]}},
	 {"address":"aws_iam_user.app","change":{"actions":["delete"]}},
	 {"address":"aws_iam_user_policy.app","change":{"actions":["no-op"]}}]}`
	got := destroyed([]byte(plan))
	if strings.Join(got, ",") != "aws_db_instance.this,aws_iam_user.app" {
		t.Fatalf("%v", got)
	}
	if got := destroyed([]byte("not json")); len(got) != 1 {
		t.Fatalf("an unreadable plan must not pass as safe: %v", got)
	}
}

func TestModuleVarsConvertsTextToWhatTheModuleTakes(t *testing.T) {
	reg, err := modules()
	if err != nil {
		t.Fatal(err)
	}
	m, _ := reg.Get("aws/rds-postgres")
	v, err := moduleVars(m, "shop", "db", map[string]string{"region": "eu-west-1", "size": "large", "storage_gb": "50"}, []string{"203.0.113.1", "203.0.113.2"}, false)
	if err != nil {
		t.Fatal(err)
	}
	cidrs := v["allowed_cidrs"].([]string)
	if v["name"] != "shop-db" || v["size"] != "db.m6g.xlarge" || v["storage_gb"] != 50.0 || len(cidrs) != 2 || cidrs[0] != "203.0.113.1/32" {
		t.Fatalf("%v", v)
	}
	if _, ok := v["deletion_protection"]; ok {
		t.Fatal("deletion protection is only lifted to destroy")
	}
	// A size that is not a class is the provider's own name for one. Left out, it is small.
	if v, _ := moduleVars(m, "shop", "db", map[string]string{"region": "r", "size": "db.r6g.large"}, nil, true); v["size"] != "db.r6g.large" || v["deletion_protection"] != false {
		t.Fatalf("%v", v)
	}
	if v, _ := moduleVars(m, "shop", "db", map[string]string{"region": "r"}, nil, false); v["size"] != "db.t4g.micro" {
		t.Fatalf("%v", v)
	}
	if _, err := moduleVars(m, "shop", "db", nil, nil, false); err == nil || !strings.Contains(err.Error(), `needs variable "region"`) {
		t.Fatalf("%v", err)
	}
	if _, err := moduleVars(m, "shop", "db", map[string]string{"region": "r", "storage_gb": "lots"}, nil, false); err == nil {
		t.Fatal("a number")
	}
}

func motoGet(t *testing.T, url string) string {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func TestResourceS3AgainstMoto(t *testing.T) {
	endpoint := os.Getenv("MK_E2E_AWS_ENDPOINT")
	if endpoint == "" || os.Getenv("MK_E2E_TERRAFORM") == "" {
		t.Skip("set MK_E2E_TERRAFORM=1 and MK_E2E_AWS_ENDPOINT to run Terraform against moto")
	}
	bin, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("no terraform")
	}
	t.Setenv("MINIKLOUD_AWS_ENDPOINT", endpoint)
	t.Setenv("AWS_S3_USE_PATH_STYLE", "true")
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "mk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _ := secrets.New(make([]byte, 32))
	states := tfstate.New(st, box)
	p := NewProvisioner(st, &fakeNodes{st: st, checks: map[int64]int{}}, box)
	dir := os.Getenv("MK_E2E_TERRAFORM_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	p.WithTerraform(&Terraform{Bin: bin, Dir: dir, States: states})
	if _, err := p.AddAccount(ctx, "aws-prod", AWS, "AKIAEXAMPLE:secret"); err != nil {
		t.Fatal(err)
	}
	r := spec.Resource{Kind: "bucket", Account: "aws-prod", Vars: map[string]string{"region": "eu-west-1", "versioning": "true"}}
	var log strings.Builder

	got, err := p.ApplyResource(ctx, "shop", "uploads", r, nil, false, &log)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if got.Module != "aws/s3-bucket" || got.Outputs["bucket"].Value != "shop-uploads" || got.Outputs["bucket"].Secret {
		t.Fatalf("%+v", got)
	}
	if k := got.Outputs["secret_key"]; !k.Secret || len(k.Value) < 10 || got.Outputs["access_key_id"].Secret {
		t.Fatalf("secret key: %+v", k)
	}
	if strings.Contains(log.String(), got.Outputs["secret_key"].Value) {
		t.Fatal("the secret key is in the job log")
	}
	if !strings.Contains(motoGet(t, endpoint+"/"), "shop-uploads") {
		t.Fatal("the bucket is not in S3")
	}
	if s, err := states.Read(ctx, ResourceState("shop", "uploads")); err != nil || s == nil {
		t.Fatalf("state: %v", err)
	}

	// The same again is no change, and neither is a check.
	if lines, err := p.CheckResource(ctx, "shop", "uploads", r, nil); err != nil || len(lines) != 0 {
		t.Fatalf("check: %v %v", lines, err)
	}
	log.Reset()
	if _, err := p.ApplyResource(ctx, "shop", "uploads", r, nil, false, &log); err != nil || !strings.Contains(log.String(), "No changes") {
		t.Fatalf("%v\n%s", err, log.String())
	}

	// A bucket deleted outside minikloud is drift.
	req, _ := http.NewRequest("DELETE", endpoint+"/shop-uploads", nil)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode >= 300 {
		t.Fatalf("delete: %v %v", res, err)
	}
	lines, err := p.CheckResource(ctx, "shop", "uploads", r, nil)
	if err != nil || len(lines) == 0 {
		t.Fatalf("drift: %v %v", lines, err)
	}
	t.Log(lines)
	// Applying makes it again, and nothing was destroyed.
	if _, err := p.ApplyResource(ctx, "shop", "uploads", r, nil, false, io.Discard); err != nil {
		t.Fatal(err)
	}

	rec := store.AppResource{App: "shop", Name: "uploads", Kind: "bucket", Module: "aws/s3-bucket", Account: "aws-prod", State: ResourceState("shop", "uploads"), Vars: `{"region":"eu-west-1","versioning":"true"}`}
	files, err := p.ExportResource(ctx, rec, nil, "https://mk.example/api/tfstate/"+rec.State)
	if err != nil || files["main.tf"] == "" || !strings.Contains(files["terraform.tfvars.json"], `"shop-uploads"`) || !strings.Contains(files["backend.tf"], rec.State) {
		t.Fatalf("export: %v %v", files, err)
	}

	if err := p.DestroyResource(ctx, rec, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(motoGet(t, endpoint+"/"), "shop-uploads") {
		t.Fatal("the bucket is still there")
	}
	if s, _ := states.Read(ctx, rec.State); s != nil {
		t.Fatal("the state is kept")
	}
	_ = time.Now
}

func TestResourceRDSAgainstMoto(t *testing.T) {
	endpoint := os.Getenv("MK_E2E_AWS_ENDPOINT")
	if endpoint == "" || os.Getenv("MK_E2E_TERRAFORM") == "" {
		t.Skip("set MK_E2E_TERRAFORM=1 and MK_E2E_AWS_ENDPOINT to run Terraform against moto")
	}
	bin, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("no terraform")
	}
	t.Setenv("MINIKLOUD_AWS_ENDPOINT", endpoint)
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "mk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _ := secrets.New(make([]byte, 32))
	states := tfstate.New(st, box)
	p := NewProvisioner(st, &fakeNodes{st: st, checks: map[int64]int{}}, box)
	dir := os.Getenv("MK_E2E_TERRAFORM_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	p.WithTerraform(&Terraform{Bin: bin, Dir: dir, States: states})
	if _, err := p.AddAccount(ctx, "aws-prod", AWS, "AKIAEXAMPLE:secret"); err != nil {
		t.Fatal(err)
	}
	r := spec.Resource{Kind: "postgres", Account: "aws-prod", Vars: map[string]string{"region": "eu-west-1", "size": "medium"}}
	hosts := []string{"203.0.113.7"}

	var log strings.Builder
	got, err := p.ApplyResource(ctx, "shop", "db", r, hosts, false, &log)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	url := got.Outputs["url"]
	if got.Module != "aws/rds-postgres" || !url.Secret || !strings.HasPrefix(url.Value, "postgres://app:") || got.Outputs["host"].Secret || got.Outputs["port"].Value != "5432" {
		t.Fatalf("%+v", got)
	}
	if strings.Contains(log.String(), url.Value) {
		t.Fatal("the connection url is in the job log")
	}
	if !strings.Contains(log.String(), "db.t4g.large") || !strings.Contains(log.String(), "203.0.113.7/32") {
		t.Fatalf("medium and the node's address did not reach the module:\n%s", log.String())
	}

	rec := store.AppResource{App: "shop", Name: "db", Kind: "postgres", Module: "aws/rds-postgres", Account: "aws-prod", State: ResourceState("shop", "db"), Vars: `{"region":"eu-west-1","size":"medium"}`}
	if err := p.DestroyResource(ctx, rec, hosts, io.Discard); err != nil {
		t.Fatalf("destroy with deletion protection: %v", err)
	}
	if s, _ := states.Read(ctx, rec.State); s != nil {
		t.Fatal("the state is kept")
	}
}
