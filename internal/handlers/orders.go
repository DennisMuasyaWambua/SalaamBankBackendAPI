package handlers

import (
	"net/http"
	"strings"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListOrdersHandler GET /api/orders?status=
func ListOrdersHandler(w http.ResponseWriter, r *http.Request) {
	orders, err := services.ListOrders(r.URL.Query().Get("status"), r.URL.Query().Get("asset_class"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orders)
}

// OrderCaptureSpecsHandler GET /api/orders/capture-spec — how each asset
// class is captured, which is what the one capture form renders itself from.
func OrderCaptureSpecsHandler(w http.ResponseWriter, r *http.Request) {
	specs, err := services.ListOrderCaptureSpecs()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, specs)
}

// CreateOrderHandler raises an order and opens its approval.
// POST /api/orders
func CreateOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CreateOrderInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	order, err := services.CreateOrder(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, order)
}

// CheckOrderHandler POST /api/orders/{orderID}/check
func CheckOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	approval, err := services.CheckOrder(actor, chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, approval)
}

// ApproveOrderHandler POST /api/orders/{orderID}/approve
func ApproveOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	approval, err := services.ApproveOrder(actor, chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, approval)
}

// RejectOrderHandler POST /api/orders/{orderID}/reject
func RejectOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	approval, err := services.RejectOrder(actor, chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, approval)
}

// RolloverOrderHandler POST /api/orders/{orderID}/rollover
func RolloverOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.RolloverInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	successor, err := services.RolloverOrder(actor, chi.URLParam(r, "orderID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, successor)
}

// LiquidateOrderHandler POST /api/orders/{orderID}/liquidate
func LiquidateOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		EffectiveDate string `json:"effective_date"`
	}
	// The effective date is optional — a bare liquidation dates itself today.
	if r.ContentLength > 0 {
		if err := decode(r, &input); err != nil {
			writeError(w, err)
			return
		}
	}

	order, err := services.LiquidateOrder(actor, chi.URLParam(r, "orderID"), input.EffectiveDate)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// PushFixedDepositProfitHandler credits a fixed deposit's profit, earned so
// far, into its portfolio's cash balance and the ledger — without closing
// the placement out. The desk's own move over an open term, not something
// that waits for maturity.
// POST /api/orders/{orderID}/push-profit
func PushFixedDepositProfitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	result, err := services.PushFixedDepositProfit(actor, chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// DeleteOrderHandler DELETE /api/orders/{orderID}
func DeleteOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.DeleteOrder(r.Context(), actor, chi.URLParam(r, "orderID")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// AccrueFixedDepositProfitHandler recognises one month of a placement's
// profit — what it earned and everything carved out of it — before any cash
// moves. Safe to call again on a month already accrued.
// POST /api/orders/{orderID}/accrue  {"period":"2026-01"}
func AccrueFixedDepositProfitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Period string `json:"period"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	result, err := services.AccrueFixedDepositProfit(actor, chi.URLParam(r, "orderID"), input.Period)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// SukukOrderDetailHandler GET /api/orders/{orderID}/sukuk — the pricing
// breakdown behind one sukuk order: clean/dirty split, accrued profit, and
// the coupon profile going forward.
func SukukOrderDetailHandler(w http.ResponseWriter, r *http.Request) {
	detail, err := services.GetSukukOrderDetail(chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// AssetClassSummaryHandler GET /api/orders/asset-class-summary?class=Fixed+Deposit
func AssetClassSummaryHandler(w http.ResponseWriter, r *http.Request) {
	class := strings.TrimSpace(r.URL.Query().Get("class"))
	if class == "" {
		writeError(w, services.BadRequest("class is required"))
		return
	}

	summary, err := services.AssetClassPlacements(class)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

// ListApprovalsHandler GET /api/approvals?include_decided=true
func ListApprovalsHandler(w http.ResponseWriter, r *http.Request) {
	includeDecided := strings.EqualFold(r.URL.Query().Get("include_decided"), "true")

	approvals, err := services.ListApprovals(includeDecided)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, approvals)
}

// FixedDepositProfitScheduleHandler is one placement's month-by-month profit
// schedule.
// GET /api/orders/{orderID}/profit-schedule?as_of=YYYY-MM-DD
func FixedDepositProfitScheduleHandler(w http.ResponseWriter, r *http.Request) {
	schedule, err := services.FixedDepositProfitScheduleFor(
		chi.URLParam(r, "orderID"), r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

// ClientFixedDepositScheduleHandler is every fixed deposit one client holds,
// each with its own schedule and the months combined in shillings. Without a
// client the whole book answers, which is what the asset-class screen shows
// before a client is picked.
// GET /api/orders/fixed-deposit-schedule?client_id=&as_of=
func ClientFixedDepositScheduleHandler(w http.ResponseWriter, r *http.Request) {
	schedule, err := services.ClientFixedDepositProfitSchedule(
		r.URL.Query().Get("client_id"), r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}
