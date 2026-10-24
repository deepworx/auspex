package examples

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type crd struct {
	Spec struct {
		Names struct {
			Kind string `json:"kind"`
		} `json:"names"`
		Versions []struct {
			Name   string `json:"name"`
			Schema struct {
				OpenAPIV3Schema map[string]any `json:"openAPIV3Schema"`
			} `json:"schema"`
		} `json:"versions"`
	} `json:"spec"`
}

// writeSchemas converts the vendored CRDs into kubeconform's JSON schema
// layout the way openapi2jsonschema does, and returns the directory.
func writeSchemas(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files, err := filepath.Glob(filepath.Join(crdDir, "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs in %s: %v", crdDir, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var c crd
		if err := yaml.Unmarshal(data, &c); err != nil {
			t.Fatalf("decode %s: %v", file, err)
		}
		for _, v := range c.Spec.Versions {
			schema, err := json.Marshal(strict(v.Schema.OpenAPIV3Schema))
			if err != nil {
				t.Fatal(err)
			}
			name := strings.ToLower(c.Spec.Names.Kind) + "_" + v.Name + ".json"
			if err := os.WriteFile(filepath.Join(dir, name), schema, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

// strict rewrites an OpenAPI v3 schema into JSON schema: objects reject
// unknown properties unless they preserve them, int-or-string accepts both
// and nullable admits null.
func strict(node any) any {
	switch n := node.(type) {
	case map[string]any:
		for k, v := range n {
			n[k] = strict(v)
		}
		if _, ok := n["properties"]; ok {
			if _, set := n["additionalProperties"]; !set && n["x-kubernetes-preserve-unknown-fields"] != true {
				n["additionalProperties"] = false
			}
		}
		if n["x-kubernetes-int-or-string"] == true {
			delete(n, "type")
			n["oneOf"] = []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}}
		}
		if typ, ok := n["type"].(string); ok && n["nullable"] == true {
			n["type"] = []any{typ, "null"}
		}
		return n
	case []any:
		for i, v := range n {
			n[i] = strict(v)
		}
		return n
	default:
		return node
	}
}
