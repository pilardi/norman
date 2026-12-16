package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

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
	showing      bool
	width        int
	height       int
	questionType string // "open_ended" or "permission"
	spinnerFrame int
}

// spinnerTickMsg is a message used to tick the spinner animation.
type spinnerTickMsg time.Time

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

	m := &permissionModal{
		question:     question,
		answers:      answers,
		textInput:    ti,
		showing:      true,
		width:        width,
		height:       height,
		questionType: questionType,
	}
	return m
}

// Init implements tea.Model interface.
func (m *permissionModal) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.spinnerTickCmd())
}

// spinnerTickCmd returns a tea.Cmd that ticks the spinner animation.
func (m *permissionModal) spinnerTickCmd() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(t time.Time) tea.Msg {
		return spinnerTickMsg(t)
	})
}

// Update implements tea.Model interface.
func (m *permissionModal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case spinnerTickMsg:
		m.spinnerFrame = (m.spinnerFrame + 1) % 10
		return m, m.spinnerTickCmd()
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
	return m, cmd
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

	// Spinner animation frames
	spinners := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	spinner := spinners[m.spinnerFrame%len(spinners)]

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
	content = append(content, styles["secondary"].Render(fmt.Sprintf("%s Waiting for your response... (Press Enter to submit, Esc to cancel)", spinner)))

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
