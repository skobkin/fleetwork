// Package oastest checks real HTTP responses against an OpenAPI document. It
// is test support: only _test.go files import it.
//
// A response passes only if the operation documents its status and media type,
// a JSON body matches the schema and a response without documented content has
// no body.
package oastest

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

const docURL = "https://openapi.invalid/openapi.json"

// Spec is a loaded OpenAPI document.
type Spec struct {
	doc      any
	compiler *jsonschema.Compiler
}

// Load reads an OpenAPI 3.1 document, whose schemas are JSON Schema.
func Load(t *testing.T, document []byte) *Spec {
	t.Helper()
	var parsed any
	if err := yaml.Unmarshal(document, &parsed); err != nil {
		t.Fatal(err)
	}
	// Through JSON, to get the value types the validator expects.
	asJSON, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(asJSON))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	if err := c.AddResource(docURL, doc); err != nil {
		t.Fatal(err)
	}

	return &Spec{doc: doc, compiler: c}
}

// node follows the keys from the document's root, and any $ref on the way. It
// returns the node and the path it was found at.
func (s *Spec) node(path ...string) (map[string]any, []string, bool) {
	current, _ := s.doc.(map[string]any)
	var at []string
	for _, key := range path {
		next, ok := current[key].(map[string]any)
		if !ok {
			return nil, nil, false
		}
		current, at = next, append(at, key)
		if ref, ok := current["$ref"].(string); ok {
			return s.node(slices.Concat(strings.Split(strings.TrimPrefix(ref, "#/"), "/"), path[len(at):])...)
		}
	}

	return current, at, true
}

func pointer(path []string) string {
	escape := strings.NewReplacer("~", "~0", "/", "~1", "{", "%7B", "}", "%7D")
	var b strings.Builder
	for _, p := range path {
		b.WriteString("/" + escape.Replace(p))
	}

	return b.String()
}

// Check validates one response of the operation; path is written as in the
// document, such as /api/v1/sessions/{id}.
func (s *Spec) Check(t *testing.T, method, path string, status int, header http.Header, body []byte) {
	t.Helper()
	name := method + " " + path + " " + strconv.Itoa(status)
	response, at, ok := s.node("paths", path, strings.ToLower(method), "responses", strconv.Itoa(status))
	if !ok {
		t.Errorf("%s: not documented", name)

		return
	}
	content, ok := response["content"].(map[string]any)
	if !ok {
		if len(body) != 0 {
			t.Errorf("%s: a body is not documented: %q", name, body)
		}

		return
	}
	media, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if _, ok := content[media]; err != nil || !ok {
		t.Errorf("%s: media type %q is not documented", name, header.Get("Content-Type"))

		return
	}
	if !strings.HasSuffix(media, "json") {
		return
	}
	schema, err := s.compiler.Compile(docURL + "#" + pointer(append(at, "content", media, "schema")))
	if err != nil {
		t.Errorf("%s: %v", name, err)

		return
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		t.Errorf("%s: invalid JSON: %v", name, err)

		return
	}
	if err := schema.Validate(value); err != nil {
		t.Errorf("%s: %v\n%s", name, err, body)
	}
}
