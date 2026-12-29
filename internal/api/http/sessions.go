package httpapi

import (
	"net/http"
	"strconv"

	"fleetwork/internal/contract"
	"fleetwork/internal/persistence/sqlite"
)

const (
	defaultHistoryPage = 50
	maxHistoryPage     = 200
)

// queryNumber reads an optional positive query parameter.
func queryNumber(r *http.Request, name string, fallback, limit int64) (int64, bool) {
	q := r.URL.Query()
	if !q.Has(name) {
		return fallback, true
	}
	n, err := strconv.ParseInt(q.Get(name), 10, 64)

	return n, err == nil && n >= 1 && n <= limit
}

func (a api) sessions(w http.ResponseWriter, r *http.Request) {
	before, okBefore := queryNumber(r, "before", 0, 1<<62)
	limit, okLimit := queryNumber(r, "limit", defaultHistoryPage, maxHistoryPage)
	scope := r.URL.Query().Get("scope")
	if !okBefore || !okLimit || (scope != "" && scope != "active" && scope != "history") {
		WriteProblem(w, http.StatusBadRequest, "invalid scope, before or limit")

		return
	}
	var records []sqlite.SessionRecord
	var err error
	if scope == "history" {
		records, err = a.Store.History(r.Context(), before, int(limit))
	} else {
		records, err = a.Store.ActiveSessions(r.Context())
	}
	if err != nil {
		fail(w, err)

		return
	}
	now := a.Clock()
	out := contract.SessionList{Sessions: make([]contract.Summary, 0, len(records))}
	for _, rec := range records {
		out.Sessions = append(out.Sessions, contract.FromSession(rec, now))
	}
	// The history is keyed by the order of ending, not by the session's ID.
	if scope == "history" && len(records) == int(limit) {
		out.NextBefore = &records[len(records)-1].HistorySeq
	}
	writeJSON(w, http.StatusOK, out)
}

func (a api) session(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	detail, err := a.Store.Session(r.Context(), id)
	if err != nil {
		fail(w, err)

		return
	}
	writeJSON(w, http.StatusOK, contract.FromDetail(detail, a.Clock()))
}
