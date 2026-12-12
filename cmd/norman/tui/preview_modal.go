package tui

import (
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

// PreviewModal renders a full-screen or large modal for previewing markdown content.
type PreviewModal struct {
	content   string
	viewport  viewport.Model
	showing   bool
	closeHint string
	width     int
	height    int
}

// NewPreviewModal creates a new preview modal with the given content and window size.
func NewPreviewModal(content string, width int, height int) *PreviewModal {
	// height is the full window height
	headerHeight := 1
	footerHeight := 1
	viewportHeight := height - headerHeight - footerHeight
	viewportWidth := width - 4 // Leave padding for border

	if viewportHeight < 10 {
		viewportHeight = 10
	}
	if viewportWidth < 40 {
		viewportWidth = 40
	}

	vp := viewport.New(viewport.WithWidth(viewportWidth), viewport.WithHeight(viewportHeight))
	vp.Style = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("38")).
		Background(lipgloss.Color("#1e1e1e")).
		Padding(1)

	pm := &PreviewModal{
		content:   content,
		viewport:  vp,
		showing:   true,
		closeHint: "Press 'Ctrl+P', 'Esc', or 'Q' to close preview",
		width:     width,
		height:    height,
	}
	pm.viewport.SetContent(content)
	return pm
}

// Init implements tea.Model interface.
func (m *PreviewModal) Init() tea.Cmd {
	return nil
}

// Update implements tea.Model interface.
func (m *PreviewModal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Adjust viewport to fit new window size
		// Take up most of the screen, leave room for header and footer
		headerHeight := 1
		footerHeight := 1
		viewportHeight := msg.Height - headerHeight - footerHeight
		viewportWidth := msg.Width - 4 // Leave padding for border

		if viewportHeight < 10 {
			viewportHeight = 10
		}
		if viewportWidth < 40 {
			viewportWidth = 40
		}

		m.width = msg.Width
		m.height = msg.Height
		m.viewport.SetWidth(viewportWidth)
		m.viewport.SetHeight(viewportHeight)
		m.viewport.SetContent(m.content)

	case tea.KeyMsg:
		// Key dismissal (esc, q, ctrl+p) is handled in model.go's previewModal block
		// Let the viewport handle other keys (arrows, page up/down, etc.)
		var viewportCmd tea.Cmd
		m.viewport, viewportCmd = m.viewport.Update(msg)
		cmd = viewportCmd

	default:
		m.viewport, cmd = m.viewport.Update(msg)
	}

	return m, cmd
}

// View implements tea.Model interface.
func (m *PreviewModal) View() tea.View {
	if !m.showing {
		return tea.NewView("")
	}

	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	header := styles["primary"].Bold(true).Render("📄 Markdown Preview")
	footer := styles["secondary"].Render(m.closeHint)

	// Join header, viewport, and footer
	view := lipgloss.JoinVertical(lipgloss.Center,
		header,
		m.viewport.View(),
		footer,
	)

	// Place the view in the center of the screen with the full window size
	return tea.NewView(lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view))
}

// RenderString returns the preview modal view as a string.
func (m *PreviewModal) RenderString() string {
	if !m.showing {
		return ""
	}

	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	header := styles["primary"].Bold(true).Render("📄 Markdown Preview")
	footer := styles["secondary"].Render(m.closeHint)

	// Join header, viewport, and footer
	view := lipgloss.JoinVertical(lipgloss.Center,
		header,
		m.viewport.View(),
		footer,
	)

	// Place the view in the center of the screen with the full window size
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view)
}

// IsShowing returns whether the preview modal is currently visible.
func (m *PreviewModal) IsShowing() bool {
	return m.showing
}

// GetContent returns the content being previewed.
func (m *PreviewModal) GetContent() string {
	return m.content
}

// SetContent updates the content being previewed.
func (m *PreviewModal) SetContent(content string) {
	m.content = content
	m.viewport.SetContent(content)
	m.viewport.GotoTop()
}

// renderFullMarkdownPreview renders the full markdown preview with glamour.
func renderFullMarkdownPreview(content string, width int, height int) string {
	// Initialize glamour renderer if not already initialized
	if glamourRenderer == nil {
		initGlamourRenderer()
	}

	// Parse markdown into text and code blocks
	blocks := parseMarkdownBlocks(content)

	var result []string

	for _, block := range blocks {
		if block.Type == BlockTypeText {
			// Render text block with glamour
			if glamourRenderer != nil {
				rendered, err := glamourRenderer.Render(block.Content)
				if err == nil {
					// Wrap glamour output to fit viewport width
					viewportWidth := width - 4
					if viewportWidth < 40 {
						viewportWidth = 40
					}
					rendered = wrapGlamourOutput(rendered, viewportWidth)
					result = append(result, strings.TrimSpace(rendered))
					continue
				}
			}
			// Fallback to basic rendering if glamour is not available or fails
			var lines []string
			renderMarkdownTextWithScheme(block.Content, &lines, DefaultDarkColorScheme(), width)
			result = append(result, strings.Join(lines, "\n"))
		} else if block.Type == BlockTypeCode {
			// Render code block with chroma highlighting and viewport with line numbers
			viewportWidth := width - 4
			if viewportWidth < 40 {
				viewportWidth = 40
			}
			codeViewportStr := renderCodeBlockAsViewport(block.Language, block.Content, viewportWidth)
			result = append(result, codeViewportStr)
		}
	}

	return strings.Join(result, "\n\n")
}

// BlockType represents the type of a markdown block.
type BlockType int

const (
	BlockTypeText BlockType = iota
	BlockTypeCode
)

// Block represents a parsed markdown block (text or code).
type Block struct {
	Type     BlockType
	Language string // for code blocks
	Content  string
}

// parseMarkdownBlocks splits markdown content into text and code blocks.
func parseMarkdownBlocks(content string) []Block {
	var blocks []Block
	lines := strings.Split(content, "\n")

	inCodeBlock := false
	var codeLang string
	var currentContent strings.Builder

	for _, line := range lines {
		// Match code block start or end: lines starting with ```
		if strings.HasPrefix(line, "```") {
			if !inCodeBlock {
				// Starting a code block
				if currentContent.Len() > 0 {
					// Save previous text block
					blocks = append(blocks, Block{Type: BlockTypeText, Content: strings.TrimRight(currentContent.String(), "\n")})
					currentContent.Reset()
				}
				inCodeBlock = true
				// Extract language - everything after the first 3 backticks
				rest := line[3:]
				// Remove any trailing backticks or spaces
				rest = strings.TrimRight(rest, "` \t\n\r")
				codeLang = strings.TrimSpace(rest)
			} else {
				// Ending a code block
				inCodeBlock = false
				if currentContent.Len() > 0 {
					// Strip any trailing backticks that might have been included
					contentStr := strings.TrimRight(currentContent.String(), "\n")
					contentStr = strings.Trim(contentStr, "` \t\n\r")
					blocks = append(blocks, Block{Type: BlockTypeCode, Language: codeLang, Content: contentStr})
					currentContent.Reset()
				}
			}
		} else if inCodeBlock {
			// Inside a code block - add the line
			currentContent.WriteString(line + "\n")
		} else {
			// Outside a code block - add the line as text
			currentContent.WriteString(line + "\n")
		}
	}

	// After loop, if inCodeBlock is false and currentContent has data, it's a text block
	if !inCodeBlock && currentContent.Len() > 0 {
		blocks = append(blocks, Block{Type: BlockTypeText, Content: strings.TrimRight(currentContent.String(), "\n")})
	} else if inCodeBlock && currentContent.Len() > 0 {
		// This shouldn't happen if markdown is well-formed (always closed)
		contentStr := strings.TrimRight(currentContent.String(), "\n")
		contentStr = strings.Trim(contentStr, "` \t\n\r")
		blocks = append(blocks, Block{Type: BlockTypeCode, Language: codeLang, Content: contentStr})
	}

	return blocks
}

// highlightCodeToTerminal highlights code using chroma's terminal formatter.
func highlightCodeToTerminal(language string, code string) string {
	// Get lexer by language name
	lexer := lexers.Get(language)
	if lexer == nil {
		lexer = lexers.Fallback
	}
	lexer = chroma.Coalesce(lexer)

	// Use a neutral style for terminal highlighting that works in both light and dark terminals
	styleName := os.Getenv("CHROMA_STYLE")
	if styleName == "" {
		styleName = "pygments" // Default Pygments style, generally neutral/compatible
	}
	style := styles.Get(styleName)
	if style == nil {
		style = styles.Fallback
	}

	iterator, err := lexer.Tokenise(nil, code)
	if err != nil {
		return code
	}

	var buf strings.Builder
	// Use truecolor/16m formatter for proper syntax highlighting colors
	// In chroma v2, the truecolor formatter is registered as "terminal16m" or "tty16m"
	formatter := formatters.Get("terminal16m")
	if formatter == nil {
		formatter = formatters.Get("tty16m")
	}
	if formatter == nil {
		formatter = formatters.Get("terminal256")
	}
	if formatter == nil {
		formatter = formatters.Get("tty256")
	}
	if formatter == nil {
		formatter = formatters.Get("terminal")
	}
	if formatter == nil {
		formatter = formatters.Get("tty")
	}
	if formatter == nil {
		return code
	}
	err = formatter.Format(&buf, style, iterator)
	if err != nil {
		return code
	}

	return buf.String()
}

// renderCodeBlockAsViewport creates a viewport with line numbers for a code block.
func renderCodeBlockAsViewport(language string, code string, width int) string {
	// Highlight the code
	highlightedCode := highlightCodeToTerminal(language, code)

	// Calculate number of lines
	lines := strings.Split(strings.TrimRight(highlightedCode, "\n"), "\n")
	lineCount := len(lines)
	if lineCount == 0 {
		lineCount = 1
	}

	// Create viewport model for the code block
	vp := viewport.New(viewport.WithWidth(width), viewport.WithHeight(lineCount))
	vp.SetContent(highlightedCode)

	// Add line numbers to the viewport gutter
	vp.LeftGutterFunc = func(info viewport.GutterContext) string {
		if info.Soft {
			return "     │ "
		}
		if info.Index >= info.TotalLines {
			return "   ~ │ "
		}
		return fmt.Sprintf("%4d │ ", info.Index+1)
	}

	// Render viewport
	return vp.View()
}
