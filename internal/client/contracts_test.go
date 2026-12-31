package client

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// Optionally check the actual JSON sent by all HTTP fixtures against an
// exported tools response without requiring a live account or server sources.
type inputSchema struct {
	Type       string                 `json:"type"`
	Enum       []string               `json:"enum"`
	Items      *inputSchema           `json:"items"`
	Required   []string               `json:"required"`
	OneOf      []inputSchema          `json:"oneOf"`
	Properties map[string]inputSchema `json:"properties"`
	MaxLength  int                    `json:"maxLength"`
	MaxItems   int                    `json:"maxItems"`
}

func toolContracts(t *testing.T) map[string]inputSchema {
	t.Helper()
	path := os.Getenv("VOCAMASH_TOOL_CONTRACTS")
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Tools []struct {
			Name  string      `json:"name"`
			Input inputSchema `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil || len(catalog.Tools) == 0 {
		t.Fatal("expected a tools response in VOCAMASH_TOOL_CONTRACTS")
	}
	result := map[string]inputSchema{}
	for _, tool := range catalog.Tools {
		if needsKey(tool.Name) != slices.Contains(tool.Input.Required, "idempotency_key") {
			t.Fatalf("incorrect automatic key policy for %s", tool.Name)
		}
		result[tool.Name] = tool.Input
	}
	return result
}

func checkContract(t *testing.T, contracts map[string]inputSchema, r *http.Request) {
	t.Helper()
	name, ok := strings.CutPrefix(r.URL.Path, agentAPI+"/tools/")
	if !ok || r.Method != "POST" || contracts == nil {
		return
	}
	schema, ok := contracts[name]
	if !ok {
		t.Fatalf("%s missing from tools", name)
	}
	body, err := r.GetBody()
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	var args object
	if err := json.NewDecoder(body).Decode(&args); err != nil {
		t.Fatal(err)
	}
	for _, required := range schema.Required {
		// The public tools list describes assisted tests. The interactive
		// terminal starts its own formal profile with only an operation key.
		if name == "start_assessment" && required == "profile" && r.Header.Get("X-Vocamash-Assessment") == "interactive" {
			continue
		}
		if _, ok := args[required]; !ok {
			t.Fatalf("%s missing required field %s", name, required)
		}
	}
	// Lookup and vocabulary edits offer mutually exclusive target fields.
	if len(schema.OneOf) > 0 {
		matches := 0
		for _, choice := range schema.OneOf {
			if len(choice.Required) != 1 {
				t.Fatalf("%s has an unsupported target schema", name)
			}
			if _, ok := args[choice.Required[0]]; ok {
				matches++
			}
		}
		if matches != 1 {
			t.Fatalf("%s must send exactly one selector", name)
		}
	}
	for field, value := range args {
		prop, ok := schema.Properties[field]
		if !ok || !prop.accepts(value) {
			t.Fatalf("%s has unsupported field or value for %s", name, field)
		}
	}
}

func (s inputSchema) accepts(v any) bool {
	switch value := v.(type) {
	case []any:
		if s.Type != "array" || s.Items == nil || s.MaxItems > 0 && len(value) > s.MaxItems {
			return false
		}
		for _, item := range value {
			if !s.Items.accepts(item) {
				return false
			}
		}
		return true
	case object:
		return s.Type == "object"
	case string:
		return s.Type == "string" && (s.MaxLength == 0 || len([]rune(value)) <= s.MaxLength) && (len(s.Enum) == 0 || slices.Contains(s.Enum, value))
	case bool:
		return s.Type == "boolean"
	case float64:
		return s.Type == "number" || s.Type == "integer" && float64(int(value)) == value
	}
	return false
}
