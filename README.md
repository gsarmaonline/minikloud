# minikloud

A graphical, drag-and-drop experience on top of AWS, focused on EKS and RDS.

The first milestone is a **cloud visualiser**: minikloud scans an AWS account
across every enabled region, stores what it finds in SQLite, and shows it as
an inventory table and a relationship graph. Scans run on a schedule and on
demand ("Scan now" in the header).

Scanned resource types:

| Service     | Types                                                   |
| ----------- | ------------------------------------------------------- |
| EC2         | VPCs, subnets, security groups, instances               |
| EKS         | clusters, managed node groups                           |
| Kubernetes  | namespaces and deployments inside each cluster          |
| RDS         | DB instances, DB clusters                               |
| ElastiCache | cache clusters, replication groups, serverless caches   |
| S3          | buckets (listed once per account)                       |

## Stack

- **Backend:** Go + [Gin](https://gin-gonic.com/) (`cmd/`, `internal/`)
- **Frontend:** Vite + React + TypeScript, [Mantine](https://mantine.dev/) UI,
  [React Flow](https://reactflow.dev/) canvas, TanStack Query, Zustand (`web/`)
- **Packaging:** the built SPA is embedded into the Go binary (`web/embed.go`)

## Requirements

- Go 1.26+
- Node 24+ and pnpm 11+

## Development

```sh
make dev     # Go API on :8080 + Vite on :5173 (open http://localhost:5173)
make test    # Go tests
make lint    # go vet + oxlint
```

## Production build

```sh
make build   # builds web/dist, then bin/minikloud with the SPA embedded
make run     # serves UI + API on :8080
```

## Configuration

| Variable                  | Default             | Description                                             |
| ------------------------- | ------------------- | ------------------------------------------------------- |
| `MINIKLOUD_ADDR`          | `:8080`             | Listen address                                          |
| `MINIKLOUD_MODE`          | `debug`             | Gin mode: `debug`, `release`                            |
| `MINIKLOUD_DB`            | `data/minikloud.db` | SQLite database path                                    |
| `MINIKLOUD_SCAN_INTERVAL` | `1h`                | Time between scheduled scans (Go duration); `0` = off   |
| `MINIKLOUD_AWS_PROFILE`   |                     | Shared config profile (else the default chain)          |
| `MINIKLOUD_AWS_ROLE_ARN`  |                     | Role to assume for scanning                             |
| `MINIKLOUD_AWS_REGIONS`   |                     | Comma-separated regions to scan (default: all enabled)  |

AWS credentials come from the standard SDK chain (env vars, `AWS_PROFILE`,
SSO, instance roles). Run `aws sso login` first if you use SSO.

### AWS permissions

The scanner is read-only. The `ReadOnlyAccess` managed policy is enough; the
minimal set is:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Resource": "*",
    "Action": [
      "sts:GetCallerIdentity",
      "ec2:DescribeRegions", "ec2:DescribeVpcs", "ec2:DescribeSubnets",
      "ec2:DescribeSecurityGroups", "ec2:DescribeInstances",
      "eks:ListClusters", "eks:DescribeCluster", "eks:ListNodegroups", "eks:DescribeNodegroup",
      "rds:DescribeDBInstances", "rds:DescribeDBClusters",
      "elasticache:DescribeCacheClusters", "elasticache:DescribeReplicationGroups",
      "elasticache:DescribeCacheSubnetGroups", "elasticache:DescribeServerlessCaches",
      "s3:ListAllMyBuckets"
    ]
  }]
}
```

Namespaces and deployments are not in that list. They are read from each
cluster's Kubernetes API with the same identity, so the caller also needs
permission to list them there. A cluster that is unreachable or denies the
call is recorded on the scan, and workloads stored from an earlier successful
read of that cluster are left as they were.

## How scanning works

- Each service has a collector that runs once per region (S3 runs once per
  account). Collectors run in parallel; one failing collector does not stop
  the others, and its error is recorded on the scan.
- Resources are upserted by ARN with `first_seen` / `last_seen`. A resource is
  marked deleted only when its collector **succeeded** in that region and no
  longer returned it, so a permissions error never wipes data.
- Relationships (instance → subnet → VPC, node group → cluster, DB → subnet,
  security-group usage, EKS worker instance → node group, namespace → cluster,
  deployment → namespace) are derived from the API responses and drawn in the
  graph view. Workloads are collected once per cluster, not once per region.
- Only one scan runs at a time. Scheduled scans continue from the last scan's
  start time, so restarting the server does not trigger an immediate rescan.

## Layout

```
cmd/minikloud/        entrypoint
internal/config/      env-based config
internal/inventory/   resource model shared by scanner, store, and API
internal/awsscan/     AWS SDK collectors (ec2, eks, rds, elasticache, s3)
internal/scan/        scan scheduler / on-demand runner
internal/store/       SQLite persistence (scans, resources, relationships)
internal/server/      Gin router, API handlers, SPA fallback
web/                  Vite app; web/dist is embedded at build time
```

## API

| Method | Path                         | Description                                    |
| ------ | ---------------------------- | ---------------------------------------------- |
| GET    | `/api/scans`                 | Recent scans and the running scan id           |
| POST   | `/api/scans`                 | Start a scan (409 if one is running)           |
| GET    | `/api/scans/:id`             | One scan                                       |
| GET    | `/api/resources`             | List; `region`, `type`, `q`, `deleted`, `limit`, `offset` |
| GET    | `/api/resources/detail?arn=` | One resource with raw data and relationships   |
| GET    | `/api/inventory/stats`       | Counts by type and region                      |
| GET    | `/api/inventory/graph`       | Nodes and edges; same filters as the list      |
