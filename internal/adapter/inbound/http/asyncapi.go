package http

import (
	"fmt"
	"html"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

const asyncAPISpecPath = "api/asyncapi.yaml"

// AsyncAPIHandler serves the AsyncAPI specification viewer.
// The YAML is HTML-escaped by Go and placed directly in the `schema` attribute
// so the web component reads it on element upgrade — no JS timing required.
func AsyncAPIHandler(c *gin.Context) {
	raw, err := os.ReadFile(asyncAPISpecPath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": fmt.Sprintf("could not read AsyncAPI spec: %v", err),
		})
		return
	}

	// html.EscapeString converts &, <, >, ", ' so the YAML is safe as an
	// HTML attribute value. The browser unescapes it before the web component
	// reads getAttribute('schema').
	escaped := html.EscapeString(string(raw))

	page := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>IAM User Profile — AsyncAPI Events</title>
    <style>
        * { margin: 0; padding: 0; box-sizing: border-box; }
        body {
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Arial, sans-serif;
            background: #0f172a;
            color: #e5e7eb;
        }
        header {
            background: linear-gradient(135deg, #1e293b 0%%, #0f172a 100%%);
            padding: 1.25rem 2rem;
            border-bottom: 1px solid rgba(255,255,255,0.08);
            display: flex;
            align-items: center;
            gap: 1.5rem;
        }
        header h1 { font-size: 1.4rem; font-weight: 600; color: #f8fafc; }
        header p  { margin-top: 0.2rem; font-size: 0.85rem; color: #94a3b8; }
        .badge {
            padding: 3px 10px;
            font-size: 0.7rem;
            border-radius: 6px;
            background: #22c55e;
            color: #022c22;
            font-weight: 700;
            white-space: nowrap;
        }
        async-api {
            display: block;
            height: calc(100vh - 72px);
            --sl-color-primary-500: #6366f1;
            --sl-color-primary-600: #4f46e5;
        }
    </style>
</head>
<body>
    <header>
        <div>
            <h1>IAM AsyncAPI</h1>
            <p>Events published to <strong>iam-user-events</strong> SNS topic</p>
        </div>
        <span class="badge">AsyncAPI 3.0</span>
    </header>

    <async-api
        schema="%s"
        config='{"show":{"sidebar":true,"info":true,"operations":true,"messages":true,"schemas":true},"sidebar":{"showServers":true}}'>
    </async-api>

    <script src="https://unpkg.com/@asyncapi/web-component@1.4.3/lib/asyncapi-web-component.js" defer></script>
</body>
</html>`, escaped)

	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, page)
}
