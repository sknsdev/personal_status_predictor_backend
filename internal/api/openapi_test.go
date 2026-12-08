package api

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// TestOpenAPISpecIsValidYAML — спецификация embedded в бинарь и отдаётся
// клиентам; CI гарантирует, что она всегда синтаксически валидна.
func TestOpenAPISpecIsValidYAML(t *testing.T) {
	var v map[string]any
	if err := yaml.Unmarshal(openapiSpec, &v); err != nil {
		t.Fatalf("openapi.yaml is not valid YAML: %v", err)
	}
	if _, ok := v["openapi"]; !ok {
		t.Fatal("openapi.yaml: missing 'openapi' version key")
	}
	paths, ok := v["paths"].(map[string]any)
	if !ok || len(paths) < 10 {
		t.Fatalf("openapi.yaml: expected >=10 paths, got %v", paths)
	}
	schemas, ok := v["components"].(map[string]any)["schemas"].(map[string]any)
	if !ok || len(schemas) < 20 {
		t.Fatalf("openapi.yaml: expected >=20 schemas, got %v", schemas)
	}
}
