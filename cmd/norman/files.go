package main

import (
	"context"
	"fmt"
	"io"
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

// handleFilesUpload uploads a file to the workspace store (client bytes via io.Reader → workspace store path).
// Usage: norman files upload <workspace> --workspace-path <workspace-path> --in <source>
// If --in -, the CLI consumes data from os.Stdin (standard input).
// If --in <file-path>, the CLI opens the file using os.Open(<file-path>).
func handleFilesUpload(ctx context.Context, args []string, workspacePath string, inSource string) error {
	if workspacePath == "" {
		return fmt.Errorf("usage: norman files upload <workspace> --workspace-path <workspace-path> --in <source>")
	}
	if inSource == "" {
		return fmt.Errorf("usage: norman files upload <workspace> --workspace-path <workspace-path> --in <source>")
	}

	name := ""
	for i, arg := range args {
		if arg == "--workspace-path" && i+1 < len(args) {
			workspacePath = args[i+1]
		} else if arg == "--in" && i+1 < len(args) {
			inSource = args[i+1]
		} else if !startswith(arg, "--") {
			if name == "" {
				name = arg
			}
		}
	}

	if name == "" {
		return fmt.Errorf("usage: norman files upload <workspace> --workspace-path <workspace-path> --in <source>")
	}
	if workspacePath == "" {
		return fmt.Errorf("usage: norman files upload <workspace> --workspace-path <workspace-path> --in <source>")
	}
	if inSource == "" {
		return fmt.Errorf("usage: norman files upload <workspace> --workspace-path <workspace-path> --in <source>")
	}

	var content io.Reader
	if inSource == "-" {
		content = os.Stdin
	} else {
		f, err := os.Open(inSource)
		if err != nil {
			return fmt.Errorf("failed to open input file %s: %v", inSource, err)
		}
		defer func() { _ = f.Close() }()
		content = f
	}

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	params := &protocol.UploadWorkspaceFileParams{
		WorkspacePath: workspacePath,
	}

	rsp, err := c.UploadWorkspaceFileWithBody(ctx, name, params, "application/octet-stream", content)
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
	fmt.Printf("Uploaded to workspace '%s' as %s (%d bytes)\n", name, serverPath, size)
	return nil
}

// handleFilesDownload downloads a file from a workspace (workspace store path → client bytes via io.ReadCloser).
// Usage: norman files download <workspace> <workspace-path> --dest <local-file-path> | --out
func handleFilesDownload(ctx context.Context, args []string, dest string, out bool) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: norman files download <workspace> <workspace-path> --dest <local-file-path> | --out")
	}

	name := args[0]
	workspacePath := args[1]

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create client: %v", err)
	}

	rsp, err := c.DownloadWorkspaceFile(ctx, name, workspacePath)
	if err != nil {
		return fmt.Errorf("error downloading file '%s' from workspace '%s': %v", workspacePath, name, err)
	}
	defer rsp.Body.Close()

	if rsp.StatusCode != 200 {
		var body string
		bodyBytes, err := io.ReadAll(rsp.Body)
		if err != nil {
			body = fmt.Sprintf("error reading body: %v", err)
		} else {
			body = string(bodyBytes)
		}
		return fmt.Errorf("server error (%d): %s", rsp.StatusCode, body)
	}

	if out {
		_, err = io.Copy(os.Stdout, rsp.Body)
		if err != nil {
			return fmt.Errorf("write to stdout: %v", err)
		}
		fmt.Fprintf(os.Stderr, "Downloaded '%s' from workspace '%s' to stdout\n", workspacePath, name)
		return nil
	}

	if dest != "" {
		f, err := os.Create(dest)
		if err != nil {
			return fmt.Errorf("create file %s: %v", dest, err)
		}
		defer func() { _ = f.Close() }()

		_, err = io.Copy(f, rsp.Body)
		if err != nil {
			return fmt.Errorf("write file %s: %v", dest, err)
		}
		fmt.Fprintf(os.Stderr, "Downloaded '%s' from workspace '%s' to %s\n", workspacePath, name, dest)
		return nil
	}

	return fmt.Errorf("must specify either --dest <file> or --out")
}

func startswith(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
