package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// BillingOverviewHandler GET /api/accounting/overview
func BillingOverviewHandler(w http.ResponseWriter, r *http.Request) {
	overview, err := services.GetBillingOverview()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, overview)
}

// ListInvoicesHandler GET /api/accounting/invoices
func ListInvoicesHandler(w http.ResponseWriter, r *http.Request) {
	invoices, err := services.ListInvoices()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invoices)
}

// CreateInvoiceHandler POST /api/accounting/invoices
func CreateInvoiceHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CreateInvoiceInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	invoice, err := services.CreateInvoice(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, invoice)
}

// ReceiveInvoicePaymentHandler POST /api/accounting/invoices/{invoiceID}/payments
func ReceiveInvoicePaymentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.PaymentInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	invoice, err := services.ReceiveInvoicePayment(actor, chi.URLParam(r, "invoiceID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invoice)
}

// ListBillsHandler GET /api/accounting/bills
func ListBillsHandler(w http.ResponseWriter, r *http.Request) {
	bills, err := services.ListBills()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bills)
}

// CreateBillHandler POST /api/accounting/bills
func CreateBillHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CreateBillInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	bill, err := services.CreateBill(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, bill)
}

// PayBillHandler POST /api/accounting/bills/{billID}/payments
func PayBillHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.PaymentInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	bill, err := services.PayBill(actor, chi.URLParam(r, "billID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bill)
}

// OutstandingPayablesHandler GET /api/accounting/profit-share-payables
func OutstandingPayablesHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.OutstandingPayables()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// SettlePayablesHandler POST /api/accounting/profit-share-payables/settle
func SettlePayablesHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.SettlePayablesInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	posted, err := services.SettlePayables(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, posted)
}

// BankMovementsHandler GET /api/accounting/banking?from=&to=
func BankMovementsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	movements, err := services.ListBankMovements(query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, movements)
}
