---
title: "TUI Rich Text Rendering with Glamour"
type: assessment
status: implemented
date: 2026-12-08
author: Pablo (via goose)
related: [client-ui-architecture.md, server-richoutput-rendering-hints.md]
---

# TUI Rich Text Rendering with Glamour

## TL;DR

| Decision | Rationale |
|----------|-----------|
| **Replace regex-based markdown renderer with `charm.land/glamour/v2`** | Glamour is the official Charm markdown renderer, built on `goldmark` with full GFM support, syntax highlighting via `chroma`, and proven TUI integration. |
| **Use glamour for inline chat rendering with word wrap** | Glamour handles ANSI output correctly, supports syntax highlighting, tables, blockquotes, and complex markdown that the regex-based implementation cannot handle reliably. |
| **Add a "preview mode" toggle for complex markdown** | For code-heavy or complex markdown content, users can press `m` to expand into a full-screen preview pane with no word wrap or larger viewport. |
| **Other content types (JSON, HTML) require separate handling** | Glamour is markdown-specific. JSON should use the existing `renderJSONTree()`, HTML may need `html2text` or a dedicated HTML-to-ANSI renderer, and charts/diagrams should leverage the server's `RichOutput` schema with `render_hint`. |

---

## 1. Current Implementation Analysis

### Current Markdown Renderer (`cmd/norman/tui/markdown_renderer.go`)

The current implementation uses a **regex-based state machine** with `lipgloss` for styling:

**Strengths:**
- Works without additional dependencies beyond `lipgloss`
- Handles basic markdown: headers, bold, italic, inline code, lists, code blocks
- Has a working state machine for multi-line code blocks (`inCodeBlock`, `codeBlockContent`)
- Wraps text to fit the viewport width

**Weaknesses:**
- **Incomplete markdown support**: Tables, blockquotes, definition lists, footnotes, strikethrough, task lists are not fully supported or are rendered poorly
- **Regex-based parsing is fragile**: Complex markdown (nested lists, mixed formatting, references) can break the regex patterns
- **Syntax highlighting for code blocks is missing**: Code blocks are rendered with a dark background but no syntax highlighting
- **Tight coupling**: The renderer is tied to the `renderMarkdown` and `renderMarkdownString` functions with specific `map[string]interface{}` signatures

### Current Layout (`cmd/norman/tui/chat_panel.go`, `cmd/norman/tui/model.go`)

- The chat panel uses a **70/30 split**: 70% for chat (with markdown), 30% for events
- Markdown is rendered **inline** in the chat viewport using `lipgloss`
- Streaming content is detected and rendered based on content type (JSON, HTML, Markdown, Text)
- The viewport uses `bubbletea/viewport` for scrolling

---

## 2. Charmbracelet Glamour Library Review

### Library Overview

**Glamour** (`charm.land/glamour/v2`) is the official markdown renderer from Charm, designed specifically for TUI applications. It uses `goldmark` under the hood with custom ANSI renderers.

### Key API

```go
import "charm.land/glamour/v2"

// Simple render with a default style
out, err := glamour.Render(in, "dark")

// Custom renderer with options
r, err := glamour.NewTermRenderer(
    glamour.WithStandardStyle("dark"),
    glamour.WithWordWrap(40),
    glamour.WithChromaFormatter("monokai"),
)
out, err := r.Render(in)
```

### Built-in Styles

Glamour includes built-in styles:
- `dark`, `light`, `ascii`, `notty`, `pink`
- `dracula`, `tokyo-night`, `tokyo_night`

### Features Supported by Glamour

| Feature | Glamour Support |
|---------|-----------------|
| Headers (h1-h6) | ✅ |
| Bold, Italic, Strikethrough | ✅ |
| Inline code, Code blocks | ✅ |
| Syntax highlighting (via chroma) | ✅ |
| Lists (ordered, unordered, task) | ✅ |
| Tables | ✅ |
| Blockquotes | ✅ |
| Definition lists | ✅ |
| Footnotes | ✅ |
| Links (with underline/color) | ✅ |
| Images | ✅ |
| Horizontal rules | ✅ |

---

## 3. Proposed Integration Approach

### Option A: Replace Inline Rendering with Glamour (Recommended)

**Approach:** Use glamour to render markdown inline in the existing chat panel viewport.

**Changes needed:**

1. **Add glamour dependency:**
   ```bash
   go get charm.land/glamour/v2
   ```

2. **Create a new glamour-based markdown renderer** (`cmd/norman/tui/glamour_renderer.go`):
   ```go
   package tui

   import (
       "charm.land/glamour/v2"
   )

   // GlamourRenderer wraps glamour's TermRenderer for reuse
   type GlamourRenderer struct {
       renderer *glamour.TermRenderer
   }

   // NewGlamourRenderer creates a new glamour renderer with word wrap
   func NewGlamourRenderer(width int) (*GlamourRenderer, error) {
       r, err := glamour.NewTermRenderer(
           glamour.WithStandardStyle("dark"),
           glamour.WithWordWrap(width),
           glamour.WithChromaFormatter("monokai"),
       )
       if err != nil {
           return nil, err
       }
       return &GlamourRenderer{renderer: r}, nil
   }

   // RenderMarkdown renders markdown string to ANSI text
   func (gr *GlamourRenderer) RenderMarkdown(content string) (string, error) {
       return gr.renderer.Render(content)
   }
   ```

3. **Update `chat_panel.go` to use the glamour renderer:**
   - Replace `renderMarkdownString()` and `renderMarkdownWithScheme()` calls with `glamourRenderer.RenderMarkdown()`
   - Handle streaming content by accumulating chunks and rendering when complete or at intervals

**Pros:**
- Full markdown support with syntax highlighting
- Proven library with active maintenance
- Consistent styling across the application

**Cons:**
- Glamour's ANSI output may include lipgloss styles that need to be compatible with the TUI's color scheme
- Word wrap is handled by glamour, which may produce different line breaks than the current implementation

---

### Option B: Dedicated Markdown Preview Pane / Modal

**Approach:** For complex markdown (especially code-heavy content), provide a dedicated preview pane that can be toggled.

**Implementation:**
- Add a new `markdownPreviewPanel` component similar to `eventPanel`
- Toggle with a keyboard shortcut (e.g., `m` or `Ctrl+M`)
- Use glamour to render the full markdown with proper syntax highlighting
- Allow scrolling within the preview pane using `bubbletea/viewport`

**Pros:**
- Better UX for complex markdown and code blocks
- Doesn't disrupt the chat flow
- Users can focus on reading markdown without scrolling through chat history

**Cons:**
- Requires additional TUI components and state management
- May clutter the UI for simple text messages

---

### Option C: Hybrid Approach (Best of Both Worlds)

**Approach:** Use glamour for inline rendering with a "preview mode" for complex content.

1. **Inline rendering:** Use glamour to render markdown inline in the chat panel with word wrap
2. **Preview toggle:** Press `m` to expand the current message into a full-screen preview pane
3. **Streaming handling:** For streaming content, render incrementally with glamour (or fallback to text if glamour rendering is too slow for chunks)

---

## 4. Implementation Steps (Option A - Recommended)

### Step 1: Add Glamour Dependency

```bash
cd /home/pablo/workspaces/norman
go get charm.land/glamour/v2
```

### Step 2: Create Glamour Renderer Component

Create `cmd/norman/tui/glamour_renderer.go` with `GlamourRenderer` struct and `NewGlamourRenderer()`, `RenderMarkdown()`, `RenderMarkdownBytes()` methods.

### Step 3: Update Chat Panel to Use Glamour Renderer

Modify `cmd/norman/tui/chat_panel.go`:
1. Add `glamourRenderer *GlamourRenderer` to `ChatPanel` struct
2. Initialize in `NewChatPanel()`:
   ```go
   gr, err := NewGlamourRenderer(contentWidth)
   if err != nil {
       // fallback to old renderer or handle error
   }
   p.glamourRenderer = gr
   ```
3. Replace `renderMarkdownString()` calls with `glamourRenderer.RenderMarkdown()`

### Step 4: Update Streaming Content Handling

For streaming content in `updateStreamingViewport()` and `updateViewport()`:
- Accumulate chunks until a complete markdown block is detected
- Use glamour to render the accumulated content
- For incomplete JSON/HTML, fallback to text wrapping

---

## 5. Layout Recommendations

### For the Console Layout:

1. **Keep the 70/30 split** for chat and events - this is working well
2. **Use glamour for inline rendering** - it handles word wrap and ANSI output correctly
3. **Add a "preview mode" toggle** (`m` key) for complex markdown:
   - When pressed, open a full-width modal with the rendered markdown
   - Use glamour with a larger word wrap or no wrap for code blocks
   - Allow scrolling within the preview pane

### For Streaming Content:

- Glamour's `Render()` is synchronous and may block for large content
- For streaming, accumulate chunks and render incrementally
- Consider using `glamour.RenderBytes()` for batched rendering

---

## 6. Support for Other Content Types

Glamour is specifically designed for **markdown rendering** and uses `goldmark` under the hood. It does not natively support other content types like JSON or HTML as rich text. Here's how we should handle other advanced content types:

### 6.1 JSON Rendering

**Current implementation:** `renderJSONTree()` in `cmd/norman/tui/json_renderer.go`

**Recommendation:** Keep the existing `renderJSONTree()` implementation for JSON content. Glamour does not support JSON rendering. The JSON tree renderer provides a structured, indented view of JSON data with proper coloring via `lipgloss`.

### 6.2 HTML Rendering

**Current implementation:** HTML is detected via `hasHTMLTags()` and rendered as wrapped plain text via `wrapString()`.

**Recommendation:** For HTML content, consider using a HTML-to-plaintext or HTML-to-ANSI converter:
- **Option 1:** Use `html2text` CLI tool (via `uvx html2text`) to convert HTML to formatted text
- **Option 2:** Use a Go library like `github.com/microcosm-cc/bluemonday` for sanitization and `github.com/ajg/form` or `github.com/PuerkitoBio/goquery` for extraction, then render with `lipgloss`
- **Option 3:** If the HTML is simple (e.g., tables, lists), convert to markdown first using a library like `github.com/99designs/gohtml2md`, then render with glamour

### 6.3 Charts and Diagrams

**Current implementation:** The server's `RichOutput` schema includes `render_hint` and `structured_data` for charts, diagrams, and other advanced visualizations.

**Recommendation:** 
- Leverage the server's `RichOutput` schema with `render_hint` to determine the content type
- For mermaid diagrams, plantuml, or other diagram formats, the server should render them to ANSI art or provide an image link
- For ASCII charts or terminal-based visualizations, the server can generate ANSI-formatted output directly
- Consider integrating with `charmbracelet/harbor` or `charmbracelet/bubbles/sparkline` for terminal charts if needed

### 6.4 Code Blocks with Syntax Highlighting

**Glamour support:** Glamour natively supports syntax highlighting via the `chroma` library.

**Recommendation:** Use `glamour.WithChromaFormatter("monokai")` or similar formatters for code blocks. Glamour's ANSI renderer handles syntax highlighting automatically for fenced code blocks.

---

## 7. Implementation Status

### Completed
1. ✅ **Implemented Option A** (replace inline rendering with glamour) - created the `glamour_renderer.go` and updated `chat_panel.go` and `markdown_renderer.go`.
2. ✅ **Added preview mode toggle** (`m` key) for complex markdown - created the markdown preview modal component.
3. ✅ **Validated glamour integration** with existing color scheme and ensured lipgloss compatibility.
4. ✅ **Reviewed server's `RichOutput` schema** to ensure charts, diagrams, and other advanced content types are properly formatted for TUI rendering.
