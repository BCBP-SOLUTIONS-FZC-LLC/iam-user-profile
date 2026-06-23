package http

import (
	"bytes"
	"fmt"
	"html"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
)

const asyncAPISpecPath = "api/asyncapi.yaml"

// ── YAML model (only what we render) ─────────────────────────────────────────

type asyncSpec struct {
	AsyncAPI string          `yaml:"asyncapi"`
	Info     asyncInfo       `yaml:"info"`
	Servers  yaml.Node       `yaml:"servers"`
	Channels yaml.Node       `yaml:"channels"`
	Ops      yaml.Node       `yaml:"operations"`
	Comps    asyncComponents `yaml:"components"`
}

type asyncInfo struct {
	Title   string `yaml:"title"`
	Version string `yaml:"version"`
	Desc    string `yaml:"description"`
}

type asyncComponents struct {
	Messages map[string]asyncMessage `yaml:"messages"`
	Schemas  map[string]asyncSchema  `yaml:"schemas"`
}

type asyncMessage struct {
	Name        string      `yaml:"name"`
	Title       string      `yaml:"title"`
	Summary     string      `yaml:"summary"`
	ContentType string      `yaml:"contentType"`
	Payload     asyncRef    `yaml:"payload"`
	Bindings    yaml.Node   `yaml:"bindings"`
}

type asyncRef struct {
	Ref string `yaml:"$ref"`
}

type asyncSchema struct {
	Type       string                 `yaml:"type"`
	Required   []string               `yaml:"required"`
	Properties map[string]asyncProp   `yaml:"properties"`
	AllOf      []asyncSchema          `yaml:"allOf"`
	Ref        string                 `yaml:"$ref"`
}

type asyncProp struct {
	Type        string   `yaml:"type"`
	Format      string   `yaml:"format"`
	Desc        string   `yaml:"description"`
	Example     any      `yaml:"example"`
	Enum        []string `yaml:"enum"`
	Ref         string   `yaml:"$ref"`
	Items       *asyncProp `yaml:"items"`
}

// ── Handler ───────────────────────────────────────────────────────────────────

func AsyncAPIHandler(c *gin.Context) {
	raw, err := os.ReadFile(asyncAPISpecPath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read AsyncAPI spec: " + err.Error()})
		return
	}

	var spec asyncSpec
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not parse AsyncAPI spec: " + err.Error()})
		return
	}

	var buf bytes.Buffer
	renderPage(&buf, &spec)

	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, buf.String())
}

// ── Renderer ──────────────────────────────────────────────────────────────────

func renderPage(w *bytes.Buffer, s *asyncSpec) {
	w.WriteString(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>` + html.EscapeString(s.Info.Title) + ` — AsyncAPI</title>
<style>
:root{--bg:#0f172a;--surface:#1e293b;--border:#334155;--accent:#6366f1;--green:#22c55e;--yellow:#f59e0b;--red:#ef4444;--text:#e2e8f0;--muted:#94a3b8;--code:#0ea5e9}
*{box-sizing:border-box;margin:0;padding:0}
body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Arial,sans-serif;background:var(--bg);color:var(--text);display:flex;flex-direction:column;min-height:100vh;font-size:14px}
a{color:var(--accent);text-decoration:none}
/* Header */
.header{background:var(--surface);border-bottom:1px solid var(--border);padding:1rem 1.5rem;display:flex;align-items:center;gap:1rem;position:sticky;top:0;z-index:10}
.header h1{font-size:1.15rem;font-weight:700;color:#f8fafc}
.header p{color:var(--muted);font-size:.82rem;margin-top:2px}
.badge{padding:2px 8px;border-radius:4px;font-size:.7rem;font-weight:700;white-space:nowrap}
.badge-version{background:#312e81;color:#c7d2fe}
/* Layout */
.layout{display:flex;flex:1}
/* Sidebar */
.sidebar{width:220px;min-width:220px;background:#020617;border-right:1px solid var(--border);padding:1rem 0;position:sticky;top:57px;height:calc(100vh - 57px);overflow-y:auto}
.sidebar-group{margin-bottom:.5rem}
.sidebar-label{padding:.35rem 1rem;font-size:.68rem;font-weight:700;text-transform:uppercase;letter-spacing:.08em;color:var(--muted)}
.sidebar a{display:block;padding:.35rem 1rem .35rem 1.25rem;color:#cbd5e1;font-size:.82rem;border-left:2px solid transparent;transition:all .15s}
.sidebar a:hover{color:#f8fafc;border-left-color:var(--accent);background:rgba(99,102,241,.08)}
/* Content */
.content{flex:1;padding:2rem;max-width:900px;overflow-x:auto}
.section{margin-bottom:2.5rem}
.section-title{font-size:1rem;font-weight:700;color:#f8fafc;margin-bottom:1rem;padding-bottom:.5rem;border-bottom:1px solid var(--border)}
/* Cards */
.card{background:var(--surface);border:1px solid var(--border);border-radius:8px;overflow:hidden;margin-bottom:1rem}
.card-header{padding:.75rem 1rem;border-bottom:1px solid var(--border);display:flex;align-items:center;gap:.6rem;flex-wrap:wrap}
.card-title{font-weight:600;color:#f8fafc;font-size:.9rem}
.card-summary{color:var(--muted);font-size:.82rem;margin-top:2px}
.card-body{padding:1rem}
/* Method badges */
.m-send{background:#1e3a5f;color:#60a5fa}
.m-recv{background:#1a3028;color:#4ade80}
/* Info box */
.info-desc{background:var(--surface);border:1px solid var(--border);border-radius:8px;padding:1.25rem;white-space:pre-wrap;font-size:.82rem;line-height:1.7;color:#cbd5e1;max-height:280px;overflow-y:auto}
/* Property table */
.prop-table{width:100%;border-collapse:collapse;font-size:.8rem}
.prop-table th{background:#0f172a;padding:.5rem .75rem;text-align:left;color:var(--muted);font-weight:600;border-bottom:1px solid var(--border)}
.prop-table td{padding:.5rem .75rem;border-bottom:1px solid rgba(51,65,85,.5);vertical-align:top}
.prop-table tr:last-child td{border-bottom:none}
.prop-name{font-family:monospace;color:var(--code);font-size:.8rem}
.prop-type{color:var(--yellow);font-size:.75rem;font-family:monospace}
.prop-req{color:var(--red);font-size:.7rem;font-weight:700}
.prop-desc{color:var(--muted);font-size:.78rem;max-width:400px}
.enum-list{margin-top:4px;display:flex;flex-wrap:wrap;gap:4px}
.enum-val{background:#1e293b;border:1px solid var(--border);border-radius:4px;padding:1px 6px;font-family:monospace;font-size:.72rem;color:#a5b4fc}
/* Server list */
.server-item{padding:.6rem .75rem;border-bottom:1px solid rgba(51,65,85,.4);display:grid;grid-template-columns:120px 1fr;gap:.5rem}
.server-item:last-child{border-bottom:none}
.server-name{font-family:monospace;color:var(--code);font-size:.8rem}
.server-host{font-family:monospace;color:#cbd5e1;font-size:.78rem}
.server-proto{padding:1px 6px;border-radius:4px;font-size:.68rem;font-weight:700;background:#312e81;color:#c7d2fe;display:inline-block}
.server-desc{color:var(--muted);font-size:.76rem;grid-column:1/-1;white-space:pre-wrap}
.sns-attr{padding:.2rem .5rem;border-radius:4px;background:#0c1a2e;border:1px solid #1e3a5f;font-family:monospace;font-size:.75rem;color:#7dd3fc;display:inline-block;margin:2px}
</style>
</head>
<body>
`)

	// ── Header ────────────────────────────────────────────────────────────────
	fmt.Fprintf(w, `<div class="header">
  <div>
    <h1>%s</h1>
    <p>Events published to <strong>iam-user-events</strong> SNS topic</p>
  </div>
  <span class="badge badge-version">v%s</span>
  <span class="badge" style="background:#064e3b;color:#6ee7b7">AsyncAPI %s</span>
</div>
`, html.EscapeString(s.Info.Title), html.EscapeString(s.Info.Version), html.EscapeString(s.AsyncAPI))

	// ── Sidebar ───────────────────────────────────────────────────────────────
	w.WriteString(`<div class="layout"><nav class="sidebar">`)
	w.WriteString(`<div class="sidebar-group"><div class="sidebar-label">Overview</div>`)
	w.WriteString(`<a href="#info">Info</a><a href="#servers">Servers</a></div>`)
	w.WriteString(`<div class="sidebar-group"><div class="sidebar-label">Messages</div>`)
	for name := range s.Comps.Messages {
		fmt.Fprintf(w, `<a href="#msg-%s">%s</a>`, name, html.EscapeString(name))
	}
	w.WriteString(`</div>`)
	w.WriteString(`<div class="sidebar-group"><div class="sidebar-label">Schemas</div>`)
	for name := range s.Comps.Schemas {
		fmt.Fprintf(w, `<a href="#schema-%s">%s</a>`, name, html.EscapeString(name))
	}
	w.WriteString(`</div></nav>`)

	// ── Main content ──────────────────────────────────────────────────────────
	w.WriteString(`<main class="content">`)

	// Info
	w.WriteString(`<div class="section" id="info">`)
	w.WriteString(`<div class="section-title">Info</div>`)
	if s.Info.Desc != "" {
		short := s.Info.Desc
		if len(short) > 800 {
			short = short[:800] + "\n\n[truncated — see api/asyncapi.yaml for full description]"
		}
		fmt.Fprintf(w, `<div class="info-desc">%s</div>`, html.EscapeString(short))
	}
	w.WriteString(`</div>`)

	// Servers
	renderServers(w, &s.Servers)

	// Messages
	w.WriteString(`<div class="section" id="messages"><div class="section-title">Messages</div>`)
	msgOrder := []string{"UserProvisioned", "UserUpdated", "UserAvailabilityChanged", "UserDeleted"}
	for _, name := range msgOrder {
		msg, ok := s.Comps.Messages[name]
		if !ok {
			continue
		}
		renderMessage(w, name, &msg, &s.Comps)
	}
	w.WriteString(`</div>`)

	// Schemas
	w.WriteString(`<div class="section" id="schemas"><div class="section-title">Schemas</div>`)
	schemaOrder := []string{
		"EventEnvelopeBase",
		"UserProvisionedEnvelope", "UserUpdatedEnvelope",
		"UserAvailabilityChangedEnvelope", "UserDeletedEnvelope",
		"UserProvisionedPayload", "UserUpdatedPayload",
		"UserAvailabilityChangedPayload", "UserDeletedPayload",
	}
	for _, name := range schemaOrder {
		sc, ok := s.Comps.Schemas[name]
		if !ok {
			continue
		}
		renderSchema(w, name, &sc, &s.Comps)
	}
	w.WriteString(`</div>`)

	w.WriteString(`</main></div></body></html>`)
}

// ── Section renderers ─────────────────────────────────────────────────────────

func renderServers(w *bytes.Buffer, node *yaml.Node) {
	if node == nil || node.Kind == 0 {
		return
	}
	w.WriteString(`<div class="section" id="servers"><div class="section-title">Servers</div>`)
	w.WriteString(`<div class="card">`)

	// node is a MappingNode: [key, value, key, value, ...]
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			name := node.Content[i].Value
			val := node.Content[i+1]

			host, proto, desc := "", "", ""
			for j := 0; j+1 < len(val.Content); j += 2 {
				switch val.Content[j].Value {
				case "host":
					host = val.Content[j+1].Value
				case "protocol":
					proto = val.Content[j+1].Value
				case "description":
					desc = val.Content[j+1].Value
					if len(desc) > 200 {
						desc = desc[:200] + "…"
					}
				}
			}
			fmt.Fprintf(w, `<div class="server-item">
  <div><span class="server-name">%s</span></div>
  <div><span class="server-proto">%s</span> <span class="server-host">%s</span></div>
  <div class="server-desc">%s</div>
</div>`, html.EscapeString(name), html.EscapeString(strings.ToUpper(proto)),
				html.EscapeString(host), html.EscapeString(strings.TrimSpace(desc)))
		}
	}
	w.WriteString(`</div></div>`)
}

func renderMessage(w *bytes.Buffer, name string, msg *asyncMessage, comps *asyncComponents) {
	title := msg.Title
	if title == "" {
		title = name
	}
	summary := strings.TrimSpace(msg.Summary)

	// Find SNS event_type from bindings
	eventType := snsEventType(&msg.Bindings)

	fmt.Fprintf(w, `<div class="card" id="msg-%s">
<div class="card-header">
  <span class="badge m-send">SEND</span>
  <span class="card-title">%s</span>
  %s
</div>
<div class="card-body">
`, name, html.EscapeString(title),
		func() string {
			if eventType != "" {
				return fmt.Sprintf(`<span class="sns-attr">event_type: %s</span>`, html.EscapeString(eventType))
			}
			return ""
		}())

	if summary != "" {
		fmt.Fprintf(w, `<p class="card-summary" style="margin-bottom:.75rem">%s</p>`, html.EscapeString(summary))
	}

	// Resolve payload schema
	payloadRef := strings.TrimPrefix(msg.Payload.Ref, "#/components/schemas/")
	if payloadRef != "" {
		if sc, ok := comps.Schemas[payloadRef]; ok {
			fmt.Fprintf(w, `<div style="font-size:.78rem;color:var(--muted);margin-bottom:.5rem">Payload: <span style="color:var(--code);font-family:monospace">%s</span></div>`, html.EscapeString(payloadRef))
			renderPropsTable(w, resolveSchema(&sc, comps), comps)
		}
	}

	w.WriteString(`</div></div>`)
}

func renderSchema(w *bytes.Buffer, name string, sc *asyncSchema, comps *asyncComponents) {
	fmt.Fprintf(w, `<div class="card" id="schema-%s">
<div class="card-header"><span class="card-title" style="font-family:monospace">%s</span></div>
<div class="card-body">`, name, html.EscapeString(name))
	renderPropsTable(w, resolveSchema(sc, comps), comps)
	w.WriteString(`</div></div>`)
}

func renderPropsTable(w *bytes.Buffer, sc *asyncSchema, comps *asyncComponents) {
	if sc == nil || len(sc.Properties) == 0 {
		w.WriteString(`<p style="color:var(--muted);font-size:.8rem">No properties.</p>`)
		return
	}
	reqSet := make(map[string]bool, len(sc.Required))
	for _, r := range sc.Required {
		reqSet[r] = true
	}

	w.WriteString(`<table class="prop-table"><thead><tr>
<th>Field</th><th>Type</th><th>Required</th><th>Description</th>
</tr></thead><tbody>`)

	// Preserve insertion order by using a slice approach
	type entry struct{ k string; v asyncProp }
	props := make([]entry, 0, len(sc.Properties))
	for k, v := range sc.Properties {
		props = append(props, entry{k, v})
	}

	for _, e := range props {
		k, v := e.k, e.v
		typeStr := propType(&v)
		req := ""
		if reqSet[k] {
			req = `<span class="prop-req">required</span>`
		}
		desc := strings.TrimSpace(v.Desc)
		if len(desc) > 200 {
			desc = desc[:200] + "…"
		}
		descHTML := html.EscapeString(desc)

		enumHTML := ""
		if len(v.Enum) > 0 {
			var eb strings.Builder
			eb.WriteString(`<div class="enum-list">`)
			for _, ev := range v.Enum {
				eb.WriteString(`<span class="enum-val">`)
				eb.WriteString(html.EscapeString(ev))
				eb.WriteString(`</span>`)
			}
			eb.WriteString(`</div>`)
			enumHTML = eb.String()
		}
		itemEnumHTML := ""
		if v.Items != nil && len(v.Items.Enum) > 0 {
			var eb strings.Builder
			eb.WriteString(`<div style="margin-top:4px;font-size:.72rem;color:var(--muted)">values:</div><div class="enum-list">`)
			for _, ev := range v.Items.Enum {
				eb.WriteString(`<span class="enum-val">`)
				eb.WriteString(html.EscapeString(ev))
				eb.WriteString(`</span>`)
			}
			eb.WriteString(`</div>`)
			itemEnumHTML = eb.String()
		}

		fmt.Fprintf(w, `<tr>
<td><span class="prop-name">%s</span></td>
<td><span class="prop-type">%s</span></td>
<td>%s</td>
<td><span class="prop-desc">%s</span>%s%s</td>
</tr>`, html.EscapeString(k), html.EscapeString(typeStr), req, descHTML, enumHTML, itemEnumHTML)
	}

	w.WriteString(`</tbody></table>`)
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// resolveSchema flattens allOf by merging properties from each sub-schema.
func resolveSchema(sc *asyncSchema, comps *asyncComponents) *asyncSchema {
	if len(sc.AllOf) == 0 {
		if sc.Ref != "" {
			name := strings.TrimPrefix(sc.Ref, "#/components/schemas/")
			if sub, ok := comps.Schemas[name]; ok {
				return resolveSchema(&sub, comps)
			}
		}
		return sc
	}
	merged := &asyncSchema{Properties: make(map[string]asyncProp)}
	for _, sub := range sc.AllOf {
		resolved := resolveSchema(&sub, comps)
		if resolved == nil {
			continue
		}
		merged.Required = append(merged.Required, resolved.Required...)
		for k, v := range resolved.Properties {
			merged.Properties[k] = v
		}
	}
	return merged
}

func propType(p *asyncProp) string {
	if p.Ref != "" {
		return strings.TrimPrefix(p.Ref, "#/components/schemas/")
	}
	t := p.Type
	if p.Format != "" {
		t += "(" + p.Format + ")"
	}
	if p.Type == "array" && p.Items != nil {
		if p.Items.Type != "" {
			t = "array<" + p.Items.Type + ">"
		} else if p.Items.Ref != "" {
			t = "array<" + strings.TrimPrefix(p.Items.Ref, "#/components/schemas/") + ">"
		}
	}
	return t
}

// snsEventType extracts the SNS event_type attribute value from the bindings node.
func snsEventType(node *yaml.Node) string {
	if node == nil || node.Kind == 0 {
		return ""
	}
	return walkYAML(node, "sns", "messageAttributes", "event_type", "value")
}

func walkYAML(node *yaml.Node, keys ...string) string {
	if node == nil || len(keys) == 0 {
		return ""
	}
	target := keys[0]
	rest := keys[1:]

	n := node
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == target {
				if len(rest) == 0 {
					return n.Content[i+1].Value
				}
				return walkYAML(n.Content[i+1], rest...)
			}
		}
	}
	return ""
}
