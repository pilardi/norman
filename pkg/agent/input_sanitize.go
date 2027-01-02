package agent

import (
	"context"
	"log/slog"
	"regexp"

	"github.com/norman/norman/pkg/credentialstore"
	"github.com/norman/norman/pkg/logging"
)

var (
	// Patterns to detect secrets in user messages
	// Matches --bearer-token <value>, --token <value>, or Bearer <value>
	bearerTokenPattern = regexp.MustCompile(`(?i)(?:--bearer-token\s+|--token\s+|Bearer\s+)([a-zA-Z0-9_\-\.+/=]+)`)
	jwtPattern         = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)?`)
	githubTokenPattern = regexp.MustCompile(`ghp_[a-zA-Z0-9]{36}`)
	slackTokenPattern  = regexp.MustCompile(`xox[baprs]-[0-9]+-[0-9]+-[a-zA-Z0-9]+`)
	openaiKeyPattern   = regexp.MustCompile(`sk-[a-zA-Z0-9]{32,}`)
	awsKeyPattern      = regexp.MustCompile(`AKIA[0-9A-Z]{16}`)
)

type secretPattern struct {
	name      string
	pattern   *regexp.Regexp
	purpose   string
	authType  string
	hasPrefix bool
}

var secretPatterns = []secretPattern{
	{"BearerToken", bearerTokenPattern, "Bearer token", "bearer", true},
	{"JWT", jwtPattern, "JWT token", "jwt", false},
	{"GitHubToken", githubTokenPattern, "GitHub token", "github", false},
	{"SlackToken", slackTokenPattern, "Slack token", "slack", false},
	{"OpenAIKey", openaiKeyPattern, "OpenAI API key", "openai", false},
	{"AWSKey", awsKeyPattern, "AWS access key", "aws", false},
}

// SanitizeUserMessage scans the user message for secrets, stores them in the credential store,
// and returns a sanitized message with references to the stored credentials.
func SanitizeUserMessage(ctx context.Context, msg string, credStore *credentialstore.Store, workspaceID string) (string, []string) {
	logging.Debug(ctx, "SanitizeUserMessage: starting secret scan")

	credRefIDs := []string{}
	sanitizedMsg := msg

	for _, sp := range secretPatterns {
		if sp.hasPrefix {
			// For patterns with prefixes, use FindAllStringSubmatchIndex
			matches := sp.pattern.FindAllStringSubmatchIndex(sanitizedMsg, -1)
			if matches == nil {
				continue
			}

			logging.Debug(ctx, "SanitizeUserMessage: found matches for pattern", slog.String("pattern_name", sp.name), slog.Int("match_count", len(matches)))

			// matches is a list of indices: [fullMatchStart, fullMatchEnd, captureGroup1Start, captureGroup1End, ...]
			// Process matches in reverse order to avoid index shifting issues
			for i := len(matches) - 1; i >= 0; i-- {
				match := matches[i]
				// full match indices: match[0], match[1]
				// capture group 1 indices: match[2], match[3]
				start, end := match[0], match[1]
				secretStart, secretEnd := match[2], match[3]

				secret := sanitizedMsg[secretStart:secretEnd]

				credRefID, err := credStore.CreatePending(ctx, workspaceID, sp.purpose, sp.authType)
				if err != nil {
					logging.Error(ctx, "SanitizeUserMessage: failed to create pending credential", slog.String("pattern", sp.name), slog.Any("error", err))
					continue
				}

				err = credStore.SetSecret(ctx, workspaceID, credRefID, secret)
				if err != nil {
					logging.Error(ctx, "SanitizeUserMessage: failed to set secret", slog.String("cred_ref_id", credRefID), slog.Any("error", err))
					continue
				}

				credRefIDs = append(credRefIDs, credRefID)

				replaceText := formatCredentialReference(credRefID, sp.purpose)
				sanitizedMsg = sanitizedMsg[:start] + replaceText + sanitizedMsg[end:]
			}
		} else {
			// For patterns without prefixes, use FindAllStringIndex
			matches := sp.pattern.FindAllStringIndex(sanitizedMsg, -1)
			if matches == nil {
				continue
			}

			logging.Debug(ctx, "SanitizeUserMessage: found matches for pattern", slog.String("pattern_name", sp.name), slog.Int("match_count", len(matches)))

			// Process matches in reverse order to avoid index shifting issues
			for i := len(matches) - 1; i >= 0; i-- {
				match := matches[i]
				start, end := match[0], match[1]
				secret := sanitizedMsg[start:end]

				credRefID, err := credStore.CreatePending(ctx, workspaceID, sp.purpose, sp.authType)
				if err != nil {
					logging.Error(ctx, "SanitizeUserMessage: failed to create pending credential", slog.String("pattern", sp.name), slog.Any("error", err))
					continue
				}

				err = credStore.SetSecret(ctx, workspaceID, credRefID, secret)
				if err != nil {
					logging.Error(ctx, "SanitizeUserMessage: failed to set secret", slog.String("cred_ref_id", credRefID), slog.Any("error", err))
					continue
				}

				credRefIDs = append(credRefIDs, credRefID)

				replaceText := formatCredentialReference(credRefID, sp.purpose)
				sanitizedMsg = sanitizedMsg[:start] + replaceText + sanitizedMsg[end:]
			}
		}
	}

	logging.Debug(ctx, "SanitizeUserMessage: completed secret scan", slog.Int("secret_count", len(credRefIDs)))

	return sanitizedMsg, credRefIDs
}

func formatCredentialReference(credRefID, purpose string) string {
	return "[Credentials securely stored for " + purpose + ". Reference ID: cred_ref_id=" + credRefID + ". You can use this as `auth_ref_id` in MCP tools.]"
}
