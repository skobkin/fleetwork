package httpapi

import (
	"net/http"

	"fleetwork/internal/contract"
)

func (a api) me(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, contract.Me{
		Version: a.Version, PublicURL: a.PublicURL, RetentionDays: a.RetentionDays,
	})
}
