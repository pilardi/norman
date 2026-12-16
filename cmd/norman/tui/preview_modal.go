package tui

import (
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	glamourStyles "charm.land/glamour/v2/styles"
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
	viewportWidth := width - 2 // Leave space for border (left and right)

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
		Background(lipgloss.Color("#1e1e1e"))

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
		viewportWidth := msg.Width - 2 // Leave space for border (left and right)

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

	view := m.renderModalView()

	// Place the view in the center of the screen with the full window size
	return tea.NewView(lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view))
}

// RenderString returns the preview modal view as a string.
func (m *PreviewModal) RenderString() string {
	if !m.showing {
		return ""
	}

	view := m.renderModalView()

	// Place the view in the center of the screen with the full window size
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view)
}

// renderModalView generates the modal view with header, viewport, and footer.
func (m *PreviewModal) renderModalView() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	header := styles["primary"].Bold(true).Render("📄 Markdown Preview")
	footer := styles["secondary"].Render(m.closeHint)

	// Join header, viewport, and footer
	return lipgloss.JoinVertical(lipgloss.Center,
		header,
		m.viewport.View(),
		footer,
	)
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
	// Determine viewport width for word wrap
	viewportWidth := width - 2
	if viewportWidth < 40 {
		viewportWidth = 40
	}

	// Create a glamour renderer with word wrap enabled for the preview modal
	var wordWrapRenderer *glamour.TermRenderer
	{
		// Determine style: respect GLAMOUR_STYLE environment variable, fallback to dark theme
		glamourStyle := os.Getenv("GLAMOUR_STYLE")
		if glamourStyle == "" {
			glamourStyle = glamourStyles.DarkStyle
		}

		renderer, err := glamour.NewTermRenderer(
			glamour.WithStandardStyle(glamourStyle),
			glamour.WithWordWrap(viewportWidth),
		)
		if err == nil {
			wordWrapRenderer = renderer
		}
	}

	// Parse markdown into text and code blocks
	blocks := parseMarkdownBlocks(content)

	var result []string

	for _, block := range blocks {
		if block.Type == BlockTypeText {
			// Render text block with glamour using word wrap
			if wordWrapRenderer != nil {
				rendered, err := wordWrapRenderer.Render(block.Content)
				if err == nil {
					// Normalize leading spaces: remove leading spaces from all lines
					// to ensure consistent left alignment (fixes issue where wrapped
					// lines have padding but the first line doesn't)
					lines := strings.Split(rendered, "\n")
					for i, line := range lines {
						lines[i] = strings.TrimLeft(line, " \t")
					}
					rendered = strings.Join(lines, "\n")
					result = append(result, strings.TrimSpace(rendered))
					continue
				}
			}
			// Fallback to default glamourRenderer if word wrap renderer fails
			if glamourRenderer == nil {
				initGlamourRenderer()
			}
			if glamourRenderer != nil {
				rendered, err := glamourRenderer.Render(block.Content)
				if err == nil {
					// Normalize leading spaces for fallback renderer too
					lines := strings.Split(rendered, "\n")
					for i, line := range lines {
						lines[i] = strings.TrimLeft(line, " \t")
					}
					rendered = strings.Join(lines, "\n")
					result = append(result, strings.TrimSpace(rendered))
					continue
				}
			}
		} else if block.Type == BlockTypeCode {
			// Render code block with chroma highlighting and viewport with line numbers
			viewportWidth := width - 2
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

// wrapCodeLines wraps lines of code to the given width, preserving indentation.
func wrapCodeLines(code string, width int) string {
	lines := strings.Split(code, "\n")
	var wrappedLines []string
	for _, line := range lines {
		if line == "" {
			wrappedLines = append(wrappedLines, "")
			continue
		}
		// Preserve leading whitespace (indentation)
		leadingSpace := 0
		for _, ch := range line {
			if ch == ' ' || ch == '\t' {
				leadingSpace++
			} else {
				break
			}
		}
		indentStr := strings.Repeat(" ", leadingSpace)
		content := line[leadingSpace:]

		// Wrap content to width - leadingSpace
		wrapWidth := width - leadingSpace
		if wrapWidth <= 0 {
			wrapWidth = width
		}

		wrappedContent := wrapTextToWidth(content, wrapWidth)

		// Add indent to all wrapped lines
		wrappedLines = append(wrappedLines, addIndentToWrappedLines(wrappedContent, indentStr))
	}
	return strings.Join(wrappedLines, "\n")
}

// wrapTextToWidth wraps text to the given width, breaking at suitable characters.
func wrapTextToWidth(text string, width int) string {
	if width <= 0 {
		return text
	}
	var result []string
	start := 0
	for start < len(text) {
		end := start + width
		if end > len(text) {
			end = len(text)
		}
		// Try to break at space or comma, etc.
		breakPos := end
		if end < len(text) {
			// Look for a space or comma or other delimiter
			// Scan backwards from end-1
			for i := end - 1; i >= start; i-- {
				ch := text[i]
				if ch == ' ' || ch == '\t' || ch == ',' || ch == '|' || ch == '&' || ch == '=' || ch == ':' {
					breakPos = i
					break
				}
			}
		}

		// If breakPos is start, then we have to break at end
		if breakPos == start && end < len(text) {
			breakPos = end
		}

		line := text[start:breakPos]
		result = append(result, line)
		start = breakPos
		if start < len(text) && (text[start] == ' ' || text[start] == '\t') {
			start++
		}
	}
	return strings.Join(result, "\n")
}

// addIndentToWrappedLines adds the given indent to each line of the wrapped text.
func addIndentToWrappedLines(text string, indent string) string {
	lines := strings.Split(text, "\n")
	var wrapped []string
	for _, line := range lines {
		wrapped = append(wrapped, indent+line)
	}
	return strings.Join(wrapped, "\n")
}

// renderCodeBlockAsViewport creates a viewport with line numbers for a code block.
func renderCodeBlockAsViewport(language string, code string, width int) string {
	// Wrap code lines to fit within the width
	wrappedCode := wrapCodeLines(code, width)

	// Highlight the code
	highlightedCode := highlightCodeToTerminal(language, wrappedCode)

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
