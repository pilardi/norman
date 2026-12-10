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

### Policy on HTML Generation

**HTML generation by the agent is actively discouraged.** 

The TUI client is designed for terminal-based interfaces, and HTML content:
- Loses all formatting and structure when rendered as wrapped plain text
- Cannot be properly rendered in a terminal environment without complex HTML-to-ANSI conversion pipelines
- Creates inconsistent user experiences across different terminal emulators

**Recommendation:** Agents should generate content in **Markdown** format for all rich text output. Markdown is natively supported by the `glamour_renderer.go` and provides:
- Full GFM support (headers, lists, code blocks, tables)
- Syntax highlighting via `chroma` library
- Consistent rendering across all terminal environments

If complex visualizations (charts, diagrams, dashboards) are required, the server should render them to **ANSI art** or provide structured `RichOutput` with `render_hint`, rather than HTML.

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
| `GlamourRenderer` | `tui/glamour_renderer.go` | Markdown rendering with syntax highlighting | `charm.land/glamour/v2` |
| `JSONRenderer` | `tui/json_renderer.go` (existing) | JSON tree rendering with box-drawing characters | None (built-in) |
| `TableRenderer` | `tui/table_renderer.go` (optional) | Interactive tables via `bubbles/table` | `charm.land/bubbles/v2/table` |
| `RichOutputRenderer` | `tui/rich_output_renderer.go` (new) | Server-generated ANSI art for charts/diagrams | Server-side rendering |

**Note on HTML:** HTML generation by agents is actively discouraged. The TUI client renders HTML as wrapped plain text, losing all formatting. Agents should generate content in **Markdown** format for all rich text output.

---

## 8. Implementation Status

### Completed
1. ✅ **Implemented `glamour_renderer.go`** - Created the glamour-based markdown renderer and updated `chat_panel.go` and `markdown_renderer.go`.
2. ✅ **Validated glamour integration** with existing color scheme and ensured lipgloss compatibility via `lipglossWidth()` and `wrapStyledLinePreservingAnsi()`.

### Pending
3. ⏳ **Add preview mode toggle** (`m` key) for complex markdown / large code fragments - Create the markdown preview modal component to handle very large content fragments that exceed the viewport width/height.
4. ⏳ **Review server's `RichOutput` schema** to ensure charts, diagrams, and other advanced content types are properly formatted for TUI rendering.
