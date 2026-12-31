package tui

import (
	"fmt"
	"math"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// credentialModal renders a modal dialog for securely entering credentials.
type credentialModal struct {
	credRefID      string
	purpose        string
	authType       string
	timeoutSeconds int
	textInput      textinput.Model
	progress       progress.Model
	showing        bool
	width          int
	height         int
}

// timeTickMsg is a message used to tick the progress bar animation.
type credTimeTickMsg time.Time

// tickCmd returns a tea.Cmd that ticks the progress bar animation.
func credTickCmd() tea.Cmd {
	return tea.Tick(50*time.Millisecond, func(t time.Time) tea.Msg {
		return credTimeTickMsg(t)
	})
}

// newCredentialModal creates a new credential modal with the given parameters, width, and height.
func newCredentialModal(credRefID string, purpose string, authType string, timeoutSeconds int, width int, height int) *credentialModal {
	ti := textinput.New()
	ti.Placeholder = "Enter secret value..."
	ti.EchoMode = textinput.EchoPassword
	ti.Focus()

	// Initialize the progress bar component for indeterminate waiting state
	p := progress.New()

	m := &credentialModal{
		credRefID:      credRefID,
		purpose:        purpose,
		authType:       authType,
		timeoutSeconds: timeoutSeconds,
		textInput:      ti,
		progress:       p,
		showing:        true,
		width:          width,
		height:         height,
	}
	return m
}

// Init implements tea.Model interface.
func (m *credentialModal) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.progress.Init(), credTickCmd())
}

// Update implements tea.Model interface.
func (m *credentialModal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	var progressCmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case credTimeTickMsg:
		// Animate the progress bar using a sine wave for indeterminate waiting state
		nano := time.Time(msg).Nanosecond()
		increment := math.Abs(math.Sin(float64(nano) / 10000000))
		cmd = m.progress.SetPercent(m.progress.Percent() + increment/200)
		return m, tea.Batch(cmd, credTickCmd())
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

// View implements tea.Model interface.
func (m *credentialModal) View() tea.View {
	if !m.showing {
		return tea.NewView("")
	}

	view := m.renderModalView()

	// Place the view in the center of the screen with the full window size
	return tea.NewView(lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view))
}

// RenderString returns the credential modal view as a string.
func (m *credentialModal) RenderString() string {
	if !m.showing {
		return ""
	}

	view := m.renderModalView()

	// Place the view in the center of the screen with the full window size
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view)
}

// renderModalView generates the modal view with credential request details and text input.
func (m *credentialModal) renderModalView() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Build the modal content
	var content []string
	content = append(content, styles["primary"].Bold(true).Render("Secure Credential Request"))
	content = append(content, "")
	content = append(content, styles["secondary"].Render(fmt.Sprintf("Credential Reference: %s", m.credRefID)))
	content = append(content, styles["secondary"].Render(fmt.Sprintf("Purpose: %s", m.purpose)))
	content = append(content, styles["secondary"].Render(fmt.Sprintf("Authentication Type: %s", m.authType)))
	content = append(content, styles["secondary"].Render(fmt.Sprintf("Timeout: %d seconds", m.timeoutSeconds)))
	content = append(content, "")
	content = append(content, styles["primary"].Render("Secret Value:"))
	content = append(content, m.textInput.View())
	content = append(content, "")
	content = append(content, styles["secondary"].Render("Enter your secret securely. This value will not be visible to the LLM."))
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

// GetResponse returns the user's secret from the text input.
func (m *credentialModal) GetResponse() string {
	return m.textInput.Value()
}
