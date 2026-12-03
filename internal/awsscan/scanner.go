// Package awsscan discovers resources in an AWS account across all enabled
// regions using per-service SDK collectors.
package awsscan

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"golang.org/x/sync/errgroup"

	"minikloud/internal/inventory"
)

// defaultRegion is used for account-level calls (STS, DescribeRegions, S3
// ListBuckets) when no region is configured.
const defaultRegion = "us-east-1"

type Options struct {
	// Profile selects a shared config profile; empty uses the default chain.
	Profile string
	// RoleARN, if set, is assumed on top of the base credentials.
	RoleARN string
	// Regions limits the scan; empty means every region enabled for the account.
	Regions []string
	// Concurrency is the number of collector runs in flight.
	Concurrency int
}

// env is the context a collector runs in.
type env struct {
	partition string
	account   string
	region    string
}

type collectorFunc func(ctx context.Context, cfg aws.Config, e env) ([]inventory.Resource, error)

type collector struct {
	name string
	run  collectorFunc
}

var regionalCollectors = []collector{
	{"ec2", collectEC2},
	{"eks", collectEKS},
	{"rds", collectRDS},
	{"elasticache", collectElastiCache},
}

var globalCollectors = []collector{
	{"s3", collectS3},
}

type Scanner struct {
	opts Options
}

func New(opts Options) *Scanner {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 8
	}
	return &Scanner{opts: opts}
}

func (s *Scanner) loadConfig(ctx context.Context) (aws.Config, error) {
	var loadOpts []func(*config.LoadOptions) error
	if s.opts.Profile != "" {
		loadOpts = append(loadOpts, config.WithSharedConfigProfile(s.opts.Profile))
	}
	loadOpts = append(loadOpts, config.WithRetryMaxAttempts(8))
	cfg, err := config.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		return cfg, fmt.Errorf("load AWS config: %w", err)
	}
	if cfg.Region == "" {
		cfg.Region = defaultRegion
	}
	if s.opts.RoleARN != "" {
		provider := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), s.opts.RoleARN,
			func(o *stscreds.AssumeRoleOptions) { o.RoleSessionName = "minikloud" })
		cfg.Credentials = aws.NewCredentialsCache(provider)
	}
	return cfg, nil
}

// Identity returns the account ID and caller ARN for the configured credentials.
func (s *Scanner) Identity(ctx context.Context) (account, arn string, err error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return "", "", err
	}
	out, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", "", fmt.Errorf("get caller identity: %w", err)
	}
	return aws.ToString(out.Account), aws.ToString(out.Arn), nil
}

// Scan runs every collector in every region. Collector failures are reported
// in the result; an error is returned only when the scan cannot start.
func (s *Scanner) Scan(ctx context.Context) (inventory.ScanResult, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return inventory.ScanResult{}, err
	}
	ident, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return inventory.ScanResult{}, fmt.Errorf("get caller identity: %w", err)
	}
	base := env{
		partition: partitionOf(aws.ToString(ident.Arn)),
		account:   aws.ToString(ident.Account),
	}

	regions := s.opts.Regions
	if len(regions) == 0 {
		if regions, err = enabledRegions(ctx, cfg); err != nil {
			return inventory.ScanResult{}, err
		}
	}

	type task struct {
		c      collector
		region string // collector region: a real region or GlobalRegion
	}
	var tasks []task
	for _, c := range globalCollectors {
		tasks = append(tasks, task{c, inventory.GlobalRegion})
	}
	for _, r := range regions {
		for _, c := range regionalCollectors {
			tasks = append(tasks, task{c, r})
		}
	}

	var (
		mu     sync.Mutex
		result = inventory.ScanResult{AccountID: base.account}
	)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(s.opts.Concurrency)
	for _, t := range tasks {
		g.Go(func() error {
			e := base
			e.region = t.region
			rcfg := cfg.Copy()
			if t.region != inventory.GlobalRegion {
				rcfg.Region = t.region
			}
			resources, err := t.c.run(gctx, rcfg, e)

			mu.Lock()
			defer mu.Unlock()
			key := inventory.CollectorKey{Collector: t.c.name, Region: t.region}
			if err != nil {
				result.Errors = append(result.Errors, inventory.CollectorError{CollectorKey: key, Error: err.Error()})
				return nil
			}
			for i := range resources {
				r := &resources[i]
				r.AccountID = base.account
				r.Collector = t.c.name
				r.CollectorRegion = t.region
				if r.Region == "" {
					r.Region = t.region
				}
			}
			result.Resources = append(result.Resources, resources...)
			result.Succeeded = append(result.Succeeded, key)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}

	linkEKSNodes(result.Resources, base)
	if err := ctx.Err(); err != nil {
		return result, err
	}
	collectWorkloads(ctx, cfg, &result)
	if err := ctx.Err(); err != nil {
		return result, err
	}
	sortResult(&result)
	return result, nil
}

func enabledRegions(ctx context.Context, cfg aws.Config) ([]string, error) {
	out, err := ec2.NewFromConfig(cfg).DescribeRegions(ctx, &ec2.DescribeRegionsInput{})
	if err != nil {
		return nil, fmt.Errorf("describe regions: %w", err)
	}
	regions := make([]string, 0, len(out.Regions))
	for _, r := range out.Regions {
		regions = append(regions, aws.ToString(r.RegionName))
	}
	slices.Sort(regions)
	return regions, nil
}

// partitionOf extracts the partition ("aws", "aws-cn", ...) from an ARN.
func partitionOf(arn string) string {
	parts := strings.SplitN(arn, ":", 3)
	if len(parts) < 2 || parts[1] == "" {
		return "aws"
	}
	return parts[1]
}

func sortResult(r *inventory.ScanResult) {
	slices.SortFunc(r.Resources, func(a, b inventory.Resource) int { return strings.Compare(a.ARN, b.ARN) })
	cmpKey := func(a, b inventory.CollectorKey) int {
		if c := strings.Compare(a.Region, b.Region); c != 0 {
			return c
		}
		return strings.Compare(a.Collector, b.Collector)
	}
	slices.SortFunc(r.Succeeded, cmpKey)
	slices.SortFunc(r.Errors, func(a, b inventory.CollectorError) int { return cmpKey(a.CollectorKey, b.CollectorKey) })
}
