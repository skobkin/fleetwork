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
		"body":    {"/a/{id}", 204, jsonType, `{}`},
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
