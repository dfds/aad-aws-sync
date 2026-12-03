package azure

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

type cleanupTransport func(*http.Request) (*http.Response, error)

func (f cleanupTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDeleteGroup(t *testing.T) {
	t.Setenv("AAS_AZURE_TOKEN", "test-token")
	for _, status := range []int{204, 404, 403, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			client := NewAzureClient(Config{})
			client.limiter = nil
			client.httpClient = &http.Client{Transport: cleanupTransport(func(req *http.Request) (*http.Response, error) {
				assert.Equal(t, "DELETE", req.Method)
				assert.Equal(t, "https://graph.microsoft.com/v1.0/groups/stale-group", req.URL.String())
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"denied"}}`))}, nil
			})}
			err := client.DeleteGroup(context.Background(), "stale-group")
			if status == 204 || status == 404 {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}
