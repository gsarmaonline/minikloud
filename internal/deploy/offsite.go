package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	// Encrypt encrypts backups, and the names of the files, before they leave
	// the cluster, with rclone's crypt. Whoever has the bucket cannot read
	// them, and neither can you without EncryptionPassword: keep it elsewhere
	// too, because it is the only way back to the data.
	Encrypt            bool   `json:"encrypt,omitempty"`
	EncryptionPassword string `json:"encryption_password,omitempty"`
}

// OffsiteView is an Offsite without its secret.
type OffsiteView struct {
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix"`
	AccessKeyID string `json:"access_key_id"`
	Encrypt     bool   `json:"encrypt"`
}

var (
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	keyIDRe  = regexp.MustCompile(`^[A-Za-z0-9+/=_.-]{1,128}$`)
	secretRe = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
	// A long passphrase may have spaces; control characters would not survive
	// the environment.
	passphraseRe = regexp.MustCompile(`^[\x20-\x7e]{12,256}$`)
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
	if o.Encrypt && !passphraseRe.MatchString(o.EncryptionPassword) {
		return invalid("the encryption password needs 12 to 256 printable characters")
	}
	return nil
}

// path is where an attachment's backups are, below the remote.
func (o Offsite) path(app, attachment string) string {
	p := app + "/" + attachment
	if o.Prefix != "" {
		p = o.Prefix + "/" + p
	}
	if o.Encrypt {
		// The crypted remote already points at the bucket and folder.
		return cryptRemote + ":" + app + "/" + attachment
	}
	return "offsite:" + o.Bucket + "/" + p
}

// cryptRemote is the name of the rclone remote that encrypts what it writes to
// the offsite remote.
const cryptRemote = "crypted"

// root is the bucket and folder that the backups of every app are under.
func (o Offsite) root() string {
	if o.Prefix != "" {
		return "offsite:" + o.Bucket + "/" + o.Prefix
	}
	return "offsite:" + o.Bucket
}

// env is the rclone settings, as the variables rclone reads for a remote
// named "offsite".
func (o Offsite) env() (map[string]string, error) {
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
	if o.Encrypt {
		pass, err := obscure(o.EncryptionPassword)
		if err != nil {
			return nil, err
		}
		env["RCLONE_CONFIG_CRYPTED_TYPE"] = "crypt"
		env["RCLONE_CONFIG_CRYPTED_REMOTE"] = o.root()
		env["RCLONE_CONFIG_CRYPTED_PASSWORD"] = pass
		env["RCLONE_CONFIG_CRYPTED_FILENAME_ENCRYPTION"] = "standard"
		env["RCLONE_CONFIG_CRYPTED_DIRECTORY_NAME_ENCRYPTION"] = "true"
	}
	return env, nil
}

func (o Offsite) view() OffsiteView {
	return OffsiteView{Enabled: true, Endpoint: o.Endpoint, Region: o.Region, Bucket: o.Bucket, Prefix: o.Prefix, AccessKeyID: o.AccessKeyID, Encrypt: o.Encrypt}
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

// resolveOffsite validates a target as typed in the form. An empty secret
// takes the one stored for the cluster.
func (e *Engine) resolveOffsite(c store.Cluster, in Offsite) (Offsite, error) {
	if in.SecretAccessKey == "" {
		old, err := e.offsiteOf(c)
		if err != nil {
			return Offsite{}, err
		}
		if old != nil {
			in.SecretAccessKey = old.SecretAccessKey
		}
	}
	if in.Encrypt && in.EncryptionPassword == "" {
		old, err := e.offsiteOf(c)
		if err != nil {
			return Offsite{}, err
		}
		if old != nil {
			in.EncryptionPassword = old.EncryptionPassword
		}
	}
	if !in.Encrypt {
		in.EncryptionPassword = ""
	}
	return in, in.Validate()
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
	in, err = e.resolveOffsite(c, in)
	if err != nil {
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

// OffsiteTest is the result of trying a target.
type OffsiteTest struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

// TestOffsite writes a small file to the target and deletes it again, from a
// Job on the cluster, so it proves what a backup would do: the network path
// from the cluster, the endpoint, the bucket and the keys. The target is not
// stored. An empty secret takes the stored one.
func (e *Engine) TestOffsite(ctx context.Context, clusterID int64, in Offsite) (OffsiteTest, error) {
	c, err := e.store.Cluster(ctx, clusterID)
	if err != nil {
		return OffsiteTest{}, err
	}
	in, err = e.resolveOffsite(c, in)
	if err != nil {
		return OffsiteTest{}, err
	}
	script, err := offsiteTestScript(in)
	if err != nil {
		return OffsiteTest{}, err
	}
	var out bytes.Buffer
	err = e.runner.RunOnServer(ctx, c.ID, script, &out)
	text := strings.TrimSpace(out.String())
	if err != nil {
		if text == "" {
			return OffsiteTest{}, err
		}
		return OffsiteTest{OK: false, Output: text}, nil
	}
	return OffsiteTest{OK: true, Output: text}, nil
}

const offsiteTestNamespace = "default"

func offsiteTestScript(o Offsite) (string, error) {
	// With encryption the test goes through the crypted remote, so it proves
	// the password works, and the raw listing shows what the bucket holds.
	root := o.root()
	target := root
	if o.Encrypt {
		target = cryptRemote + ":"
	}
	env, err := o.env()
	if err != nil {
		return "", err
	}
	secret, err := encode(obj{"apiVersion": "v1", "kind": "Secret",
		"metadata":   obj{"name": offsiteSecret, "namespace": offsiteTestNamespace},
		"type":       "Opaque",
		"stringData": env})
	if err != nil {
		return "", err
	}
	job, err := encode(rcloneJob(offsiteTestNamespace, "minikloud-offsite-test", "", fmt.Sprintf(
		`set -eu
f=%[1]s%[3]s.minikloud-test-$(date +%%s)
echo "minikloud connection test" > /tmp/t
rclone copyto /tmp/t "$f" --s3-no-check-bucket
%[4]srclone deletefile "$f"
echo "OK: wrote and deleted a test file in %[2]s"
`, target, root, sep(o.Encrypt), rawList(o))))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`set -u
kq() { k3s kubectl -n %[1]s "$@"; }
cleanup() { kq delete job/minikloud-offsite-test secret/%[2]s --ignore-not-found --wait=false >/dev/null 2>&1 </dev/null || true; }
trap cleanup EXIT
cleanup
sleep 1
k3s kubectl apply -f - <<'EOF1'
%[3]s
---
%[4]s
EOF1
i=0
while [ $i -lt 90 ]; do
  ok=$(kq get job minikloud-offsite-test -o jsonpath='{.status.succeeded}' </dev/null 2>/dev/null || true)
  bad=$(kq get job minikloud-offsite-test -o jsonpath='{.status.failed}' </dev/null 2>/dev/null || true)
  [ -n "$ok" ] && break
  [ -n "$bad" ] && break
  i=$((i + 1)); sleep 2
done
kq logs job/minikloud-offsite-test </dev/null 2>&1 | grep -v 'Config file' | tail -n 20
[ -n "$ok" ] || { echo "error: the test did not succeed"; exit 1; }
`, offsiteTestNamespace, offsiteSecret, strings.TrimSpace(secret), strings.TrimSpace(job)), nil
}

// sep joins the test file name to its folder: the crypted remote's root
// already ends in a colon.
func sep(encrypted bool) string {
	if encrypted {
		return ""
	}
	return "/"
}

// rawList is a script line that shows the names the bucket holds, which with
// encryption are not the names the backups have.
func rawList(o Offsite) string {
	if !o.Encrypt {
		return ""
	}
	return fmt.Sprintf(`echo "Stored in the bucket as:"; rclone lsf --files-only %s | head -n 3
`, shellQuote(o.root()))
}
