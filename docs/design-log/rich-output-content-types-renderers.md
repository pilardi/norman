---
title: "Rich Output Content Types and Alternative Renderers"
type: assessment
status: proposed
date: 2026-12-08
author: Pablo (via goose)
related: [tui-rich-text-rendering-glamour.md, client-ui-architecture.md, server-richoutput-rendering-hints.md]
---

# Rich Output Content Types and Alternative Renderers

## TL;DR

| Content Type | Recommended Renderer | Rationale |
|--------------|---------------------|-----------|
| **Markdown** | `charm.land/glamour/v2` | Official Charm markdown renderer with full GFM support, syntax highlighting, and ANSI output. |
| **JSON** | `renderJSONTree()` (existing) | Custom tree renderer with box-drawing characters; glamour does not support JSON. |
| **HTML** | HTML-to-markdown converter + glamour, or `html2text` CLI | Glamour passes HTML through as-is; need conversion to markdown or plaintext first. |
| **Tables** | Glamour (static) or `charm.land/bubbles/v2/table` (interactive) | Glamour handles static GFM tables; bubbles/table provides interactive TUI tables. |
| **Charts/Diagrams** | Server-generated ANSI art or `bubbles/progress` | Server should render mermaid/plantuml to ANSI art; use bubbles components for progress bars. |

---

## 1. Content Type Detection and Routing

### Current Detection Logic (`cmd/norman/tui/content_detector.go`)

```go
func detectContentType(s string) (contentType string, renderHint protocol.RichOutputRenderHint) {
	trimmed := strings.TrimSpace(s)

	// Check for JSON first (most specific structured format).
	if isJSON(trimmed) {
		return "json", protocol.Json
	}

	// Check for HTML.
	if hasHTMLTags(trimmed) {
		return "html", protocol.Html
	}

	// Check for markdown (headers, code blocks, lists).
	if hasMarkdown(trimmed) {
		return "markdown", protocol.Markdown
	}

	// Default to text.
	return "text", protocol.Text
}
```

### Recommended Content Type Routing

| Content Type | Detection | Renderer | Component |
|--------------|-----------|----------|-----------|
| `json` | `isJSON(trimmed)` | `renderJSONTree()` | `json_renderer.go` |
| `html` | `hasHTMLTags(trimmed)` | HTML-to-markdown + glamour, or `html2text` | `html_renderer.go` (new) |
| `markdown` | `hasMarkdown(trimmed)` | `glamour.TermRenderer` | `glamour_renderer.go` (new) |
| `text` | Fallback | `wrapString()` | `chat_panel.go` |
| `rich_output` | Server `render_hint` | Server-generated ANSI or `bubbles/*` components | `rich_output_renderer.go` (new) |

---

## 2. Markdown Rendering with Glamour

### Library: `charm.land/glamour/v2`

**Features:**
- Full GFM support (GitHub Flavored Markdown)
- Syntax highlighting via `chroma` library
- Tables, blockquotes, definition lists, footnotes
- Custom styles: `dark`, `light`, `ascii`, `notty`, `pink`, `dracula`, `tokyo-night`

**API Usage:**
```go
import "charm.land/glamour/v2"

// Simple render with default style
out, err := glamour.Render(in, "dark")

// Custom renderer with options
r, err := glamour.NewTermRenderer(
    glamour.WithStandardStyle("dark"),
    glamour.WithWordWrap(width),
    glamour.WithChromaFormatter("monokai"),
)
out, err := r.Render(in)
```

**Integration Steps:**
1. Add dependency: `go get charm.land/glamour/v2`
2. Create `cmd/norman/tui/glamour_renderer.go` with `GlamourRenderer` struct
3. Update `chat_panel.go` to use `glamourRenderer.RenderMarkdown()`
4. Handle streaming content by accumulating chunks and rendering incrementally

---

## 3. JSON Rendering

### Current Implementation: `renderJSONTree()`

**Location:** `cmd/norman/tui/json_renderer.go`

**Features:**
- Recursive map rendering with box-drawing characters (`├─`, `│`, `└─`)
- Type annotations: `string`, `number`, `bool`, `null`, `object`, `array[N]`
- Truncation for long strings (>60 characters)

**Recommendation:** Keep the existing `renderJSONTree()` implementation. Glamour does not support JSON rendering.

**Example Output:**
```
┌─ JSON Output ───────────────────────────────────────┐
│  ├─ data:                                           │
│  │  ├─ user:                                       │
│  │  │  ├─ name: "John Doe"                          │
│  │  │  ├─ age: number: 30.00                        │
│  │  │  └─ active: bool: true                        │
│  │  └─ items:                                      │
│  │     ├─ [0]                                      │
│  │     │     string: "item 1"                       │
│  │     └─ [1]                                      │
│  │           string: "item 2"                       │
└──────────────────────────────────────────────────────┘
```

---

## 4. HTML Rendering

### Current Implementation: Wrapped Plain Text

**Location:** `cmd/norman/tui/chat_panel.go`

HTML is detected via `hasHTMLTags(trimmed)` and rendered as wrapped plain text via `wrapString()`. This loses all formatting and structure.

### Recommended Approaches

#### Option 1: HTML-to-Markdown Converter + Glamour

Use a Go library to convert HTML to markdown, then render with glamour:

**Library Options:**
- `github.com/99designs/gohtml2md` - HTML to markdown converter
- `github.com/avelino/go-html-to-md` - Another HTML to markdown converter
- `github.com/microcosm-cc/bluemonday` - HTML sanitization (for security)

**Pipeline:**
```
HTML Input → [bluemonday sanitize] → [HTML-to-Markdown converter] → [glamour render] → ANSI Output
```

#### Option 2: HTML-to-Plaintext via `html2text` CLI

Use the `html2text` CLI tool (via `uvx html2text`) to convert HTML to formatted plaintext:

```bash
uvx html2text --ignore-links < html_input.html > plaintext_output.txt
```

**Go Integration:**
```go
// Use os/exec to call html2text CLI
cmd := exec.Command("uvx", "html2text", "--ignore-links")
cmd.Stdin = strings.NewReader(htmlInput)
output, err := cmd.Output()
```

#### Option 3: Server-Side HTML to ANSI Conversion

If the HTML is complex (e.g., dashboards, charts), the server should render it to ANSI art or provide a structured `RichOutput` with `render_hint`.

**Recommendation:** Use **Option 1** for simple HTML (tables, lists, paragraphs), and **Option 3** for complex HTML (dashboards, charts).

---

## 5. Tables Rendering

### Glamour Support (Static Tables)

Glamour supports GFM tables via `goldmark/extension.GFM`. The `ansi/renderer.go` registers table nodes:

```go
// tables
reg.Register(astext.KindTable, r.renderNode)
reg.Register(astext.KindTableHeader, r.renderNode)
reg.Register(astext.KindTableRow, r.renderNode)
reg.Register(astext.KindTableCell, r.renderNode)
```

**Features:**
- Auto-column width calculation
- Alignment (left, right, center)
- Border characters via style config

**Limitations:**
- Static rendering only (no interactivity)
- Long content may be truncated or wrapped

### Interactive Tables: `charm.land/bubbles/v2/table`

For interactive tables (sorting, filtering, paging), use the `table` component from `bubbles`:

**Features:**
- Keyboard navigation (`up`, `down`, `page up`, `page down`, `home`, `end`)
- Custom styles via `Styles` struct
- Integration with `bubbletea/viewport` for scrolling

**API Usage:**
```go
import "charm.land/bubbles/v2/table"

// Create columns
cols := []table.Column{
    {Title: "ID", Width: 10},
    {Title: "Name", Width: 20},
}

// Create rows
rows := []table.Row{
    {"1", "Item 1"},
    {"2", "Item 2"},
}

// Create table model
t := table.New(
    table.WithColumns(cols),
    table.WithRows(rows),
)
```

**Recommendation:** 
- Use **glamour** for static markdown tables in chat messages
- Use **`bubbles/table`** for interactive data tables (if needed in the future)

---

## 6. Charts and Diagrams

### Server's `RichOutput` Schema

The server's `RichOutput` schema includes `render_hint` and `structured_data` for charts, diagrams, and other advanced visualizations.

**Supported Formats:**
- Mermaid diagrams
- PlantUML
- ASCII charts
- Terminal-based visualizations

### Recommended Approaches

#### Option 1: Server-Generated ANSI Art

The server should render mermaid/plantuml diagrams to ANSI art before sending to the TUI client.

**Benefits:**
- Consistent rendering across all clients
- No client-side dependency on diagram rendering libraries
- Can use terminal-specific features (colors, animations)

**Implementation:**
- Server uses `mermaid-go` or `plantuml-client` to render diagrams to ANSI
- Server sends ANSI-formatted output via WebSocket with `render_hint: "diagram"`

#### Option 2: Client-Side Rendering with `bubbles/*` Components

For simple charts (progress bars, gauges, sparklines), use the `bubbles` components:

**Available Components:**
- `progress` - Progress bars with color blending
- `spinner` - Loading spinners
- `table` - Interactive data tables
- `viewport` - Scrollable content areas

**Example: Progress Bar**
```go
import "charm.land/bubbles/v2/progress"

p := progress.New(
    progress.WithColors(
        lipgloss.Color("#5A56E0"), // Purple haze
        lipgloss.Color("#EE6FF8"), // Neon pink
    ),
)
```

#### Option 3: Image Links for Complex Diagrams

For complex diagrams that cannot be rendered in the terminal, the server should provide image links or download instructions.

**Recommendation:** Use **Option 1** (server-generated ANSI art) for diagrams, and **Option 2** (`bubbles/*` components) for simple charts and progress indicators.

---

## 7. Summary of Renderer Components

| Component | File | Purpose | Dependency |
|-----------|------|---------|------------|
| `GlamourRenderer` | `tui/glamour_renderer.go` (new) | Markdown rendering with syntax highlighting | `charm.land/glamour/v2` |
| `JSONRenderer` | `tui/json_renderer.go` (existing) | JSON tree rendering with box-drawing characters | None (built-in) |
| `HTMLRenderer` | `tui/html_renderer.go` (new) | HTML-to-markdown or HTML-to-plaintext conversion | `html2text` CLI or HTML-to-MD library |
| `TableRenderer` | `tui/table_renderer.go` (optional) | Interactive tables via `bubbles/table` | `charm.land/bubbles/v2/table` |
| `RichOutputRenderer` | `tui/rich_output_renderer.go` (new) | Server-generated ANSI art for charts/diagrams | Server-side rendering |

---

## 8. Next Steps

1. **Implement `glamour_renderer.go`** - Create the glamour-based markdown renderer and update `chat_panel.go`
2. **Add preview mode toggle** (`m` key) for complex markdown - Create the markdown preview modal component
3. **Create `html_renderer.go`** - Implement HTML-to-markdown or HTML-to-plaintext conversion
4. **Validate glamour integration** with existing color scheme and ensure lipgloss compatibility
5. **Review server's `RichOutput` schema** to ensure charts, diagrams, and other advanced content types are properly formatted for TUI rendering
