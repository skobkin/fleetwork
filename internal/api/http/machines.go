package httpapi

import (
	"log/slog"
	"net/http"

	"fleetwork/internal/contract"
	"fleetwork/internal/persistence/sqlite"
)

func (a api) machine(m sqlite.Machine) contract.Machine { return contract.FromMachine(m, a.Version) }

func (a api) machines(w http.ResponseWriter, r *http.Request) {
	machines, err := a.Store.Machines(r.Context())
	if err != nil {
		fail(w, err)

		return
	}
	out := contract.MachineList{Machines: make([]contract.Machine, 0, len(machines))}
	for _, m := range machines {
		out.Machines = append(out.Machines, a.machine(m))
	}
	writeJSON(w, http.StatusOK, out)
}

// writeKey is the only response that carries a key; writeJSON marks it
// no-store.
func (a api) writeKey(w http.ResponseWriter, status int, m sqlite.Machine, key string) {
	a.Notify.MachinesChanged()
	writeJSON(w, status, contract.MachineKey{Machine: a.machine(m), Key: key})
}

func (a api) createMachine(w http.ResponseWriter, r *http.Request) {
	var body contract.MachineRequest
	if !readBody(w, r, &body) {
		WriteProblem(w, http.StatusBadRequest, "send the machine's name as JSON")

		return
	}
	key, prefix, hash, err := a.NewKey()
	if err != nil {
		fail(w, err)

		return
	}
	m, err := a.Store.CreateMachine(r.Context(), body.Name, prefix, hash, a.Clock())
	if err != nil {
		fail(w, err)

		return
	}
	slog.Info("machine added", "machine", m.ID)
	a.writeKey(w, http.StatusCreated, m, key)
}

func (a api) replaceKey(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	key, prefix, hash, err := a.NewKey()
	if err != nil {
		fail(w, err)

		return
	}
	m, err := a.Store.ReplaceKey(r.Context(), id, prefix, hash, a.Clock())
	if err != nil {
		fail(w, err)

		return
	}
	slog.Info("machine key replaced", "machine", id)
	a.writeKey(w, http.StatusOK, m, key)
}

func (a api) revokeKey(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ended, err := a.Store.RevokeKey(r.Context(), id, a.Clock())
	if err != nil {
		fail(w, err)

		return
	}
	slog.Info("machine key revoked", "machine", id, "ended_sessions", len(ended))
	if len(ended) > 0 {
		// Not a removal: by the time this arrives a new key may have brought
		// a session back.
		a.Notify.SessionsChanged(ended)
	}
	a.Notify.MachinesChanged()
	w.WriteHeader(http.StatusNoContent)
}

func (a api) deleteMachine(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.Sessions.DeleteMachine(r.Context(), id); err != nil {
		fail(w, err)

		return
	}
	w.WriteHeader(http.StatusNoContent)
}
