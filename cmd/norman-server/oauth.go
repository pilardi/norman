package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
)

// OAuthApp represents an OAuth application configuration.
type OAuthApp struct {
	Name           string  `json:"name"`
	ClientID       string  `json:"client_id"`
	ClientSecret   *string `json:"client_secret,omitempty"`
	Issuer         string  `json:"issuer"`
	RedirectURL    *string `json:"redirect_url,omitempty"`
	RequestRefresh *bool   `json:"request_refresh,omitempty"`
	Scopes         *string `json:"scopes,omitempty"`
	PrivateKey     *string `json:"private_key,omitempty"`
	PrivateKeyID   *string `json:"private_key_id,omitempty"`
}

// OAuthAppRegistry manages OAuth applications.
type OAuthAppRegistry struct {
	mu   sync.RWMutex
	apps map[string]*OAuthApp
}

// NewOAuthAppRegistry creates a new OAuth app registry.
func NewOAuthAppRegistry() *OAuthAppRegistry {
	return &OAuthAppRegistry{
		apps: make(map[string]*OAuthApp),
	}
}

// Add adds an OAuth app to the registry.
func (r *OAuthAppRegistry) Add(app *OAuthApp) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.apps[app.Name]; exists {
		return fmt.Errorf("oauth app with name '%s' already exists", app.Name)
	}

	r.apps[app.Name] = app
	return nil
}

// Get retrieves an OAuth app by name.
func (r *OAuthAppRegistry) Get(name string) (*OAuthApp, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	app, exists := r.apps[name]
	if !exists {
		return nil, false
	}

	// Return a copy to prevent external modification
	appCopy := *app
	return &appCopy, true
}

// List returns all OAuth apps (without secrets).
func (r *OAuthAppRegistry) List() []*OAuthApp {
	r.mu.RLock()
	defer r.mu.RUnlock()

	apps := make([]*OAuthApp, 0, len(r.apps))
	for _, app := range r.apps {
		// Return copy without secrets for listing
		appCopy := OAuthApp{
			Name:           app.Name,
			ClientID:       app.ClientID,
			Issuer:         app.Issuer,
			RedirectURL:    app.RedirectURL,
			RequestRefresh: app.RequestRefresh,
			Scopes:         app.Scopes,
			PrivateKey:     app.PrivateKey,
			PrivateKeyID:   app.PrivateKeyID,
		}
		apps = append(apps, &appCopy)
	}
	return apps
}

// Remove removes an OAuth app by name.
func (r *OAuthAppRegistry) Remove(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.apps[name]; !exists {
		return fmt.Errorf("oauth app with name '%s' not found", name)
	}

	delete(r.apps, name)
	return nil
}

// ListOAuthApps handles the listOAuthApps endpoint.
func (s *server) ListOAuthApps(c echo.Context) error {
	apps := s.oauthAppRegistry.List()

	// Convert to protocol OAuthApp slice
	oauthApps := make([]protocol.OAuthApp, 0, len(apps))
	for _, app := range apps {
		oauthApp := protocol.OAuthApp{
			Name:           &app.Name,
			ClientId:       &app.ClientID,
			Issuer:         &app.Issuer,
			RedirectUrl:    app.RedirectURL,
			RequestRefresh: app.RequestRefresh,
			Scopes:         app.Scopes,
		}
		oauthApps = append(oauthApps, oauthApp)
	}

	return c.JSON(http.StatusOK, oauthApps)
}

// AddOAuthApp handles the addOAuthApp endpoint.
func (s *server) AddOAuthApp(c echo.Context) error {
	var req protocol.OAuthAppRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}
	if req.ClientId == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "client_id is required"})
	}
	if req.Issuer == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "issuer is required"})
	}

	// Check if app with same name already exists in config
	for _, app := range s.cfg.System.OAuth.Apps {
		if app.Name == req.Name {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("oauth app with name '%s' already exists", req.Name)})
		}
	}

	// Create OAuth app
	app := &OAuthApp{
		Name:         req.Name,
		ClientID:     req.ClientId,
		Issuer:       req.Issuer,
		ClientSecret: req.ClientSecret,
	}

	if req.RedirectUrl != nil {
		app.RedirectURL = req.RedirectUrl
	}
	if req.RequestRefresh != nil {
		app.RequestRefresh = req.RequestRefresh
	}
	if req.Scopes != nil {
		app.Scopes = req.Scopes
	}
	if req.PrivateKey != nil {
		app.PrivateKey = req.PrivateKey
	}
	if req.PrivateKeyId != nil {
		app.PrivateKeyID = req.PrivateKeyId
	}

	if err := s.oauthAppRegistry.Add(app); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}

	// Persist OAuth app to config.yaml
	oauthAppConfig := config.OAuthAppConfig{
		Name:           req.Name,
		ClientID:       req.ClientId,
		Issuer:         req.Issuer,
		ClientSecret:   req.ClientSecret,
		RedirectURL:    req.RedirectUrl,
		RequestRefresh: req.RequestRefresh,
		Scopes:         req.Scopes,
		PrivateKey:     req.PrivateKey,
		PrivateKeyID:   req.PrivateKeyId,
	}

	if err := s.cfg.AddOAuthApp(oauthAppConfig); err != nil {
		logging.Error(c.Request().Context(), "failed to add OAuth app to config", "app_name", req.Name, "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to persist OAuth app to config: %v", err),
		})
	}

	configPath := filepath.Join(s.cfg.System.BaseDirPath(), "config.yaml")
	if err := s.cfg.Save(configPath); err != nil {
		logging.Error(c.Request().Context(), "failed to save config", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to save config: %v", err),
		})
	}

	return c.JSON(http.StatusCreated, map[string]interface{}{
		"success": true,
		"name":    app.Name,
	})
}

// GetOAuthApp handles the getOAuthApp endpoint.
func (s *server) GetOAuthApp(c echo.Context, name string) error {
	app, exists := s.oauthAppRegistry.Get(name)
	if !exists {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "oauth app not found"})
	}

	// Convert to protocol OAuthAppDetail
	detail := protocol.OAuthAppDetail{
		Name:           &app.Name,
		ClientId:       &app.ClientID,
		Issuer:         &app.Issuer,
		RedirectUrl:    app.RedirectURL,
		RequestRefresh: app.RequestRefresh,
		Scopes:         app.Scopes,
		PrivateKey:     app.PrivateKey,
		PrivateKeyId:   app.PrivateKeyID,
	}

	if app.ClientSecret != nil {
		detail.ClientSecret = app.ClientSecret
	}

	return c.JSON(http.StatusOK, detail)
}

// RemoveOAuthApp handles the removeOAuthApp endpoint.
func (s *server) RemoveOAuthApp(c echo.Context, name string) error {
	if err := s.oauthAppRegistry.Remove(name); err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	}

	// Remove OAuth app from config and persist to config.yaml
	if err := s.cfg.RemoveOAuthApp(name); err != nil {
		logging.Error(c.Request().Context(), "failed to remove OAuth app from config", "app_name", name, "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to remove OAuth app from config: %v", err),
		})
	}

	configPath := filepath.Join(s.cfg.System.BaseDirPath(), "config.yaml")
	if err := s.cfg.Save(configPath); err != nil {
		logging.Error(c.Request().Context(), "failed to save config", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to save config: %v", err),
		})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"success": true,
		"name":    name,
	})
}
