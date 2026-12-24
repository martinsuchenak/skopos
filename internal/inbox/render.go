package inbox

import (
	"bytes"
	"html"
	"sync"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
	mdhtml "github.com/yuin/goldmark/v2/renderer/html"
)

// Markdown rendering for the dashboard (docs/design/inbox.md, decision 8).
// Storage and the agent-facing surfaces (MCP, CLI) keep the raw markdown;
// only the read path for the UI renders it, server-side, in two layers:
//
//  1. goldmark with the GFM extension (tables, strikethrough, linkify) and
//     the DEFAULT renderer config — html.WithUnsafe is deliberately NOT set,
//     so raw HTML in the markdown source is escaped, never passed through.
//  2. bluemonday's UGC policy, which strips anything hostile that survives
//     rendering (javascript:/data: link schemes, event-handler attributes,
//     script/style/iframe elements).
//
// The output is pinned by adversarial tests in render_test.go; the dashboard
// CSP (script-src 'self') remains the backstop, not the only layer.
var (
	renderOnce sync.Once
	mdParser   parser.Parser
	mdRenderer mdhtml.Renderer
	sanitizer  *bluemonday.Policy
)

func initRenderers() {
	renderOnce.Do(func() {
		mdParser = parser.New(parser.WithExtensions(extension.NewGFMParser()))
		mdRenderer = mdhtml.New(mdhtml.WithExtensions(extension.NewGFMHTMLRenderer()))
		sanitizer = bluemonday.UGCPolicy()
	})
}

// RenderMarkdown converts item markdown to dashboard-safe HTML.
func RenderMarkdown(source string) string {
	initRenderers()
	var buf bytes.Buffer
	src := []byte(source)
	if err := mdRenderer.Render(&buf, src, mdParser.Parse(src)); err != nil {
		// Rendering should never fail for in-memory output; degrade to fully
		// escaped source rather than showing nothing (or unsanitized HTML).
		return html.EscapeString(source)
	}
	return sanitizer.Sanitize(buf.String())
}
