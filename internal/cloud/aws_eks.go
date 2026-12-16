package cloud

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"minikloud/internal/store"
)

// eksSource imports EKS clusters. An imported cluster is read-only: its
// Kubernetes API is only ever asked, with GET.
type eksSource struct{ regional }

func newEKSSource(cfg aws.Config) *eksSource {
	return &eksSource{regional{cfg: cfg, list: listEKS}}
}

func listEKS(ctx context.Context, cfg aws.Config) ([]Found, error, error) {
	c := eks.NewFromConfig(cfg)
	var out []Found
	pages := eks.NewListClustersPaginator(c, &eks.ListClustersInput{})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, name := range page.Clusters {
			d, err := c.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: &name})
			if err != nil {
				return nil, nil, err
			}
			f := Found{ID: cfg.Region + "/" + name, Name: name, Region: cfg.Region, Tags: map[string]string{}}
			if cl := d.Cluster; cl != nil {
				f.Details = facts("version", aws.ToString(cl.Version), "state", string(cl.Status), "endpoint", aws.ToString(cl.Endpoint))
				for k, v := range cl.Tags {
					f.Tags[k] = v
				}
			}
			out = append(out, f)
		}
	}
	return out, nil, nil
}

// kube connects to the Kubernetes API of a cluster, as the account's IAM user.
func (s *eksSource) kube(ctx context.Context, region, name string) (*kubeReader, error) {
	cfg := s.cfg.Copy()
	cfg.Region = region
	d, err := eks.NewFromConfig(cfg).DescribeCluster(ctx, &eks.DescribeClusterInput{Name: &name})
	if err != nil {
		return nil, wrap(err)
	}
	cl := d.Cluster
	if cl == nil || cl.Endpoint == nil || cl.CertificateAuthority == nil {
		return nil, invalid("the cluster has no endpoint yet")
	}
	ca, err := base64.StdEncoding.DecodeString(aws.ToString(cl.CertificateAuthority.Data))
	pool := x509.NewCertPool()
	if err != nil || !pool.AppendCertsFromPEM(ca) {
		return nil, invalid("the cluster's certificate could not be read")
	}
	if !strings.HasPrefix(*cl.Endpoint, "https://") {
		return nil, invalid("the cluster's endpoint is not https")
	}
	token, err := eksToken(ctx, cfg, name)
	if err != nil {
		return nil, err
	}
	return &kubeReader{base: strings.TrimSuffix(*cl.Endpoint, "/"), token: token, http: &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
		// The token is for this cluster and goes nowhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// eksToken is what `aws eks get-token` makes: a presigned question to STS about
// who the caller is, bound to the cluster's name. EKS asks it to learn who we are.
func eksToken(ctx context.Context, cfg aws.Config, cluster string) (string, error) {
	cfg = cfg.Copy()
	cfg.APIOptions = nil // signing sends nothing
	req, err := sts.NewPresignClient(sts.NewFromConfig(cfg)).PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{},
		func(o *sts.PresignOptions) {
			o.ClientOptions = append(o.ClientOptions, func(o *sts.Options) {
				o.APIOptions = append(o.APIOptions,
					smithyhttp.SetHeaderValue("x-k8s-aws-id", cluster),
					smithyhttp.SetHeaderValue("X-Amz-Expires", "60"))
			})
		})
	if err != nil {
		return "", err
	}
	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(req.URL)), nil
}

// kubeReader reads from a Kubernetes API. It has no way to do anything else.
type kubeReader struct {
	base  string
	token string
	http  *http.Client
}

func (k *kubeReader) get(ctx context.Context, path string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+k.token)
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, invalid("the cluster's API could not be reached from minikloud (if its endpoint is private, minikloud has to be in its network): %v", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, max))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, invalid("the cluster does not let this IAM user look inside it. Add an EKS access entry for the user with the policy AmazonEKSAdminViewPolicy")
	case resp.StatusCode != http.StatusOK:
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Message == "" {
			e.Message = resp.Status
		}
		return nil, invalid("the cluster answered: %s", e.Message)
	}
	return raw, nil
}

// list reads every item of a collection, page by page.
func kubeList[T any](ctx context.Context, k *kubeReader, path string) ([]T, error) {
	var all []T
	next := ""
	for {
		q := url.Values{"limit": {"500"}}
		if next != "" {
			q.Set("continue", next)
		}
		raw, err := k.get(ctx, path+"?"+q.Encode(), 64<<20)
		if err != nil {
			return nil, err
		}
		var page struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []T `json:"items"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if next = page.Metadata.Continue; next == "" {
			return all, nil
		}
	}
}

type kubeMeta struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	Labels          map[string]string `json:"labels"`
	OwnerReferences []struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"ownerReferences"`
}

func (k *kubeReader) nodes(ctx context.Context) ([]store.ImportNode, error) {
	list, err := kubeList[struct {
		Metadata kubeMeta `json:"metadata"`
		Status   struct {
			Capacity   map[string]string `json:"capacity"`
			Conditions []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"conditions"`
			Addresses []struct {
				Type    string `json:"type"`
				Address string `json:"address"`
			} `json:"addresses"`
			NodeInfo struct {
				KubeletVersion string `json:"kubeletVersion"`
			} `json:"nodeInfo"`
		} `json:"status"`
	}](ctx, k, "/api/v1/nodes")
	if err != nil {
		return nil, err
	}
	out := make([]store.ImportNode, 0, len(list))
	for _, n := range list {
		l := n.Metadata.Labels
		node := store.ImportNode{Name: n.Metadata.Name, Version: n.Status.NodeInfo.KubeletVersion,
			InstanceType: l["node.kubernetes.io/instance-type"], Zone: l["topology.kubernetes.io/zone"], Group: l["eks.amazonaws.com/nodegroup"],
			CPU: n.Status.Capacity["cpu"], Memory: kubeMemory(n.Status.Capacity["memory"])}
		for _, c := range n.Status.Conditions {
			if c.Type == "Ready" {
				node.Ready = c.Status == "True"
			}
		}
		for _, a := range n.Status.Addresses {
			if a.Type == "InternalIP" && node.IP == "" {
				node.IP = a.Address
			}
		}
		out = append(out, node)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// kubeMemory turns "16384000Ki" into "15.6 GiB".
func kubeMemory(q string) string {
	ki, err := strconv.ParseFloat(strings.TrimSuffix(q, "Ki"), 64)
	if err != nil || !strings.HasSuffix(q, "Ki") {
		return q
	}
	return fmt.Sprintf("%.1f GiB", ki/(1<<20))
}

// ClusterApp is what runs in an imported cluster under one name: the workloads
// that belong together, and their pods.
type ClusterApp struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Workloads []ClusterWorkload `json:"workloads"`
	Pods      []ClusterPod      `json:"pods"`
}

// ClusterWorkload is a Deployment, StatefulSet or DaemonSet.
type ClusterWorkload struct {
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Ready   int      `json:"ready"`
	Desired int      `json:"desired"`
	Images  []string `json:"images"`
}

// ClusterPod is a pod of an app.
type ClusterPod struct {
	Name       string   `json:"name"`
	Phase      string   `json:"phase"`
	Restarts   int      `json:"restarts"`
	Node       string   `json:"node"`
	Containers []string `json:"containers"`
}

// appName is what a workload is grouped under: its Helm release or instance
// if it says, else its app label, else its own name.
func appName(labels map[string]string, fallback string) string {
	for _, l := range []string{"app.kubernetes.io/instance", "app.kubernetes.io/name", "app", "k8s-app"} {
		if v := labels[l]; v != "" {
			return v
		}
	}
	return fallback
}

func (k *kubeReader) apps(ctx context.Context) ([]ClusterApp, error) {
	type workload struct {
		Metadata kubeMeta `json:"metadata"`
		Spec     struct {
			Replicas *int `json:"replicas"`
			Template struct {
				Spec struct {
					Containers []struct {
						Image string `json:"image"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
		Status struct {
			ReadyReplicas          int `json:"readyReplicas"`
			NumberReady            int `json:"numberReady"`
			DesiredNumberScheduled int `json:"desiredNumberScheduled"`
		} `json:"status"`
	}
	apps := map[[2]string]*ClusterApp{}
	at := func(ns, name string) *ClusterApp {
		key := [2]string{ns, name}
		if apps[key] == nil {
			apps[key] = &ClusterApp{Namespace: ns, Name: name, Workloads: []ClusterWorkload{}, Pods: []ClusterPod{}}
		}
		return apps[key]
	}
	owner := map[[3]string]string{} // namespace, kind, name of a workload -> its app
	for _, kind := range []struct{ kind, path string }{{"Deployment", "deployments"}, {"StatefulSet", "statefulsets"}, {"DaemonSet", "daemonsets"}} {
		list, err := kubeList[workload](ctx, k, "/apis/apps/v1/"+kind.path)
		if err != nil {
			return nil, err
		}
		for _, w := range list {
			name := appName(w.Metadata.Labels, w.Metadata.Name)
			owner[[3]string{w.Metadata.Namespace, kind.kind, w.Metadata.Name}] = name
			cw := ClusterWorkload{Kind: kind.kind, Name: w.Metadata.Name, Ready: w.Status.ReadyReplicas, Desired: 1, Images: []string{}}
			switch {
			case kind.kind == "DaemonSet":
				cw.Ready, cw.Desired = w.Status.NumberReady, w.Status.DesiredNumberScheduled
			case w.Spec.Replicas != nil:
				cw.Desired = *w.Spec.Replicas
			}
			for _, c := range w.Spec.Template.Spec.Containers {
				cw.Images = append(cw.Images, c.Image)
			}
			a := at(w.Metadata.Namespace, name)
			a.Workloads = append(a.Workloads, cw)
		}
	}
	pods, err := kubeList[struct {
		Metadata kubeMeta `json:"metadata"`
		Spec     struct {
			NodeName   string `json:"nodeName"`
			Containers []struct {
				Name string `json:"name"`
			} `json:"containers"`
		} `json:"spec"`
		Status struct {
			Phase             string `json:"phase"`
			ContainerStatuses []struct {
				RestartCount int `json:"restartCount"`
			} `json:"containerStatuses"`
		} `json:"status"`
	}](ctx, k, "/api/v1/pods")
	if err != nil {
		return nil, err
	}
	for _, p := range pods {
		name := appName(p.Metadata.Labels, p.Metadata.Name)
		for _, o := range p.Metadata.OwnerReferences {
			kind, on := o.Kind, o.Name
			if kind == "ReplicaSet" { // named after its Deployment and a hash
				if hash := p.Metadata.Labels["pod-template-hash"]; hash != "" {
					kind, on = "Deployment", strings.TrimSuffix(on, "-"+hash)
				}
			}
			if app, ok := owner[[3]string{p.Metadata.Namespace, kind, on}]; ok {
				name = app
			}
		}
		cp := ClusterPod{Name: p.Metadata.Name, Phase: p.Status.Phase, Node: p.Spec.NodeName, Containers: []string{}}
		for _, c := range p.Spec.Containers {
			cp.Containers = append(cp.Containers, c.Name)
		}
		for _, c := range p.Status.ContainerStatuses {
			cp.Restarts += c.RestartCount
		}
		a := at(p.Metadata.Namespace, name)
		a.Pods = append(a.Pods, cp)
	}
	out := make([]ClusterApp, 0, len(apps))
	for _, a := range apps {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

var kubeName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

func (k *kubeReader) logs(ctx context.Context, namespace, pod, container string) (string, error) {
	if !kubeName.MatchString(namespace) || !kubeName.MatchString(pod) || !kubeName.MatchString(container) {
		return "", invalid("that is not the name of a pod's container")
	}
	q := url.Values{"container": {container}, "tailLines": {"500"}, "timestamps": {"true"}}
	raw, err := k.get(ctx, "/api/v1/namespaces/"+namespace+"/pods/"+pod+"/log?"+q.Encode(), 2<<20)
	return string(raw), err
}

// cluster opens the Kubernetes API of an imported cluster.
func (p *Provisioner) cluster(ctx context.Context, importID int64) (*kubeReader, error) {
	c, err := p.store.CloudImport(ctx, importID)
	if err != nil {
		return nil, err
	}
	if c.Kind != KindCluster {
		return nil, store.ErrNotFound
	}
	src, err := p.source(ctx, c.AccountID, KindCluster)
	if err != nil {
		return nil, err
	}
	k, ok := src.(clusterSource)
	if !ok {
		return nil, errors.New("the source of clusters cannot connect to them")
	}
	return k.kube(ctx, c.Region, c.Name)
}

// ClusterApps lists what runs in an imported cluster, as it is now.
func (p *Provisioner) ClusterApps(ctx context.Context, importID int64) ([]ClusterApp, error) {
	k, err := p.cluster(ctx, importID)
	if err != nil {
		return nil, err
	}
	return k.apps(ctx)
}

// ClusterLogs is the end of the log of one container in an imported cluster.
func (p *Provisioner) ClusterLogs(ctx context.Context, importID int64, namespace, pod, container string) (string, error) {
	k, err := p.cluster(ctx, importID)
	if err != nil {
		return "", err
	}
	return k.logs(ctx, namespace, pod, container)
}

// clusterSource is a source of clusters that can be looked inside.
type clusterSource interface {
	kube(ctx context.Context, region, name string) (*kubeReader, error)
}
