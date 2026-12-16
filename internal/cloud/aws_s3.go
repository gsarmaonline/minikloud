package cloud

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// s3Source imports S3 buckets.
type s3Source struct{ cfg aws.Config }

func newS3Source(cfg aws.Config) *s3Source { return &s3Source{cfg: cfg} }

func (s *s3Source) s3(region string) *s3.Client {
	if region == "" {
		region = "us-east-1"
	}
	return s3.NewFromConfig(s.cfg, func(o *s3.Options) {
		o.Region = region
		o.UsePathStyle = s.cfg.BaseEndpoint != nil
	})
}

func (s *s3Source) discover(ctx context.Context) (Discovery, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var d Discovery
	pages := s3.NewListBucketsPaginator(s.s3(""), &s3.ListBucketsInput{MaxBuckets: aws.Int32(1000)})
	for pages.HasMorePages() {
		out, err := pages.NextPage(ctx)
		if err != nil {
			return Discovery{}, wrap(err)
		}
		for _, b := range out.Buckets {
			name := aws.ToString(b.Name)
			region := aws.ToString(b.BucketRegion)
			if region == "" {
				region = s.locate(ctx, name)
			}
			d.Items = append(d.Items, Found{ID: name, Name: name, Region: region, Tags: map[string]string{}})
		}
	}

	// Tags are asked for bucket by bucket, a few at a time.
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i := range d.Items {
		f := &d.Items[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			tags, err := s.tags(ctx, *f)
			if err != nil {
				mu.Lock()
				d.TagsError = "some tags could not be read: " + wrap(err).Error() + ". The IAM user needs s3:GetBucketTagging to filter by tag"
				mu.Unlock()
				return
			}
			f.Tags = tags
		}()
	}
	wg.Wait()
	return d, nil
}

func (s *s3Source) tags(ctx context.Context, f Found) (map[string]string, error) {
	out, err := s.s3(f.Region).GetBucketTagging(ctx, &s3.GetBucketTaggingInput{Bucket: &f.ID})
	var api smithy.APIError
	if errors.As(err, &api) && api.ErrorCode() == "NoSuchTagSet" {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, t := range out.TagSet {
		m[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return m, nil
}

// locate asks where a bucket is, for an answer of ListBuckets that does not
// say. Empty when it cannot be told.
func (s *s3Source) locate(ctx context.Context, bucket string) string {
	out, err := s.s3("").GetBucketLocation(ctx, &s3.GetBucketLocationInput{Bucket: &bucket})
	if err != nil {
		return ""
	}
	switch out.LocationConstraint {
	case "":
		return "us-east-1" // S3's way of saying it
	case "EU":
		return "eu-west-1"
	}
	return string(out.LocationConstraint)
}

// Whether a bucket can be read by the public, as far as the bucket itself says.
const (
	accessBlocked    = "blocked"     // all public access is blocked on the bucket
	accessPublic     = "public"      // its policy makes it public
	accessNotBlocked = "not blocked" // nothing on the bucket prevents making it public
	accessUnknown    = "unknown"     // the key may not look
)

func (s *s3Source) details(ctx context.Context, f Found) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c := s.s3(f.Region)
	access := accessUnknown
	block, err := c.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: &f.ID})
	var api smithy.APIError
	switch {
	case err == nil:
		access = accessNotBlocked
		if b := block.PublicAccessBlockConfiguration; b != nil && aws.ToBool(b.BlockPublicAcls) && aws.ToBool(b.IgnorePublicAcls) && aws.ToBool(b.BlockPublicPolicy) && aws.ToBool(b.RestrictPublicBuckets) {
			access = accessBlocked
		}
	case errors.As(err, &api) && api.ErrorCode() == "NoSuchPublicAccessBlockConfiguration":
		access = accessNotBlocked
	}
	if access != accessBlocked {
		if st, err := c.GetBucketPolicyStatus(ctx, &s3.GetBucketPolicyStatusInput{Bucket: &f.ID}); err == nil && st.PolicyStatus != nil && aws.ToBool(st.PolicyStatus.IsPublic) {
			access = accessPublic
		}
	}
	return map[string]string{"public_access": access}, nil
}
