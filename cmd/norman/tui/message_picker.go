package tui

import (
	"fmt"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// assistantMessageItem represents an assistant message in the message picker list.
type assistantMessageItem struct {
	message   ChatMessage
	snippet   string
	timestamp string
}

// FilterValue implements list.Item.
func (item assistantMessageItem) FilterValue() string {
	return item.message.Content
}

// Title implements list.Item.
func (item assistantMessageItem) Title() string {
	return fmt.Sprintf("Assistant • %s", item.timestamp)
}

// Description implements list.Item.
func (item assistantMessageItem) Description() string {
	return item.snippet
}

// SetFilterMatches implements list.Item.
func (item *assistantMessageItem) SetFilterMatches(matches []bool) {}

// FilterMatches implements list.Item.
func (item assistantMessageItem) FilterMatches() []bool {
	return nil
}

// MessagePickerModel is the model for the message picker list.
type MessagePickerModel struct {
	list       list.Model
	showing    bool
	closeHint  string
	width      int
	height     int
	itemWidth  int
	itemHeight int
}

// NewMessagePickerModel creates a new message picker model with the given assistant messages.
func NewMessagePickerModel(messages []ChatMessage, width int, height int) *MessagePickerModel {
	// Filter only assistant messages
	var assistantMsgs []ChatMessage
	for _, msg := range messages {
		if msg.Role == "assistant" {
			assistantMsgs = append(assistantMsgs, msg)
		}
	}

	// Create list items
	var items []list.Item
	for _, msg := range assistantMsgs {
		ts := msg.Timestamp.Format("15:04:05")
		snippet := getMessageSnippet(msg.Content, 3)
		items = append(items, assistantMessageItem{
			message:   msg,
			snippet:   snippet,
			timestamp: ts,
		})
	}

	// Sort items by timestamp (oldest first) - they should already be in order, but ensure it
	// The messages are already in chronological order in the chatPanel.messages slice

	// Create list delegate
	delegate := list.NewDefaultDelegate()
	delegate.ShowDescription = true

	// Create list model
	listWidth := width - 4 // Leave padding for border
	if listWidth < 40 {
		listWidth = 40
	}
	listHeight := height - 4 // Leave room for header and footer

	l := list.New(items, delegate, listWidth, listHeight)
	l.Title = "Assistant Messages (Press Enter to preview, Esc to cancel)"
	l.SetShowHelp(false)
	l.SetShowFilter(false)
	l.SetShowPagination(false)
	l.SetShowStatusBar(false)

	l.Styles.Title = lipgloss.NewStyle().
		Foreground(lipgloss.Color("205")).
		PaddingLeft(1)

	l.Styles.PaginationStyle = lipgloss.NewStyle().PaddingLeft(1)
	l.Styles.HelpStyle = lipgloss.NewStyle().PaddingLeft(1)

	return &MessagePickerModel{
		list:       l,
		showing:    true,
		closeHint:  "Press 'Enter' to preview, 'Esc' or 'q' to cancel",
		width:      width,
		height:     height,
		itemWidth:  listWidth,
		itemHeight: listHeight,
	}
}

// Init implements tea.Model interface.
func (m *MessagePickerModel) Init() tea.Cmd {
	return nil
}

// Update implements tea.Model interface.
func (m *MessagePickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Adjust list to fit new window size
		listWidth := msg.Width - 4 // Leave padding for border
		if listWidth < 40 {
			listWidth = 40
		}
		listHeight := msg.Height - 4 // Leave room for header and footer

		m.width = msg.Width
		m.height = msg.Height
		m.itemWidth = listWidth
		m.itemHeight = listHeight

		m.list.SetWidth(listWidth)
		m.list.SetHeight(listHeight)

	case tea.KeyMsg:
		switch msg.String() {
		case "esc", "q":
			m.showing = false
			return m, nil
		case "enter":
			// User selected an item, return the selected message
			// We'll signal this by returning a special message type
			selectedItem := m.list.SelectedItem()
			if item, ok := selectedItem.(assistantMessageItem); ok {
				return m, func() tea.Msg {
					return MessagePickerSelectedMsg{Message: item.message}
				}
			}
		}

		// Update the list model
		m.list, cmd = m.list.Update(msg)
	}

	return m, cmd
}

// View implements tea.Model interface.
func (m *MessagePickerModel) View() tea.View {
	if !m.showing {
		return tea.NewView("")
	}

	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	header := styles["primary"].Bold(true).Render("📄 Select Message to Preview")
	footer := styles["secondary"].Render(m.closeHint)

	// Join header, list, and footer
	view := lipgloss.JoinVertical(lipgloss.Center,
		header,
		m.list.View(),
		footer,
	)

	// Place the view in the center of the screen
	return tea.NewView(lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view))
}

// RenderString returns the message picker view as a string.
func (m *MessagePickerModel) RenderString() string {
	if !m.showing {
		return ""
	}

	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	header := styles["primary"].Bold(true).Render("📄 Select Message to Preview")
	footer := styles["secondary"].Render(m.closeHint)

	// Join header, list, and footer
	view := lipgloss.JoinVertical(lipgloss.Center,
		header,
		m.list.View(),
		footer,
	)

	// Place the view in the center of the screen
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, view)
}

// IsShowing returns whether the message picker is currently visible.
func (m *MessagePickerModel) IsShowing() bool {
	return m.showing
}

// MessagePickerSelectedMsg is the message type returned when a message is selected from the picker.
type MessagePickerSelectedMsg struct {
	Message ChatMessage
}

// SetSelectedIndex sets the selected item index in the list
func (m *MessagePickerModel) SetSelectedIndex(index int) {
	m.list.Select(index)
}
