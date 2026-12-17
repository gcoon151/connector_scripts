// Package ibmcloud is a small client for what the operator needs from IBM Cloud:
// exchange an API key for an IAM token, and create / find / get Satellite Connectors
// through the containers GraphQL API (see notes/satellite-connector-api.md).
//
// It deliberately uses only net/http. Nothing here logs or returns the API key or token.
package ibmcloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultIAMURL     = "https://iam.cloud.ibm.com"
	DefaultGraphQLURL = "https://containers.cloud.ibm.com/graphql"
	// DefaultResourceControllerURL is used to look up the account's default resource group.
	DefaultResourceControllerURL = "https://resource-controller.cloud.ibm.com"
)

// ErrNotFound is returned when a connector does not exist.
var ErrNotFound = errors.New("connector not found")

// ErrInvalidKey is returned (wrapped) when IAM rejects the API key itself (unknown, revoked, locked or
// malformed). Other failures (network, 5xx) are NOT this error: they are transient and worth retrying.
var ErrInvalidKey = errors.New("IBM Cloud rejected the API key")

// Connector is the subset of a Satellite Connector the operator cares about.
type Connector struct {
	ID    string
	Name  string
	State string
}

// Deleting reports whether the connector is being (or has been) removed.
func (c Connector) Deleting() bool {
	return strings.EqualFold(c.State, "deleting") || strings.EqualFold(c.State, "deleted")
}

// Client talks to IAM and the containers GraphQL endpoint.
type Client struct {
	HTTP       *http.Client
	IAMURL     string
	GraphQLURL string
	// ResourceControllerURL is the Resource Controller base URL (default resource group lookup).
	ResourceControllerURL string
	Region                string
	// ResourceGroupID is sent as X-Auth-Resource-Group and used when creating connectors.
	ResourceGroupID string

	token     string
	accountID string
	expiry    time.Time
}

// New returns a Client with default endpoints.
func New(region, resourceGroupID string) *Client {
	return &Client{
		HTTP:                  &http.Client{Timeout: 30 * time.Second},
		IAMURL:                DefaultIAMURL,
		GraphQLURL:            DefaultGraphQLURL,
		ResourceControllerURL: DefaultResourceControllerURL,
		Region:                region,
		ResourceGroupID:       resourceGroupID,
	}
}

// Authenticate exchanges the API key for an IAM access token and records the account ID.
func (c *Client) Authenticate(ctx context.Context, apiKey string) error {
	form := url.Values{}
	form.Set("grant_type", "urn:ibm:params:oauth:grant-type:apikey")
	form.Set("apikey", apiKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.IAMURL+"/identity/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("IAM token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		// The body can describe the error (e.g. invalid key); it does not echo the key.
		msg := fmt.Sprintf("IAM token request returned HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: %s", ErrInvalidKey, msg)
		}
		return errors.New(msg)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil || tr.AccessToken == "" {
		return errors.New("IAM token response had no access_token")
	}
	acct, err := accountFromToken(tr.AccessToken)
	if err != nil {
		return err
	}
	c.token = tr.AccessToken
	c.accountID = acct
	c.expiry = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
	return nil
}

// AuthenticateWithCRToken exchanges a Kubernetes/OpenShift projected Service Account token (cr_token)
// and an IAM Trusted Profile ID for an IAM access token.
func (c *Client) AuthenticateWithCRToken(ctx context.Context, crToken, profileID string) error {
	form := url.Values{}
	form.Set("grant_type", "urn:ibm:params:oauth:grant-type:cr-token")
	form.Set("cr_token", crToken)
	form.Set("profile_id", profileID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.IAMURL+"/identity/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("IAM cr-token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("IAM cr-token request returned HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: %s", ErrInvalidKey, msg)
		}
		return errors.New(msg)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil || tr.AccessToken == "" {
		return errors.New("IAM cr-token response had no access_token")
	}
	acct, err := accountFromToken(tr.AccessToken)
	if err != nil {
		return err
	}
	c.token = tr.AccessToken
	c.accountID = acct
	c.expiry = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
	return nil
}

// AccountID is the IBM Cloud account the API key belongs to (valid after Authenticate).
func (c *Client) AccountID() string { return c.accountID }

// accountFromToken reads the account id (account.bss) from the JWT payload. The signature is not
// verified: the token came straight from IAM over TLS and is only used to pick a header value.
func accountFromToken(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", errors.New("IAM token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", errors.New("IAM token payload is not valid base64")
	}
	var claims struct {
		Account struct {
			BSS string `json:"bss"`
		} `json:"account"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Account.BSS == "" {
		return "", errors.New("IAM token has no account.bss claim")
	}
	return claims.Account.BSS, nil
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func (c *Client) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	if c.token == "" {
		return errors.New("not authenticated")
	}
	payload, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.GraphQLURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Region", c.Region)
	req.Header.Set("X-Auth-Resource-Account", c.accountID)
	if c.ResourceGroupID != "" {
		req.Header.Set("X-Auth-Resource-Group", c.ResourceGroupID)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("graphql request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("graphql returned HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	var gr gqlResponse
	if err := json.Unmarshal(body, &gr); err != nil {
		return fmt.Errorf("graphql response was not JSON: %w", err)
	}
	if len(gr.Errors) > 0 {
		return fmt.Errorf("graphql error: %s", gr.Errors[0].Message)
	}
	return json.Unmarshal(gr.Data, out)
}

// ensureResourceGroup fills c.ResourceGroupID with the account's default resource group when none was
// given. The create mutation requires a resource group (resourceGroupID is String!), and the ibmcloud CLI
// does the same lookup (GET /v3/resource_groups, the entry with "default": true).
func (c *Client) ensureResourceGroup(ctx context.Context) error {
	if c.ResourceGroupID != "" {
		return nil
	}
	if c.token == "" {
		return errors.New("not authenticated")
	}
	u := c.ResourceControllerURL + "/v3/resource_groups?account_id=" + url.QueryEscape(c.accountID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("resource group lookup failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("resource group lookup returned HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	var out struct {
		Resources []struct {
			ID      string `json:"id"`
			Default bool   `json:"default"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fmt.Errorf("resource group response was not JSON: %w", err)
	}
	for _, g := range out.Resources {
		if g.Default {
			c.ResourceGroupID = g.ID
			return nil
		}
	}
	if len(out.Resources) > 0 {
		c.ResourceGroupID = out.Resources[0].ID
		return nil
	}
	return errors.New("no default resource group found in the account; set spec.resourceGroupID")
}

// Create orders a new connector and returns its ID.
func (c *Client) Create(ctx context.Context, name string) (Connector, error) {
	const q = `mutation($input: CreateSatelliteConnectorInput!) {
  createSatelliteConnector(input: $input) { satelliteConnector { id name } } }`
	if err := c.ensureResourceGroup(ctx); err != nil {
		return Connector{}, err
	}
	input := map[string]any{"name": name, "regionName": c.Region, "resourceGroupID": c.ResourceGroupID}
	var out struct {
		Create struct {
			Connector struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"satelliteConnector"`
		} `json:"createSatelliteConnector"`
	}
	if err := c.graphql(ctx, q, map[string]any{"input": input}, &out); err != nil {
		return Connector{}, err
	}
	if out.Create.Connector.ID == "" {
		return Connector{}, errors.New("create returned no connector id")
	}
	return Connector{ID: out.Create.Connector.ID, Name: out.Create.Connector.Name}, nil
}

// Remove asks IBM Cloud to delete the connector. The call returns at once; deletion is asynchronous, so
// callers must poll Get until it returns ErrNotFound (or a state of "deleted").
func (c *Client) Remove(ctx context.Context, id string) error {
	const q = `mutation($input: RemoveSatelliteConnectorInput!) {
  removeSatelliteConnector(input: $input) { satelliteConnector { id name } } }`
	if err := c.ensureResourceGroup(ctx); err != nil {
		return err
	}
	var out struct {
		Remove struct {
			Connector struct {
				ID string `json:"id"`
			} `json:"satelliteConnector"`
		} `json:"removeSatelliteConnector"`
	}
	return c.graphql(ctx, q, map[string]any{"input": map[string]any{"id": id}}, &out)
}

// Get returns the connector with the given ID, or ErrNotFound.
func (c *Client) Get(ctx context.Context, id string) (Connector, error) {
	const q = `query($id: ID!) { node(id: $id) { ... on SatelliteConnector { id name state } } }`
	if err := c.ensureResourceGroup(ctx); err != nil {
		return Connector{}, err
	}
	var out struct {
		Node *struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"node"`
	}
	if err := c.graphql(ctx, q, map[string]any{"id": id}, &out); err != nil {
		return Connector{}, err
	}
	if out.Node == nil || out.Node.ID == "" {
		return Connector{}, ErrNotFound
	}
	return Connector{ID: out.Node.ID, Name: out.Node.Name, State: out.Node.State}, nil
}

// FindByName pages through all connectors and returns the first live one with this name, or ErrNotFound.
// Connectors that are being deleted are skipped so a re-created name is not mistaken for the old one.
func (c *Client) FindByName(ctx context.Context, name string) (Connector, error) {
	const q = `query($first: Int, $after: String) { satelliteConnectors(first: $first, after: $after) {
  edges { node { id name state } } pageInfo { endCursor hasNextPage } } }`
	if err := c.ensureResourceGroup(ctx); err != nil {
		return Connector{}, err
	}
	after := ""
	for {
		vars := map[string]any{"first": 50}
		if after != "" {
			vars["after"] = after
		}
		var out struct {
			List struct {
				Edges []struct {
					Node struct {
						ID    string `json:"id"`
						Name  string `json:"name"`
						State string `json:"state"`
					} `json:"node"`
				} `json:"edges"`
				PageInfo struct {
					EndCursor   string `json:"endCursor"`
					HasNextPage bool   `json:"hasNextPage"`
				} `json:"pageInfo"`
			} `json:"satelliteConnectors"`
		}
		if err := c.graphql(ctx, q, vars, &out); err != nil {
			return Connector{}, err
		}
		for _, e := range out.List.Edges {
			cn := Connector{ID: e.Node.ID, Name: e.Node.Name, State: e.Node.State}
			if cn.Name == name && !cn.Deleting() {
				return cn, nil
			}
		}
		if !out.List.PageInfo.HasNextPage || out.List.PageInfo.EndCursor == "" {
			return Connector{}, ErrNotFound
		}
		after = out.List.PageInfo.EndCursor
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
