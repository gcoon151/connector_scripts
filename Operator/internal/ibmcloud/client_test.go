package ibmcloud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testKey = "SUPER-SECRET-KEY"

func fakeJWT(account string) string {
	p, _ := json.Marshal(map[string]any{"account": map[string]string{"bss": account}})
	return "h." + base64.RawURLEncoding.EncodeToString(p) + ".s"
}

// newFake returns a client wired to a fake IAM + GraphQL server. handler receives the GraphQL query text and variables.
func newFake(t *testing.T, handler func(q string, vars map[string]any, r *http.Request) any) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/identity/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		grantType := r.Form.Get("grant_type")
		if grantType == "urn:ibm:params:oauth:grant-type:cr-token" {
			if r.Form.Get("cr_token") == "valid-cr-token" && r.Form.Get("profile_id") == "Profile-123" {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fakeJWT("acct123"), "expires_in": 3600})
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"errorMessage":"Invalid CR token or profile ID"}`)
			return
		}
		if r.Form.Get("apikey") != testKey {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"errorMessage":"Provided API key could not be found"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fakeJWT("acct123"), "expires_in": 3600})
	})
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": handler(body.Query, body.Variables, r)})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := New("us-east", "rg1")
	c.IAMURL = srv.URL
	c.GraphQLURL = srv.URL + "/graphql"
	return c
}

func TestAuthenticateSetsAccountAndRejectsBadKey(t *testing.T) {
	c := newFake(t, func(string, map[string]any, *http.Request) any { return nil })
	if err := c.Authenticate(context.Background(), testKey); err != nil {
		t.Fatal(err)
	}
	if c.AccountID() != "acct123" {
		t.Fatalf("account = %q", c.AccountID())
	}
	err := c.Authenticate(context.Background(), "wrong-key-value")
	if err == nil {
		t.Fatal("expected error for bad key")
	}
	if strings.Contains(err.Error(), "wrong-key-value") {
		t.Fatal("error leaks the API key")
	}
}

func TestAuthenticateWithCRToken(t *testing.T) {
	c := newFake(t, func(string, map[string]any, *http.Request) any { return nil })
	if err := c.AuthenticateWithCRToken(context.Background(), "valid-cr-token", "Profile-123"); err != nil {
		t.Fatalf("expected successful cr-token auth: %v", err)
	}
	if c.AccountID() != "acct123" {
		t.Fatalf("account = %q, want acct123", c.AccountID())
	}
	if err := c.AuthenticateWithCRToken(context.Background(), "invalid-token", "Profile-123"); err == nil {
		t.Fatal("expected error for invalid cr-token")
	}
}

func TestCreateSendsHeadersAndInput(t *testing.T) {
	var gotHdr http.Header
	var gotInput map[string]any
	c := newFake(t, func(q string, vars map[string]any, r *http.Request) any {
		gotHdr = r.Header
		gotInput = vars["input"].(map[string]any)
		return map[string]any{"createSatelliteConnector": map[string]any{"satelliteConnector": map[string]any{"id": "ID1", "name": "n"}}}
	})
	if err := c.Authenticate(context.Background(), testKey); err != nil {
		t.Fatal(err)
	}
	got, err := c.Create(context.Background(), "n")
	if err != nil || got.ID != "ID1" {
		t.Fatalf("got %+v err %v", got, err)
	}
	if gotHdr.Get("X-Region") != "us-east" || gotHdr.Get("X-Auth-Resource-Account") != "acct123" || gotHdr.Get("X-Auth-Resource-Group") != "rg1" {
		t.Fatalf("headers wrong: %v", gotHdr)
	}
	if gotInput["name"] != "n" || gotInput["regionName"] != "us-east" || gotInput["resourceGroupID"] != "rg1" {
		t.Fatalf("input wrong: %v", gotInput)
	}
}

func TestGetNotFound(t *testing.T) {
	c := newFake(t, func(string, map[string]any, *http.Request) any { return map[string]any{"node": nil} })
	_ = c.Authenticate(context.Background(), testKey)
	if _, err := c.Get(context.Background(), "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestFindByNamePaginatesAndSkipsDeleting(t *testing.T) {
	c := newFake(t, func(q string, vars map[string]any, r *http.Request) any {
		node := func(id, name, state string) map[string]any {
			return map[string]any{"node": map[string]any{"id": id, "name": name, "state": state}}
		}
		if vars["after"] == nil {
			return map[string]any{"satelliteConnectors": map[string]any{
				"edges":    []any{node("old", "mine", "deleting"), node("other", "other", "CREATED")},
				"pageInfo": map[string]any{"endCursor": "c1", "hasNextPage": true}}}
		}
		return map[string]any{"satelliteConnectors": map[string]any{
			"edges":    []any{node("live", "mine", "CREATED")},
			"pageInfo": map[string]any{"endCursor": "c2", "hasNextPage": false}}}
	})
	_ = c.Authenticate(context.Background(), testKey)
	got, err := c.FindByName(context.Background(), "mine")
	if err != nil || got.ID != "live" {
		t.Fatalf("got %+v err %v", got, err)
	}
	if _, err := c.FindByName(context.Background(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestServerErrorIsNotAnInvalidKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	c := New("us-east", "rg1")
	c.IAMURL = srv.URL
	err := c.Authenticate(context.Background(), testKey)
	if err == nil || errors.Is(err, ErrInvalidKey) {
		t.Fatalf("a 503 is transient, not a bad key: %v", err)
	}
}

func TestRemoveSendsMutationWithID(t *testing.T) {
	var q string
	var in map[string]any
	c := newFake(t, func(query string, vars map[string]any, r *http.Request) any {
		q, in = query, vars["input"].(map[string]any)
		return map[string]any{"removeSatelliteConnector": map[string]any{"satelliteConnector": map[string]any{"id": "ID1", "name": "n"}}}
	})
	_ = c.Authenticate(context.Background(), testKey)
	if err := c.Remove(context.Background(), "ID1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(q, "removeSatelliteConnector") || in["id"] != "ID1" {
		t.Fatalf("query=%q input=%v", q, in)
	}
}
