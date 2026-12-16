package cloud

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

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

	src, err := newS3Source("AKIAEXAMPLE:secret")
	if err != nil {
		t.Fatal(err)
	}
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
	if _, err := src.s3("us-east-1").DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &name}); err == nil || !strings.Contains(err.Error(), "importing only reads") {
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
