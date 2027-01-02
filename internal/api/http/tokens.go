package httpapi

import (
	"log/slog"
	"net/http"

	"fleetwork/internal/contract"
)

func (a api) tokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := a.Store.APITokens(r.Context())
	if err != nil {
		fail(w, err)

		return
	}
	out := contract.APITokenList{Tokens: make([]contract.APIToken, 0, len(tokens))}
	for _, t := range tokens {
		out.Tokens = append(out.Tokens, contract.FromAPIToken(t))
	}
	writeJSON(w, http.StatusOK, out)
}

// createToken answers with the only response that carries a token; writeJSON
// marks it no-store.
func (a api) createToken(w http.ResponseWriter, r *http.Request) {
	var body contract.APITokenRequest
	if !readBody(w, r, &body) {
		WriteProblem(w, http.StatusBadRequest, "send the token's name as JSON")

		return
	}
	secret, prefix, hash, err := a.NewToken()
	if err != nil {
		fail(w, err)

		return
	}
	t, err := a.Store.CreateAPIToken(r.Context(), body.Name, prefix, hash, a.Clock())
	if err != nil {
		fail(w, err)

		return
	}
	slog.Info("API token added", "token", t.ID)
	writeJSON(w, http.StatusCreated, contract.APITokenSecret{Token: contract.FromAPIToken(t), Secret: secret})
}

func (a api) revokeToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.Tokens.Revoke(r.Context(), id); err != nil {
		fail(w, err)

		return
	}
	slog.Info("API token revoked", "token", id)
	w.WriteHeader(http.StatusNoContent)
}
