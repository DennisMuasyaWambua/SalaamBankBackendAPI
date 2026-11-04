package handlers

// The price master — Sprint 5 of docs/PHASE_3_4_SPEC.md. Binding and
// serialising only: what a price may be, how old it may get and who may set
// one by hand all live in services/prices.go.

import (
	"net/http"
	"strings"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Prices ------------------------------------------------------------ */

// IngestPricesHandler POST /api/prices
//
// Takes one price or a feed load. A bulk load reports per row rather than
// failing wholesale, so the response is 200 with the outcomes in it even when
// some rows were rejected — one bad line in a feed file should not reject the
// other nine hundred.
func IngestPricesHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var payload struct {
		services.PriceInput
		Prices []services.PriceInput `json:"prices"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	inputs := payload.Prices
	if len(inputs) == 0 {
		inputs = []services.PriceInput{payload.PriceInput}
	}

	report, err := services.IngestPrices(actor, inputs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ListPricesHandler GET /api/securities/{securityID}/prices
//
// The whole chain, superseded rows included: what was corrected and when is
// the point of keeping them.
func ListPricesHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	prices, err := services.ListPrices(chi.URLParam(r, "securityID"),
		query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prices)
}

// PriceAsAtHandler GET /api/securities/{securityID}/price?as_of=&type=
//
// The figure a valuation would use, with its age and whether that is within
// the window for its asset class.
func PriceAsAtHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	price, err := services.PriceAsAt(chi.URLParam(r, "securityID"),
		query.Get("as_of"), query.Get("type"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, price)
}

// PriceExceptionsHandler GET /api/prices/exceptions?as_of=
//
// The morning report: every holding the book cannot value on an acceptable
// price. What the day close gates on.
func PriceExceptionsHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.PriceExceptions(r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

/* ---- Feeds ------------------------------------------------------------- */

// ListPriceFeedLayoutsHandler GET /api/prices/feed-layouts
//
// What a file can be loaded as, so a client does not hard-code the layouts.
func ListPriceFeedLayoutsHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, services.ListPriceFeedLayouts())
}

// LoadPriceFeedHandler POST /api/prices/feed
//
// Loads a delimited file. Parsing is all-or-nothing — a file whose columns
// have moved is rejected whole rather than half-loaded — and ingesting is per
// row, so the response carries the outcome of each.
//
// ?preview=true parses and reports without storing anything, which is how a
// loader checks a file before committing it.
func LoadPriceFeedHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.FeedLoadInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	if strings.EqualFold(r.URL.Query().Get("preview"), "true") {
		prices, err := services.ParsePriceFeed(input)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"rows": len(prices), "prices": prices,
		})
		return
	}

	report, err := services.LoadPriceFeed(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

/* ---- Staleness rules --------------------------------------------------- */

// ListStalenessRulesHandler GET /api/prices/staleness-rules
func ListStalenessRulesHandler(w http.ResponseWriter, r *http.Request) {
	rules, err := services.ListStalenessRules()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

// SetStalenessRuleHandler PUT /api/prices/staleness-rules/{assetClass}
func SetStalenessRuleHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input models.PriceStalenessRule
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	// The path names the class; the body only carries the window.
	input.AssetClassCode = chi.URLParam(r, "assetClass")

	rule, err := services.SetStalenessRule(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

/* ---- Overrides --------------------------------------------------------- */

// ListPriceOverridesHandler GET /api/prices/overrides?state=
func ListPriceOverridesHandler(w http.ResponseWriter, r *http.Request) {
	requests, err := services.ListPriceOverrides(r.URL.Query().Get("state"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, requests)
}

// RequestPriceOverrideHandler POST /api/prices/overrides
//
// 201 and nothing is priced: the request is a record of somebody asking, and
// the price only moves when a second person agrees.
func RequestPriceOverrideHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.RequestPriceOverrideInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	request, err := services.RequestPriceOverride(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, request)
}

// ApprovePriceOverrideHandler POST /api/prices/overrides/{requestID}/approve
//
// Returns the price the approval created, not the request: the caller's next
// question is what the book will now value on.
func ApprovePriceOverrideHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Note string `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	price, err := services.ApprovePriceOverride(actor,
		chi.URLParam(r, "requestID"), input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, price)
}

// RejectPriceOverrideHandler POST /api/prices/overrides/{requestID}/reject
func RejectPriceOverrideHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Note string `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	request, err := services.RejectPriceOverride(actor,
		chi.URLParam(r, "requestID"), input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, request)
}

/* ---- Benchmarks -------------------------------------------------------- */

// ListBenchmarksHandler GET /api/benchmarks?include_inactive=true
func ListBenchmarksHandler(w http.ResponseWriter, r *http.Request) {
	includeInactive := strings.EqualFold(r.URL.Query().Get("include_inactive"), "true")
	benchmarks, err := services.ListBenchmarks(includeInactive)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, benchmarks)
}

// CreateBenchmarkHandler POST /api/benchmarks
func CreateBenchmarkHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.BenchmarkInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	benchmark, err := services.CreateBenchmark(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, benchmark)
}

// DeactivateBenchmarkHandler DELETE /api/benchmarks/{benchmarkID}
//
// Retires the index; the levels already captured are kept, because they still
// explain a comparison made last year.
func DeactivateBenchmarkHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	if err := services.DeactivateBenchmark(actor, chi.URLParam(r, "benchmarkID")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "retired"})
}

// ListBenchmarkLevelsHandler GET /api/benchmarks/{benchmarkID}/levels
func ListBenchmarkLevelsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	levels, err := services.ListBenchmarkLevels(chi.URLParam(r, "benchmarkID"),
		query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, levels)
}

// IngestBenchmarkLevelsHandler POST /api/benchmarks/{benchmarkID}/levels
func IngestBenchmarkLevelsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var payload struct {
		services.BenchmarkLevelInput
		Levels []services.BenchmarkLevelInput `json:"levels"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	inputs := payload.Levels
	if len(inputs) == 0 {
		inputs = []services.BenchmarkLevelInput{payload.BenchmarkLevelInput}
	}

	written, err := services.IngestBenchmarkLevels(actor,
		chi.URLParam(r, "benchmarkID"), inputs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"levels": written})
}
