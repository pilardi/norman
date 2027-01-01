package mcp

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// InitMCPClient initializes and connects an MCP client with the given configuration.
func InitMCPClient(ctx context.Context, name string, endpoint string, transportTypeStr string, authType string, apiKeyHeader string, apiKeyValue string, bearerToken string, tlsCert string, tlsKey string, command string, oauthConfig *OAuthConfig) (*Client, error) {
	impl := &mcp.Implementation{Name: "norman-agent", Version: "1.0"}

	// Determine transport type from endpoint URL or transportTypeStr
	transportType := TransportSSE
	if transportTypeStr != "" {
		transportType = TransportType(transportTypeStr)
	} else {
		// Infer transport type from endpoint URL
		// SSE endpoints typically contain '/sse', streamable endpoints typically contain '/mcp'
		if strings.Contains(endpoint, "/sse") {
			transportType = TransportSSE
		} else if strings.Contains(endpoint, "/mcp") || strings.HasSuffix(endpoint, "/mcp") {
			transportType = TransportStreamable
		}
	}

	// Create base HTTP client with custom transport if authentication is provided
	var httpClient *http.Client
	baseTransport := &http.Transport{
		TLSClientConfig: &tls.Config{},
	}

	if authType == "bearer" && bearerToken != "" {
		customTransport := &authTransport{
			base:      baseTransport,
			authType:  "Bearer",
			authValue: bearerToken,
		}
		httpClient = &http.Client{
			Transport: customTransport,
		}
	} else if authType == "api_key" && apiKeyValue != "" {
		headerName := apiKeyHeader
		if headerName == "" {
			headerName = "X-API-Key"
		}
		customTransport := &authTransport{
			base:       baseTransport,
			authType:   "header",
			authHeader: headerName,
			authValue:  apiKeyValue,
		}
		httpClient = &http.Client{
			Transport: customTransport,
		}
	} else if authType == "tls_client_cert" && tlsCert != "" && tlsKey != "" {
		// Parse TLS cert and key
		cert, err := tls.X509KeyPair([]byte(tlsCert), []byte(tlsKey))
		if err != nil {
			return nil, fmt.Errorf("failed to parse TLS cert/key for %s: %w", name, err)
		}
		baseTransport = &http.Transport{
			TLSClientConfig: &tls.Config{
				Certificates:       []tls.Certificate{cert},
				InsecureSkipVerify: false,
			},
		}
		httpClient = &http.Client{
			Transport: baseTransport,
		}
	} else {
		// No auth, use nil to let SSEClientTransport use http.DefaultClient
		httpClient = nil
	}

	mcpClient := NewClient(impl, endpoint, httpClient, transportType, command, oauthConfig)

	// Connect MCP client
	connCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := mcpClient.Connect(connCtx); err != nil {
		return nil, fmt.Errorf("failed to connect to MCP server %s: %w", name, err)
	}

	return mcpClient, nil
}

// authTransport is a custom HTTP transport that adds authentication headers to requests.
type authTransport struct {
	base       *http.Transport
	authType   string
	authHeader string
	authValue  string
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Create a clone of the request to avoid modifying the original
	reqClone := req.Clone(req.Context())

	if t.authType == "Bearer" {
		reqClone.Header.Set("Authorization", "Bearer "+t.authValue)
	} else if t.authType == "header" && t.authHeader != "" {
		reqClone.Header.Set(t.authHeader, t.authValue)
	}

	return t.base.RoundTrip(reqClone)
}
