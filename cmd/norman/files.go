package main

import (
	"context"
	"fmt"
	"os"

	"github.com/norman/norman/pkg/client"
	"github.com/norman/norman/pkg/protocol"
)

// handleFilesList lists the files stored for a workspace (path-based,
// workspace-scoped). Delegates to the server ListWorkspaceFiles endpoint.
func handleFilesList(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: norman files list <workspace>")
	}

	name := args[0]

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	rsp, err := c.ListWorkspaceFiles(ctx, name)
	if err != nil {
		return fmt.Errorf("error listing files for workspace '%s': %v", name, err)
	}

	parsed, err := protocol.ParseListWorkspaceFilesResponse(rsp)
	if err != nil {
		return fmt.Errorf("error parsing response: %v", err)
	}

	if parsed.StatusCode() != 200 {
		return fmt.Errorf("server error (%d): %s", parsed.StatusCode(), string(parsed.GetBody()))
	}

	files := parsed.GetJSON200()
	if files == nil || len(*files) == 0 {
		fmt.Printf("No files stored for workspace '%s'.\n", name)
		return nil
	}

	fmt.Printf("Files in workspace '%s':\n", name)
	for _, f := range *files {
		path := client.StrVal(f.Path)
		filename := client.StrVal(f.Name)
		size := 0
		if f.SizeBytes != nil {
			size = *f.SizeBytes
		}
		fmt.Printf("  %-40s %s (%d bytes)\n", path, filename, size)
	}
	return nil
}

// handleFilesUpload uploads a sandbox file into server-side workspace storage.
// The client delegates to the server UploadWorkspaceFile endpoint; the server
// pulls bytes from the sandbox path via the FileTransfer layer.
func handleFilesUpload(ctx context.Context, args []string, nameOverride string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: norman files upload <workspace> <sandbox_path> [--name <basename>]")
	}

	name := args[0]
	sandboxPath := args[1]

	var namePtr *string
	if nameOverride != "" {
		namePtr = &nameOverride
	}

	// Determine the workspace store path (same as sandbox path for upload process)
	workspaceStorePath := sandboxPath

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	body := protocol.WorkspaceFileUploadRequest{
		SandboxPath:        sandboxPath,
		WorkspaceStorePath: workspaceStorePath,
		Name:               namePtr,
	}

	rsp, err := c.UploadWorkspaceFile(ctx, name, body)
	if err != nil {
		return fmt.Errorf("error uploading file to workspace '%s': %v", name, err)
	}

	parsed, err := protocol.ParseUploadWorkspaceFileResponse(rsp)
	if err != nil {
		return fmt.Errorf("error parsing response: %v", err)
	}

	if parsed.StatusCode() != 201 {
		return fmt.Errorf("server error (%d): %s", parsed.StatusCode(), string(parsed.GetBody()))
	}

	file := parsed.GetJSON201()
	if file == nil {
		return fmt.Errorf("no file metadata returned")
	}

	serverPath := client.StrVal(file.Path)
	size := 0
	if file.SizeBytes != nil {
		size = *file.SizeBytes
	}
	fmt.Printf("Uploaded '%s' to workspace '%s' as %s (%d bytes)\n", sandboxPath, name, serverPath, size)
	return nil
}

// handleFilesDownload downloads a server-side workspace file and writes it to
// a local destination file (--dest) or prints to stdout (--out).
// Path-based reference; workspace-scoped download endpoint.
func handleFilesDownload(ctx context.Context, args []string, dest string, out bool) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: norman files download <workspace> <path> [--dest <file> | --out]")
	}

	name := args[0]
	path := args[1]

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	rsp, err := c.DownloadWorkspaceFile(ctx, name, path)
	if err != nil {
		return fmt.Errorf("error downloading file '%s' from workspace '%s': %v", path, name, err)
	}

	parsed, err := protocol.ParseDownloadWorkspaceFileResponse(rsp)
	if err != nil {
		return fmt.Errorf("error parsing response: %v", err)
	}

	if parsed.StatusCode() != 200 {
		body := "no body"
		if len(parsed.Body) > 0 {
			body = string(parsed.Body)
		}
		return fmt.Errorf("server error (%d): %s", parsed.StatusCode(), body)
	}

	if out {
		_, err = os.Stdout.Write(parsed.Body)
		if err != nil {
			return fmt.Errorf("write to stdout: %v", err)
		}
		fmt.Printf("Downloaded '%s' from workspace '%s' to stdout (%d bytes)\n", path, name, len(parsed.Body))
		return nil
	}

	if dest != "" {
		if err := os.WriteFile(dest, parsed.Body, 0644); err != nil {
			return fmt.Errorf("write file %s: %v", dest, err)
		}
		fmt.Printf("Downloaded '%s' from workspace '%s' to %s (%d bytes)\n", path, name, dest, len(parsed.Body))
		return nil
	}

	return fmt.Errorf("must specify either --dest <file> or --out")
}
