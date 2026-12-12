package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"minikloud/internal/store"
)

func TestCloudNodesAreDestroyedNotForgotten(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	ctx := t.Context()

	acct, err := st.CreateCloudAccount(ctx, "hz", "hetzner", []byte("sealed-token-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := st.CreateNode(ctx, store.Node{Name: "prod-1", Host: "203.0.113.1", Port: 22, Username: "root"})
	if err := st.AddCloudServer(ctx, store.CloudServer{NodeID: n.ID, AccountID: acct.ID, ProviderID: "101"}); err != nil {
		t.Fatal(err)
	}

	// Accounts list without their tokens.
	rec := do(h, "GET", "/api/cloud/accounts", "", cookie)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sealed-token") || !strings.Contains(rec.Body.String(), `"hz"`) {
		t.Fatalf("accounts: %d %s", rec.Code, rec.Body)
	}

	// The node says it is a cloud server, so the UI offers Destroy.
	rec = do(h, "GET", "/api/nodes/"+itoa(n.ID), "", cookie)
	var v nodeView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if !v.Cloud {
		t.Fatalf("node view: %s", rec.Body)
	}

	// Deleting only its record would leave the server running and billed.
	rec = do(h, "DELETE", "/api/nodes/"+itoa(n.ID), "", cookie)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "destroy it instead") {
		t.Fatalf("delete a cloud node: %d %s", rec.Code, rec.Body)
	}
	if _, err := st.Node(ctx, n.ID); err != nil {
		t.Fatalf("the node was deleted: %v", err)
	}

	// An account with servers cannot be removed: its token is how they are deleted.
	rec = do(h, "DELETE", "/api/cloud/accounts/"+itoa(acct.ID), "", cookie)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete an account in use: %d %s", rec.Code, rec.Body)
	}

	// A machine minikloud did not create is refused by Destroy.
	own, _ := st.CreateNode(ctx, store.Node{Name: "mine", Host: "10.0.0.9", Port: 22, Username: "root"})
	if rec := do(h, "POST", "/api/nodes/"+itoa(own.ID)+"/destroy", "{}", cookie); rec.Code != http.StatusConflict {
		t.Fatalf("destroy a machine of the user's: %d %s", rec.Code, rec.Body)
	}
}

func TestTerraformExport(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	ctx := t.Context()
	c, _ := st.CreateCluster(ctx, "prod", "tok")
	path := "/api/clusters/" + itoa(c.ID) + "/terraform"

	// A cluster without servers of minikloud's has nothing to export.
	if rec := do(h, "GET", path, "", cookie); rec.Code != http.StatusConflict {
		t.Fatalf("no servers: %d %s", rec.Code, rec.Body)
	}

	acct, _ := st.CreateCloudAccount(ctx, "aws", "aws", []byte("sealed"))
	n, _ := st.CreateNode(ctx, store.Node{Name: "prod-1", Host: "203.0.113.1", Port: 22, Username: "root"})
	st.SetNodeCluster(ctx, n.ID, &c.ID)
	if err := st.AddCloudServer(ctx, store.CloudServer{NodeID: n.ID, AccountID: acct.ID, ProviderID: "eu-west-1/i-1", Location: "eu-west-1", Size: "t4g.medium"}); err != nil {
		t.Fatal(err)
	}
	// Servers made through AWS's API have no Terraform state, and none can be made for them.
	if rec := do(h, "GET", path, "", cookie); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "cannot take over servers at aws") {
		t.Fatalf("native servers at AWS: %d %s", rec.Code, rec.Body)
	}

	h2, st3 := newTestServer(t, nil)
	cookie2 := login(t, h2, st3)
	c2, _ := st3.CreateCluster(ctx, "prod", "tok")
	acct2, _ := st3.CreateCloudAccount(ctx, "hz", "hetzner", []byte("sealed"))
	n2, _ := st3.CreateNode(ctx, store.Node{Name: "prod-1", Host: "203.0.113.1", Port: 22, Username: "root"})
	st3.SetNodeCluster(ctx, n2.ID, &c2.ID)
	if err := st3.AddCloudServer(ctx, store.CloudServer{NodeID: n2.ID, AccountID: acct2.ID, ProviderID: "101", Location: "fsn1", Size: "cx22", Driver: "terraform"}); err != nil {
		t.Fatal(err)
	}
	rec := do(h2, "GET", "/api/clusters/"+itoa(c2.ID)+"/terraform", "", cookie2)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range zr.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		got[f.Name] = string(b)
	}
	if !strings.Contains(got["main.tf"], `hcloud_server`) || !strings.Contains(got["main.tf"], `"prod-1" = {`) ||
		!strings.Contains(got["backend.tf"], `/api/tfstate/cluster-prod`) || got["README.md"] == "" {
		t.Fatalf("files: %v", got)
	}
	if strings.Contains(got["main.tf"], "sealed") || strings.Contains(got["backend.tf"], "mk_") {
		t.Error("a secret is in the export")
	}
}

func TestCloudStatusAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	ctx := t.Context()
	c, _ := st.CreateCluster(ctx, "prod", "tok")
	path := "/api/clusters/" + itoa(c.ID) + "/cloud"

	if rec := do(h, "GET", path, "", cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("a cluster minikloud made nothing for: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", path+"/reconcile", `{}`, cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("reconcile it: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", path, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a login: %d", rec.Code)
	}

	acct, _ := st.CreateCloudAccount(ctx, "hz", "hetzner", []byte("sealed"))
	if _, err := st.SetCloudDesired(ctx, store.CloudDesired{ClusterID: c.ID, AccountID: acct.ID, Size: "cx22", Location: "fsn1", Count: 3}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.CloudAttemptFailed(ctx, c.ID, 1, "quota exceeded (resource_limit_exceeded)", time.Now().Add(time.Minute), false); err != nil {
		t.Fatal(err)
	}
	rec := do(h, "GET", path, "", cookie)
	var v cloudStatusView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if rec.Code != http.StatusOK || v.Wanted != 3 || v.Actual != 0 || v.Status != "pending" || v.Attempts != 1 ||
		!strings.Contains(v.Message, "quota exceeded") || v.NextTry == nil || v.Working || v.Size != "cx22" || v.Location != "fsn1" {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
}

func TestReplaceAndAdoptAreGuarded(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	ctx := t.Context()
	c, _ := st.CreateCluster(ctx, "prod", "tok")
	own, _ := st.CreateNode(ctx, store.Node{Name: "mine", Host: "10.0.0.9", Port: 22, Username: "root"})

	// A machine of the user's is not minikloud's to replace.
	if rec := do(h, "POST", "/api/nodes/"+itoa(own.ID)+"/replace", `{}`, cookie); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "did not create") {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	// There is no Terraform in these tests, and nothing to take over.
	if rec := do(h, "POST", "/api/clusters/"+itoa(c.ID)+"/terraform/adopt", `{}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("adopt: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", "/api/nodes/"+itoa(own.ID)+"/replace", `{}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a login: %d", rec.Code)
	}
}
