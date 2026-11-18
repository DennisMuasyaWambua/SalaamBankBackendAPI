package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListCustodiansHandler GET /api/custodians
func ListCustodiansHandler(w http.ResponseWriter, r *http.Request) {
	custodians, err := services.ListCustodians()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, custodians)
}

// CreateCustodianHandler POST /api/custodians
func CreateCustodianHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CustodianInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	custodian, err := services.CreateCustodian(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, custodian)
}

// UpdateCustodianHandler PATCH /api/custodians/{custodianID}
func UpdateCustodianHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.UpdateCustodianInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	custodian, err := services.UpdateCustodian(actor, chi.URLParam(r, "custodianID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, custodian)
}

// UploadCustodianCashStatementHandler POST /api/custodians/{custodianID}/cash-statements
// takes the custodian's daily cash extract — a CSV naming each portfolio and
// its reported cash balance — and reconciles it against the ledger on the
// spot, flagging anything that disagrees.
func UploadCustodianCashStatementHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, services.MaxDocumentBytes+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeMessage(w, http.StatusBadRequest, "Expected a multipart upload with a file part")
		return
	}
	part, header, err := r.FormFile("file")
	if err != nil {
		writeMessage(w, http.StatusBadRequest, "Attach the statement in a part named \"file\"")
		return
	}
	defer part.Close()

	result, err := services.ImportCustodianCashStatement(actor, chi.URLParam(r, "custodianID"),
		r.FormValue("statement_date"), header.Filename, part)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// ListCustodianCashStatementsHandler GET /api/custodians/{custodianID}/cash-statements
func ListCustodianCashStatementsHandler(w http.ResponseWriter, r *http.Request) {
	statements, err := services.ListCustodianCashStatements(chi.URLParam(r, "custodianID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statements)
}

// GetCustodianCashStatementHandler GET /api/custodians/{custodianID}/cash-statements/{statementID}
func GetCustodianCashStatementHandler(w http.ResponseWriter, r *http.Request) {
	statement, err := services.GetCustodianCashStatement(chi.URLParam(r, "custodianID"), chi.URLParam(r, "statementID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statement)
}

// ResolveCustodyCashAccountHandler GET /api/custodians/cash-account?custodian_id=&custodian=&currency=
// Answers where a placement in this custodian and currency actually lands
// — the account a portfolio's own opening receipt and every order's
// draw-down already resolve to silently.
func ResolveCustodyCashAccountHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	account, err := services.ResolveCustodyCashAccount(
		query.Get("custodian_id"), query.Get("custodian"), query.Get("currency"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, account)
}

// ListCustodyCashAccountsHandler GET /api/custodians/cash-accounts
// Every account cashAccountFor could ever produce, so a picker can offer
// the account directly — the custodian and currency that choosing one
// implies are the same pairing the ledger already posts against.
func ListCustodyCashAccountsHandler(w http.ResponseWriter, r *http.Request) {
	accounts, err := services.ListCustodyCashAccounts()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}
