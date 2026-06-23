package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// AsyncAPIHandler serves the AsyncAPI specification viewer with the web component.
func AsyncAPIHandler(c *gin.Context) {
	html := `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>IAM User Profile - AsyncAPI Events</title>

    <style>
        * {
            margin: 0;
            padding: 0;
            box-sizing: border-box;
        }

        body {
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Arial, sans-serif;
            background: #0f172a;
            color: #e5e7eb;
        }

        header {
            background: linear-gradient(135deg, #1e293b 0%, #0f172a 100%);
            padding: 1.5rem 2rem;
            border-bottom: 1px solid rgba(255,255,255,0.08);
        }

        header h1 {
            font-size: 1.6rem;
            font-weight: 600;
            color: #f8fafc;
        }

        header p {
            margin-top: 0.25rem;
            font-size: 0.9rem;
            color: #94a3b8;
        }

        .badge {
            display: inline-block;
            margin-top: 0.4rem;
            padding: 3px 8px;
            font-size: 0.7rem;
            border-radius: 6px;
            background: #22c55e;
            color: #022c22;
            font-weight: 600;
        }

        async-api {
            display: block;
            height: calc(100vh - 80px);

            /* THEME OVERRIDES */
            --sl-color-primary-500: #6366f1;
            --sl-color-primary-600: #4f46e5;

            --asyncapi-background: #0f172a;
            --asyncapi-color: #e5e7eb;
            --asyncapi-font-family: "Inter", sans-serif;

            --asyncapi-sidebar-background: #020617;
            --asyncapi-border-color: rgba(255,255,255,0.06);

            --asyncapi-text-color-primary: #e5e7eb;
            --asyncapi-text-color-secondary: #94a3b8;
        }
    </style>
</head>

<body>
    <header>
        <h1>IAM AsyncAPI</h1>
        <p>Event contracts published to <strong>iam-user-events</strong> (SNS)</p>
        <span class="badge">LIVE</span>
    </header>

    <async-api
        schema-url="/asyncapi-docs/asyncapi.yaml"
        config='{
          "show": {
            "sidebar": true,
            "info": true,
            "operations": true,
            "messages": true,
            "schemas": true,
            "errors": true
          },
          "sidebar": {
            "showServers": true
          }
        }'>
    </async-api>

    <script src="https://unpkg.com/@asyncapi/web-component@latest/lib/asyncapi-web-component.js"></script>
</body>
</html>`

	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, html)
}
