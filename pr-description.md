## Summary

This PR encompasses two major improvements to the Norman TUI client:

1. **Library Migration to Charm Library v2**: Migrated from `charm.land/bubbletea` and `charm.land/bubbles` to their v2 equivalents (`charm.land/bubbletea/v2`, `charm.land/bubbles/v2`, `charm.land/lipgloss/v2`), ensuring compatibility with the latest Charm library APIs and improvements.

2. **Simplified TUI Workflow**: Removed the intermediate message picker component and replaced the session history list with a viewport-based component, streamlining the user experience and reducing UI complexity.

---

## Key Changes

### Library Migration (bubbletea/v2, bubbles/v2, lipgloss/v2)
- Migrated all TUI components to use `charm.land/bubbletea/v2`, `charm.land/bubbles/v2/list`, `charm.land/bubbles/v2/viewport`, and `charm.land/lipgloss/v2`
- Updated viewport API usage to use `viewport.WithWidth()` and `viewport.WithHeight()` instead of positional arguments
- Fixed chroma syntax highlighting to work properly with the new library versions
- Respected the `GLAMOUR_STYLE` environment variable for markdown rendering style

### Simplified TUI Workflow

#### Removed Message Picker Component
- Deleted the `message_picker.go` component that showed a separate list of assistant messages to preview
- Session history viewport now handles message selection directly, simplifying the client architecture

#### Viewport-Based Session History
- Replaced `list.Model` with `viewport.Model` (`historyViewport`) for session history rendering
- Each session entry is rendered as a block with dynamic height:
  - Title line (role and timestamp, e.g., "You • 15:39:19" or "Assistant • 15:39:19")
  - Snippet lines (up to 3 lines of response content, word-wrapped to ~60 characters per line)
  - "..." at the end if truncated
- Selected entry is highlighted with a background color (`#3b4261`)

#### Focus Cycling and Navigation
- **Tab key** now cycles focus between: 1) chat box (text input), 2) session history (viewport), 3) event history (event panel)
- **Up/Down arrows or j/k keys** navigate the session history viewport when focused
- **Enter key** has dual behavior: send message (when chat box focused) or open preview modal (when session history focused)
- **Esc key** exits preview modal or specific states, but never exits the application from the main view

#### Session Switcher Improvements
- Session selection window now opens with the currently selected session highlighted, rather than the first one

#### Styling and Visual Improvements
- Session history viewport now has the same border styling as the chat box (margin and border line highlighted when focused)
- Viewport width matches the chatbox width (70% of total panel width minus 2 for border)
- Text styling restored: title uses primary color with bold formatting, snippet uses secondary color, selected entry uses primary color with background color

#### Startup Improvements
- Terminal screen and scrollback buffer are now cleared on TUI startup using ANSI escape sequences to prevent lines from previous console sessions from being visible at the top
- Removed duplicate 'Session closed.' message on exit

---

## Files Modified

- `cmd/norman/tui/message_picker.go` - Deleted (no longer needed)
- `cmd/norman/tui/chat_panel.go` - Replaced list.Model with viewport.Model, added `generateHistoryContent()`, `getMessageSnippet()`, `wrapLines()`, `wrapText()`, updated styling and focus management
- `cmd/norman/tui/model.go` - Removed messagePicker field, updated tab key cycle, updated enter key handling, added viewport imports and fixes
- `cmd/norman/tui/commands.go` - Updated `sessionListMsg` to include `currentSessionID`
- `cmd/norman/tui/session_switcher.go` - Updated `newSessionSwitcher` to select the current session
- `cmd/norman/tui/main.go` - Added ANSI escape sequences to clear terminal screen and scrollback buffer on startup
- `cmd/norman/tui/colors.go` - Styling definitions for viewport text (title, snippet, selected)
- `README.md` - Updated TUI keyboard shortcuts documentation

---

## Testing

- Build and lint pass with 0 issues
- Session history viewport correctly displays up to 3 lines of response content, properly word-wrapped to ~60 characters per line, with '...' at the end if truncated
- Session history viewport opens focused on the last item in the history and scrolls to show it
- Navigation via up/down arrows (or j/k) works correctly in the session history viewport
- Enter key opens the preview modal for the selected message in session history
- Esc key does not exit the application from the main view
- Session switcher opens with the currently selected session highlighted
- Terminal screen is cleared on TUI startup, preventing lines from previous console sessions from being visible