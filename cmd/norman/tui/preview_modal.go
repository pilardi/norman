package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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

	vp := viewport.New(viewportWidth, viewportHeight)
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
		m.viewport.Width = viewportWidth
		m.viewport.Height = viewportHeight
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
func (m *PreviewModal) View() string {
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

	if glamourRenderer == nil {
		// Fallback to basic rendering if glamour is not available
		var lines []string
		renderMarkdownTextWithScheme(content, &lines, DefaultDarkColorScheme(), width)
		return strings.Join(lines, "\n")
	}

	// Calculate viewport width (width - 4 for border padding)
	viewportWidth := width - 4
	if viewportWidth < 40 {
		viewportWidth = 40
	}

	// Render with glamour
	rendered, err := glamourRenderer.Render(content)
	if err != nil {
		// Fallback to basic rendering if glamour fails
		var lines []string
		renderMarkdownTextWithScheme(content, &lines, DefaultDarkColorScheme(), width)
		return strings.Join(lines, "\n")
	}

	// Wrap glamour output to fit viewport width
	rendered = wrapGlamourOutput(rendered, viewportWidth)

	return strings.TrimSpace(rendered)
}
