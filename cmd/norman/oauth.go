package main

import (
	"context"
	"fmt"

	"github.com/norman/norman/pkg/client"
	"github.com/norman/norman/pkg/protocol"
	"github.com/urfave/cli/v3"
)

// listOAuthApps handles the oauth list command.
func listOAuthApps(ctx context.Context, cmd *cli.Command) error {
	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.ListOAuthApps(ctx)
	if err != nil {
		return fmt.Errorf("failed to list OAuth apps: %w", err)
	}

	parsed, err := protocol.ParseListOAuthAppsResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	oauthApps := parsed.GetJSON200()
	if oauthApps == nil || len(*oauthApps) == 0 {
		fmt.Println("No OAuth applications found.")
		return nil
	}

	fmt.Println("OAuth Applications:")
	fmt.Println("-------------------")
	for _, app := range *oauthApps {
		if app.Name != nil {
			fmt.Printf("- %s\n", *app.Name)
		}
	}
	return nil
}

// addOAuthApp handles the oauth add command.
func addOAuthApp(ctx context.Context, cmd *cli.Command) error {
	name := cmd.String("name")
	clientID := cmd.String("client-id")
	issuer := cmd.String("issuer")
	clientSecret := cmd.String("client-secret")
	redirectURL := cmd.String("redirect-url")
	requestRefresh := cmd.Bool("request-refresh")
	scopes := cmd.String("scopes")
	privateKey := cmd.String("private-key")
	privateKeyID := cmd.String("private-key-id")

	req := protocol.AddOAuthAppJSONRequestBody{
		Name:           name,
		ClientId:       clientID,
		Issuer:         issuer,
		ClientSecret:   nil,
		RedirectUrl:    nil,
		RequestRefresh: nil,
		Scopes:         nil,
		PrivateKey:     nil,
		PrivateKeyId:   nil,
	}

	if clientSecret != "" {
		req.ClientSecret = &clientSecret
	}
	if redirectURL != "" {
		req.RedirectUrl = &redirectURL
	}
	if requestRefresh {
		req.RequestRefresh = &requestRefresh
	}
	if scopes != "" {
		req.Scopes = &scopes
	}
	if privateKey != "" {
		req.PrivateKey = &privateKey
	}
	if privateKeyID != "" {
		req.PrivateKeyId = &privateKeyID
	}

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.AddOAuthApp(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to add OAuth app: %w", err)
	}

	_, err = protocol.ParseAddOAuthAppResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	fmt.Printf("OAuth application '%s' added successfully.\n", name)
	return nil
}

// getOAuthApp handles the oauth get command.
func getOAuthApp(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() < 1 {
		return fmt.Errorf("usage: norman oauth get <name>")
	}
	name := cmd.Args().First()

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.GetOAuthApp(ctx, name)
	if err != nil {
		return fmt.Errorf("failed to get OAuth app: %w", err)
	}

	parsed, err := protocol.ParseGetOAuthAppResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	app := parsed.GetJSON200()
	if app == nil {
		return fmt.Errorf("failed to get OAuth app details")
	}

	fmt.Println("OAuth Application Details:")
	fmt.Println("--------------------------")
	if app.Name != nil {
		fmt.Printf("Name: %s\n", *app.Name)
	}
	if app.ClientId != nil {
		fmt.Printf("Client ID: %s\n", *app.ClientId)
	}
	if app.ClientSecret != nil {
		fmt.Printf("Client Secret: %s\n", *app.ClientSecret)
	}
	if app.Issuer != nil {
		fmt.Printf("Issuer: %s\n", *app.Issuer)
	}
	if app.RedirectUrl != nil {
		fmt.Printf("Redirect URL: %s\n", *app.RedirectUrl)
	}
	if app.RequestRefresh != nil {
		fmt.Printf("Request Refresh: %v\n", *app.RequestRefresh)
	}
	if app.Scopes != nil {
		fmt.Printf("Scopes: %s\n", *app.Scopes)
	}
	if app.PrivateKey != nil {
		fmt.Printf("Private Key: [configured]\n")
	}
	if app.PrivateKeyId != nil {
		fmt.Printf("Private Key ID: %s\n", *app.PrivateKeyId)
	}

	return nil
}

// removeOAuthApp handles the oauth remove command.
func removeOAuthApp(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() < 1 {
		return fmt.Errorf("usage: norman oauth remove <name>")
	}
	name := cmd.Args().First()

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.RemoveOAuthApp(ctx, name)
	if err != nil {
		return fmt.Errorf("failed to remove OAuth app: %w", err)
	}

	_, err = protocol.ParseRemoveOAuthAppResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	fmt.Printf("OAuth application '%s' removed successfully.\n", name)
	return nil
}
