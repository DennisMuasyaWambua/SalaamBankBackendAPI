package handlers

import (
	"encoding/json"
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

// FixedDepositPlacementActivityHandler GET /api/orders/{orderID}/activity
func FixedDepositPlacementActivityHandler(w http.ResponseWriter, r *http.Request) {
	events, err := services.FixedDepositPlacementActivity(chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, events)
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

// OrderDetailHandler GET /api/orders/{orderID}
func OrderDetailHandler(w http.ResponseWriter, r *http.Request) {
	order, err := services.OrderDetailFor(chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// UpdateOrderHandler PATCH /api/orders/{orderID}
func UpdateOrderHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.UpdateOrderInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	order, err := services.UpdateOrder(actor, chi.URLParam(r, "orderID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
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

// ReverseRolloverHandler POST /api/orders/{orderID}/reverse-rollover
// orderID is the successor the rollover produced, not the matured leg.
func ReverseRolloverHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	if err := services.ReverseRollover(r.Context(), actor, chi.URLParam(r, "orderID")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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

// ListProfitReceivedHandler GET /api/orders/{orderID}/profit-received
//
// Every still-posted profit receipt against this one order, newest first —
// deliberately open to any signed-in user, not gated by any order or
// accounting permission: it only ever returns this one order's own receipts,
// never the ledger at large, which is what makes that safe. See
// services.ListProfitReceivedTransactions and CorrectProfitReceivedDate.
func ListProfitReceivedHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := currentUser(r); err != nil {
		writeError(w, err)
		return
	}
	rows, err := services.ListProfitReceivedTransactions(chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// PushFixedDepositProfitHandler credits a fixed deposit's profit, earned so
// far, into its portfolio's cash balance and the ledger — without closing
// the placement out. The desk's own move over an open term, not something
// that waits for maturity.
// POST /api/orders/{orderID}/push-profit
// Body: {"received_on": "2026-04-12"} to date the receipt; an empty body
// or a blank received_on means "received today".
func PushFixedDepositProfitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		ReceivedOn string `json:"received_on"`
	}
	if r.ContentLength > 0 {
		if err := decode(r, &input); err != nil {
			writeError(w, err)
			return
		}
	}

	result, err := services.PushFixedDepositProfit(actor, chi.URLParam(r, "orderID"), input.ReceivedOn)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// AccrueProfitHandler raises the income for every period of a position that
// has ended and not yet been accrued — any scheduled asset class — without
// moving cash. Receiving it is a separate step (push-profit, collect-coupon,
// record-repayment). Body: {"through": "2026-04"} to stop at a period; blank
// accrues everything ended.
// POST /api/orders/{orderID}/accrue-profit
func AccrueProfitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var body struct {
		Through string `json:"through"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, services.BadRequest("Request body is not valid JSON"))
			return
		}
	}
	result, err := services.AccrueProfit(actor, chi.URLParam(r, "orderID"), body.Through)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// SetOpeningAccruedProfitHandler seeds a historical placement's already-
// accrued profit at cutover. POST /api/orders/{orderID}/opening-accrued-profit
func SetOpeningAccruedProfitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Amount float64 `json:"amount"`
		Reason string  `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	order, err := services.SetOpeningAccruedProfit(actor, chi.URLParam(r, "orderID"), input.Amount, input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// SukukCouponScheduleHandler is one sukuk's coupon calendar — what each
// coupon date pays, and which of them have already been collected.
// GET /api/orders/{orderID}/coupon-schedule?as_of=YYYY-MM-DD
func SukukCouponScheduleHandler(w http.ResponseWriter, r *http.Request) {
	schedule, err := services.SukukCouponScheduleFor(
		chi.URLParam(r, "orderID"), r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

// CollectSukukCouponHandler collects exactly the next coupon that has
// elapsed unpushed — the desk's own move over an open sukuk, the same
// shape as a fixed deposit's push-profit.
// POST /api/orders/{orderID}/collect-coupon
// Body: {"collected_on": "2026-04-12"} to date the receipt; an empty body
// or a blank collected_on means "received today".
func CollectSukukCouponHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		CollectedOn string `json:"collected_on"`
	}
	if r.ContentLength > 0 {
		if err := decode(r, &input); err != nil {
			writeError(w, err)
			return
		}
	}

	result, err := services.CollectSukukCoupon(actor, chi.URLParam(r, "orderID"), input.CollectedOn)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// CollectAllSukukCouponsHandler pushes everything a sukuk has left
// unpushed in one go — used when a holding is closing out or catching up a
// backlog, the same use a fixed deposit's own liquidation push serves.
// POST /api/orders/{orderID}/collect-all-coupons
// Body: {"collected_on": "2026-04-12"} to date the receipt; an empty body
// or a blank collected_on means "received today".
func CollectAllSukukCouponsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		CollectedOn string `json:"collected_on"`
	}
	if r.ContentLength > 0 {
		if err := decode(r, &input); err != nil {
			writeError(w, err)
			return
		}
	}

	result, err := services.CollectAllSukukCoupons(actor, chi.URLParam(r, "orderID"), input.CollectedOn)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// PrivateFinancingScheduleHandler is one facility's repayment schedule —
// what it amortises on, and what has already been collected against it.
// GET /api/orders/{orderID}/repayment-schedule?as_of=YYYY-MM-DD
func PrivateFinancingScheduleHandler(w http.ResponseWriter, r *http.Request) {
	schedule, err := services.PrivateFinancingScheduleFor(
		chi.URLParam(r, "orderID"), r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

// RecordPrivateFinancingRepaymentHandler collects the next repayment due on
// a facility — the principal coming back and the profit earned on it.
//
// The body may state the day the money actually came in; blank is today.
// That date is what the postings carry and what the schedule is read at, so
// cash banked on the 12th and recorded on the 14th still lands on the 12th.
// POST /api/orders/{orderID}/record-repayment
func RecordPrivateFinancingRepaymentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	// An empty body is still a valid request: it means "collected today".
	var input struct {
		CollectedOn string `json:"collected_on"`
	}
	if r.ContentLength > 0 {
		if err := decode(r, &input); err != nil {
			writeError(w, err)
			return
		}
	}

	result, err := services.RecordPrivateFinancingRepayment(actor,
		chi.URLParam(r, "orderID"), input.CollectedOn)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// LiquidatePrivateFinancingHandler closes a facility out before its term
// runs — settled early by the borrower, or written off as irrecoverable.
// Which one it is must be stated: they are opposite events to the ledger.
// POST /api/orders/{orderID}/close-facility
func LiquidatePrivateFinancingHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Outcome       string `json:"outcome"`
		EffectiveDate string `json:"effective_date"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	order, err := services.LiquidatePrivateFinancing(actor, chi.URLParam(r, "orderID"),
		input.Outcome, input.EffectiveDate)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// UpdatePrivateFinancingSplitHandler changes how a facility divides its
// profit between the client and the manager, for repayments not yet
// collected.
// PATCH /api/orders/{orderID}/profit-split
func UpdatePrivateFinancingSplitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		ClientSharePct *float64 `json:"client_share_pct"`
		// The month the new split applies from, as YYYY-MM. Blank is the
		// current month — the ordinary case, a change agreed now.
		EffectiveFrom string `json:"effective_from"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.ClientSharePct == nil {
		writeError(w, services.BadRequest("client_share_pct is required"))
		return
	}

	order, err := services.UpdatePrivateFinancingSplit(actor, chi.URLParam(r, "orderID"),
		*input.ClientSharePct, input.EffectiveFrom)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// AddFixedDepositRateChangeHandler POST /api/orders/{orderID}/rate-changes
func AddFixedDepositRateChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		RatePct       *float64 `json:"rate_pct"`
		EffectiveFrom string   `json:"effective_from"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.RatePct == nil {
		writeError(w, services.BadRequest("rate_pct is required"))
		return
	}

	order, err := services.AddFixedDepositRateChange(actor, chi.URLParam(r, "orderID"),
		input.EffectiveFrom, *input.RatePct)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// RemoveFixedDepositRateChangeHandler DELETE /api/orders/{orderID}/rate-changes/{month}
func RemoveFixedDepositRateChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	order, err := services.RemoveFixedDepositRateChange(actor, chi.URLParam(r, "orderID"), chi.URLParam(r, "month"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// CorrectFixedDepositRateHandler PATCH /api/orders/{orderID}/fixed-deposit-rate
func CorrectFixedDepositRateHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		RatePct *float64 `json:"rate_pct"`
		Reason  string   `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.RatePct == nil {
		writeError(w, services.BadRequest("rate_pct is required"))
		return
	}

	order, err := services.CorrectFixedDepositRate(actor, chi.URLParam(r, "orderID"), *input.RatePct, input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// CorrectSukukRateHandler PATCH /api/orders/{orderID}/sukuk-rate
func CorrectSukukRateHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		RatePct *float64 `json:"rate_pct"`
		Reason  string   `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.RatePct == nil {
		writeError(w, services.BadRequest("rate_pct is required"))
		return
	}

	order, err := services.CorrectSukukRate(actor, chi.URLParam(r, "orderID"), *input.RatePct, input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// CorrectPrivateFinancingRateHandler PATCH /api/orders/{orderID}/private-financing-rate
func CorrectPrivateFinancingRateHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		RatePct *float64 `json:"rate_pct"`
		Reason  string   `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.RatePct == nil {
		writeError(w, services.BadRequest("rate_pct is required"))
		return
	}

	order, err := services.CorrectPrivateFinancingRate(actor, chi.URLParam(r, "orderID"), *input.RatePct, input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// AddFixedDepositShareChangeHandler POST /api/orders/{orderID}/share-changes
func AddFixedDepositShareChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		ClientSharePct *float64 `json:"client_share_pct"`
		EffectiveFrom  string   `json:"effective_from"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.ClientSharePct == nil {
		writeError(w, services.BadRequest("client_share_pct is required"))
		return
	}

	order, err := services.AddFixedDepositShareChange(actor, chi.URLParam(r, "orderID"),
		input.EffectiveFrom, *input.ClientSharePct)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// RemoveFixedDepositShareChangeHandler DELETE /api/orders/{orderID}/share-changes/{month}
func RemoveFixedDepositShareChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	order, err := services.RemoveFixedDepositShareChange(actor, chi.URLParam(r, "orderID"), chi.URLParam(r, "month"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// AddSukukShareChangeHandler POST /api/orders/{orderID}/sukuk-share-changes
func AddSukukShareChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		ClientSharePct *float64 `json:"client_share_pct"`
		EffectiveFrom  string   `json:"effective_from"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if input.ClientSharePct == nil {
		writeError(w, services.BadRequest("client_share_pct is required"))
		return
	}

	order, err := services.AddSukukShareChange(actor, chi.URLParam(r, "orderID"),
		input.EffectiveFrom, *input.ClientSharePct)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

// RemoveSukukShareChangeHandler DELETE /api/orders/{orderID}/sukuk-share-changes/{month}
func RemoveSukukShareChangeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	order, err := services.RemoveSukukShareChange(actor, chi.URLParam(r, "orderID"), chi.URLParam(r, "month"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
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
