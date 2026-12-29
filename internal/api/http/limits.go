package httpapi

import (
	"net/http"
	"time"
)

// Limits on requests. The rate applies per machine key and is enforced by the
// machine authentication.
const (
	MaxBodyBytes  = 256 << 10
	RatePerSecond = 20
	RateBurst     = 100
)

// HealthTimeout bounds the health check. It is below the 5 s that the image's
// own check waits.
const HealthTimeout = 3 * time.Second

// limitBody refuses a request that announces a too large body and cuts off one
// that turns out too large.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > MaxBodyBytes {
			WriteProblem(w, http.StatusRequestEntityTooLarge, "the request body is too large")

			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		next.ServeHTTP(w, r)
	})
}
