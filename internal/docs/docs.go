// Package docs serves the OpenAPI specification and a Swagger UI for it.
//
// The spec is embedded, so the binary carries its own documentation and the
// two cannot drift apart at deploy time.
package docs

import (
	_ "embed"
	"net/http"
	"os"
	"strings"
)

//go:embed openapi.yaml
var specification []byte

const SpecPath = "/openapi.yaml"

// Enabled reports whether the docs should be served. They describe the whole
// attack surface, so they are off in production.
func Enabled() bool {
	return !strings.EqualFold(os.Getenv("APP_ENV"), "production")
}

// SpecHandler serves the raw OpenAPI document.
func SpecHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Write(specification)
}

// UIHandler serves Swagger UI pointed at the embedded spec.
func UIHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(swaggerUI))
}

const swaggerUI = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Salaam Fund Management API</title>
<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.17.14/swagger-ui.css">
<style>
  body { margin: 0; background: #f4f6f8; }
  .topbar { display: none; }
  #header { background: linear-gradient(180deg,#092f2c,#062522); color:#dce9e7;
            padding: 18px 24px; font: 600 20px "Segoe UI", Arial, sans-serif; letter-spacing: 2px; }
  #header small { display:block; font-size:10px; letter-spacing:1.5px; font-weight:500;
                  color:#c7d1cf; margin-top:4px; }
</style>
</head>
<body>
<div id="header">SALAAM<small>INVESTMENT BANK &bull; FUND MANAGEMENT API</small></div>
<div id="swagger-ui"></div>
<script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.17.14/swagger-ui-bundle.js" crossorigin></script>
<script>
  window.ui = SwaggerUIBundle({
    url: "/openapi.yaml",
    dom_id: "#swagger-ui",
    deepLinking: true,
    persistAuthorization: true,
    displayRequestDuration: true,
    tryItOutEnabled: true,
    docExpansion: "none"
  });
</script>
</body>
</html>`
