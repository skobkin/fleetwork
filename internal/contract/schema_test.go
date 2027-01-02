package contract

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type schema = map[string]any

// TestFixturesMatchOpenAPI keeps the document and the Go types in step. It
// understands only what the document uses.
func TestFixturesMatchOpenAPI(t *testing.T) {
	data, err := os.ReadFile("../apidocs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]schema `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for name, fixture := range fixtures() {
		data, err := json.Marshal(fixture.value)
		if err != nil {
			t.Fatal(err)
		}
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		s, ok := doc.Components.Schemas[fixture.schema]
		if !ok {
			t.Errorf("no schema %s", fixture.schema)

			continue
		}
		for _, problem := range check(doc.Components.Schemas, s, value, name) {
			t.Error(problem)
		}
	}
}

// A comma in an unquoted description of a {...} mapping cuts the text and makes
// a key without a value of the rest.
func TestOpenAPIHasNoEmptyKeys(t *testing.T) {
	data, err := os.ReadFile("../apidocs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var walk func(v any, path string)
	walk = func(v any, path string) {
		switch v := v.(type) {
		case schema:
			for k, item := range v {
				if item == nil {
					t.Errorf("%s: %q has no value", path, k)
				}
				walk(item, path+"."+k)
			}
		case []any:
			for i, item := range v {
				walk(item, fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
	walk(doc, "openapi")
}

// The document names the timeline's event kinds, so a new one must be added.
func TestOpenAPINamesEveryEventKind(t *testing.T) {
	data, err := os.ReadFile("../apidocs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]schema `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	description, _ := doc.Components.Schemas["TimelineEvent"]["description"].(string)
	source, err := parser.ParseFile(token.NewFileSet(), "../domain/session.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for name, object := range source.Scope.Objects {
		if object.Kind != ast.Con || !strings.HasPrefix(name, "Change") {
			continue
		}
		found++
		value := object.Decl.(*ast.ValueSpec).Values[0].(*ast.BasicLit).Value
		if !strings.Contains(description, "`"+strings.Trim(value, `"`)+"`") {
			t.Errorf("TimelineEvent doesn't name %s", value)
		}
	}
	if found == 0 {
		t.Error("no event kinds in the code")
	}
}

// merge resolves $ref and allOf into one schema.
func merge(all map[string]schema, s schema) schema {
	if ref, ok := s["$ref"].(string); ok {
		return merge(all, all[strings.TrimPrefix(ref, "#/components/schemas/")])
	}
	parts, ok := s["allOf"].([]any)
	if !ok {
		return s
	}
	properties, required := schema{}, []any{}
	for _, part := range parts {
		m := merge(all, part.(schema))
		if p, ok := m["properties"].(schema); ok {
			for k, v := range p {
				properties[k] = v
			}
		}
		if r, ok := m["required"].([]any); ok {
			required = append(required, r...)
		}
	}

	return schema{"type": "object", "properties": properties, "required": required}
}

func check(all map[string]schema, s schema, v any, path string) []string {
	s = merge(all, s)
	if options, ok := s["oneOf"].([]any); ok {
		var closest []string
		for _, option := range options {
			problems := check(all, option.(schema), v, path)
			if len(problems) == 0 {
				return nil
			}
			closest = append(closest, problems...)
		}

		return closest
	}
	fail := func(format string, args ...any) []string { return []string{path + ": " + fmt.Sprintf(format, args...)} }
	types := []any{s["type"]}
	if list, ok := s["type"].([]any); ok {
		types = list
	}
	kind := map[bool]string{true: "null"}[v == nil]
	switch value := v.(type) {
	case bool:
		kind = "boolean"
	case string:
		kind = "string"
	case float64:
		kind = "integer"
		if value != float64(int64(value)) {
			kind = "number"
		}
	case []any:
		kind = "array"
	case map[string]any:
		kind = "object"
	}
	if s["type"] != nil && !slices.Contains(types, any(kind)) {
		return fail("is %s, the schema says %v", kind, s["type"])
	}
	if enum, ok := s["enum"].([]any); ok && !slices.ContainsFunc(enum, func(e any) bool { return fmt.Sprint(e) == fmt.Sprint(v) }) {
		return fail("%v is not in %v", v, enum)
	}
	var problems []string
	switch value := v.(type) {
	case []any:
		items, ok := s["items"].(schema)
		if !ok {
			return fail("the schema has no items")
		}
		for i, item := range value {
			problems = append(problems, check(all, items, item, fmt.Sprintf("%s[%d]", path, i))...)
		}
	case map[string]any:
		properties, _ := s["properties"].(schema)
		if extra, ok := s["additionalProperties"].(schema); ok {
			for k, item := range value {
				problems = append(problems, check(all, extra, item, path+"."+k)...)
			}

			return problems
		}
		required, _ := s["required"].([]any)
		for _, k := range required {
			if _, ok := value[k.(string)]; !ok {
				problems = append(problems, fail("%s is missing", k)...)
			}
		}
		for k, item := range value {
			p, ok := properties[k].(schema)
			if !ok {
				problems = append(problems, fail("%s is not in the schema", k)...)

				continue
			}
			problems = append(problems, check(all, p, item, path+"."+k)...)
		}
	}

	return problems
}
