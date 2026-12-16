package cloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/smithy-go/middleware"
)

// importCalls is every call to AWS that importing may make. It is a list of
// names and not a rule about them: plenty of calls that start with Get or
// Describe should never be made here, GetSecretValue first among them.
var importCalls = map[string]bool{
	// S3
	"ListBuckets": true, "GetBucketLocation": true, "GetBucketTagging": true,
	"GetPublicAccessBlock": true, "GetBucketPolicyStatus": true,
	// EC2
	"DescribeRegions": true, "DescribeInstances": true,
	// RDS
	"DescribeDBInstances": true,
	// ElastiCache
	"DescribeCacheClusters": true, "ListTagsForResource": true,
	// Secrets Manager: names and dates, never values
	"ListSecrets": true,
	// EKS
	"ListClusters": true, "DescribeCluster": true,
}

// onlyReads stops any AWS call that is not in importCalls before it is sent,
// whatever the key allows and whether or not the account is marked read-only.
func onlyReads(stack *middleware.Stack) error {
	return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("minikloudOnlyReads",
		func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
			if op := awsmiddleware.GetOperationName(ctx); !importCalls[op] {
				return middleware.InitializeOutput{}, middleware.Metadata{}, fmt.Errorf("refusing to call %s: it is not one of the calls importing makes, which only read", op)
			}
			return next.HandleInitialize(ctx, in)
		}), middleware.After)
}

func importConfig(token string) (cfg aws.Config, err error) {
	id, secret, ok := strings.Cut(token, ":")
	if !ok || id == "" || secret == "" {
		return cfg, errors.New(`the AWS token is "ACCESS_KEY_ID:SECRET_ACCESS_KEY" of an IAM user`)
	}
	cfg = aws.Config{
		Region:           "us-east-1",
		Credentials:      credentials.NewStaticCredentialsProvider(id, secret, ""),
		RetryMaxAttempts: 3,
		APIOptions:       []func(*middleware.Stack) error{onlyReads},
	}
	if e := os.Getenv("MINIKLOUD_AWS_ENDPOINT"); e != "" {
		cfg.BaseEndpoint = aws.String(e)
	}
	return cfg, nil
}

// The regions every AWS account has without opting in, for a key that may not
// ask EC2 which regions there are.
var defaultRegions = []string{
	"ap-northeast-1", "ap-northeast-2", "ap-northeast-3", "ap-south-1", "ap-southeast-1", "ap-southeast-2",
	"ca-central-1", "eu-central-1", "eu-north-1", "eu-west-1", "eu-west-2", "eu-west-3",
	"sa-east-1", "us-east-1", "us-east-2", "us-west-1", "us-west-2",
}

// regional is a source of things that AWS lists one region at a time.
type regional struct {
	cfg  aws.Config
	list func(ctx context.Context, cfg aws.Config) (items []Found, tagsErr error, err error)
}

func (r *regional) regions(ctx context.Context) []string {
	out, err := ec2.NewFromConfig(r.cfg).DescribeRegions(ctx, &ec2.DescribeRegionsInput{})
	if err != nil || len(out.Regions) == 0 {
		return defaultRegions
	}
	var names []string
	for _, x := range out.Regions {
		names = append(names, aws.ToString(x.RegionName))
	}
	return names
}

func (r *regional) discover(ctx context.Context) (Discovery, error) {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	d := Discovery{Scanned: map[string]bool{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed []string
	var firstErr error
	sem := make(chan struct{}, 8)
	for _, region := range r.regions(ctx) {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			cfg := r.cfg.Copy()
			cfg.Region = region
			items, tagsErr, err := r.list(ctx, cfg)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = append(failed, region)
				if firstErr == nil {
					firstErr = wrap(err)
				}
				return
			}
			if tagsErr != nil {
				d.TagsError = "some tags could not be read: " + wrap(tagsErr).Error()
			}
			d.Scanned[region] = true
			d.Items = append(d.Items, items...)
		}()
	}
	wg.Wait()
	if len(d.Scanned) == 0 {
		if firstErr == nil {
			firstErr = errors.New("no region could be looked at")
		}
		return Discovery{}, firstErr
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		d.RegionsError = fmt.Sprintf("could not look in %s: %v", strings.Join(failed, ", "), firstErr)
	}
	return d, nil
}

// details are all known from listing.
func (r *regional) details(_ context.Context, f Found) (map[string]string, error) {
	return f.Details, nil
}

// facts builds a details map, leaving out what is empty.
func facts(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] != "" {
			m[kv[i]] = kv[i+1]
		}
	}
	return m
}

func yesNo(b *bool) string {
	switch {
	case b == nil:
		return ""
	case *b:
		return "yes"
	}
	return "no"
}

func listInstances(ctx context.Context, cfg aws.Config) ([]Found, error, error) {
	var out []Found
	pages := ec2.NewDescribeInstancesPaginator(ec2.NewFromConfig(cfg), &ec2.DescribeInstancesInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, res := range page.Reservations {
			for _, i := range res.Instances {
				state := ""
				if i.State != nil {
					state = string(i.State.Name)
				}
				if state == "terminated" {
					continue
				}
				id := aws.ToString(i.InstanceId)
				f := Found{ID: cfg.Region + "/" + id, Name: id, Region: cfg.Region, Tags: map[string]string{},
					Details: facts("type", string(i.InstanceType), "state", state, "public_ip", aws.ToString(i.PublicIpAddress), "private_ip", aws.ToString(i.PrivateIpAddress))}
				for _, t := range i.Tags {
					f.Tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
				}
				if n := f.Tags["Name"]; n != "" {
					f.Name = n
				}
				out = append(out, f)
			}
		}
	}
	return out, nil, nil
}

func listDatabases(ctx context.Context, cfg aws.Config) ([]Found, error, error) {
	var out []Found
	pages := rds.NewDescribeDBInstancesPaginator(rds.NewFromConfig(cfg), &rds.DescribeDBInstancesInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, db := range page.DBInstances {
			id := aws.ToString(db.DBInstanceIdentifier)
			endpoint := ""
			if e := db.Endpoint; e != nil && e.Address != nil {
				endpoint = *e.Address
				if e.Port != nil {
					endpoint += ":" + strconv.Itoa(int(*e.Port))
				}
			}
			backups := ""
			if n := db.BackupRetentionPeriod; n != nil {
				if backups = "off"; *n > 0 {
					backups = fmt.Sprintf("kept %d days", *n)
				}
			}
			f := Found{ID: cfg.Region + "/" + id, Name: id, Region: cfg.Region, Tags: map[string]string{},
				Details: facts("engine", strings.TrimSpace(aws.ToString(db.Engine)+" "+aws.ToString(db.EngineVersion)),
					"size", aws.ToString(db.DBInstanceClass), "state", aws.ToString(db.DBInstanceStatus), "endpoint", endpoint,
					"backups", backups, "publicly_accessible", yesNo(db.PubliclyAccessible))}
			for _, t := range db.TagList {
				f.Tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
			}
			out = append(out, f)
		}
	}
	return out, nil, nil
}

func listCaches(ctx context.Context, cfg aws.Config) ([]Found, error, error) {
	c := elasticache.NewFromConfig(cfg)
	var out []Found
	var tagsErr error
	seen := map[string]bool{}
	pages := elasticache.NewDescribeCacheClustersPaginator(c, &elasticache.DescribeCacheClustersInput{ShowCacheNodeInfo: aws.Bool(true)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, cc := range page.CacheClusters {
			// The members of a replication group are one cache to whoever made it.
			name := aws.ToString(cc.ReplicationGroupId)
			if name == "" {
				name = aws.ToString(cc.CacheClusterId)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			f := Found{ID: cfg.Region + "/" + name, Name: name, Region: cfg.Region, Tags: map[string]string{},
				Details: facts("engine", strings.TrimSpace(aws.ToString(cc.Engine)+" "+aws.ToString(cc.EngineVersion)),
					"size", aws.ToString(cc.CacheNodeType), "state", aws.ToString(cc.CacheClusterStatus), "endpoint", cacheEndpoint(cc))}
			if cc.ARN != nil {
				tags, err := c.ListTagsForResource(ctx, &elasticache.ListTagsForResourceInput{ResourceName: cc.ARN})
				if err != nil {
					tagsErr = err
				} else {
					for _, t := range tags.TagList {
						f.Tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
					}
				}
			}
			out = append(out, f)
		}
	}
	return out, tagsErr, nil
}

func cacheEndpoint(cc ectypes.CacheCluster) string {
	e := cc.ConfigurationEndpoint
	if e == nil && len(cc.CacheNodes) > 0 {
		e = cc.CacheNodes[0].Endpoint
	}
	if e == nil || e.Address == nil {
		return ""
	}
	if e.Port == nil {
		return *e.Address
	}
	return *e.Address + ":" + strconv.Itoa(int(*e.Port))
}

// listSecrets lists what secrets there are. Their values are never asked for.
func listSecrets(ctx context.Context, cfg aws.Config) ([]Found, error, error) {
	var out []Found
	pages := secretsmanager.NewListSecretsPaginator(secretsmanager.NewFromConfig(cfg), &secretsmanager.ListSecretsInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, s := range page.SecretList {
			changed := ""
			if s.LastChangedDate != nil {
				changed = s.LastChangedDate.UTC().Format("2 Jan 2006")
			}
			f := Found{ID: aws.ToString(s.ARN), Name: aws.ToString(s.Name), Region: cfg.Region, Tags: map[string]string{},
				Details: facts("description", aws.ToString(s.Description), "changed", changed, "rotation", yesNo(s.RotationEnabled))}
			for _, t := range s.Tags {
				f.Tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
			}
			out = append(out, f)
		}
	}
	return out, nil, nil
}
