package oastest_test

import (
	"net/http"
	"testing"

	"fleetwork/internal/oastest"
)

const document = `
openapi: 3.1.0
paths:
  /a/{id}:
    get:
      responses:
        '200':
          content:
            application/json:
              schema: {$ref: '#/components/schemas/A'}
        '201':
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Open'}
        '202':
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Both'}
        '204': {description: none}
        '404': {$ref: '#/components/responses/Problem'}
components:
  responses:
    Problem:
      content:
        application/problem+json:
          schema: {$ref: '#/components/schemas/A'}
  schemas:
    A:
      type: object
      additionalProperties: false
      required: [at]
      properties:
        at: {type: string, format: date-time}
    Open:
      type: object
      required: [in]
      properties:
        in:
          type: object
          properties:
            at: {type: string}
    Base:
      type: object
      properties:
        at: {type: string}
    Both:
      allOf:
        - {$ref: '#/components/schemas/Base'}
        - type: object
          properties:
            more: {type: string}
`

// The checker must reject what the document does not allow, or the API tests
// prove nothing. Each case runs in its own test so the failure can be seen.
func TestCheck(t *testing.T) {
	spec := oastest.Load(t, []byte(document))
	jsonType := http.Header{"Content-Type": {"application/json"}}
	problem := http.Header{"Content-Type": {"application/problem+json"}}
	good := []byte(`{"at":"2026-01-01T00:00:00Z"}`)
	spec.Check(t, "GET", "/a/{id}", 200, jsonType, good)
	spec.Check(t, "GET", "/a/{id}", 404, problem, good)
	spec.Check(t, "GET", "/a/{id}", 204, http.Header{}, nil)
	spec.Check(t, "GET", "/a/{id}", 201, jsonType, []byte(`{"in":{"at":"x"}}`))
	// The parts of an allOf stay open, or they would refuse each other's fields.
	spec.Check(t, "GET", "/a/{id}", 202, jsonType, []byte(`{"at":"x","more":"y"}`))

	for name, c := range map[string]struct {
		path   string
		status int
		header http.Header
		body   string
	}{
		"status":  {"/a/{id}", 500, jsonType, string(good)},
		"path":    {"/b", 200, jsonType, string(good)},
		"media":   {"/a/{id}", 200, problem, string(good)},
		"missing": {"/a/{id}", 200, jsonType, `{}`},
		"extra":   {"/a/{id}", 200, jsonType, `{"at":"2026-01-01T00:00:00Z","x":1}`},
		"format":  {"/a/{id}", 200, jsonType, `{"at":"yesterday"}`},
		"ref":     {"/a/{id}", 404, problem, `{}`},
		// Apps must accept new fields, but the server's tests must see them.
		"undeclared": {"/a/{id}", 201, jsonType, `{"in":{},"x":1}`},
		"nested":     {"/a/{id}", 201, jsonType, `{"in":{"x":1}}`},
		"body":       {"/a/{id}", 204, jsonType, `{}`},
	} {
		probe := &testing.T{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			spec.Check(probe, "GET", c.path, c.status, c.header, []byte(c.body))
		}()
		<-done
		if !probe.Failed() {
			t.Errorf("%s: accepted", name)
		}
	}
}
