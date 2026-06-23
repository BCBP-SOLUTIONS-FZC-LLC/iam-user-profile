package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// AsyncAPIHandler serves the AsyncAPI specification viewer with the web component.
// The web component is served from CDN and loads the asyncapi.yaml from /asyncapi-docs/
func AsyncAPIHandler(c *gin.Context) {
	html := `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>IAM User Profile - AsyncAPI Events Contract</title>
    <style>
        * {
            margin: 0;
            padding: 0;
            box-sizing: border-box;
        }
        body {
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif;
            background: #ffffff;
            color: #333;
        }
        header {
            background: linear-gradient(135deg, #667eea 0%, #764ba2 100%);
            color: white;
            padding: 2rem;
            box-shadow: 0 2px 8px rgba(0,0,0,0.1);
        }
        header h1 {
            margin: 0 0 0.5rem 0;
            font-size: 1.8rem;
        }
        header p {
            margin: 0;
            opacity: 0.95;
            font-size: 0.95rem;
        }
        async-api {
            --sl-color-primary-500: #667eea;
            --asyncapi-colors-border-light: #e0e0e0;
            display: block;
            min-height: 100vh;
        }
    </style>
</head>
<body>
    <header>
        <h1>AsyncAPI - Domain Events</h1>
        <p>Events published by iam-user-profile to the iam-user-events SNS topic</p>
    </header>

    <async-api
        schema-url="/asyncapi-docs/asyncapi.yaml"
        config='{"show": {"sidebar": true, "info": true, "operations": true, "messages": true, "schemas": true}}'>
    </async-api>

    <script src="https://unpkg.com/@asyncapi/web-component@latest/lib/asyncapi-web-component.js"></script>
</body>
</html>
`
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, html)
}
