package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"time"

	"fleetwork/internal/persistence/sqlite"
)

// Store is what the REST endpoints read and change.
type Store interface {
	ActiveSessions(ctx context.Context) ([]sqlite.SessionRecord, error)
	History(ctx context.Context, before int64, limit int) ([]sqlite.SessionRecord, error)
	Session(ctx context.Context, id int64) (sqlite.SessionDetail, error)
	Machines(ctx context.Context) ([]sqlite.Machine, error)
	CreateMachine(ctx context.Context, name, prefix string, hash [32]byte, now time.Time) (sqlite.Machine, error)
	ReplaceKey(ctx context.Context, id int64, prefix string, hash [32]byte, now time.Time) (sqlite.Machine, error)
	RevokeKey(ctx context.Context, id int64, now time.Time) ([]int64, error)
	APITokens(ctx context.Context) ([]sqlite.APIToken, error)
	CreateAPIToken(ctx context.Context, name, prefix string, hash [32]byte, now time.Time) (sqlite.APIToken, error)
}

// Tokens revokes an API token and closes its connections; *apitoken.Auth does.
type Tokens interface {
	Revoke(ctx context.Context, id int64) error
}

// Notifier tells the open web interfaces what a request changed.
type Notifier interface {
	SessionsChanged(ids []int64)
	MachinesChanged()
}

// Sessions deletes machines: it also forgets their sessions and tells the
// open web interfaces. *fleet.Service does.
type Sessions interface {
	DeleteMachine(ctx context.Context, id int64) error
}

// APIConfig is what the REST endpoints need. All fields are required.
type APIConfig struct {
	Store    Store
	Notify   Notifier
	Sessions Sessions
	Clock    func() time.Time
	// NewKey creates a machine key: machinekey.Generate.
	NewKey func() (key, prefix string, hash [32]byte, err error)
	// NewToken creates an API token: apitoken.Generate.
	NewToken      func() (token, prefix string, hash [32]byte, err error)
	Tokens        Tokens
	Version       string
	PublicURL     string
	RetentionDays int
}

type api struct{ APIConfig }

// NewAPI serves the REST endpoints under /api/v1. It must sit behind the
// authentication that NewRouter puts on each route: it checks nothing itself.
func NewAPI(cfg APIConfig) http.Handler {
	a := api{cfg}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/me", a.me)
	mux.HandleFunc("GET /api/v1/sessions", a.sessions)
	mux.HandleFunc("GET /api/v1/sessions/{id}", a.session)
	mux.HandleFunc("GET /api/v1/machines", a.machines)
	mux.HandleFunc("POST /api/v1/machines", a.createMachine)
	mux.HandleFunc("POST /api/v1/machines/{id}/key", a.replaceKey)
	mux.HandleFunc("DELETE /api/v1/machines/{id}/key", a.revokeKey)
	mux.HandleFunc("DELETE /api/v1/machines/{id}", a.deleteMachine)
	mux.HandleFunc("GET /api/v1/tokens", a.tokens)
	mux.HandleFunc("POST /api/v1/tokens", a.createToken)
	mux.HandleFunc("DELETE /api/v1/tokens/{id}", a.revokeToken)

	return mux
}

const maxAPIBody = 4 << 10

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// A failed write means the caller is gone.
	_ = json.NewEncoder(w).Encode(v)
}

// fail answers with the problem an error of the store stands for.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sqlite.ErrNotFound):
		WriteProblem(w, http.StatusNotFound, "not found")
	case errors.Is(err, sqlite.ErrMachineExists):
		WriteProblem(w, http.StatusConflict, sqlite.ErrMachineExists.Error())
	case errors.Is(err, sqlite.ErrTokenExists):
		WriteProblem(w, http.StatusConflict, sqlite.ErrTokenExists.Error())
	case errors.Is(err, sqlite.ErrInvalidName):
		WriteProblem(w, http.StatusBadRequest, sqlite.ErrInvalidName.Error())
	default:
		slog.Error("API request failed", "error", err)
		WriteProblem(w, http.StatusInternalServerError, "internal error")
	}
}

// readBody takes exactly one JSON object with known fields.
func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAPIBody))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil {
		return false
	}
	_, err := dec.Token()

	return errors.Is(err, io.EOF)
}

// pathID reads the {id} of the path; anything but a positive number names
// nothing.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		fail(w, sqlite.ErrNotFound)

		return 0, false
	}

	return id, true
}
