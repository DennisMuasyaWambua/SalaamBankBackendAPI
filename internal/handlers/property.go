package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// PropertySummaryHandler GET /api/property/summary
func PropertySummaryHandler(w http.ResponseWriter, r *http.Request) {
	summary, err := services.BuildPropertySummary()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

// ListPropertiesHandler GET /api/property/properties
func ListPropertiesHandler(w http.ResponseWriter, r *http.Request) {
	properties, err := services.ListProperties()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, properties)
}

// CreatePropertyHandler POST /api/property/properties
func CreatePropertyHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreatePropertyInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	property, err := services.CreateProperty(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, property)
}

// UpdatePropertyHandler PATCH /api/property/properties/{propertyID}
func UpdatePropertyHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.UpdatePropertyInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	property, err := services.UpdateProperty(actor, chi.URLParam(r, "propertyID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, property)
}

// ListTenantsHandler GET /api/property/tenants
func ListTenantsHandler(w http.ResponseWriter, r *http.Request) {
	tenants, err := services.ListTenants()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tenants)
}

// CreateTenantHandler POST /api/property/tenants
func CreateTenantHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateTenantInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	tenant, err := services.CreateTenant(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tenant)
}

// ListLeasesHandler GET /api/property/leases
func ListLeasesHandler(w http.ResponseWriter, r *http.Request) {
	leases, err := services.ListLeases()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, leases)
}

// CreateLeaseHandler POST /api/property/leases
// RentScheduleHandler is one lease's rent over its whole term: what the
// tenant is invoiced each quarter, and how the rent inside it divides.
// GET /api/property/leases/{leaseID}/rent-schedule?as_of=YYYY-MM-DD
func RentScheduleHandler(w http.ResponseWriter, r *http.Request) {
	var salesTax *float64
	if raw := strings.TrimSpace(r.URL.Query().Get("sales_tax_pct")); raw != "" {
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			writeError(w, services.BadRequest("sales_tax_pct must be a number"))
			return
		}
		salesTax = &value
	}
	schedule, err := services.RentScheduleFor(
		chi.URLParam(r, "leaseID"), r.URL.Query().Get("as_of"), salesTax)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

func CreateLeaseHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateLeaseInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	lease, err := services.CreateLease(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, lease)
}

// AddLeaseShareChangeHandler POST /api/property/leases/{leaseID}/share-changes
func AddLeaseShareChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.LeaseShareChangeInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	lease, err := services.AddLeaseShareChange(actor, chi.URLParam(r, "leaseID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lease)
}

// RemoveLeaseShareChangeHandler DELETE /api/property/leases/{leaseID}/share-changes/{month}
func RemoveLeaseShareChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	lease, err := services.RemoveLeaseShareChange(actor, chi.URLParam(r, "leaseID"), chi.URLParam(r, "month"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lease)
}

// UpdateLeaseBaseShareHandler PATCH /api/property/leases/{leaseID}/share
func UpdateLeaseBaseShareHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.UpdateLeaseBaseShareInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	lease, err := services.UpdateLeaseBaseShare(actor, chi.URLParam(r, "leaseID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lease)
}

// AddLeaseRateChangeHandler POST /api/property/leases/{leaseID}/rate-changes
func AddLeaseRateChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.LeaseRateChangeInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	lease, err := services.AddLeaseRateChange(actor, chi.URLParam(r, "leaseID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lease)
}

// RemoveLeaseRateChangeHandler DELETE /api/property/leases/{leaseID}/rate-changes/{month}
func RemoveLeaseRateChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	lease, err := services.RemoveLeaseRateChange(actor, chi.URLParam(r, "leaseID"), chi.URLParam(r, "month"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lease)
}

// ListRentInvoicesHandler GET /api/property/rent-invoices
func ListRentInvoicesHandler(w http.ResponseWriter, r *http.Request) {
	invoices, err := services.ListRentInvoices()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invoices)
}

// CreateRentInvoiceHandler POST /api/property/rent-invoices
func CreateRentInvoiceHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateRentInvoiceInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	invoice, err := services.CreateRentInvoice(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, invoice)
}

// ReceiveRentPaymentHandler POST /api/property/rent-invoices/{invoiceID}/payments
func ReceiveRentPaymentHandler(w http.ResponseWriter, r *http.Request) {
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
	invoice, err := services.ReceiveRentPayment(actor, chi.URLParam(r, "invoiceID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invoice)
}

// ListPropertyExpensesHandler GET /api/property/expenses
func ListPropertyExpensesHandler(w http.ResponseWriter, r *http.Request) {
	expenses, err := services.ListPropertyExpenses()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, expenses)
}

// CreatePropertyExpenseHandler POST /api/property/expenses
func CreatePropertyExpenseHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreatePropertyExpenseInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	expense, err := services.CreatePropertyExpense(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, expense)
}

// ListValuationsHandler GET /api/property/valuations
func ListValuationsHandler(w http.ResponseWriter, r *http.Request) {
	valuations, err := services.ListValuations()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, valuations)
}

// RecordValuationHandler POST /api/property/valuations
func RecordValuationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateValuationInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	valuation, err := services.RecordValuation(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, valuation)
}

// ListAllPropertyDocumentsHandler GET /api/property/documents
func ListAllPropertyDocumentsHandler(w http.ResponseWriter, r *http.Request) {
	documents, err := services.ListAllPropertyDocuments()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, documents)
}
