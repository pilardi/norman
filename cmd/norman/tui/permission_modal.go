package tui

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	glamourStyles "charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
)

// permissionModal renders a modal dialog for asking user permission or answering questions.
type permissionModal struct {
	question     string
	answers      []string // e.g., ["approve", "deny", "continue", "abort"]
	textInput    textinput.Model
	progress     progress.Model
	showing      bool
	width        int
	height       int
	questionType string // "open_ended" or "permission"
}

// timeTickMsg is a message used to tick the progress bar animation.
type timeTickMsg time.Time

// tickCmd returns a tea.Cmd that ticks the progress bar animation.
func tickCmd() tea.Cmd {
	return tea.Tick(50*time.Millisecond, func(t time.Time) tea.Msg {
		return timeTickMsg(t)
	})
}

// newPermissionModal creates a new permission modal with the given question, width, height, and optional answers.
func newPermissionModal(question string, width int, height int, questionType string, answers ...string) *permissionModal {
	ti := textinput.New()

	// Set placeholder based on question type
	if questionType == "permission" && len(answers) > 0 {
		ti.Placeholder = fmt.Sprintf("Type your response (e.g., %s)", fmtJoin(answers, ", "))
	} else {
		ti.Placeholder = "Type your response..."
	}
	ti.Focus()

	// Initialize the progress bar component for indeterminate waiting state
	p := progress.New()

	m := &permissionModal{
		question:     question,
		answers:      answers,
		textInput:    ti,
		progress:     p,
		showing:      true,
		width:        width,
		height:       height,
		questionType: questionType,
	}
	return m
}

// Init implements tea.Model interface.
func (m *permissionModal) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.progress.Init(), tickCmd())
}

// Update implements tea.Model interface.
func (m *permissionModal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	var progressCmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case timeTickMsg:
		// Animate the progress bar using a sine wave for indeterminate waiting state
		nano := time.Time(msg).Nanosecond()
		increment := math.Abs(math.Sin(float64(nano) / 10000000))
		cmd = m.progress.SetPercent(m.progress.Percent() + increment/200)
		return m, tea.Batch(cmd, tickCmd())
	case tea.KeyMsg:
		switch msg.String() {
		case "enter":
			// Submit the response - state is managed by the parent Model
			return m, tea.Quit
		case "esc":
			// Cancel - state is managed by the parent Model
			return m, tea.Quit
		}
	}

	m.textInput, cmd = m.textInput.Update(msg)
	m.progress, progressCmd = m.progress.Update(msg)
	return m, tea.Batch(cmd, progressCmd)
}

// renderQuestion renders the question text using glamour if it's markdown, or plain text otherwise.
func (m *permissionModal) renderQuestion() string {
	// Determine style: respect GLAMOUR_STYLE environment variable, fallback to dark theme
	glamourStyle := os.Getenv("GLAMOUR_STYLE")
	if glamourStyle == "" {
		glamourStyle = glamourStyles.DarkStyle
	}

	renderer, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(glamourStyle),
	)
	if err != nil {
		// Fallback to plain text
		return m.question
	}

	rendered, err := renderer.Render(m.question)
	if err != nil {
		// Fallback to plain text
		return m.question
	}
	return strings.TrimSpace(rendered)
}

// View implements tea.Model interface.
func (m *permissionModal) View() tea.View {
	if !m.showing {
		return tea.NewView("")
	}

	view := m.renderModalView()

	// Place the view in the center of the screen with the full window size
	return tea.NewView(lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view))
}

// RenderString returns the permission modal view as a string.
func (m *permissionModal) RenderString() string {
	if !m.showing {
		return ""
	}

	view := m.renderModalView()

	// Place the view in the center of the screen with the full window size
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view)
}

// renderModalView generates the modal view with question, answers, and text input.
func (m *permissionModal) renderModalView() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Render question with glamour
	questionText := m.renderQuestion()

	// Format answers
	var ansStr string
	if len(m.answers) > 0 {
		ansStr = fmt.Sprintf("Valid responses: %s", fmtJoin(m.answers, ", "))
	}

	// Build the modal content
	var content []string
	content = append(content, styles["primary"].Bold(true).Render("Question / Permission Request"))
	content = append(content, "")
	content = append(content, questionText)
	if ansStr != "" {
		content = append(content, "")
		content = append(content, styles["secondary"].Render(ansStr))
	}
	content = append(content, "")
	content = append(content, styles["primary"].Render("Response:"))
	content = append(content, m.textInput.View())
	content = append(content, "")
	content = append(content, styles["secondary"].Render("Waiting for your response..."))
	content = append(content, m.progress.View())

	// Join content vertically
	modalContent := lipgloss.JoinVertical(lipgloss.Left, content...)

	// Create the modal box style using lipgloss native components
	modalStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("38")).
		Background(lipgloss.Color("#1e1e1e")).
		Padding(1, 2)

	return modalStyle.Render(modalContent)
}

// GetResponse returns the user's response from the text input.
func (m *permissionModal) GetResponse() string {
	return m.textInput.Value()
}

// fmtJoin joins a slice of strings with a separator.
func fmtJoin(items []string, sep string) string {
	if len(items) == 0 {
		return ""
	}
	result := items[0]
	for i := 1; i < len(items); i++ {
		result += sep + items[i]
	}
	return result
}
