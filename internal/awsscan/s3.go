package awsscan

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"minikloud/internal/inventory"
)

// collectS3 lists buckets once per account; ListBuckets is global and reports
// each bucket's region. Tags are not collected (one call per bucket).
func collectS3(ctx context.Context, cfg aws.Config, e env) ([]inventory.Resource, error) {
	client := s3.NewFromConfig(cfg)
	var out []inventory.Resource

	pages := s3.NewListBucketsPaginator(client, &s3.ListBucketsInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list buckets: %w", err)
		}
		for _, b := range page.Buckets {
			name := aws.ToString(b.Name)
			out = append(out, inventory.Resource{
				ARN:     fmt.Sprintf("arn:%s:s3:::%s", e.partition, name),
				Region:  firstNonEmpty(aws.ToString(b.BucketRegion), inventory.GlobalRegion),
				Service: "s3", Type: inventory.TypeBucket,
				ResourceID: name, Name: name, State: "available", Data: mustJSON(b),
			})
		}
	}
	return out, nil
}
