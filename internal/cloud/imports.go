package cloud

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"minikloud/internal/store"
)

// Importing shows things that already exist in a cloud account. It only ever
// reads from the provider, so it works the same with a read-only account, and
// what is imported is kept apart from what minikloud made: nothing that
// destroys a server or a resource can reach it.

// Kinds of thing that can be imported.
const (
	KindBucket   = "bucket"
	KindDatabase = "database"
	KindCache    = "cache"
	KindServer   = "server"
	KindSecret   = "secret"
	KindCluster  = "cluster"
)

// ImportKinds lists them.
var ImportKinds = []string{KindBucket, KindDatabase, KindCache, KindServer, KindSecret, KindCluster}

// Found is a thing seen in a cloud account.
type Found struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Region string            `json:"region"`
	Tags   map[string]string `json:"tags"`
	// Details are what is known of it from listing alone.
	Details map[string]string `json:"details"`
}

// Discovery is what a look at an account found.
type Discovery struct {
	Items []Found
	// TagsError says why the items have no tags, when they could not be read.
	// The rest of the discovery is still good.
	TagsError string
	// Scanned are the regions that were looked in, for things that are listed
	// region by region. Nil when one look covers the account.
	Scanned map[string]bool
	// RegionsError says which regions could not be looked in.
	RegionsError string
}

// source finds and describes one kind of thing at one provider. It must only
// read.
type source interface {
	discover(ctx context.Context) (Discovery, error)
	// details are the further facts shown for an imported thing.
	details(ctx context.Context, f Found) (map[string]string, error)
}

func newSource(provider, kind, token string) (source, error) {
	switch {
	case provider == Hetzner && kind == KindServer:
		return newHetznerServers(token), nil
	case provider == AWS:
		cfg, err := importConfig(token)
		if err != nil {
			return nil, err
		}
		switch kind {
		case KindBucket:
			return newS3Source(cfg), nil
		case KindDatabase:
			return &regional{cfg: cfg, list: listDatabases}, nil
		case KindCache:
			return &regional{cfg: cfg, list: listCaches}, nil
		case KindServer:
			return &regional{cfg: cfg, list: listInstances}, nil
		case KindSecret:
			return &regional{cfg: cfg, list: listSecrets}, nil
		case KindCluster:
			return newEKSSource(cfg), nil
		}
	}
	return nil, invalid("minikloud cannot import a %s from %s yet", kind, provider)
}

func (p *Provisioner) source(ctx context.Context, accountID int64, kind string) (source, error) {
	_, a, token, err := p.openWithToken(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return p.sources(a.Provider, kind, token)
}

// Candidate is a found thing, and whether it is imported already.
type Candidate struct {
	Found
	Imported bool `json:"imported"`
}

// Discover lists what of a kind is in an account, to pick imports from.
func (p *Provisioner) Discover(ctx context.Context, accountID int64, kind string) ([]Candidate, string, error) {
	src, err := p.source(ctx, accountID, kind)
	if err != nil {
		return nil, "", err
	}
	d, err := src.discover(ctx)
	if err != nil {
		return nil, "", err
	}
	have, err := p.store.CloudImports(ctx, kind)
	if err != nil {
		return nil, "", err
	}
	imported := map[string]bool{}
	for _, c := range have {
		if c.AccountID == accountID {
			imported[c.ExternalID] = true
		}
	}
	// A server minikloud made is a node already.
	own := map[string]bool{}
	if kind == KindServer {
		if own, err = p.store.CloudServerIDs(ctx, accountID); err != nil {
			return nil, "", err
		}
	}
	out := make([]Candidate, 0, len(d.Items))
	for _, f := range d.Items {
		if own[f.ID] {
			continue
		}
		if f.Tags == nil {
			f.Tags = map[string]string{}
		}
		out = append(out, Candidate{Found: f, Imported: imported[f.ID]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	var warnings []string
	for _, w := range []string{d.RegionsError, d.TagsError} {
		if w != "" {
			warnings = append(warnings, w)
		}
	}
	return out, strings.Join(warnings, ". "), nil
}

// MaxImport bounds one request.
const MaxImport = 500

// Import records the picked things. Each is looked up at the provider, so only
// what is really in the account is imported.
func (p *Provisioner) Import(ctx context.Context, accountID int64, kind string, ids []string) (int, error) {
	if len(ids) == 0 || len(ids) > MaxImport {
		return 0, invalid("pick between 1 and %d things to import", MaxImport)
	}
	src, err := p.source(ctx, accountID, kind)
	if err != nil {
		return 0, err
	}
	d, err := src.discover(ctx)
	if err != nil {
		return 0, err
	}
	found := map[string]Found{}
	for _, f := range d.Items {
		found[f.ID] = f
	}
	var picked []store.CloudImport
	for _, id := range ids {
		f, ok := found[id]
		if !ok {
			return 0, invalid("%s is not in the account: refresh the list and pick again", id)
		}
		picked = append(picked, store.CloudImport{AccountID: accountID, Kind: kind, ExternalID: f.ID, Name: f.Name, Region: f.Region, Tags: f.Tags, Details: f.Details})
	}
	p.describe(ctx, src, picked)
	for _, c := range picked {
		if err := p.store.SaveCloudImport(ctx, c); err != nil {
			return 0, err
		}
	}
	return len(picked), nil
}

// describe fills in the details of imports, a few at a time.
func (p *Provisioner) describe(ctx context.Context, src source, imports []store.CloudImport) {
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i := range imports {
		c := &imports[i]
		if c.Status == store.ImportMissing {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			d, err := src.details(ctx, Found{ID: c.ExternalID, Name: c.Name, Region: c.Region, Details: c.Details})
			if err != nil {
				c.Status, c.Message = store.ImportError, err.Error()
				return
			}
			c.Status, c.Message, c.Details = store.ImportOK, "", d
			if k, ok := src.(clusterSource); ok {
				lookInside(ctx, k, c)
			}
		}()
	}
	wg.Wait()
}

// lookInside fetches the nodes of a cluster. A cluster that cannot be looked
// inside is still imported, with the reason, and keeps the nodes last seen.
func lookInside(ctx context.Context, src clusterSource, c *store.CloudImport) {
	k, err := src.kube(ctx, c.Region, c.Name)
	if err == nil {
		var nodes []store.ImportNode
		if nodes, err = k.nodes(ctx); err == nil {
			c.Nodes = nodes
			return
		}
	}
	c.Status, c.Message = store.ImportError, err.Error()
}

// RefreshImports looks again at everything imported of a kind: what changed,
// and what is gone.
func (p *Provisioner) RefreshImports(ctx context.Context, kind string) error {
	all, err := p.store.CloudImports(ctx, kind)
	if err != nil {
		return err
	}
	byAccount := map[int64][]store.CloudImport{}
	for _, c := range all {
		byAccount[c.AccountID] = append(byAccount[c.AccountID], c)
	}
	for accountID, imports := range byAccount {
		src, err := p.source(ctx, accountID, kind)
		var d Discovery
		if err == nil {
			d, err = src.discover(ctx)
		}
		if err != nil {
			// Not being able to look says nothing about whether it is there.
			for _, c := range imports {
				c.Status, c.Message = store.ImportError, fmt.Sprintf("could not check: %v", err)
				if err := p.store.UpdateCloudImport(ctx, c); err != nil {
					return err
				}
			}
			continue
		}
		found := map[string]Found{}
		for _, f := range d.Items {
			found[f.ID] = f
		}
		for i := range imports {
			c := &imports[i]
			f, ok := found[c.ExternalID]
			if !ok && d.Scanned != nil && !d.Scanned[c.Region] {
				// Its region did not answer, which says nothing about the thing.
				c.Status, c.Message = store.ImportError, "could not check: "+c.Region+" could not be looked at"
				continue
			}
			if !ok {
				c.Status, c.Message = store.ImportMissing, "it is no longer in the account"
				continue
			}
			c.Status, c.Name, c.Region = "", f.Name, f.Region
			if f.Details != nil {
				c.Details = f.Details
			}
			if d.TagsError == "" {
				c.Tags = f.Tags
			}
		}
		var seen []store.CloudImport
		var at []int
		for i, c := range imports {
			if c.Status == "" {
				seen, at = append(seen, c), append(at, i)
			}
		}
		p.describe(ctx, src, seen)
		for j, i := range at {
			imports[i] = seen[j]
		}
		for _, c := range imports {
			if err := p.store.UpdateCloudImport(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// RunImports keeps what is imported up to date until ctx ends.
func (p *Provisioner) RunImports(ctx context.Context, every time.Duration, warn func(error)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, kind := range ImportKinds {
				if err := p.RefreshImports(ctx, kind); err != nil {
					warn(err)
				}
			}
		}
	}
}
