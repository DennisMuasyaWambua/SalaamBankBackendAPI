package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// Client cutover: the four-CSV wizard (holdings.csv, lines.csv,
// custodian_balances.csv, custodian_positions.csv) that replaced the
// single-file Opening Balance import, bringing a client's pre-existing
// investments onto the books at a cutover date. Named apart from this
// package's existing onboarding.go, which is the unrelated client-KYC
// onboarding process (capture through activation) -- "onboarding" already
// belongs to that feature. See services/onboarding.go for the engine this
// only binds and serialises.

// openOptionalFormFile returns the named multipart field, or (nil, nil) if
// the caller did not attach it -- several of the four files are optional at
// Validate time (a preparer may upload only holdings.csv first, to see the
// holding_ids it generates, before writing lines.csv at all).
func openOptionalFormFile(r *http.Request, field string) (io.ReadCloser, error) {
	file, _, err := r.FormFile(field)
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			return nil, nil
		}
		return nil, services.BadRequest("Could not read the " + field + " file")
	}
	return file, nil
}

func parseOnboardingUpload(w http.ResponseWriter, r *http.Request) (
	holdings []services.OnboardingHoldingInput,
	lines []services.LineInput,
	balances []services.CustodianBalanceInput,
	positions []services.CustodianPositionInput,
	err error,
) {
	r.Body = http.MaxBytesReader(w, r.Body, services.MaxDocumentBytes+(1<<20))
	if parseErr := r.ParseMultipartForm(8 << 20); parseErr != nil {
		return nil, nil, nil, nil, services.BadRequest("Expected a multipart upload")
	}

	if file, fileErr := openOptionalFormFile(r, "holdings"); fileErr != nil {
		return nil, nil, nil, nil, fileErr
	} else if file != nil {
		defer file.Close()
		if holdings, err = services.ParseHoldingsCSV(file); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if file, fileErr := openOptionalFormFile(r, "lines"); fileErr != nil {
		return nil, nil, nil, nil, fileErr
	} else if file != nil {
		defer file.Close()
		if lines, err = services.ParseLinesCSV(file); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if file, fileErr := openOptionalFormFile(r, "custodian_balances"); fileErr != nil {
		return nil, nil, nil, nil, fileErr
	} else if file != nil {
		defer file.Close()
		if balances, err = services.ParseCustodianBalancesCSV(file); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if file, fileErr := openOptionalFormFile(r, "custodian_positions"); fileErr != nil {
		return nil, nil, nil, nil, fileErr
	} else if file != nil {
		defer file.Close()
		if positions, err = services.ParseCustodianPositionsCSV(file); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	return holdings, lines, balances, positions, nil
}

// ValidateOnboardingBatchHandler POST /api/onboarding/validate -- multipart,
// client_id + cutover_date form fields plus up to four file fields
// (holdings, lines, custodian_balances, custodian_positions). Nothing is
// saved; call as many times as needed while fixing the CSVs.
func ValidateOnboardingBatchHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := currentUser(r); err != nil {
		writeError(w, err)
		return
	}
	holdings, lines, balances, positions, err := parseOnboardingUpload(w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	result, err := services.ValidateOnboardingBatch(
		r.FormValue("client_id"), r.FormValue("cutover_date"), holdings, lines, balances, positions)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// SubmitOnboardingBatchHandler POST /api/onboarding/batches -- re-validates
// and, if clean, captures lines.csv as a real journal (PENDING, not yet
// posted) and stages every holding for approval.
func SubmitOnboardingBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	holdings, lines, balances, positions, err := parseOnboardingUpload(w, r)
	if err != nil {
		writeError(w, err)
		return
	}
	acknowledgements := map[string]string{}
	if raw := strings.TrimSpace(r.FormValue("acknowledgements")); raw != "" {
		if jsonErr := json.Unmarshal([]byte(raw), &acknowledgements); jsonErr != nil {
			writeError(w, services.BadRequest("acknowledgements must be a JSON object of warning code to note"))
			return
		}
	}
	batch, err := services.SubmitOnboardingBatch(actor,
		r.FormValue("client_id"), r.FormValue("cutover_date"), r.FormValue("portfolio_id"), r.FormValue("note"),
		holdings, lines, balances, positions, acknowledgements)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, batch)
}

// ListOnboardingBatchesHandler GET /api/onboarding/batches?client_id=
func ListOnboardingBatchesHandler(w http.ResponseWriter, r *http.Request) {
	clientID := r.URL.Query().Get("client_id")
	if clientID == "" {
		writeError(w, services.BadRequest("Name the client"))
		return
	}
	batches, err := services.ListOnboardingBatches(clientID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batches)
}

// GetOnboardingBatchHandler GET /api/onboarding/batches/{batchID}
func GetOnboardingBatchHandler(w http.ResponseWriter, r *http.Request) {
	batch, err := services.GetOnboardingBatch(chi.URLParam(r, "batchID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

// DeleteOnboardingBatchHandler DELETE /api/onboarding/batches/{batchID} --
// discards a batch's own staging rows, never the ledger. Refused while any
// journal it captured is still posted, or any holding already raised as a
// live position.
func DeleteOnboardingBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.DeleteOnboardingBatch(actor, chi.URLParam(r, "batchID")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// ApproveOnboardingBatchHandler POST /api/onboarding/batches/{batchID}/approve
// -- posts the journal(s) and promotes every non-placeholder holding.
// Self-approval is allowed.
func ApproveOnboardingBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	batch, err := services.ApproveOnboardingBatch(actor, chi.URLParam(r, "batchID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

// RejectOnboardingBatchInput is the reason a batch is turned down.
type RejectOnboardingBatchInput struct {
	Reason string `json:"reason"`
}

// RejectOnboardingBatchHandler POST /api/onboarding/batches/{batchID}/reject
func RejectOnboardingBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input RejectOnboardingBatchInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	batch, err := services.RejectOnboardingBatch(actor, chi.URLParam(r, "batchID"), input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

// OnboardingTemplateHandler GET /api/onboarding/templates/{file}.csv -- one
// of holdings, lines, custodian_balances, custodian_positions.
func OnboardingTemplateHandler(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSuffix(chi.URLParam(r, "file"), ".csv")
	content, ok := services.OnboardingTemplate(name)
	if !ok {
		writeMessage(w, http.StatusNotFound, "No template named "+name)
		return
	}
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.csv"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(content))
}
