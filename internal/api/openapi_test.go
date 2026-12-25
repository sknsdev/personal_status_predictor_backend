package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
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

func TestOpenAPIMatchesRegisteredRoutes(t *testing.T) {
	var spec struct {
		Paths map[string]map[string]yaml.Node `yaml:"paths"`
	}
	if err := yaml.Unmarshal(openapiSpec, &spec); err != nil {
		t.Fatal(err)
	}
	documented := make(map[string]bool)
	for path, operations := range spec.Paths {
		for method := range operations {
			switch method {
			case "get", "post", "put", "patch", "delete", "head", "options", "trace":
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}

	file, err := parser.ParseFile(token.NewFileSet(), "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	registered := make(map[string]bool)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Routes" {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (selector.Sel.Name != "Handle" && selector.Sel.Name != "HandleFunc") {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				t.Fatalf("expected a literal route pattern in %s", selector.Sel.Name)
			}
			pattern, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			registered[pattern] = true
			return true
		})
	}
	for pattern := range registered {
		if !documented[pattern] {
			t.Errorf("missing from OpenAPI: %s", pattern)
		}
	}
	for pattern := range documented {
		if !registered[pattern] {
			t.Errorf("not registered in Routes: %s", pattern)
		}
	}
}
