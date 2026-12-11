package tui

import (
	"os"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/lipgloss"
)

// glamourRenderer is a singleton instance of the glamour term renderer.
var glamourRenderer *glamour.TermRenderer

// initGlamourRenderer initializes the glamour renderer with style from GLAMOUR_STYLE environment variable or default dark theme.
func initGlamourRenderer() {
	if glamourRenderer != nil {
		return
	}

	// Determine style: respect GLAMOUR_STYLE environment variable, fallback to dark
	glamourStyle := os.Getenv("GLAMOUR_STYLE")
	if glamourStyle == "" {
		glamourStyle = styles.DarkStyle
	}

	// Create glamour term renderer
	// Glamour uses goldmark as the markdown parser and chroma for syntax highlighting
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(glamourStyle),
		glamour.WithWordWrap(0), // Word wrap is handled at the chat panel level
	)
	if err != nil {
		// Fallback to a minimal renderer if glamour fails to initialize
		return
	}

	glamourRenderer = renderer
}

// renderMarkdownWithGlamour renders markdown content using glamour and returns ANSI-styled text.
func renderMarkdownWithGlamour(content string, maxWidth int) string {
	if glamourRenderer == nil {
		initGlamourRenderer()
		if glamourRenderer == nil {
			// Fallback to basic rendering if glamour is not available
			return renderMarkdownFallback(content, maxWidth)
		}
	}

	// Glamour's Render method returns ANSI-styled text
	rendered, err := glamourRenderer.Render(content)
	if err != nil {
		// Fallback to basic rendering if glamour fails
		return renderMarkdownFallback(content, maxWidth)
	}

	// Glamour's output may have trailing newlines, clean them up
	rendered = strings.TrimSpace(rendered)

	// Glamour handles word wrapping internally, but we need to respect maxWidth
	// Glamour's WithWordWrap(0) means no wrapping, but we can wrap the output if needed
	if maxWidth > 0 {
		rendered = wrapGlamourOutput(rendered, maxWidth)
	}

	return rendered
}

// wrapGlamourOutput wraps glamour's ANSI-styled output to fit within maxWidth characters.
func wrapGlamourOutput(content string, maxWidth int) string {
	if maxWidth <= 0 {
		return content
	}

	lines := strings.Split(content, "\n")
	var result []string

	for _, line := range lines {
		if line == "" {
			result = append(result, line)
			continue
		}

		// Glamour's ANSI-styled lines need to be wrapped while preserving ANSI codes
		// We use the existing wrapStyledLine function for this
		// Note: glamour's output is already styled, so we need to be careful not to double-apply styles
		wrapped := wrapStyledLinePreservingAnsi(line, maxWidth)
		result = append(result, wrapped)
	}

	return strings.Join(result, "\n")
}

// wrapStyledLinePreservingAnsi wraps a line with ANSI codes to fit within maxWidth characters,
// breaking on word boundaries while preserving ANSI styling.
func wrapStyledLinePreservingAnsi(s string, maxWidth int) string {
	if maxWidth <= 0 || len(s) == 0 {
		return s
	}

	// Process line by line to preserve newlines
	lines := strings.Split(s, "\n")
	var result strings.Builder

	for i, line := range lines {
		if i > 0 {
			result.WriteByte('\n')
		}

		// Wrap this line using words
		words := strings.Fields(line)
		var lineBuilder strings.Builder
		var currentLineVisibleWidth int

		for _, w := range words {
			// Calculate visible width of the word (excluding ANSI codes)
			wordVisibleWidth := lipglossWidth(w)
			spaceNeeded := 0
			if lineBuilder.Len() > 0 {
				spaceNeeded = 1 // space before word
			}

			// Check if adding this word would exceed maxWidth
			if currentLineVisibleWidth+spaceNeeded+wordVisibleWidth > maxWidth && lineBuilder.Len() > 0 {
				// Check if the word itself is longer than or equal to maxWidth
				if wordVisibleWidth >= maxWidth {
					// Word is too long to fit on a single line with other content, render the current line first
					if lineBuilder.Len() > 0 {
						result.WriteString(lineBuilder.String())
						result.WriteByte('\n')
						lineBuilder = strings.Builder{}
						currentLineVisibleWidth = 0
					}
					// Render the long word as-is without breaking it
					result.WriteString(w)
					continue
				} else {
					// Render the current line and add to result
					result.WriteString(lineBuilder.String())
					result.WriteByte('\n')
					lineBuilder = strings.Builder{}
					currentLineVisibleWidth = 0
				}
			}

			// Add space before word if not the first word on the line
			if lineBuilder.Len() > 0 {
				lineBuilder.WriteByte(' ')
				currentLineVisibleWidth += 1
			}
			lineBuilder.WriteString(w)
			currentLineVisibleWidth += wordVisibleWidth
		}
		if lineBuilder.Len() > 0 {
			result.WriteString(lineBuilder.String())
		}
	}

	return result.String()
}

// lipglossWidth returns the visible width of a string, excluding ANSI codes.
func lipglossWidth(s string) int {
	return lipgloss.Width(s)
}

// renderMarkdownFallback is a fallback markdown renderer when glamour is not available.
func renderMarkdownFallback(content string, maxWidth int) string {
	var lines []string
	renderMarkdownTextWithScheme(content, &lines, DefaultDarkColorScheme(), maxWidth)
	return strings.Join(lines, "\n")
}
