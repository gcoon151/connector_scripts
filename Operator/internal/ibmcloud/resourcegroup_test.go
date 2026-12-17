package ibmcloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// With no resource group configured, Create must look up the account default and send it,
// because the create mutation requires resourceGroupID (a real run failed with "found null").
func TestCreateUsesAccountDefaultResourceGroupWhenNoneGiven(t *testing.T) {
	var gotInput map[string]any
	var gotHdr http.Header
	var rcAccount, rcAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("/identity/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fakeJWT("acct123"), "expires_in": 3600})
	})
	mux.HandleFunc("/v3/resource_groups", func(w http.ResponseWriter, r *http.Request) {
		rcAccount = r.URL.Query().Get("account_id")
		rcAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{"resources": []any{
			map[string]any{"id": "rg-other", "default": false},
			map[string]any{"id": "rg-default", "default": true},
		}})
	})
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotInput = body.Variables["input"].(map[string]any)
		gotHdr = r.Header
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"createSatelliteConnector": map[string]any{
			"satelliteConnector": map[string]any{"id": "ID1", "name": "n"}}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c := New("us-east", "") // no resource group
	c.IAMURL, c.GraphQLURL, c.ResourceControllerURL = srv.URL, srv.URL+"/graphql", srv.URL
	if err := c.Authenticate(context.Background(), testKey); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(context.Background(), "n"); err != nil {
		t.Fatal(err)
	}
	if gotInput["resourceGroupID"] != "rg-default" {
		t.Fatalf("resourceGroupID = %v, want rg-default", gotInput["resourceGroupID"])
	}
	if gotHdr.Get("X-Auth-Resource-Group") != "rg-default" {
		t.Fatalf("X-Auth-Resource-Group = %q", gotHdr.Get("X-Auth-Resource-Group"))
	}
	if rcAccount != "acct123" || rcAuth == "" {
		t.Fatalf("lookup should use the token's account; got account=%q auth-set=%v", rcAccount, rcAuth != "")
	}
}

func TestCreateFailsClearlyWhenNoDefaultResourceGroup(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/identity/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fakeJWT("acct123"), "expires_in": 3600})
	})
	mux.HandleFunc("/v3/resource_groups", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"resources": []any{map[string]any{"id": "x", "default": false}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := New("us-east", "")
	c.IAMURL, c.GraphQLURL, c.ResourceControllerURL = srv.URL, srv.URL+"/graphql", srv.URL
	_ = c.Authenticate(context.Background(), testKey)
	_, err := c.Create(context.Background(), "n")
	if err == nil || err.Error() != "no default resource group found in the account; set spec.resourceGroupID" {
		t.Fatalf("unexpected error: %v", err)
	}
}
