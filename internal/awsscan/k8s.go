package awsscan

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"golang.org/x/sync/errgroup"

	"minikloud/internal/inventory"
)

const (
	k8sCollector    = "k8s"
	eksTokenPrefix  = "k8s-aws-v1."
	eksClusterIDHdr = "x-k8s-aws-id"
)

// collectWorkloads lists namespaces and deployments for every cluster found
// in this scan. Each cluster is its own collector: a cluster that cannot be
// reached is recorded as an error and is not marked succeeded, so workloads
// stored from an earlier read of that cluster stay put.
func collectWorkloads(ctx context.Context, cfg aws.Config, result *inventory.ScanResult) {
	var clusters []inventory.Resource
	for _, r := range result.Resources {
		if r.Type == inventory.TypeEKSCluster {
			clusters = append(clusters, r)
		}
	}
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for _, cluster := range clusters {
		g.Go(func() error {
			resources, err := readCluster(gctx, cfg, cluster)
			key := inventory.CollectorKey{Collector: k8sCollector, Region: cluster.Region + "/" + cluster.Name}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				result.Errors = append(result.Errors, inventory.CollectorError{CollectorKey: key, Error: err.Error()})
				return nil
			}
			result.Resources = append(result.Resources, resources...)
			result.Succeeded = append(result.Succeeded, key)
			return nil
		})
	}
	_ = g.Wait()
}

type describedCluster struct {
	Endpoint             string
	CertificateAuthority struct {
		Data string
	}
}

func readCluster(ctx context.Context, cfg aws.Config, cluster inventory.Resource) ([]inventory.Resource, error) {
	var desc describedCluster
	if err := json.Unmarshal(cluster.Data, &desc); err != nil {
		return nil, fmt.Errorf("read cluster endpoint: %w", err)
	}
	if desc.Endpoint == "" || desc.CertificateAuthority.Data == "" {
		return nil, fmt.Errorf("cluster has no API endpoint")
	}
	ca, err := base64.StdEncoding.DecodeString(desc.CertificateAuthority.Data)
	if err != nil {
		return nil, fmt.Errorf("decode cluster CA: %w", err)
	}
	rcfg := cfg.Copy()
	rcfg.Region = cluster.Region
	client, err := kubeClient(ca)
	if err != nil {
		return nil, err
	}
	token := func(ctx context.Context) (string, error) {
		return eksToken(ctx, rcfg, cluster.Name)
	}
	namespaces, err := listItems(ctx, client, desc.Endpoint, "/api/v1/namespaces", token)
	if err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	deployments, err := listItems(ctx, client, desc.Endpoint, "/apis/apps/v1/deployments", token)
	if err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}
	return workloads(cluster, namespaces, deployments)
}

func kubeClient(caPEM []byte) (*http.Client, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("cluster CA is not a certificate")
	}
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
			DialContext:     (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
		},
	}, nil
}

// eksToken presigns GetCallerIdentity the way the cluster's authenticator expects.
func eksToken(ctx context.Context, cfg aws.Config, clusterName string) (string, error) {
	presigner := sts.NewPresignClient(sts.NewFromConfig(cfg))
	out, err := presigner.PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{}, func(o *sts.PresignOptions) {
		o.ClientOptions = append(o.ClientOptions, func(opts *sts.Options) {
			opts.APIOptions = append(opts.APIOptions,
				smithyhttp.SetHeaderValue(eksClusterIDHdr, clusterName),
				// The cluster authenticator rejects a presigned URL that does not
				// carry a short X-Amz-Expires, and the SDK does not add one itself.
				func(stack *middleware.Stack) error {
					return stack.Build.Add(middleware.BuildMiddlewareFunc("EKSTokenExpires", func(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (middleware.BuildOutput, middleware.Metadata, error) {
						req, ok := in.Request.(*smithyhttp.Request)
						if !ok {
							return next.HandleBuild(ctx, in)
						}
						q := req.URL.Query()
						q.Set("X-Amz-Expires", "60")
						req.URL.RawQuery = q.Encode()
						return next.HandleBuild(ctx, in)
					}), middleware.After)
				},
			)
		})
	})
	if err != nil {
		return "", fmt.Errorf("presign cluster token: %w", err)
	}
	return encodeEKSToken(out), nil
}

func encodeEKSToken(req *v4.PresignedHTTPRequest) string {
	return eksTokenPrefix + base64.RawURLEncoding.EncodeToString([]byte(req.URL))
}

type listPage struct {
	Metadata struct {
		Continue string `json:"continue"`
	} `json:"metadata"`
	Items []json.RawMessage `json:"items"`
}

func listItems(ctx context.Context, client *http.Client, endpoint, path string, token func(context.Context) (string, error)) ([]json.RawMessage, error) {
	var items []json.RawMessage
	cont := ""
	for {
		q := endpoint + path + "?limit=500"
		if cont != "" {
			q += "&continue=" + url.QueryEscape(cont)
		}
		tok, err := token(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, q, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: %s", res.Status, trimBody(body))
		}
		var page listPage
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("decode list: %w", err)
		}
		items = append(items, page.Items...)
		if page.Metadata.Continue == "" {
			return items, nil
		}
		cont = page.Metadata.Continue
	}
}

func trimBody(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 180 {
		s = s[:180]
	}
	return s
}

type nsDoc struct {
	Metadata struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	} `json:"metadata"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

type depDoc struct {
	Metadata struct {
		Name      string            `json:"name"`
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int32 `json:"replicas"`
		Template struct {
			Spec struct {
				Containers []struct {
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ReadyReplicas int32 `json:"readyReplicas"`
	} `json:"status"`
}

type deploymentData struct {
	Replicas int32    `json:"replicas"`
	Ready    int32    `json:"ready"`
	Images   []string `json:"images,omitempty"`
}

func workloads(cluster inventory.Resource, namespaces, deployments []json.RawMessage) ([]inventory.Resource, error) {
	key := cluster.Region + "/" + cluster.Name
	var out []inventory.Resource
	for _, raw := range namespaces {
		var ns nsDoc
		if err := json.Unmarshal(raw, &ns); err != nil {
			return nil, fmt.Errorf("decode namespace: %w", err)
		}
		if ns.Metadata.Name == "" {
			continue
		}
		phase := ns.Status.Phase
		if phase == "" {
			phase = "Active"
		}
		out = append(out, inventory.Resource{
			ARN: cluster.ARN + "/namespace/" + ns.Metadata.Name, AccountID: cluster.AccountID,
			Region: cluster.Region, Service: "k8s", Type: inventory.TypeK8sNamespace,
			ResourceID: cluster.Name + "/" + ns.Metadata.Name, Name: ns.Metadata.Name, State: phase,
			Tags: ns.Metadata.Labels, Collector: k8sCollector, CollectorRegion: key,
			Data:      mustJSON(map[string]string{"phase": phase}),
			Relations: []inventory.Relation{{Target: cluster.ARN, Kind: inventory.RelMemberOf}},
		})
	}
	for _, raw := range deployments {
		var dep depDoc
		if err := json.Unmarshal(raw, &dep); err != nil {
			return nil, fmt.Errorf("decode deployment: %w", err)
		}
		if dep.Metadata.Name == "" || dep.Metadata.Namespace == "" {
			continue
		}
		replicas := int32(1)
		if dep.Spec.Replicas != nil {
			replicas = *dep.Spec.Replicas
		}
		images := containerImages(dep)
		nsARN := cluster.ARN + "/namespace/" + dep.Metadata.Namespace
		out = append(out, inventory.Resource{
			ARN: nsARN + "/deployment/" + dep.Metadata.Name, AccountID: cluster.AccountID,
			Region: cluster.Region, Service: "k8s", Type: inventory.TypeK8sDeployment,
			ResourceID: cluster.Name + "/" + dep.Metadata.Namespace + "/" + dep.Metadata.Name,
			Name:       dep.Metadata.Name, State: fmt.Sprintf("%d/%d", dep.Status.ReadyReplicas, replicas),
			Tags: dep.Metadata.Labels, Collector: k8sCollector, CollectorRegion: key,
			Data:      mustJSON(deploymentData{Replicas: replicas, Ready: dep.Status.ReadyReplicas, Images: images}),
			Relations: []inventory.Relation{{Target: nsARN, Kind: inventory.RelMemberOf}},
		})
	}
	return out, nil
}

func containerImages(dep depDoc) []string {
	var images []string
	seen := map[string]bool{}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Image == "" || seen[c.Image] || len(images) == 8 {
			continue
		}
		seen[c.Image] = true
		images = append(images, c.Image)
	}
	return images
}
