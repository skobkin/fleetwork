package bearer

import (
	"net/http"
	"strings"
)

// Challenge names the scheme in the WWW-Authenticate header of a refusal.
const Challenge = "Bearer"

// FromHeader returns what follows "Bearer", in any case, in the Authorization
// header. With several such headers none counts: which one is meant is unknown.
func FromHeader(h http.Header) (string, bool) {
	headers := h.Values("Authorization")
	if len(headers) != 1 {
		return "", false
	}
	scheme, value, found := strings.Cut(headers[0], " ")
	if !found || !strings.EqualFold(scheme, Challenge) {
		return "", false
	}

	return value, true
}
