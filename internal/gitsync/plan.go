package gitsync

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"minikloud/internal/deploy"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// Actions of a plan item.
const (
	ActionCreate    = "create"
	ActionUpdate    = "update"
	ActionUnchanged = "unchanged"
	// ActionDeploy is an app that matches the repository, but a deploy that
	// sync started for it could not start, for example because its cluster
	// was not ready. An app someone left as a draft is not deployed by sync.
	ActionDeploy = "deploy"
	// ActionOrphan is an app minikloud has and the repository does not. It is
	// left alone.
	ActionOrphan = "orphan"
	// ActionDelete is an app that sync managed and whose file was removed,
	// when pruning is on.
	ActionDelete  = "delete"
	ActionInvalid = "invalid"
)

// Item is one file of the repository, or an app that has none, and what
// applying the repository does with it.
type Item struct {
	// Kind is "app" or "cluster".
	Kind    string `json:"kind"`
	Cluster string `json:"cluster"`
	// Name is the app; empty for a cluster's settings.
	Name   string `json:"name,omitempty"`
	Path   string `json:"path,omitempty"`
	Action string `json:"action"`
	// Diff shows what changes, for an update.
	Diff  string `json:"diff,omitempty"`
	Error string `json:"error,omitempty"`
	Note  string `json:"note,omitempty"`
	// Applied is true once the change was made. JobID is the deploy it started.
	Applied bool `json:"applied,omitempty"`
	// Removed marks an app that sync managed and whose file is gone from the
	// repository, whether or not pruning deleted it.
	Removed bool `json:"removed,omitempty"`
	// Pending marks an app that was saved and still has to be deployed.
	Pending bool  `json:"pending,omitempty"`
	JobID   int64 `json:"job_id,omitempty"`

	sp        spec.Spec
	clusterID int64
	appID     int64
	cf        *clusterFile
	kind      string // cluster kind
}

func (i Item) changes() bool {
	return i.Action == ActionCreate || i.Action == ActionUpdate || i.Action == ActionDeploy || i.Action == ActionDelete
}

var emailRe = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}$`)

// plan compares the repository tree with what minikloud holds.
func (s *Service) plan(ctx context.Context, dir string) ([]Item, error) {
	tree, err := readTree(dir)
	if err != nil {
		return nil, err
	}
	clusters, err := s.st.ListClusters(ctx)
	if err != nil {
		return nil, err
	}
	byName := map[string]store.Cluster{}
	for _, c := range clusters {
		byName[c.Name] = c
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	appByName := map[string]store.App{}
	for _, a := range apps {
		appByName[a.Name] = a
	}
	g, err := s.st.GitSync(ctx)
	if err != nil {
		return nil, err
	}
	pending, prevManaged := s.previous(ctx)
	seen := map[string]string{} // app name -> path that declared it
	inRepo := map[string]bool{}

	var items []Item
	for _, dc := range tree {
		c, known := byName[dc.name]
		switch {
		case dc.err != "":
			items = append(items, Item{Kind: "cluster", Cluster: dc.name, Path: dc.filePth, Action: ActionInvalid, Error: dc.err})
		case !known:
			items = append(items, Item{Kind: "cluster", Cluster: dc.name, Path: path0(dc.name), Action: ActionInvalid,
				Error: "minikloud has no cluster with this name; clusters are created in minikloud, because they need credentials"})
		case dc.file != nil:
			items = append(items, s.planCluster(ctx, c, dc))
		}
		for _, da := range dc.apps {
			inRepo[da.name] = true
			it := Item{Kind: "app", Cluster: dc.name, Name: da.name, Path: da.path}
			switch {
			case da.err != "":
				it.Action, it.Error = ActionInvalid, da.err
			case !known:
				it.Action, it.Error = ActionInvalid, "its cluster does not exist"
			case seen[da.name] != "":
				it.Action, it.Error = ActionInvalid, "the app is also declared in "+seen[da.name]
			default:
				seen[da.name] = da.path
				s.planApp(ctx, &it, c, da, appByName, pending[da.name])
			}
			items = append(items, it)
		}
	}
	var doomed []int // indexes of items that would be deleted
	var removed int  // apps that were managed and are gone from the repository
	for _, a := range apps {
		if inRepo[a.Name] || a.Environment != "" {
			continue
		}
		it := Item{Kind: "app", Cluster: clusterName(clusters, a.ClusterID), Name: a.Name, Action: ActionOrphan,
			Note: "not in the repository; left as it is", appID: a.ID}
		// Only an app that sync managed and that was then removed from the
		// repository is deleted; one it never saw is left alone.
		if prevManaged[a.Name] {
			it.Removed = true
			removed++
		}
		if g.Prune && prevManaged[a.Name] {
			if why := s.pruneBlock(a); why != "" {
				it.Note = "removed from the repository, but not deleted: " + why
			} else {
				it.Action, it.Note = ActionDelete, "removed from the repository"
				doomed = append(doomed, len(items))
			}
		}
		items = append(items, it)
	}
	// Most apps going at once is more likely a mistake than a wish.
	if removed > 1 && removed*2 > len(prevManaged) {
		for _, i := range doomed {
			items[i].Action = ActionOrphan
			items[i].Note = fmt.Sprintf("removed from the repository, but not deleted: %d of %d apps were removed at once, which looks like a mistake; delete them in minikloud if you mean it", removed, len(prevManaged))
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Kind != b.Kind {
			return a.Kind == "cluster"
		}
		if a.Cluster != b.Cluster {
			return a.Cluster < b.Cluster
		}
		return a.Name < b.Name
	})
	return items, nil
}

func path0(cluster string) string { return "clusters/" + cluster + "/" }

func clusterName(cs []store.Cluster, id int64) string {
	for _, c := range cs {
		if c.ID == id {
			return c.Name
		}
	}
	return ""
}

func (s *Service) planCluster(ctx context.Context, c store.Cluster, dc dirCluster) Item {
	it := Item{Kind: "cluster", Cluster: c.Name, Path: dc.filePth, clusterID: c.ID, kind: c.Kind}
	want := dc.file.normalized()
	if c.Kind == store.KindKubeconfig {
		if len(want.Addons) > 0 || want.TLS != nil {
			it.Action, it.Error = ActionInvalid, "this cluster was not built by minikloud: it has no add-ons or ACME email, only an issuer"
			return it
		}
	} else if want.Issuer != "" {
		it.Action, it.Error = ActionInvalid, "issuer is for a cluster minikloud did not build; this one uses tls.email"
		return it
	}
	for _, name := range want.Addons {
		comp, ok := s.pe.Bundle().Lookup(name)
		if !ok || !comp.Optional {
			it.Action, it.Error = ActionInvalid, fmt.Sprintf("%q is not an optional platform component", name)
			return it
		}
	}
	if want.TLS != nil && (len(want.TLS.Email) > 254 || !emailRe.MatchString(want.TLS.Email)) {
		it.Action, it.Error = ActionInvalid, "tls.email is not an email address"
		return it
	}
	cur, err := s.currentCluster(ctx, c)
	if err != nil {
		it.Action, it.Error = ActionInvalid, err.Error()
		return it
	}
	a, _ := cur.marshal()
	b, _ := want.marshal()
	it.cf = &want
	if string(a) == string(b) {
		it.Action = ActionUnchanged
		return it
	}
	it.Action = ActionUpdate
	it.Diff = lineDiff(string(a), string(b))
	it.Note = "the platform is not applied by this; apply it on the cluster page"
	return it
}

func (s *Service) currentCluster(ctx context.Context, c store.Cluster) (clusterFile, error) {
	addons, err := s.st.ClusterAddons(ctx, c.ID)
	if err != nil {
		return clusterFile{}, err
	}
	cf := clusterFile{Addons: addons, Issuer: c.Issuer}
	if c.ACMEEmail != "" {
		cf.TLS = &tlsFile{Email: c.ACMEEmail, Staging: c.ACMEStaging}
	}
	return cf, nil
}

func (s *Service) planApp(ctx context.Context, it *Item, c store.Cluster, da dirApp, apps map[string]store.App, pending bool) {
	it.clusterID = c.ID
	invalid := func(format string, args ...any) { it.Action, it.Error = ActionInvalid, fmt.Sprintf(format, args...) }
	sp, err := s.check(ctx, da.spec)
	if err != nil {
		invalid("%v", err)
		return
	}
	app, exists := apps[da.name]
	if !exists {
		next, err := deploy.Prepare(sp)
		if err != nil {
			invalid("%v", err)
			return
		}
		it.Action, it.sp = ActionCreate, next
		b, _ := spec.MarshalPublic(next)
		it.Diff = lineDiff("", string(b))
		return
	}
	switch {
	case app.Environment != "":
		invalid("the app is a deployment in the %s environment, which git sync does not manage", app.Environment)
		return
	case app.ClusterID != c.ID:
		invalid("the app runs on another cluster; moving an app between clusters is not supported")
		return
	}
	prev, err := s.de.RawSpec(app)
	if err != nil {
		invalid("%v", err)
		return
	}
	next, err := deploy.Prepare(deploy.MergeSecrets(prev, sp))
	if err != nil {
		invalid("%v", err)
		return
	}
	a, _ := spec.MarshalPublic(prev)
	b, _ := spec.MarshalPublic(next)
	it.appID, it.sp = app.ID, next
	if string(a) == string(b) {
		it.Action = ActionUnchanged
		if pending {
			it.Action, it.Pending, it.Note = ActionDeploy, true, "saved, but not deployed yet"
		}
		return
	}
	it.Action = ActionUpdate
	it.Diff = lineDiff(string(a), string(b))
}

// summary counts what a plan would do.
func summary(items []Item) (changes, invalid int) {
	for _, it := range items {
		switch {
		case it.Action == ActionInvalid:
			invalid++
		case it.changes():
			changes++
		}
	}
	return
}

func describe(items []Item) string {
	changes, invalid := summary(items)
	var parts []string
	if invalid > 0 {
		parts = append(parts, fmt.Sprintf("%d invalid", invalid))
	}
	parts = append(parts, fmt.Sprintf("%d to change", changes))
	return strings.Join(parts, ", ")
}

// previous reads the last sync run: the apps it saved and could not deploy,
// and the apps it managed, which are the ones pruning may delete.
func (s *Service) previous(ctx context.Context) (pending, managed map[string]bool) {
	pending, managed = map[string]bool{}, map[string]bool{}
	g, err := s.st.GitSync(ctx)
	if err != nil || len(g.Report) == 0 {
		return
	}
	var r Report
	if json.Unmarshal(g.Report, &r) != nil || r.Mode != store.GitSyncSync {
		return
	}
	for _, it := range r.Items {
		if it.Kind != "app" || it.Name == "" {
			continue
		}
		if it.Pending {
			pending[it.Name] = true
		}
		if (it.Action != ActionInvalid && it.Action != ActionOrphan) || it.Removed {
			managed[it.Name] = true
		}
	}
	return
}

// pruneBlock says why an app must not be deleted by a run, or "".
func (s *Service) pruneBlock(a store.App) string {
	if a.Status == store.AppDeploying {
		return "it is being deployed"
	}
	raw, err := s.de.RawSpec(a)
	if err != nil {
		return err.Error()
	}
	if len(raw.Attachments) > 0 {
		return "it has a database, and deleting the app deletes its data; delete it in minikloud"
	}
	return ""
}
