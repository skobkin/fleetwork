// Package ingest receives the hook events of the machines.
package ingest

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/fleet"
	"fleetwork/internal/hookproto"
)

// New handles POST /hooks/v1/event behind the machine authentication.
//
// The client treats 400, 413 and 422 as a fault of that one event; after any
// other failure it holds routine events back for a while.
func New(svc *fleet.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		machineID, ok := httpapi.MachineFrom(r.Context())
		if !ok {
			httpapi.WriteProblem(w, http.StatusUnauthorized, "a valid machine key is required")

			return
		}
		e, err := decode(r.Body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				httpapi.WriteProblem(w, http.StatusRequestEntityTooLarge, "the request body is too large")
			} else {
				httpapi.WriteProblem(w, http.StatusBadRequest, "the body is not a hook event")
			}

			return
		}
		reply, err := svc.HandleEvent(r.Context(), machineID, e)
		var spent fleet.SessionBudgetError
		switch {
		case errors.As(err, &spent):
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(spent.RetryAfter.Seconds())))))
			httpapi.WriteProblem(w, http.StatusTooManyRequests, err.Error())
		case errors.Is(err, fleet.ErrInvalidEvent):
			httpapi.WriteProblem(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, fleet.ErrTooManySessions):
			httpapi.WriteProblem(w, http.StatusUnprocessableEntity, err.Error())
		case errors.Is(err, fleet.ErrMachineRevoked):
			httpapi.WriteProblem(w, http.StatusUnauthorized, "a valid machine key is required")
		case err != nil:
			slog.ErrorContext(r.Context(), "handle hook event", "machine", machineID, "error", err)
			httpapi.WriteProblem(w, http.StatusInternalServerError, "the event could not be stored")
		default:
			w.Header().Set("Content-Type", "application/json")
			// A failed write means the caller is gone.
			_ = json.NewEncoder(w).Encode(reply)
		}
	})
}

// decode reads one event. Fields of a newer client are ignored.
func decode(body io.Reader) (e hookproto.Event, err error) {
	err = json.NewDecoder(body).Decode(&e)

	return e, err
}
