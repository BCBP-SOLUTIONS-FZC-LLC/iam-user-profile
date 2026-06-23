package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

const asyncAPISpecPath = "api/asyncapi.yaml"

// AsyncAPIHandler serves the AsyncAPI specification viewer.
// The YAML spec is read from disk and JSON-encoded into the page so the web
// component receives it directly via the `schema` attribute — no secondary
// fetch that can fail silently.
func AsyncAPIHandler(c *gin.Context) {
	raw, err := os.ReadFile(asyncAPISpecPath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": fmt.Sprintf("could not read AsyncAPI spec: %v", err),
		})
		return
	}

	// json.Marshal produces a valid JS string literal (quoted, all special
	// characters escaped) that can be assigned directly in a <script> block.
	specJSON, err := json.Marshal(string(raw))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encode spec"})
		return
	}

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

        #err {
            display: none;
            background: #7f1d1d;
            color: #fca5a5;
            padding: 1rem 2rem;
            font-size: 0.9rem;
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

    <div id="err"></div>
    <async-api id="asyncapi-root"></async-api>

    <script src="https://unpkg.com/@asyncapi/web-component@1.4.3/lib/asyncapi-web-component.js" defer></script>
    <script>
        // Spec is embedded server-side as a JSON string — no secondary fetch needed.
        var spec = %s;

        function mount() {
            var el = document.getElementById('asyncapi-root');
            if (!el || !customElements.get('async-api')) {
                setTimeout(mount, 150);
                return;
            }
            try {
                el.setAttribute('schema', spec);
                el.setAttribute('config', JSON.stringify({
                    show: { sidebar: true, info: true, operations: true, messages: true, schemas: true },
                    sidebar: { showServers: true }
                }));
            } catch (e) {
                var err = document.getElementById('err');
                err.style.display = 'block';
                err.textContent = 'AsyncAPI render error: ' + e.message;
            }
        }

        document.addEventListener('DOMContentLoaded', function() { setTimeout(mount, 300); });
    </script>
</body>
</html>`, specJSON)

	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, page)
}
