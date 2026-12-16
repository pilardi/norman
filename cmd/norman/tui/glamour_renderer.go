package tui

import (
	"os"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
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
	)
	if err != nil {
		// Fallback to a minimal renderer if glamour fails to initialize
		return
	}

	glamourRenderer = renderer
}
