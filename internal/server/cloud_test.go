package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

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
