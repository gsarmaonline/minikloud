package deploy

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"minikloud/internal/store"
)

// Offsite is an S3-compatible bucket that backups are copied to. It is the
// setting of a cluster, shared by its apps; each attachment writes under
// <prefix>/<app>/<attachment>/.
type Offsite struct {
	// Endpoint is empty for AWS S3, or the https URL of another provider.
	Endpoint        string `json:"endpoint,omitempty"`
	Region          string `json:"region,omitempty"`
	Bucket          string `json:"bucket"`
	Prefix          string `json:"prefix,omitempty"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
}

// OffsiteView is an Offsite without its secret.
type OffsiteView struct {
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix"`
	AccessKeyID string `json:"access_key_id"`
}

var (
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	keyIDRe  = regexp.MustCompile(`^[A-Za-z0-9+/=_.-]{1,128}$`)
	secretRe = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
)

// Validate checks every field. The values end up in shell scripts and in
// rclone's settings, so what they may contain is narrow.
func (o Offsite) Validate() error {
	if o.Endpoint != "" {
		u, err := url.Parse(o.Endpoint)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") || strings.ContainsAny(o.Endpoint, " '\"`$\\;") {
			return invalid("the endpoint must be an address such as https://s3.example.com, without a path")
		}
	}
	if o.Region != "" && !regionRe.MatchString(o.Region) {
		return invalid("the region may have lowercase letters, digits and hyphens")
	}
	if o.Endpoint == "" && o.Region == "" {
		return invalid("enter a region for AWS S3, or an endpoint for another provider")
	}
	if !bucketRe.MatchString(o.Bucket) {
		return invalid("the bucket name is not valid: 3 to 63 lowercase letters, digits, dots and hyphens")
	}
	if o.Prefix != "" && (!prefixRe.MatchString(o.Prefix) || strings.Contains(o.Prefix, "..")) {
		return invalid("the folder may have letters, digits, dots, hyphens and underscores, separated by slashes")
	}
	if !keyIDRe.MatchString(o.AccessKeyID) {
		return invalid("the access key id is not valid")
	}
	if !secretRe.MatchString(o.SecretAccessKey) {
		return invalid("enter the secret access key")
	}
	return nil
}

// path is where an attachment's backups are, below the remote.
func (o Offsite) path(app, attachment string) string {
	p := app + "/" + attachment
	if o.Prefix != "" {
		p = o.Prefix + "/" + p
	}
	return "offsite:" + o.Bucket + "/" + p
}

// env is the rclone settings, as the variables rclone reads for a remote
// named "offsite".
func (o Offsite) env() map[string]string {
	env := map[string]string{
		"RCLONE_CONFIG_OFFSITE_TYPE":              "s3",
		"RCLONE_CONFIG_OFFSITE_PROVIDER":          "Other",
		"RCLONE_CONFIG_OFFSITE_ACCESS_KEY_ID":     o.AccessKeyID,
		"RCLONE_CONFIG_OFFSITE_SECRET_ACCESS_KEY": o.SecretAccessKey,
		// A wrong endpoint or key should end the job with an error within a
		// minute or two, not retry for most of an hour.
		"RCLONE_CONTIMEOUT":        "20s",
		"RCLONE_TIMEOUT":           "60s",
		"RCLONE_RETRIES":           "2",
		"RCLONE_LOW_LEVEL_RETRIES": "2",
		"RCLONE_RETRIES_SLEEP":     "2s",
	}
	if o.Endpoint == "" {
		env["RCLONE_CONFIG_OFFSITE_PROVIDER"] = "AWS"
	} else {
		env["RCLONE_CONFIG_OFFSITE_ENDPOINT"] = o.Endpoint
	}
	if o.Region != "" {
		env["RCLONE_CONFIG_OFFSITE_REGION"] = o.Region
	}
	return env
}

func (o Offsite) view() OffsiteView {
	return OffsiteView{Enabled: true, Endpoint: o.Endpoint, Region: o.Region, Bucket: o.Bucket, Prefix: o.Prefix, AccessKeyID: o.AccessKeyID}
}

// offsiteOf opens the offsite target of a cluster; nil when it has none.
func (e *Engine) offsiteOf(c store.Cluster) (*Offsite, error) {
	if len(c.Offsite) == 0 {
		return nil, nil
	}
	plain, err := e.box.Open(c.Offsite)
	if err != nil {
		return nil, err
	}
	var o Offsite
	if err := json.Unmarshal(plain, &o); err != nil {
		return nil, err
	}
	return &o, nil
}

// Offsite returns the offsite backup target of a cluster, without its secret.
func (e *Engine) Offsite(ctx context.Context, clusterID int64) (OffsiteView, error) {
	c, err := e.store.Cluster(ctx, clusterID)
	if err != nil {
		return OffsiteView{}, err
	}
	o, err := e.offsiteOf(c)
	if err != nil || o == nil {
		return OffsiteView{}, err
	}
	return o.view(), nil
}

// SetOffsite sets the offsite backup target of a cluster. An empty secret
// keeps the one stored; an empty bucket removes the target.
func (e *Engine) SetOffsite(ctx context.Context, clusterID int64, in Offsite) (OffsiteView, error) {
	c, err := e.store.Cluster(ctx, clusterID)
	if err != nil {
		return OffsiteView{}, err
	}
	if in.Bucket == "" && in.Endpoint == "" && in.AccessKeyID == "" && in.SecretAccessKey == "" {
		return OffsiteView{}, e.store.SetClusterOffsite(ctx, clusterID, nil)
	}
	if in.SecretAccessKey == "" {
		old, err := e.offsiteOf(c)
		if err != nil {
			return OffsiteView{}, err
		}
		if old != nil {
			in.SecretAccessKey = old.SecretAccessKey
		}
	}
	if err := in.Validate(); err != nil {
		return OffsiteView{}, err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return OffsiteView{}, err
	}
	sealed, err := e.box.Seal(raw)
	if err != nil {
		return OffsiteView{}, err
	}
	if err := e.store.SetClusterOffsite(ctx, clusterID, sealed); err != nil {
		return OffsiteView{}, err
	}
	return in.view(), nil
}
