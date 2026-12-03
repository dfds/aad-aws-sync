package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.dfds.cloud/aad-aws-sync/internal/ssu_exchange"
	"go.dfds.cloud/aad-aws-sync/internal/ssu_exchange/direct"
)

type cleanupHTTPTransport func(*http.Request) (*http.Response, error)

func (f cleanupHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// Exercise the real scheduled handlers and API clients together. The transport
// is an in-memory directory: no requests can reach live AD or Exchange.
func TestScheduledCleanupRemovesAllSixCapabilityGroups(t *testing.T) {
	cleanupTestLogger(t)
	t.Setenv("AAS_CAPSVC_HOST", "https://capabilities.test")
	t.Setenv("AAS_CAPSVC_TOKEN", "test-token")
	t.Setenv("AAS_AZURE_TOKEN", "test-token")
	t.Setenv("AAS_AZURE_INTERNALDOMAINSUFFIX", "@dfds.cloud")
	t.Setenv("AAS_EXCHANGE_CCEMAIL", "cc@dfds.cloud")

	securityGroups := map[string]string{"live-security": "CI_SSU_Cap - live", "deleted-security": "CI_SSU_Cap - deleted"}
	aliases := make(map[string]bool)
	for _, root := range []string{"live", "deleted"} {
		for _, suffix := range []string{"Root", "AWS Root", "AWS Billing", "AWS Security", "AWS Operations"} {
			aliases["CI_SSU_Ex - "+root+" "+suffix] = true
		}
	}
	aliases["CI_SSU_Ex - deleted Custom"] = true
	var removed []string
	var mu sync.Mutex
	response := func(status int, payload interface{}) (*http.Response, error) {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(data))), Header: make(http.Header)}, nil
	}
	previousClient := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = previousClient })
	http.DefaultClient = &http.Client{Transport: cleanupHTTPTransport(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		path := req.URL.Path
		switch {
		case req.Method == http.MethodGet && req.URL.Host == "capabilities.test":
			return response(200, []interface{}{map[string]interface{}{"id": "live-id", "rootId": "live", "members": []interface{}{map[string]interface{}{"email": "cc@dfds.cloud", "userId": "cc@dfds.cloud", "hasAccessToThirdParty": true}}}})
		case req.URL.Host == "login.microsoftonline.com":
			return response(200, map[string]interface{}{"access_token": "test-token", "expires_in": 3600, "token_type": "Bearer"})
		case req.Method == http.MethodGet && path == "/v1.0/directory/administrativeUnits":
			return response(200, map[string]interface{}{"value": []interface{}{map[string]string{"id": "managed-unit", "displayName": "Team - Cloud Engineering - Self service"}}})
		case req.Method == http.MethodGet && path == "/v1.0/directory/administrativeUnits/managed-unit/members":
			var groups []interface{}
			for id, name := range securityGroups {
				groups = append(groups, map[string]string{"id": id, "displayName": name, "@odata.type": "#microsoft.graph.group"})
			}
			return response(200, map[string]interface{}{"value": groups})
		case req.Method == http.MethodDelete && strings.HasPrefix(path, "/v1.0/groups/"):
			id := strings.TrimPrefix(path, "/v1.0/groups/")
			name, exists := securityGroups[id]
			if !exists {
				return nil, fmt.Errorf("unexpected group deletion: %s", path)
			}
			removed = append(removed, name)
			delete(securityGroups, id)
			return response(204, nil)
		case req.Method == http.MethodGet && path == "/v1.0/groups":
			return response(200, map[string]interface{}{"value": []interface{}{map[string]string{"id": "live-exchange-root", "displayName": "CI_SSU_Ex - live Root"}}})
		case req.Method == http.MethodGet && (path == "/v1.0/groups/live-security/members" || path == "/v1.0/groups/live-exchange-root/members"):
			return response(200, map[string]interface{}{"value": []interface{}{map[string]string{"id": "cc-id", "userPrincipalName": "cc@dfds.cloud", "mail": "cc@dfds.cloud"}}})
		case req.Method == http.MethodPost && req.URL.Host == "outlook.office365.com":
			var command direct.O365BaseRequest
			if err := json.NewDecoder(req.Body).Decode(&command); err != nil {
				return nil, err
			}
			switch command.CmdletInput.CmdletName {
			case "Get-DistributionGroup":
				// Put Root on the first page and the AWS groups on the second to
				// ensure cleanup does not stop after the first page or first alias.
				var page []ssu_exchange.GetAliasesResponse
				for name := range aliases {
					firstPage := name == "CI_SSU_Ex - deleted Root"
					if firstPage == (req.URL.Query().Get("page") == "") {
						page = append(page, ssu_exchange.GetAliasesResponse{Identity: name, DisplayName: name})
					}
				}
				result := map[string]interface{}{"value": page}
				if req.URL.Query().Get("page") == "" {
					result["@odata.nextLink"] = "https://outlook.office365.com/adminapi/beta/InvokeCommand?page=2"
				}
				return response(200, result)
			case "Remove-DistributionGroup":
				name := command.CmdletInput.Parameters.Identity
				if !aliases[name] {
					return nil, fmt.Errorf("unexpected alias deletion: %s", name)
				}
				removed = append(removed, name)
				delete(aliases, name)
				return response(200, map[string]interface{}{"value": []interface{}{}})
			}
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
	})}

	if err := Capsvc2AadHandler(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := CapabilityEmailAliasHandler(context.Background()); err != nil {
		t.Fatal(err)
	}
	assert.ElementsMatch(t, []string{
		"CI_SSU_Cap - deleted",
		"CI_SSU_Ex - deleted Root",
		"CI_SSU_Ex - deleted AWS Root",
		"CI_SSU_Ex - deleted AWS Billing",
		"CI_SSU_Ex - deleted AWS Security",
		"CI_SSU_Ex - deleted AWS Operations",
	}, removed)
	assert.Equal(t, map[string]string{"live-security": "CI_SSU_Cap - live"}, securityGroups)
	assert.Len(t, aliases, 6) // Five active aliases and the unknown alias remain.
	for _, suffix := range []string{"Root", "AWS Root", "AWS Billing", "AWS Security", "AWS Operations"} {
		assert.True(t, aliases["CI_SSU_Ex - live "+suffix])
	}
	assert.True(t, aliases["CI_SSU_Ex - deleted Custom"])
}
