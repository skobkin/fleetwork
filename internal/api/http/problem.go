package httpapi

import (
	"encoding/json"
	"net/http"

	"fleetwork/internal/contract"
)

// WriteProblem sends an application/problem+json error. detail is shown to the
// caller, so it must not carry secrets or internal errors.
func WriteProblem(w http.ResponseWriter, status int, detail string) {
	h := w.Header()
	h.Set("Content-Type", "application/problem+json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// A failed write means the caller is gone.
	_ = json.NewEncoder(w).Encode(contract.Problem{
		Type: "about:blank", Title: http.StatusText(status), Status: status, Detail: detail,
	})
}
