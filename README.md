# minikloud

An opinionated cloud PaaS.

## Stack

- **Backend:** Go (standard library `net/http`), entrypoint `cmd/minikloud`.
- **Frontend:** React + TypeScript SPA built with Vite, UI components from Mantine, data fetching with TanStack Query (`web/`).
- **Packaging:** the built SPA is embedded into the Go binary (`web/embed.go`), so production is a single binary.

## Layout

```
cmd/minikloud/      Go entrypoint (the server)
cmd/mk/             the mk command line
internal/cli/       mk: commands over the HTTP API
internal/config/    environment configuration
internal/server/    HTTP handler: JSON API under /api, auth, SPA fallback for everything else
internal/nodes/     SSH identity and logins, node checks, key installation, k3s install/uninstall jobs
internal/platform/  versioned platform bundle (Argo CD, cert-manager, registry, ...) and its apply engine
internal/spec/      canonical app spec
internal/compose/   docker-compose importer that produces a spec and a review
internal/secrets/   AES-GCM encryption of stored node credentials
internal/store/     SQLite persistence (users, sessions, nodes, clusters, jobs) and migrations
web/                Vite + React + Mantine frontend
web/embed.go        embeds web/dist into the binary
```

## Development

Requirements: Go 1.26+, Node 24+, pnpm.

```sh
make dev     # Go API on :8080 + Vite dev server on :5173 (proxies /api to :8080)
make test    # Go tests
make lint    # go vet + TypeScript type-check
make build   # build the SPA, then bin/minikloud with it embedded
make run     # build and run the single binary on :8080
```

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `MINIKLOUD_ADDR` | `:8080` | Listen address |
| `MINIKLOUD_DATA_DIR` | `data` | Directory holding the SQLite database (`minikloud.db`) |
| `MINIKLOUD_ADMIN_USERNAME` | `admin` | Username of the bootstrap admin |
| `MINIKLOUD_ADMIN_PASSWORD` | _(generated)_ | Password of the bootstrap admin |
| `MINIKLOUD_SECURE_COOKIES` | `false` | Set to `true` when serving over HTTPS |
| `MINIKLOUD_TERRAFORM` | _(auto)_ | The `terraform` or `tofu` that manages new clusters' servers (see Cloud servers). Empty looks on the `PATH`; `off` never uses one; a path or name uses that executable |
| `MINIKLOUD_SITE_ORIGIN` | _(none)_ | Origin of the public website (below), allowed to ask whether you are logged in |

### Installing on a server

`deploy/install.sh` sets minikloud up on a Debian or Ubuntu server with systemd (a Hetzner Cloud
server, for instance). Run it as root. It installs the binary from the latest release (checking
its checksum), installs `kubectl` if the server has none, creates a `minikloud` user, writes the systemd unit and `/etc/minikloud.env`,
generates the admin password, starts it, turns on daily backups and sets up `ufw`.

```sh
# HTTPS on your own domain (DNS must already point at the server): Caddy and Let's Encrypt
curl -fsSL https://github.com/gsarmaonline/minikloud/releases/latest/download/install.sh | sudo bash -s -- install --domain minikloud.example.com

# Or private, on your Tailscale tailnet: no public port, https://minikloud.<tailnet>.ts.net
... | sudo bash -s -- install --tailscale tskey-auth-XXXX

# Or neither: it listens on 127.0.0.1:8080; use ssh -N -L 8080:localhost:8080 root@SERVER
```

**From your own machine,** with only SSH access to the server, `deploy/remote-install.sh` does the
same over SSH (a non-root user needs passwordless sudo):

```sh
deploy/remote-install.sh root@203.0.113.7 --domain minikloud.example.com
deploy/remote-install.sh -i ~/.ssh/key -p 2222 ubuntu@203.0.113.7 --tailscale tskey-auth-XXXX
deploy/remote-install.sh root@203.0.113.7 upgrade        # or status, backup, uninstall
deploy/remote-install.sh root@203.0.113.7 --build        # build this checkout for the server and install it
deploy/remote-install.sh root@203.0.113.7 --binary bin/minikloud   # or install a binary you built
```

`--build` needs no GitHub release, so it is how to install while the repository is private (the
release downloads of `install.sh` and `install-mk.sh` need a public one).

The result is printed, with the admin password (also in `/etc/minikloud.env`). The three ways in
are alternatives, and Tailscale is never used unless you ask: running `install` again with other
options switches to them, removes what the old one set up (the Caddy site, the Tailscale address,
the firewall rules), and keeps the data. Dropping `--tailscale` leaves the server on the tailnet
(`tailscale down` leaves it). minikloud reaches your nodes over SSH in every mode; none of this
changes that.

| Command | |
| --- | --- |
| `install.sh upgrade [--version v1.2.3]` | Backs up, installs the new binary, and goes back to the old one if the new one does not start |
| `install.sh backup` / `minikloud-backup` | A backup now: the database (consistent, through SQLite's own backup), the SSH key and the secret key, in `/var/backups/minikloud` |
| `install.sh restore FILE` | Puts a backup back; the data it replaces is kept in `/var/lib/minikloud.before-restore` |
| `install.sh status` | Version, state, address, backups |
| `install.sh uninstall [--purge]` | Removes it; `--purge` deletes the data and backups too |

**Backups** run daily at about 03:15 and the newest 14 are kept (`/etc/minikloud-backup.conf`). A
backup holds the keys to your nodes and secrets, so it is as private as the server. For a copy off
the server, `--backup-to user@host:dir` rsyncs each one over SSH (the install prints the public key
to authorize there; a Hetzner Storage Box works, with `BACKUP_SSH_PORT=23`). Hetzner's own server
backups are a second layer.

**Tailscale.** `--tailscale` needs an auth key (Settings → Keys, reusable is not required) and HTTPS
certificates enabled for the tailnet. Only people on the tailnet can open minikloud. A Git host
cannot reach it either, so push-to-deploy hooks need Tailscale Funnel, or polling.

**On Hetzner,** `deploy/cloud-init.yaml` does all of this at boot: pass it as the server's user data
(`hcloud server create ... --user-data-from-file deploy/cloud-init.yaml`). Put a Hetzner Cloud
Firewall in front too: ports 22, 80 and 443 for a domain, or none with Tailscale.

**Releases.** `make release VERSION=v1.0.0` builds `dist/minikloud-linux-{amd64,arm64}.tar.gz`,
`SHA256SUMS` and a copy of `install.sh`. Pushing a `v*` tag runs `.github/workflows/release.yml`,
which builds them and publishes a GitHub release. `minikloud --version` prints the version.

The installer replaces doing it by hand: `deploy/minikloud.service` (systemd) and
`deploy/io.minikloud.plist` (launchd, macOS) remain for installing without it, with the steps in the
comment at the top of each.

## Website

The binary serves the public website itself, from `site/` (plain HTML, CSS and JavaScript, embedded
at build time):

- **`/`** is the dashboard for someone who is logged in, and the website for anyone else (they are
  sent to `/about/`). A deep link such as `/apps/3` goes to the app, which sends a visitor to `/login`.
- **`/about/`** is the website at any time. Its top-right button says **Login**, or **Dashboard** when
  you are logged in. The login page has a *Back to the website* link.

The website and the app share an address, so the button needs no setup and no cross-origin request.

**Hosting the website elsewhere.** `site/` also works as a static site on its own (GitHub Pages,
Netlify, a bucket):

1. Set `appUrl` in `site/config.js` to where your minikloud runs.
2. Start minikloud with `MINIKLOUD_SITE_ORIGIN` set to the site's origin, for example
   `https://minikloud.example.com`.

The site asks `GET {appUrl}/api/auth/me` with your cookie. minikloud answers that one route for that
one origin, and nothing else is opened to it. A browser sends the session cookie only when the site
and the app are on the same site, such as `minikloud.example.com` and `app.example.com`; on unrelated
domains the button stays on Login, which still goes to the right place. Preview it with
`python3 -m http.server -d site`.

## Authentication

On first start, when the database has no users, minikloud creates the bootstrap admin. If
`MINIKLOUD_ADMIN_PASSWORD` is unset, a random password is generated and printed once in the
server log. The admin variables are ignored after that.

- Passwords are hashed with bcrypt.
- Login creates a server-side session (7 days). The browser holds an opaque token in an
  `HttpOnly`, `SameSite=Lax` cookie; the database stores only its SHA-256 hash.
- API `POST` requests must be `application/json`, which, with `SameSite=Lax`, blocks CSRF.

API tokens (for the `mk` CLI and CI) are sent as `Authorization: Bearer mk_...` and work on every
route a session does. Only their SHA-256 hash is stored; a token is shown once, when it is made.
Make and revoke them on the Settings page, with `mk token`, or `GET/POST /api/tokens`, `DELETE /api/tokens/{id}`.

API: `POST /api/auth/login`, `POST /api/auth/logout`, `GET /api/auth/me`.

## Command line (mk)

`mk` does what the web UI does, from a terminal or a CI job. It is a client of the HTTP API.

```sh
curl -fsSL https://github.com/gsarmaonline/minikloud/releases/latest/download/install-mk.sh | sh
# or, from a checkout: make cli   (bin/mk)

mk login https://minikloud.example.com     # asks for your password once, saves an API token
mk new web --image nginx --port 80 --deploy
mk logs web -f
mk scale web=3
mk rollback web
```

An app is named by its argument, by `-a`, or by a `.minikloud` file in the directory (`mk link <app>`),
and `-e <env>` picks one of an app's environments. `--json` prints JSON on list and show commands,
`-y` skips confirmations (a script without `-y` refuses, so it cannot destroy by accident), and a
protected environment asks you to type the app's name. For CI skip `mk login`: set `MK_URL` and
`MK_TOKEN` (make one with `mk token new ci`).

| | |
|---|---|
| `mk ls`, `new`, `rm`, `link`, `open` | apps: list, make (`--image`, `--git`, `--compose FILE`, `--file spec.yaml`), delete |
| `mk deploy`, `status`, `logs [-f] [--since 15m]`, `exec [app] [-- cmd]`, `scale web=3:large`, `releases`, `rollback [v3]` | run an app; `exec` runs a command in a pod, or opens a shell there |
| `mk promote <app> dev prod` | deploy the images one environment runs to another |
| `mk spec`, `spec edit`, `spec apply -f`, `config`, `config set [-s] K=V`, `config unset`, `hook` | an app's spec, variables and deploy-on-push URL |
| `mk env ls/new/rm/protect/unprotect/add-app` | environments |
| `mk db ls/show/query`, `backup`, `backup ls/restore/verify` | an app's data (queries are read only unless `--write`) |
| `mk secret ls/set/rm` | the secret manager |
| `mk cluster ls/new/rm/kubeconfig/addons/enable/disable/apply` | clusters (`KUBECONFIG=<(mk cluster kubeconfig prod) kubectl get nodes`) |
| `mk servers add/options`, `cloud ls/add/read-only/rm`, `tailscale set-key` | cloud servers and their accounts |
| `mk node ls/add/check/rm/destroy/assign/install-k3s/uninstall-k3s/ssh`, `ssh-key` | nodes reached over SSH; `node ssh` opens a shell through minikloud, so your machine needs no key |
| `mk sync [plan/apply/export]`, `job <id> [-f]`, `doctor`, `token ls/new/rm`, `completion` | Git sync, jobs, checks, tokens, shell completion |

`mk exec` and `mk node ssh` carry a terminal over a WebSocket (`GET /api/apps/{id}/exec`, `GET /api/nodes/{id}/terminal`). `exec` exits with the command's own status, passes piped input, and in a protected environment asks for the app's name.

Deploys, scales, backups and server changes are background jobs: `mk` follows the log until the job
ends and fails if it does. `--no-wait` starts the job and returns; `mk job <id> -f` picks it up later.

## Nodes

A node is any machine minikloud can reach over SSH (a VM, a cloud instance, a bare-metal
server). Each node logs in with one of three methods:

- **minikloud key** (default, recommended). On first start minikloud generates its own ed25519
  key at `$MINIKLOUD_DATA_DIR/ssh/id_ed25519`. Append its public key to `~/.ssh/authorized_keys`
  on the machine (the UI shows the one-line command), or give an SSH password once when adding
  the node: minikloud logs in with it, installs its key, and discards the password. No secret is
  stored for the node.
- **Password.** minikloud stores the password and logs in with it. For a non-root user it also
  answers `sudo` with it (through a temporary `SUDO_ASKPASS` helper that reads the password from
  the environment), so k3s installs work without passwordless sudo. The password never appears
  on a command line, in a file, in the root shell's environment, or in a job log.
- **Private key.** minikloud stores your private key (OpenSSH or PEM, with an optional
  passphrase). A non-root user needs passwordless `sudo` to install k3s.

Stored passwords, keys, and passphrases are encrypted with AES-256-GCM. The key is
`$MINIKLOUD_DATA_DIR/secret.key` (generated on first start), kept apart from the database, so a
copy of `minikloud.db` alone does not reveal them. **Back up `secret.key` with the database**;
without it, stored credentials cannot be read. The API never returns a stored secret; to change
it, enter a new one under "Change SSH login".

- **Trust on first use.** The host key seen on the first successful connection is saved. A
  different key later marks the node offline with a "host key changed" error until you choose
  "Trust new host key" (only do that after rebuilding the machine).
- **Health.** minikloud connects to every node each minute, runs a small POSIX `sh` script, and
  records hostname, OS, kernel, architecture, CPU count, memory, and uptime.

API (all require a session):

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/ssh-key` | minikloud public key and fingerprint |
| `GET` | `/api/nodes` | List nodes |
| `POST` | `/api/nodes` | Add a node (`name`, `host`, `port`, `username`, `auth_method`, and `password` / `private_key` + `passphrase` / one-time `install_password`) and check it |
| `PUT` | `/api/nodes/{id}/auth` | Change the SSH login (same auth fields plus `username`) and check it |
| `GET` | `/api/nodes/{id}` | Get a node |
| `DELETE` | `/api/nodes/{id}` | Remove a node (the machine is not changed) |
| `POST` | `/api/nodes/{id}/check` | Connect now and refresh facts |
| `POST` | `/api/nodes/{id}/install-key` | Install the minikloud key using a one-time `password` |
| `POST` | `/api/nodes/{id}/reset-host-key` | Forget the saved host key and trust the next one |

## Clusters and k3s

A cluster is a named group of nodes that run one k3s (Kubernetes) cluster. Each node belongs to
at most one cluster.

- **Roles are automatic.** Within a cluster, the first node you install k3s on becomes the
  **server** (started with `--cluster-init`, so more servers can be added later). Every other
  node joins it as an **agent**. Agents can be installed only after the server is installed.
- **Node requirements.** Ubuntu with systemd, x86_64 or arm64, SSH as `root`, as a password
  login (its password is used for `sudo`), or as a user with passwordless `sudo`. Agents must reach the server's SSH host on port 6443. If `ufw` is
  active, minikloud opens the k3s ports.
- **Install** runs the official `get.k3s.io` installer (stable channel) as a background job.
  The job log streams to the UI; it never contains the join token or the kubeconfig.
  Agents are marked installed only once the server reports them `Ready`.
- **kubeconfig.** After the server is installed, minikloud stores its admin kubeconfig, with
  the API address set to the server's host and the cluster/context named after the cluster.
  Download it from the cluster page.
- **Safety rails.** A node with k3s cannot be removed or moved to another cluster, a server
  cannot be uninstalled while agents remain, and a cluster cannot be deleted while any of its
  nodes has k3s. Jobs interrupted by a minikloud restart are marked failed; retry them.

API (all require a session):

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/clusters` | List clusters |
| `POST` | `/api/clusters` | Create a cluster (`name`) |
| `GET` | `/api/clusters/{id}` | Cluster with its nodes and live Kubernetes node status |
| `DELETE` | `/api/clusters/{id}` | Delete a cluster whose nodes have no k3s |
| `GET` | `/api/clusters/{id}/kubeconfig` | Download the admin kubeconfig |
| `PUT` | `/api/nodes/{id}/cluster` | Move a node into a cluster (`cluster_id`, or `null` to remove) |
| `POST` | `/api/nodes/{id}/k3s/install` | Start installing k3s; returns a job |
| `POST` | `/api/nodes/{id}/k3s/uninstall` | Start uninstalling k3s; returns a job |
| `GET` | `/api/jobs/{id}` | Job status and log |

## Platform

Every cluster runs the same platform software, pinned by a versioned **bundle**
(`internal/platform/bundle.go`, currently `2026.12.1`):

| Component | Version | |
| --- | --- | --- |
| cert-manager | v1.21.3 | always |
| Argo CD | chart 10.20.4 | always |
| system-upgrade-controller | v0.21.1 | always |
| zot registry | chart 0.1.139 | always (ClusterIP only, no auth yet) |
| BuildKit | v0.35.1 | always (other pods are blocked by a NetworkPolicy) |
| VictoriaMetrics single | chart 0.52.0 | optional |
| VictoriaLogs single (with Vector) | chart 0.13.14 | optional |
| Grafana | chart 14.7.1 | optional; data sources follow the optional components |
| Forgejo | chart 17.3.4 | optional; Git hosting with a web UI, SQLite and a 10 Gi volume; see "Git hosting" below |

Helm charts are installed as k3s `HelmChart` resources (the built-in Helm
controller); BuildKit and system-upgrade-controller come from manifests
embedded in the binary. Everything is applied over SSH on the cluster's k3s
server node with `k3s kubectl`.

Applying the bundle:

1. **Plan.** Each component is compared with what the cluster recorded: `install`,
   `upgrade` (version changed), `update` (rendered settings changed, by hash),
   `remove` (optional component turned off), or nothing.
2. **Apply.** Removals run first, then every enabled component in bundle order.
   Each one is applied and must become healthy (Helm job finished, every
   deployment, statefulset and daemonset rolled out) before the next starts.
3. **Record.** A component is recorded only once healthy, and the cluster's
   bundle version only when every component succeeded, so a failed apply can be
   run again. Re-applying with no changes repairs edits made by hand.

To ship a change, edit the bundle and bump its `Version`; every cluster then
shows the changes, and **Apply** on the cluster page rolls them out.

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/clusters/{id}/platform` | Bundle, plan per component, last platform job |
| `PUT` | `/api/clusters/{id}/platform/addons` | Choose the optional components (`addons`) |
| `POST` | `/api/clusters/{id}/platform/apply` | Start applying the bundle; returns a job |

## Apps

An app is a spec (`internal/spec`) deployed to a cluster. Each service runs an `image`, or it
has a `build` and minikloud builds the image from a Git repository on every deploy:

```yaml
services:
  web:
    port: 8080
    build:
      repo: https://github.com/org/repo   # http(s) only
      ref: main                           # branch, tag or commit; empty is the default branch
      dir: app                            # build context inside the repository
      dockerfile: Dockerfile              # inside dir
      token: ghp_...                      # private repositories; sealed, never shown again
```

- **Builds** run in BuildKit inside the cluster and push to the cluster's zot registry. The nodes
  pull through `registry-proxy`, which listens on `localhost:5000` of every node only. The
  platform must be applied first. The pods run the image by digest, so a build that changed
  nothing leaves them alone.
- **Releases.** Every deploy that changes something is recorded with the images it ran; the last
  10 are kept. **Roll back** runs an earlier release's services, variables and images again
  without building. The stored spec and the data services are not touched, so the next ordinary
  deploy builds from the spec again.
- **Images.** After a deploy, images in the registry that no kept release runs are deleted, and
  deleting an app deletes its images.
- **Deploy on push.** `POST /api/hooks/<app>/<secret>` (shown on the app page) builds and deploys.
  Add it as a webhook in GitHub, GitLab, Gitea or Forgejo (push events, JSON). minikloud reads the
  push: a push to the branch (or tag) a service builds deploys that service at the **pushed commit**,
  not at whatever the branch has moved to since; a push to another branch or repository, a deleted
  branch, a ping or any other event starts nothing and answers `200 {"ignored": "<why>"}`. A service
  with no `ref` follows the repository's default branch, and one pinned to a commit never deploys on a
  push. A push during a deploy queues one more deploy, for the newest push. A call from anything
  else (a hand-made `curl`) is not filtered and deploys as the spec says.
  **Signing.** The app page also shows a signing secret: give it to the Git host (GitHub's *Secret*
  field, GitLab's *Secret token*). A push whose signature does not match is always refused, and
  *Only accept signed pushes* refuses a push that carries none, so a leaked URL alone cannot deploy.
  Not done: filtering on the changed paths of a monorepo, and Bitbucket's payload.
- **Pods.** The app page shows each pod's state, restarts, CPU and memory (from the cluster's
  metrics server) and its logs, including the run before the last restart.
- **Alerts.** A cluster can have a webhook (Slack, Mattermost, Discord or any JSON POST URL;
  Platform → Alerts). It is told when a deploy or backup fails, when a pod keeps crashing or
  cannot pull its image, and when that clears. Pods are checked every two minutes.
- **Backups** of managed Postgres and Redis, optionally copied to an S3-compatible bucket
  (Platform → Offsite backups, with a connection test).
- **Backup warnings.** An app with a database but no offsite bucket shows a warning (backups on
  the volume die with the cluster), and so does a database whose backups are off. They appear on
  the app page, in the Backups card, in `mk status` and in `mk backup ls`.
- **Stale backup alert.** The alert webhook is told when a backup schedule stops producing
  backups (suspended, or no success for more than two periods of its schedule), and when it
  recovers.
- **Restore tests.** A backup that was never restored is a hope. Once a week minikloud restores
  each database's newest backup into a scratch Postgres or Redis in a throwaway pod, reads
  every table (or counts the keys) and records the result; a failure is sent to the webhook.
  The bucket's copy is the one tested when there is one, which also proves it can be fetched
  and decrypted. Nothing of the live data is touched. Test by hand with *Test restore* or
  `mk backup verify [app] --db NAME [--offsite] [--file F]`. Backups over 1 GiB are left to
  manual tests. Turn the weekly test off for a database with `backup: {no_verify: true}`.
- **Encrypted offsite backups.** Turn on *Encrypt backups* and choose a password. Backups and the
  names of their files, including the app and database names, are encrypted with rclone's
  `crypt` before they leave the cluster, so the bucket's owner cannot read them. The password is
  the only way back to the data: keep a copy outside minikloud. It applies to new uploads;
  files already in the bucket stay as they are, and a changed password cannot read older ones.
  Without minikloud, `rclone` reads them with a `crypt` remote over the bucket and folder
  (`rclone config`: type `crypt`, remote `bucket/folder`, the password, no salt).

## Cloud servers

A cluster's page has *Create cloud servers*. minikloud creates the servers at a cloud provider with
credentials you save once, boots them with minikloud's SSH key from cloud-init, registers them as
ordinary nodes, and installs k3s: the first server of a cluster becomes its k3s server, the others
join as agents. The login user is the image's own: `root` at Hetzner, `ubuntu` at AWS.

- **Hetzner Cloud.** An API token (Security → API tokens, read and write; a project of its own
  keeps the bill easy to read). `MINIKLOUD_HETZNER_API` changes the API address.
- **AWS (EC2).** The access key of an IAM user made for minikloud. Servers are Ubuntu 24.04 (the
  newest Canonical image for the size's architecture) in the **default VPC** of the chosen region,
  with a 40 GB gp3 disk, a public IPv4 address, and IMDSv2 required. The IAM user needs:
  `ec2:RunInstances`, `DescribeInstances`, `DescribeInstanceTypes`, `DescribeImages`,
  `DescribeRegions`, `DescribeVpcs`, `TerminateInstances`, `CreateTags`, `CreateSecurityGroup`,
  `DeleteSecurityGroup`, `DescribeSecurityGroups`, `AuthorizeSecurityGroupIngress`,
  `RevokeSecurityGroupIngress` and `ModifyInstanceAttribute`. A region without a default VPC is
  refused with the command that makes one. A cluster's servers should be in one region.
  `MINIKLOUD_AWS_ENDPOINT` changes the EC2 address (for a test double).
- **Read-only accounts.** An account can be read-only (the switch in Settings → Cloud accounts, or
  `mk cloud read-only NAME on`), whatever its credentials allow. minikloud then creates, changes and
  deletes nothing at the provider with it: no new, replaced or destroyed servers, no firewall changes,
  no Terraform apply or destroy, and no retries of work asked for earlier. Listing and drift checks
  still run. It is checked before every call, so it also stops a job that is already running (a
  Terraform apply that has started is not interrupted). An app with a resource in the account cannot
  be deployed, or deleted together with its resources, until read-only is off. It covers the provider's
  API only: SSH to servers that already exist, and apps using a database's credentials, are unaffected.
- **Importing.** Things that already exist in a cloud account can be shown in minikloud, with **Import from
  cloud** on the page they belong to: you filter by region, tag or name and tick the ones you want. Importing
  only reads, so a read-only account is enough, and removing an import does not touch the thing itself.
  Imports are checked again every hour.

  | What | Page | From | Permissions |
  |---|---|---|---|
  | Buckets | Storage | S3 | `s3:ListAllMyBuckets`, `s3:GetBucketLocation`, `s3:GetBucketTagging`, `s3:GetBucketPublicAccessBlock`, `s3:GetBucketPolicyStatus` |
  | Databases | Storage | RDS | `rds:DescribeDBInstances` |
  | Caches | Storage | ElastiCache | `elasticache:DescribeCacheClusters`, `elasticache:ListTagsForResource` |
  | Servers | Nodes | EC2, Hetzner | `ec2:DescribeInstances`; on Hetzner, a read token |
  | Secrets (names only, never values) | Secrets | Secrets Manager | `secretsmanager:ListSecrets` |
  | Clusters, with their nodes, apps and pod logs | Clusters, Nodes | EKS | `eks:ListClusters`, `eks:DescribeCluster`, and an access entry on the cluster (below) |

  An imported cluster and its nodes are read-only: minikloud sends its Kubernetes API nothing but `GET`, and
  does not deploy to it. To let it look inside, add an EKS access entry for the IAM user with the policy
  `AmazonEKSAdminViewPolicy` (listing nodes needs cluster-wide read access). The cluster's API endpoint has
  to be reachable from minikloud.

  With `ec2:DescribeRegions` minikloud looks in every region the account has enabled; without it, in the
  regions every account has by default.
- **Firewall.** One per cluster (a Hetzner firewall, an AWS security group), applied to every server
  of the cluster. SSH, 80 and 443 are open to the internet; the k3s ports (6443, 10250, UDP 8472)
  only between the cluster's own servers, so a node you add by hand is not let in. On AWS that is
  the servers' public addresses (an agent joins through the server's) and the group itself
  (node-to-node traffic uses private addresses).
- **Tailscale (Hetzner).** Choose *Put the servers on my Tailscale tailnet* with a cluster's first
  servers, and minikloud reaches them, and they reach each other, over the tailnet instead of the
  internet. It is off unless you choose it, and a cluster keeps its choice. How it works:
  1. Save a Tailscale auth key in *Settings → Tailscale*: reusable, ephemeral, tagged, with a short
     expiry. It is sealed, and used by minikloud over SSH, not put in cloud-init (every process on a
     server can read its user data).
  2. The servers boot with SSH open. minikloud logs in at the public address, installs Tailscale and
     joins the tailnet, then records the tailnet address as the node's address (the public one is
     kept, and shown, since app domains point at it).
  3. k3s is installed with `--node-ip` and `--flannel-iface tailscale0`, so the cluster's own traffic
     stays on the tailnet.
  4. Last, the firewall drops SSH and the ports between servers: only 80 and 443 stay open to the
     internet. SSH is reopened for a moment whenever a server is added.

  The machine minikloud runs on must be on the same tailnet, or it cannot reach the servers: install
  it with `install.sh install --tailscale-join KEY` (or `--tailscale KEY`). If it is not, creating
  servers stops with that explanation and is retried. Not yet for AWS, nor for clusters managed with
  Terraform (a Tailscale cluster always uses the provider's API), and not for a cluster that already
  has servers. Destroying a server does not log it out of the tailnet; an ephemeral key removes it
  when it goes offline.
- **Cost.** The servers cost money until they are destroyed. *Destroy server* (node menu) deletes
  the server and its node, and the last one takes the firewall with it. Deleting only the node
  record is refused for a cloud server, and destroying is refused while the cluster has apps,
  because their data lives on the servers. A server that is created and then fails to start is
  deleted again; one that starts but fails to install stays in the list, to retry or destroy.
- `internal/cloud` has the `Provider` interface for another provider.

### Keeping servers as they were asked for

A cluster remembers what its cloud servers should be (how many, which size, where), and
minikloud works toward it and looks at it now and then. *Add servers* raises the number and starts
the job; a destroyed server lowers it, so it is not made again.

- **Retries.** If making the servers fails (a full quota, a download that did not finish), minikloud
  tries again by itself, after 1, 2, 4 and 8 minutes. It creates only the servers that are missing,
  and sets up k3s on those that have none, so a retry never makes a second copy. After four
  failures in a row it stops and says so; *Reconcile* (`POST /api/clusters/{id}/cloud/reconcile`)
  tries again. A request made after it gave up counts from the servers that exist.
- **Drift.** Every ten minutes it checks that each server exists, runs, and has the address minikloud
  has (for Terraform, `terraform plan` against the state). A difference is **reported**, as
  `drifted` with what differs, and nothing is changed: whether to replace a server that vanished,
  with the data on it, is for a person.
- `GET /api/clusters/{id}/cloud` shows what is wanted, how many exist, the status (`pending`,
  `in_sync`, `drifted`, `failed`), the last error and when it tries next.

### Terraform

How servers are made is a *driver*. The native driver calls the provider's API. The Terraform
driver writes the configuration for the cluster's servers and firewall, runs `terraform apply`,
and keeps the state in minikloud's own state store (see Terraform state), so a person running
`terraform` against it shares the state and the lock with minikloud.

- When `terraform` (or `tofu`) is on the `PATH`, a **new** cluster at Hetzner or AWS is managed with
  it. A cluster keeps the way its servers were made. `MINIKLOUD_TERRAFORM=off` turns it off.
- The state is named `cluster-<name>`. The provider's token reaches Terraform in the environment
  (`HCLOUD_TOKEN`, or `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`), and is not written to disk.
  The first run downloads the provider's plugin.
- Servers ignore changes that would replace them, and their data with them: `user_data`, `image`
  (`ami` at AWS), `ssh_keys`, `location`, `public_net`.
- At AWS the configuration builds what the native driver builds (newest Ubuntu 24.04 for the
  size's architecture, a 40 GB gp3 disk, IMDSv2 only, a security group in the default VPC). The
  security group's rules are separate resources, since the servers' addresses are in them and the
  servers use the group. A cluster at AWS is in one region.
- **Run it yourself.** `GET /api/clusters/{id}/terraform` is a zip with `main.tf` (what minikloud
  runs), `backend.tf` (the `http` backend of the cluster's state) and a README. With a token for the
  state (*Run Terraform yourself* on the cluster page), `terraform plan` shows no changes; copy the
  state elsewhere (`terraform state pull`) to leave minikloud.
- **Manage with Terraform.** A cluster made through Hetzner's API can be taken over (*Manage with
  Terraform*, `POST /api/clusters/{id}/terraform/adopt`). The servers and the firewall are imported
  into the state as they are. minikloud plans that first, and stops, having changed nothing, if the
  plan would destroy or replace anything, or change a server in any way but a default being filled
  in. For such a cluster the zip has `import` blocks and no backend, to take it over yourself.
  Servers at AWS cannot be taken over: the rules of a security group are many resources, and are not
  imported.

### Keeping servers as they were asked for

A cluster remembers what its cloud servers should be (how many, which size, where), and
minikloud works toward it and looks at it now and then. *Create cloud servers* raises the number
and starts the job; a destroyed server lowers it, so it is not made again. A cluster that had
servers before this existed is given a record of what it has.

- **Retries.** If making the servers fails (a full quota, a download that did not finish), minikloud
  tries again by itself, after 1, 2, 4 and 8 minutes. It creates only the servers that are missing,
  and sets up k3s on those that have none, so a retry never makes a second copy. After four
  failures in a row it stops and says so; *Try again now*
  (`POST /api/clusters/{id}/cloud/reconcile`) tries again. A request made after it gave up counts
  from the servers that exist.
- **Drift.** Every ten minutes it checks that each server exists, runs, and has the address minikloud
  has (for Terraform, `terraform plan` against the state). A difference is **reported**, as
  `drifted` with what differs, and nothing is changed.
- **Replace server** (node menu, `POST /api/nodes/{id}/replace`) is how a person answers drift: the
  server is deleted if it is still there, and a new one of the same size is made and joins the
  cluster. What was on the old one is gone, so it is refused while the cluster has apps, as
  *Destroy server* is. minikloud never does it by itself.
- `GET /api/clusters/{id}/cloud` shows what is wanted, how many exist, the status (`pending`,
  `in_sync`, `drifted`, `failed`), the last error and when it tries next. The cluster page shows it.

Terraform and AWS are tested against doubles (a fake Hetzner API, and moto), not against the
providers. With a moto server (`MOTO_AMIS_PATH=amis.json moto_server -p 5599`) and `terraform` on
the `PATH`:

```sh
MK_E2E_TERRAFORM=1 go test ./internal/cloud -run 'Terraform'                             # Hetzner, against a fake
MK_E2E_TERRAFORM=1 MK_E2E_AWS_ENDPOINT=http://127.0.0.1:5599 go test ./internal/cloud -run TerraformAWS
```

## Storage and cloud resources

An app can ask a cloud account for things besides servers: a bucket, a managed Postgres or MySQL,
a Redis, a DNS record. Each is a Terraform module carried in the binary
(`internal/resource/modules/<provider>-<name>/`, a `module.yaml` and `.tf` files), and the
**capability map** is built from those files, so it cannot disagree with what exists
(`GET /api/cloud/capabilities`, and the Storage page).

```yaml
resources:
  uploads:
    kind: bucket              # postgres, mysql, redis, bucket or dns
    account: aws-prod         # a cloud account minikloud has
    vars: {region: eu-west-1, versioning: "true"}
    expose:                   # app variable: module output
      BUCKET: bucket
      AWS_ACCESS_KEY_ID: access_key_id
      AWS_SECRET_ACCESS_KEY: secret_key     # a secret output becomes a secret
  db:
    kind: postgres
    account: aws-prod
    vars: {region: eu-west-1, size: medium}   # small, medium or large, or the provider's own name
    expose: {DATABASE_URL: url}
envs:
  dev:  {resources: {db: {vars: {size: small}}}}   # one environment's inputs
```

| | Hetzner | AWS |
|---|---|---|
| PostgreSQL | in the cluster | `aws/rds-postgres` (tested against moto) |
| MySQL | not offered | `aws/rds-mysql` (not run yet) |
| Redis | in the cluster | `aws/elasticache-redis` (not run yet) |
| Object storage | in the cluster (RustFS) | `aws/s3-bucket` (tested against moto) |
| DNS records | not offered | `aws/route53-record` (not run yet) |

- **Checked when saved.** The account must exist, its provider must have a module for the kind, the
  inputs must be the module's and the outputs ones it gives. `hetzner has no bucket; available at
  aws/s3-bucket` is an error when the spec is saved, not when Terraform runs. `module:` names one
  explicitly (`aws/rds-postgres` for an account at another provider).
- **In the cluster.** Postgres, Redis and object storage at a provider with no offering are met by
  minikloud's own in-cluster data services, so they are saved as an `attachment`, in the databases an app
  already has. Object storage is RustFS (`engine: s3`, `version: 1.0.7`, an S3-compatible server): one bucket, named
  after the app unless `database:` says otherwise, with the endpoint, bucket and keys given to the app as
  `<NAME>_ENDPOINT`, `_BUCKET`, `_ACCESS_KEY` and `_SECRET_KEY`. It is not backed up yet.
- **Deploy order.** A deploy applies the resources first (a job, with the plan in its log), then
  deploys the app with their outputs as variables. Outputs are not stored in the spec.
- **State.** Each resource has a state `app-<app>-<resource>` in minikloud's state store: the same token,
  lock, versions and `terraform` access as a cluster's. The Storage page and the app's page link
  *Terraform files* (module, inputs without secrets, backend): `terraform plan` shows no changes.
- **Data is not destroyed by accident.** A plan that would destroy or replace anything in a module
  that holds data (`data_bearing`) stops the deploy, with the plan in the log, until it is deployed
  again with *allow resource changes* (`{"allow_resource_changes": true}`). Taking a resource out of the
  spec, or deleting the app, **keeps** it ("detached", listed on Storage). Destroying is asked for
  by name: `DELETE /api/resources/{app}/{name}?confirm={app}/{name}`, or `?destroy_resources={app}`
  when deleting the app. Databases keep a final snapshot, and deletion protection is lifted only to destroy.
- **Drift.** Every hour (and on *Check now*, `POST /api/apps/{id}/resources/check`) each resource is
  planned against the cloud. A difference is reported as `drifted`; nothing is changed.
- **Network.** A managed database is opened to the public addresses of the cluster's nodes (`allowed_cidrs`).
  It has a public endpoint, so it suits clusters that cannot reach the VPC.
- **Not done:** the modules besides S3 and RDS Postgres have not been run, nothing has run against a
  real provider, Hetzner has no module for any kind, and a cluster's nodes are only read when a deploy
  applies the resource (the allowed addresses do not follow nodes added later until the next deploy).

## Secrets

Passwords and keys can live in a secret manager instead of an app's spec. An app
refers to one, and minikloud reads it when the app deploys:

```yaml
secrets:
  DB_PASSWORD: secret://prod/db-password
services:
  web:
    secrets:
      STRIPE_KEY: secret://prod/stripe#key   # a field other than "value"
```

A secret is a set of fields. `secret://name` is its `value` field. The stored spec
keeps the reference, so a secret changed in the manager reaches the app on its next
deploy. A reference to a secret that is not there fails the deploy and names it.

The admin chooses where secrets are kept, on the **Secrets** page. Apps do not change
when the choice does:

- **Built in** (default): sealed in minikloud's database with its key. Nothing else to run.
- **OpenBao on a cluster**: an add-on of the platform. Turn it on for a cluster, apply the
  platform, then choose the cluster on the Secrets page. minikloud initialises it (one unseal
  key), unseals it, enables a KV version 2 engine, and unseals it again after every restart,
  so there is nothing to run. It is reached through the cluster's server node, so it is not
  exposed. Apps on every cluster can use it. minikloud keeps the unseal key and the root token
  sealed in its own database, so anyone with minikloud's data directory could unseal it. Removing
  the add-on deletes the secrets in it.
- **OpenBao elsewhere** (or Vault): minikloud uses the HTTP API with a KV version 2 engine. Give
  it the address, the engine's mount path and a token whose policy can read and write secrets
  there. The token is tried when saved, then stored sealed.

Values are write-only: the API lists names and never returns a value. Changing the choice
does not copy secrets from the old manager to the new one.

Not done: auto-unseal with a cloud KMS (one unseal key and the root token are kept by minikloud
instead), a highly available OpenBao (it is one pod), backups of OpenBao's volume, AWS Secrets
Manager, per-app access rules (every app can refer to every secret), and showing which apps use a secret.

## Looking inside

- **Contents.** Every database, cache and bucket that runs in a cluster has a page that shows what it
  holds: the tables of a Postgres and their rows, the keys of a Redis and their values, the folders and
  objects of an S3 bucket with a preview of text. It is read only: a Postgres session is opened read only,
  and no Redis or S3 command that writes is built. Values are cut (500 characters a cell, 64 KB an object)
  and a page is at most 100 rows. The reads run inside the service's own pod, over SSH to the cluster's
  server. Managed cloud databases are not browsable yet.
- **Postgres details and queries.** A Postgres page shows the database's size, connections, cache hit and
  deadlocks, and for each table its indexes, table and index scans and dead rows. Opening a table adds a
  Structure and usage tab: columns, constraints, and every index with its size, scans, rows read and cache
  hit, with indexes never used flagged. The Query tab runs a statement (15 seconds at most, 500 rows shown).
  It is read only unless "Allow changes" is switched on, and a protected environment is never written. The
  read only session prevents mistakes; it is not a barrier against a statement that switches it off, and the
  user already has a shell on the nodes.
- **Usage history.** Nodes are measured at every check (a minute): CPU, memory, disk, network and load.
  Apps and in-cluster data services are measured from the metrics server: CPU, memory, pods and restarts.
  The measurements are pushed to the VictoriaMetrics of one cluster, the one chosen under Settings, Metrics
  (turn VictoriaMetrics on in that cluster's Platform tab first), and are not kept in minikloud's own
  database. The charts on the node, cluster, app and data pages read them back with PromQL, from 1 hour to
  14 days; retention is the VictoriaMetrics add-on's (30 days). minikloud reaches it through the cluster's
  server node, so nothing is exposed. A gap is a time the machine could not be reached, and while no cluster
  is chosen, or it does not answer, nothing is kept and the charts say so. The same cluster's Grafana can
  chart the `minikloud_*` series.
- **Terminal.** A node's page has a terminal: a shell as the node's SSH user, carried over a WebSocket and
  checked against the host key like every other connection. Only a page of minikloud's own origin can
  open one. At most 8 are open at once, and one closes after half an hour without typing or 8 hours.

## Git hosting

Turning on **Forgejo** in a cluster's Platform tab runs a Git server there, with its repositories on a
volume. Its web UI opens from the Platform tab through minikloud's portal, signed in as an admin
(`minikloud`); nothing is exposed outside the cluster and registration is closed. Make a repository there
and an access token (Settings, Applications), then use it for Git sync with the address
`forgejo://<cluster id>/<owner>/<name>`: minikloud carries git's connection through the cluster's server
node, so the repository needs no public address, and the token is entered as for any other repository.
Forgejo's repositories are not part of minikloud's offsite backups. Anything that runs in the cluster
can send the portal's sign-in header to Forgejo and so act as its admin; keep untrusted workloads out of
a cluster that hosts it, or leave Forgejo off.

## Git sync

Settings → Git sync keeps apps and cluster settings in a Git repository, in one of two modes. It is
off until an admin turns it on, and it needs `git` on the minikloud host and an `http(s)` repository
URL. A token (GitHub: a fine-grained token with *Contents: read and write*; read-only is enough for
sync) is kept sealed. The repository holds one directory per cluster:

```
clusters/<cluster>/cluster.yaml        add-ons and TLS (acme email) of the cluster, or its issuer
clusters/<cluster>/apps/<app>.yaml     an app: the public form of its spec
```

- **Export (backup).** minikloud commits its configuration to the branch, one commit per change,
  every two minutes and on *Export now*. It replaces what is under `clusters/`; edits made in the
  repository are overwritten. Use it to back up, to see history, and to start a repository for sync.
- **Sync (the repository is the source).** What is committed is applied: on a push webhook
  (`/api/git-sync/hook/<secret>`, shown in Settings; push events, JSON, signature checked when the host
  sends one) and every two minutes otherwise. The whole tree is read and checked first, and if any file
  is wrong (does not parse, names the wrong app, an unknown cluster or add-on, a bad spec) nothing is
  applied and the report says which. Then each app is created or updated and deployed, and cluster
  settings are saved. **Preview** shows the same plan with a diff and changes nothing.
  Settings that the platform applies (add-ons, TLS) are saved, not applied: apply the platform on the
  cluster page, as for a change made by hand.
- **Secrets are never written.** The files hold the public form of a spec: secret names, no values. In
  sync mode an empty value keeps the stored one, and a new app should use `secret://` references.
- **Changes made in minikloud go through the repository.** While sync is on, saving an app's spec,
  creating or deleting an app, and changing a cluster's add-ons or TLS commit to the repository first
  (one commit each, as `minikloud`), then take effect here. If the repository cannot be written, the
  change is refused (a cluster setting is put back). It is also refused, with a 409, when the app's
  file changed in the repository after the page was opened (the page sends the commit it was shown), or
  when the repository holds changes to that file that are not applied yet. New secret values typed in
  the editor are kept by minikloud and never written to the repository.
- **Pruning (off by default).** An app whose file is removed is left running and shown as *not in repo*.
  With *Delete apps that are removed from the repository* on, a run deletes it, but only an app that
  sync managed before (never one it did not see), never one with a database (deleting the app deletes
  its namespace and volumes), and not when most managed apps are removed in one commit, which is
  more likely a mistake. Cloud resources an app owned are kept, detached, as for any deletion.
  *Preview* shows what pruning would delete.
- **Cloud resources need approval.** A run never approves a change that would destroy or replace a
  resource holding data. That deploy fails as it does by hand, Settings lists the app under *Waiting
  for your approval*, and someone deploys it from the app page with *Deploy allowing resource changes*.
- **When a deploy cannot start** (the cluster's platform is not applied, a platform change is
  running), the app is saved and deployed on a later run.

Not done: creating a cluster from the repository (it needs credentials, so clusters are made in
minikloud and the repository only names them), apps that are deployments in an environment (they are
listed as skipped), moving an app between clusters, cloud servers
and Terraform state, and signing the commits minikloud makes.

## Environments

Environments are names you choose (`dev`, `staging`, `prod`, `pr-123`) for the places an app runs.
Create them on the Apps page, with an optional default cluster. An app in an environment is a
deployment of its own: its name is `<app>-<environment>`, so it has its own namespace, secrets,
database, backups, releases and alerts, and it can sit on any cluster. Apps in no environment work
as before.

One spec describes the app. An `envs:` block says how each environment differs; anything it leaves
out is shared:

```yaml
name: shop
services:
  web:
    build: {repo: https://github.com/acme/shop, ref: main}
    port: 8000
    replicas: 1
    domains: [staging.shop.example.com]
envs:
  prod:
    config: {LOG_LEVEL: warn}
    secrets: {STRIPE_KEY: ""}
    services:
      web: {image: "ghcr.io/acme/shop:1.4", replicas: 3, size: large, domains: [shop.example.com]}
```

Per service an environment can set `image` (which replaces a build), `ref` (the branch or tag of a
build), `replicas`, `size`, `domains`, `config` and `secrets`; it can also add config and secrets
for the whole app. A name set as a secret in an environment replaces the same name as config.

The *Scale* card on an app's Overview tab sets each process's replicas and size (small, medium or
large) and can deploy the change. In an environment it writes that environment's override, so the
others keep their own; a scheduled process stays at one replica.

*Add to environment* on an app makes a new deployment in another environment from the same spec.
Secret values are never copied, and a database gets a password of its own. Saving a spec with
*Apply to every environment* changes all the app's deployments at once, each keeping its own name
and secrets; saving without it changes only that one. An environment can be deleted when it has no
apps.

**Promotion.** *Promote* on a deployment redeploys the images another environment of the app runs,
shown as a table of what changes before you confirm. A service that is built from Git is promoted as
the image that was built (by digest), never rebuilt, so what was tested is what goes live. The
target keeps everything of its own: variables, secrets, replicas, domains, databases. It records a
release marked *promoted*, so it can be rolled back. The stored spec is not changed, which means the
next ordinary deploy of the target goes back to what its spec says; change the spec if the promoted
image should stay. An image built on one cluster is not promoted to another cluster (its registry is
the cluster's own); use an image from a registry for that.

**Protected environments.** Mark an environment *protected* (when creating it, or with the switch on
the Apps page). Deploying, rolling back, restoring a backup, promoting to and deleting an app in it
need the app's name typed, and the API needs `?confirm=<app name>`. A push to Git does not deploy a
protected app. Editing a spec is not guarded, since it changes nothing until a deploy.

## Terraform state

minikloud keeps Terraform state and serves it as Terraform's
[`http` backend](https://developer.hashicorp.com/terraform/language/backend/http),
so the tools that change your infrastructure share one state and one lock,
and you can run `terraform` yourself against what minikloud manages.

Create a state (`POST /api/tfstates {"name": "prod"}`). The answer holds the
`backend` block to paste into your configuration and a **token**, which is shown
once. Give Terraform the token as the password:

```hcl
terraform {
  backend "http" {
    address        = "https://minikloud.example.com/api/tfstate/prod"
    lock_address   = "https://minikloud.example.com/api/tfstate/prod/lock"
    unlock_address = "https://minikloud.example.com/api/tfstate/prod/lock"
    username       = "minikloud"
  }
}
```

```sh
export TF_HTTP_PASSWORD=mk_...   # the token
terraform init && terraform apply
```

- The token guards one state and nothing else; it is not a login. Only its hash
  is stored. `POST /api/tfstates/{name}/token` replaces it and stops the old one.
- The state is encrypted at rest with the same key as the other secrets.
- Locking is the backend's own: a second `apply` is refused while one runs,
  and shown who holds the lock. A lock left behind by a crashed run is cleared
  with `terraform force-unlock`, or `DELETE /api/tfstates/{name}/lock`.
- A write whose serial is lower than the stored one is refused, so a stale run
  cannot undo a newer apply.
- The last 50 writes are kept: `GET /api/tfstates/{name}/versions`, and
  `POST /api/tfstates/{name}/versions/{n}/restore` writes one again.

## Existing clusters

Besides clusters it builds from SSH nodes with k3s, minikloud can use a cluster that already
exists (EKS, GKE, a k3s you run yourself): Clusters → Create cluster → *Existing cluster*, and
paste its kubeconfig. The host that runs minikloud needs `kubectl`; `install.sh` installs it.

- The kubeconfig is checked before it is saved (it must reach the cluster and be allowed to create
  namespaces), and kept sealed. Everything must be inside the file: a path to a certificate, key or
  token file is refused, because it would read a file of the host. A credential helper is allowed
  only if it is `aws`, `gcloud`, `gke-gcloud-auth-plugin`, `az`, `kubelogin`, `doctl`,
  `aws-iam-authenticator` or `kubectl-oidc_login`.
- minikloud installs nothing on such a cluster: no platform bundle, no registry or BuildKit. Bring
  your own ingress controller and, for HTTPS, cert-manager; name its `ClusterIssuer` under the
  cluster's *Platform → Certificate issuer*.
- Apps deploy from images, with databases, backups (also offsite), pods and logs, releases and
  rollback, the deploy webhook and alerts. Building from Git needs minikloud's own registry, so it is
  refused there. Deleting the cluster in minikloud only forgets the kubeconfig.

## Testing against a real SSH server

`go test ./...` uses an in-process fake SSH server. `internal/nodes/e2e_test.go` also checks
the sudo-with-password path against a real sshd when `MK_E2E_SSH=host:port` is set; the server
needs a user `deploy` with password `testpass123` whose `sudo` requires that password.
