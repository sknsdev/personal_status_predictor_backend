package api

import (
	_ "embed"
	"net/http"
)

// Спецификация OpenAPI 3.1 — источник истины по контракту API.
// Встроена в бинарь (go:embed), отдаётся на GET /openapi.yaml;
// Swagger UI — на GET /docs. Единственный файл спецификации:
// internal/api/openapi.yaml.
//
//go:embed openapi.yaml
var openapiSpec []byte

// swaggerHTML — минимальная Swagger UI страница, подтягивающая бандл с CDN
// и читающая /openapi.yaml. Без внешних зависимостей на нашей стороне.
const swaggerHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8"/>
  <title>Personal Status Predictor API</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css"/>
</head>
<body>
<div id="ui"></div>
<script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js" crossorigin></script>
<script>
  window.onload = function () {
    SwaggerUIBundle({ url: "/openapi.yaml", dom_id: "#ui", deepLinking: true });
  };
</script>
</body>
</html>
`

// openapiHandler — GET /openapi.yaml: embedded-спецификация.
func (s *Server) openapiHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapiSpec)
}

// docsHandler — GET /docs: Swagger UI.
func (s *Server) docsHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(swaggerHTML))
}
