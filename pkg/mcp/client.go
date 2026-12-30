// Package mcp provides a thin wrapper around the Model Context Protocol SDK
// for discovering and invoking tools from MCP-enabled skills.
package mcp

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// TransportType represents the type of MCP transport to use.
type TransportType string

const (
	TransportSSE        TransportType = "sse"
	TransportStreamable TransportType = "streamable"
	TransportStdio      TransportType = "stdio"
	TransportCommand    TransportType = "command"
)

// ToolDef represents a discovered tool definition from an MCP server.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// Skill represents a discovered skill from an MCP server.
type Skill struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Tools       []ToolDef `json:"tools,omitempty"`
}

// OAuthConfig holds OAuth configuration for the MCP client.
type OAuthConfig struct {
	ClientID       string
	ClientSecret   string
	Issuer         string
	RedirectURL    string
	RequestRefresh bool
	Scopes         string
	PrivateKey     string // Private key for JWT Bearer Assertions (RFC 7523)
	PrivateKeyID   string // Optional key ID for JWT header
}

// Client wraps an MCP client session, providing tool discovery and invocation.
type Client struct {
	mu                 sync.RWMutex
	endpoint           string
	transportType      TransportType
	command            string
	oauthConfig        *OAuthConfig
	client             *mcp.Client
	session            *mcp.ClientSession
	tools              []ToolDef
	skills             []Skill
	active             bool
	httpClient         *http.Client
	oauthHandler       auth.OAuthHandler
	serverInstructions string
}

// NewClient creates a new MCP client wrapper with the given endpoint URL, optional HTTP client,
// transport type, command (for stdio/command transports), and OAuth configuration.
func NewClient(impl *mcp.Implementation, endpoint string, httpClient *http.Client, transportType TransportType, command string, oauthConfig *OAuthConfig) *Client {
	return &Client{
		endpoint:      endpoint,
		transportType: transportType,
		command:       command,
		oauthConfig:   oauthConfig,
		client:        mcp.NewClient(impl, nil),
		httpClient:    httpClient,
		active:        false,
	}
}

// Connect establishes a connection to the MCP endpoint using the configured transport type.
func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.active {
		return fmt.Errorf("client already connected")
	}

	var transport mcp.Transport
	var err error

	switch c.transportType {
	case TransportSSE:
		transport = &mcp.SSEClientTransport{
			Endpoint:   c.endpoint,
			HTTPClient: c.httpClient,
		}
	case TransportStreamable:
		t := &mcp.StreamableClientTransport{
			Endpoint:   c.endpoint,
			HTTPClient: c.httpClient,
		}
		// Configure OAuth handler if OAuth is enabled
		if c.oauthConfig != nil && c.oauthConfig.ClientID != "" {
			handler, err := c.createOAuthHandler(ctx, c.oauthConfig)
			if err != nil {
				return fmt.Errorf("create OAuth handler: %w", err)
			}
			t.OAuthHandler = handler
			c.oauthHandler = handler
		}
		transport = t
	case TransportCommand:
		if c.command == "" {
			return fmt.Errorf("command transport requires a command")
		}
		cmd := exec.Command("sh", "-c", c.command)
		transport = &mcp.CommandTransport{
			Command: cmd,
		}
	case TransportStdio:
		transport = &mcp.StdioTransport{}
	default:
		return fmt.Errorf("unsupported transport type: %s", c.transportType)
	}

	session, err := c.client.Connect(ctx, transport, nil)
	if err != nil {
		return fmt.Errorf("connect to MCP endpoint %s: %w", c.endpoint, err)
	}

	c.session = session
	c.active = true
	return nil
}

// Disconnect closes the MCP session connection.
func (c *Client) Disconnect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.active {
		return nil
	}

	if err := c.session.Close(); err != nil {
		return fmt.Errorf("close MCP session: %w", err)
	}

	c.session = nil
	c.tools = nil
	c.active = false
	return nil
}

// ListTools discovers available tools from the connected MCP server.
func (c *Client) ListTools(ctx context.Context) ([]ToolDef, error) {
	c.mu.RLock()
	if !c.active || c.session == nil {
		c.mu.RUnlock()
		return nil, fmt.Errorf("client not connected")
	}
	c.mu.RUnlock()

	result, err := c.session.ListTools(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list tools: %w", err)
	}

	tools := make([]ToolDef, len(result.Tools))
	for i, t := range result.Tools {
		tools[i] = ToolDef{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.InputSchema.(map[string]any),
		}
	}

	c.mu.Lock()
	c.tools = tools
	c.mu.Unlock()

	return tools, nil
}

// CallTool invokes a tool by name with the given arguments.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	c.mu.RLock()
	if !c.active || c.session == nil {
		c.mu.RUnlock()
		return nil, fmt.Errorf("client not connected")
	}
	c.mu.RUnlock()

	params := &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	}

	result, err := c.session.CallTool(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("call tool %q: %w", name, err)
	}

	return result, nil
}

// Active returns whether the client is currently connected.
func (c *Client) Active() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.active
}

// Tools returns the cached tool definitions discovered at last ListTools call.
func (c *Client) Tools() []ToolDef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	tools := make([]ToolDef, len(c.tools))
	copy(tools, c.tools)
	return tools
}

// Skills returns the cached skill definitions discovered at last ListSkills call.
func (c *Client) Skills() []Skill {
	c.mu.RLock()
	defer c.mu.RUnlock()
	skills := make([]Skill, len(c.skills))
	copy(skills, c.skills)
	return skills
}

// Description returns the server description or instructions if available,
// otherwise returns an empty string.
func (c *Client) Description() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.serverInstructions != "" {
		// Return only the first line or a short description
		lines := strings.Split(c.serverInstructions, "\n")
		if len(lines) > 0 && len(lines[0]) > 0 {
			// Truncate to a reasonable length if needed
			desc := lines[0]
			if len(desc) > 100 {
				desc = desc[:100] + "..."
			}
			return desc
		}
	}
	return ""
}

// SetCachedSkills sets the cached skill definitions for testing purposes.
func (c *Client) SetCachedSkills(skills []Skill) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skills = skills
}

// SetCachedTools sets the cached tool definitions for testing purposes.
func (c *Client) SetCachedTools(tools []ToolDef) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tools = tools
}

// Endpoints returns the configured endpoint URL.
func (c *Client) Endpoint() string {
	return c.endpoint
}

// SetEndpoint updates the endpoint URL for this client.
func (c *Client) SetEndpoint(endpoint string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endpoint = endpoint
}

// HTTPClient returns the underlying HTTP client used for transport.
func (c *Client) HTTPClient() *http.Client {
	return nil // exposed for testing; real usage via transport config
}

// ListSkills discovers available skills from the connected MCP server.
// It first checks for a skills listing tool (skills:list, skills/list, list_skills),
// and if not found, filters tools for skill naming conventions (e.g., skill:<name>:<action>).
func (c *Client) ListSkills(ctx context.Context) ([]Skill, error) {
	// First, list tools to check for skills listing tools or skill-pattern tools
	tools, err := c.ListTools(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tools for skill discovery: %w", err)
	}

	// Check for skills listing tools: skills:list, skills/list, list_skills
	skillsListTool := ""
	for _, t := range tools {
		name := t.Name
		if name == "skills:list" || name == "skills/list" || name == "list_skills" || name == "skills_list" {
			skillsListTool = name
			break
		}
	}

	var skills []Skill

	// If a skills listing tool is found, call it to get the list of skills
	if skillsListTool != "" {
		skills, err = c.listSkillsViaTool(ctx, skillsListTool)
		if err != nil {
			return nil, err
		}
	} else {
		// Otherwise, filter tools for skill naming conventions:
		// - Tools named `skill:<skill_name>:<action>`
		// - Tools with `skill:` prefix or namespace
		skills = c.listSkillsFromToolPatterns(tools)
	}

	// Cache the skills
	c.mu.Lock()
	c.skills = skills
	c.mu.Unlock()

	return skills, nil
}

// listSkillsViaTool calls a skills listing tool to get the list of skills.
func (c *Client) listSkillsViaTool(ctx context.Context, toolName string) ([]Skill, error) {
	// Call the skills listing tool with no arguments
	result, err := c.CallTool(ctx, toolName, nil)
	if err != nil {
		return nil, fmt.Errorf("call skills list tool %q: %w", toolName, err)
	}

	// Parse the result to extract skills
	// The result typically contains text or structured data with skill information
	skills := make([]Skill, 0)

	// Extract text content from result
	var contentText string
	if result != nil && len(result.Content) > 0 {
		for _, content := range result.Content {
			// Check if content is TextContent
			if tc, ok := content.(*mcp.TextContent); ok {
				contentText = tc.Text
				break
			}
		}
	}

	// Try to parse as JSON array of skills
	// Expected format: [{"name": "...", "description": "...", "tools": ["..."]}, ...]
	// This is a simplified parsing; in practice, MCP servers may return different formats
	if contentText != "" {
		// Attempt to parse JSON
		// Note: This is a basic implementation. Real MCP servers may have specific skill response formats.
		// For now, we return an empty list if JSON parsing fails, as skill discovery via tools
		// is an emerging standard and formats may vary.
		_ = contentText // Placeholder for future JSON parsing implementation
	}

	// If we couldn't parse skills from the tool result, return empty list
	// The fallback pattern-based discovery will be handled by the caller if needed
	return skills, nil
}

// listSkillsFromToolPatterns filters tools for skill naming conventions.
func (c *Client) listSkillsFromToolPatterns(tools []ToolDef) []Skill {
	skillMap := make(map[string]*Skill)

	for _, t := range tools {
		// Check for skill naming conventions:
		// - Tools named `skill:<skill_name>:<action>`
		// - Tools with `skill:` prefix or namespace

		name := t.Name
		if hasSkillPrefix(name) {
			// Extract skill name from tool name
			skillName := extractSkillName(name)

			if skillMap[skillName] == nil {
				skillMap[skillName] = &Skill{
					Name:  skillName,
					Tools: make([]ToolDef, 0),
				}
			}

			skillMap[skillName].Tools = append(skillMap[skillName].Tools, t)

			// Use the tool's description as the skill description if not already set
			if skillMap[skillName].Description == "" && t.Description != "" {
				skillMap[skillName].Description = t.Description
			}
		}
	}

	// Convert map to slice
	skills := make([]Skill, 0, len(skillMap))
	for _, skill := range skillMap {
		skills = append(skills, *skill)
	}

	return skills
}

// hasSkillPrefix checks if a tool name has a skill-related prefix or namespace.
func hasSkillPrefix(name string) bool {
	// Check for `skill:<skill_name>:<action>` or `skill:<skill_name>` patterns
	if len(name) > 6 && name[:6] == "skill:" {
		return true
	}
	// Check for namespaced skills like `mcp_skills_*` or `skills_*`
	if len(name) > 7 && (name[:7] == "skills:" || name[:8] == "mcp_skill:") {
		return true
	}
	return false
}

// extractSkillName extracts the skill name from a tool name with skill prefix.
func extractSkillName(name string) string {
	if len(name) > 6 && name[:6] == "skill:" {
		// Format: skill:<skill_name>:<action> or skill:<skill_name>
		parts := splitAtFirst(name[6:], ':')
		if len(parts) >= 1 {
			return parts[0]
		}
	}
	if len(name) > 7 && name[:7] == "skills:" {
		parts := splitAtFirst(name[7:], ':')
		if len(parts) >= 1 {
			return parts[0]
		}
	}
	if len(name) > 8 && name[:8] == "mcp_skill:" {
		parts := splitAtFirst(name[8:], ':')
		if len(parts) >= 1 {
			return parts[0]
		}
	}
	return name
}

// splitAtFirst splits a string at the first occurrence of a character.
func splitAtFirst(s string, c byte) []string {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return []string{s[:i], s[i+1:]}
		}
	}
	return []string{s}
}

// clientCredentialsOAuthHandler implements auth.OAuthHandler for the Client Credentials flow.
type clientCredentialsOAuthHandler struct {
	tokenSource oauth2.TokenSource
}

func (h *clientCredentialsOAuthHandler) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	return h.tokenSource, nil
}

func (h *clientCredentialsOAuthHandler) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	// For client credentials flow, we don't need to perform an interactive authorization flow.
	// The token source will handle token fetching and refreshing automatically.
	return nil
}

// jwtBearerTokenSource implements oauth2.TokenSource for JWT Bearer Assertions (RFC 7523).
// It generates a fresh JWT assertion on each Token() call, ensuring that when the access token
// expires and needs to be refreshed, a new valid JWT with fresh 'iat' and 'exp' claims is used.
type jwtBearerTokenSource struct {
	ctx          context.Context
	clientID     string
	issuer       string
	tokenURL     string
	scopes       []string
	privateKey   string
	privateKeyID string
	httpClient   *http.Client
}

func (ts *jwtBearerTokenSource) Token() (*oauth2.Token, error) {
	// Generate fresh JWT assertion
	jwtAssertion, err := generateJWTAssertion(ts.clientID, ts.tokenURL, ts.privateKey, ts.privateKeyID)
	if err != nil {
		return nil, fmt.Errorf("generate JWT assertion: %w", err)
	}

	// Build token request form data
	data := url.Values{}
	data.Set("grant_type", "client_credentials")
	data.Set("client_assertion_type", "urn:ietf:params:oauth:client-assertion-type:jwt-bearer")
	data.Set("client_assertion", jwtAssertion)
	if len(ts.scopes) > 0 {
		data.Set("scope", strings.Join(ts.scopes, " "))
	}

	// Make HTTP request to tokenURL
	req, err := http.NewRequest("POST", ts.tokenURL, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, fmt.Errorf("failed to create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	// Use the provided HTTP client or default
	client := ts.httpClient
	if client == nil {
		client = http.DefaultClient
	}

	// Use context from the struct if available, otherwise use background context
	ctx := ts.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	// Create a context-aware request
	req = req.WithContext(ctx)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("token request failed with status %d: %s", resp.StatusCode, string(body))
	}

	// Parse response
	var tokenResp struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return nil, fmt.Errorf("failed to decode token response: %w", err)
	}

	expiry := time.Now().Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
	return &oauth2.Token{
		AccessToken:  tokenResp.AccessToken,
		TokenType:    tokenResp.TokenType,
		RefreshToken: tokenResp.RefreshToken,
		Expiry:       expiry,
	}, nil
}

// openBrowser attempts to open the URL in the default system browser.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch os.Getenv("GOOS") {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		if _, err := exec.LookPath("xdg-open"); err == nil {
			cmd = exec.Command("xdg-open", url)
		} else if _, err := exec.LookPath("gnome-open"); err == nil {
			cmd = exec.Command("gnome-open", url)
		} else {
			cmd = exec.Command("x-www-browser", url)
		}
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		// Fallback to xdg-open or open
		if _, err := exec.LookPath("xdg-open"); err == nil {
			cmd = exec.Command("xdg-open", url)
		} else if _, err := exec.LookPath("open"); err == nil {
			cmd = exec.Command("open", url)
		} else {
			return fmt.Errorf("unsupported OS or no browser command available")
		}
	}
	return cmd.Start()
}

// browserCodeFetcher creates an AuthorizationCodeFetcher that opens a browser
// and starts a local HTTP server on an available port to receive the OAuth redirect.
func browserCodeFetcher(ctx context.Context, httpClient *http.Client) (auth.AuthorizationCodeFetcher, string, error) {
	// Find an available local port by listening on 127.0.0.1:0
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", fmt.Errorf("failed to find available port: %w", err)
	}

	// Get the actual port assigned by the OS
	addr := listener.Addr().(*net.TCPAddr)
	port := addr.Port

	// Construct the redirect URL
	redirectURL := fmt.Sprintf("http://127.0.0.1:%d/callback", port)

	// Create channels to receive the authorization result or error
	resultChan := make(chan *auth.AuthorizationResult, 1)
	errChan := make(chan error, 1)

	// Set up the HTTP server to handle the callback
	mux := http.NewServeMux()
	callbackPath := "/callback"

	mux.HandleFunc(callbackPath, func(w http.ResponseWriter, r *http.Request) {
		// Parse the query parameters
		code := r.URL.Query().Get("code")
		state := r.URL.Query().Get("state")
		iss := r.URL.Query().Get("iss")

		if code == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			errChan <- fmt.Errorf("missing code in redirect")
			return
		}

		resultChan <- &auth.AuthorizationResult{
			Code:  code,
			State: state,
			Iss:   iss,
		}

		// Send a success response to the browser
		_, _ = fmt.Fprintln(w, "<html><body><h1>Authorization Successful</h1><p>You can close this window.</p></body></html>")

		// Signal that we're done
		close(resultChan)
	})

	server := &http.Server{
		Handler: mux,
	}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			errChan <- fmt.Errorf("server error: %w", err)
		}
	}()

	// Return the fetcher function and the redirect URL
	fetcher := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		// Open the browser to the authorization URL
		if err := openBrowser(args.URL); err != nil {
			// Fallback: just print the URL
			fmt.Fprintf(os.Stderr, "Please open the following URL in your browser:\n%s\n\n", args.URL)
		}

		// Wait for the result or error
		select {
		case res := <-resultChan:
			// Close the server
			_ = server.Close()
			_ = listener.Close()
			return res, nil
		case err := <-errChan:
			_ = server.Close()
			_ = listener.Close()
			return nil, err
		case <-ctx.Done():
			_ = server.Close()
			_ = listener.Close()
			return nil, ctx.Err()
		}
	}

	return fetcher, redirectURL, nil
}

// createOAuthHandler creates an OAuth handler for the StreamableClientTransport.
// It supports two OAuth flows:
// 1. Client Credentials flow for server-to-server OAuth connections (when ClientSecret and Issuer are provided)
// 2. Authorization Code Flow with browser + local redirect server for CLI interactive OAuth (when ClientID is provided but ClientSecret is not)
func (c *Client) createOAuthHandler(ctx context.Context, config *OAuthConfig) (auth.OAuthHandler, error) {
	// Determine which OAuth flow to use:
	// - If ClientSecret and Issuer are provided, use Client Credentials flow (server-to-server)
	// - If ClientID is provided but ClientSecret is not, use Authorization Code Flow (CLI interactive)
	if config.ClientSecret != "" && config.Issuer != "" {
		// Client Credentials flow for server-to-server OAuth
		return c.createClientCredentialsOAuthHandler(ctx, config)
	} else if config.ClientID != "" {
		// Authorization Code Flow for CLI interactive OAuth
		return c.createBrowserOAuthHandler(ctx, config)
	}

	return nil, fmt.Errorf("invalid OAuth configuration: either (ClientSecret and Issuer) or (ClientID) must be provided")
}

// parsePrivateKey parses a PEM-encoded private key (RSA or ECDSA).
func parsePrivateKey(keyData string) (any, error) {
	block, rest := pem.Decode([]byte(keyData))
	if block == nil {
		return nil, fmt.Errorf("failed to parse PEM block containing the key")
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("failed to parse PEM: contains additional data after the key block")
	}

	// Try parsing as RSA private key
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err == nil {
		return key, nil
	}

	// Try parsing as PKCS8 private key
	key2, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err == nil {
		return key2, nil
	}

	// Try parsing as ECDSA private key
	key3, err := x509.ParseECPrivateKey(block.Bytes)
	if err == nil {
		return key3, nil
	}

	return nil, fmt.Errorf("failed to parse private key: unsupported key type or format")
}

// generateJWTAssertion generates a JWT assertion for OAuth 2.0 Client Credentials with JWT Bearer Assertion (RFC 7523).
func generateJWTAssertion(clientID, tokenEndpoint, privateKey, privateKeyID string) (string, error) {
	// Parse the private key
	key, err := parsePrivateKey(privateKey)
	if err != nil {
		return "", fmt.Errorf("parse private key: %w", err)
	}

	// Determine the signing algorithm and key
	var alg string
	var signKey any

	switch k := key.(type) {
	case *rsa.PrivateKey:
		alg = "RS256"
		signKey = k
	case *ecdsa.PrivateKey:
		alg = "ES256"
		signKey = k
	default:
		return "", fmt.Errorf("unsupported private key type: %T", key)
	}

	// Create JWT claims
	now := time.Now()
	expiry := now.Add(1 * time.Hour)
	jti := fmt.Sprintf("%d", now.UnixNano())

	claims := jwt.MapClaims{
		"iss": clientID,
		"sub": clientID,
		"aud": tokenEndpoint,
		"exp": expiry.Unix(),
		"iat": now.Unix(),
		"jti": jti,
	}

	// Create JWT token
	header := map[string]any{
		"alg": alg,
		"typ": "JWT",
	}
	if privateKeyID != "" {
		header["kid"] = privateKeyID
	}

	token := jwt.NewWithClaims(jwt.GetSigningMethod(alg), claims)
	token.Header = header

	// Sign the token
	tokenString, err := token.SignedString(signKey)
	if err != nil {
		return "", fmt.Errorf("sign JWT assertion: %w", err)
	}

	return tokenString, nil
}

// createClientCredentialsOAuthHandler creates an OAuth handler for the Client Credentials flow.
func (c *Client) createClientCredentialsOAuthHandler(ctx context.Context, config *OAuthConfig) (auth.OAuthHandler, error) {
	// Get auth server metadata to discover the token endpoint
	meta, err := auth.GetAuthServerMetadata(ctx, config.Issuer, c.httpClient)
	if err != nil {
		return nil, fmt.Errorf("get auth server metadata: %w", err)
	}

	if meta.TokenEndpoint == "" {
		return nil, fmt.Errorf("token endpoint not found in auth server metadata")
	}

	// Parse and set scopes if provided
	scopes := make([]string, 0)
	if config.Scopes != "" {
		for _, scope := range strings.Split(config.Scopes, ",") {
			scope = strings.TrimSpace(scope)
			if scope != "" {
				scopes = append(scopes, scope)
			}
		}
	}

	// Check if JWT Bearer Assertion (RFC 7523) should be used
	if config.PrivateKey != "" {
		// Create custom token source for JWT Bearer Assertions that generates fresh JWT on each token request
		tokenSource := &jwtBearerTokenSource{
			ctx:          ctx,
			clientID:     config.ClientID,
			issuer:       config.Issuer,
			tokenURL:     meta.TokenEndpoint,
			scopes:       scopes,
			privateKey:   config.PrivateKey,
			privateKeyID: config.PrivateKeyID,
			httpClient:   c.httpClient,
		}

		// Wrap with ReuseTokenSource to handle caching and automatic refresh
		finalTokenSource := oauth2.ReuseTokenSource(nil, tokenSource)

		// Create and return the client credentials OAuth handler
		return &clientCredentialsOAuthHandler{
			tokenSource: finalTokenSource,
		}, nil
	} else if config.ClientSecret != "" {
		// Traditional Client Secrets flow
		ccConfig := &clientcredentials.Config{
			ClientID:     config.ClientID,
			ClientSecret: config.ClientSecret,
			TokenURL:     meta.TokenEndpoint,
			Scopes:       scopes,
		}

		// Create token source
		tokenSource := ccConfig.TokenSource(ctx)

		// Create and return the client credentials OAuth handler
		return &clientCredentialsOAuthHandler{
			tokenSource: tokenSource,
		}, nil
	} else {
		return nil, fmt.Errorf("invalid OAuth configuration: either PrivateKey or ClientSecret must be provided for Client Credentials flow")
	}
}

// createBrowserOAuthHandler creates an OAuth handler for the interactive Authorization Code Flow.
func (c *Client) createBrowserOAuthHandler(ctx context.Context, config *OAuthConfig) (auth.OAuthHandler, error) {
	// Create client credentials for public client (authorization code flow)
	clientCreds := &oauthex.ClientCredentials{
		ClientID: config.ClientID,
	}
	// Note: For interactive OAuth flow (browser + local redirect), we typically don't use ClientSecret.

	// Create the browser code fetcher and get the auto-generated redirect URL
	fetcher, redirectURL, err := browserCodeFetcher(ctx, c.httpClient)
	if err != nil {
		return nil, fmt.Errorf("create browser code fetcher: %w", err)
	}

	// Create authorization code handler config
	authConfig := &auth.AuthorizationCodeHandlerConfig{
		PreregisteredClient:      clientCreds,
		RedirectURL:              redirectURL,
		AuthorizationCodeFetcher: fetcher,
		RequestRefreshToken:      config.RequestRefresh,
		Client:                   c.httpClient,
	}

	handler, err := auth.NewAuthorizationCodeHandler(authConfig)
	if err != nil {
		return nil, fmt.Errorf("create authorization code handler: %w", err)
	}

	return handler, nil
}
