package handlers

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Asset classes ---- */

// ListAssetClassesHandler GET /api/asset-classes?include_inactive=
func ListAssetClassesHandler(w http.ResponseWriter, r *http.Request) {
	includeInactive, _ := strconv.ParseBool(r.URL.Query().Get("include_inactive"))
	classes, err := services.ListAssetClassesWithAmounts(includeInactive)
	if err != nil {
		writeError(w, err)
		return
	}
	feasibility, err := services.UniverseFeasibility()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"asset_classes": classes,
		"feasibility":   feasibility,
		// The universe's own segments that are not classes on the register —
		// Cash Control today. Returned here so whatever renders the universe
		// lists them from the one response the classes come from rather than
		// keeping a hardcoded copy that eventually drifts from it. See
		// services.UniverseSegments for why these cannot simply be seeded as
		// asset classes.
		"segments": services.UniverseSegments(),
	})
}

// SaveAssetClassHandler POST /api/asset-classes and PATCH /api/asset-classes/{classID}
func SaveAssetClassHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.AssetClassInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	class, err := services.SaveAssetClass(actor, chi.URLParam(r, "classID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	status := http.StatusOK
	if chi.URLParam(r, "classID") == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, class)
}

/* ---- Investment Policy Statement ---- */

// ListIPSHandler GET /api/ips?scope=&portfolio_id=
func ListIPSHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.ListIPS(r.URL.Query().Get("scope"),
		r.URL.Query().Get("portfolio_id"), r.URL.Query().Get("fund_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// GetIPSHandler GET /api/ips/{ipsID}
func GetIPSHandler(w http.ResponseWriter, r *http.Request) {
	ips, err := services.GetIPS(chi.URLParam(r, "ipsID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ips)
}

// UploadIPSHandler POST /api/ips — multipart with the policy document.
func UploadIPSHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	upload, file, ok := readUpload(w, r)
	if !ok {
		return
	}
	defer file.Close()

	ips, err := services.UploadIPS(r.Context(), actor, services.UploadIPSInput{
		Scope:         r.FormValue("scope"),
		PortfolioID:   r.FormValue("portfolio_id"),
		FundID:        r.FormValue("fund_id"),
		Title:         r.FormValue("title"),
		ChangeSummary: r.FormValue("change_summary"),
	}, upload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ips)
}

// SetIPSRulesHandler PUT /api/ips/{ipsID}/rules
func SetIPSRulesHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Rules []services.IPSRuleInput `json:"rules"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	ips, err := services.SetIPSRules(actor, chi.URLParam(r, "ipsID"), input.Rules)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ips)
}

// PublishIPSHandler POST /api/ips/{ipsID}/publish
func PublishIPSHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.PublishIPSInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	ips, err := services.PublishIPS(actor, chi.URLParam(r, "ipsID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ips)
}

// PreviewIPSHandler GET /api/ips/{ipsID}/preview — inline for a PDF.
func PreviewIPSHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenIPSDocument(r.Context(), chi.URLParam(r, "ipsID"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !previewable(document.ContentType) {
		sendDocument(w, document, reader)
		return
	}
	sendDocumentInline(w, document, reader)
}

// DownloadIPSHandler GET /api/ips/{ipsID}/download
func DownloadIPSHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenIPSDocument(r.Context(), chi.URLParam(r, "ipsID"))
	if err != nil {
		writeError(w, err)
		return
	}
	sendDocument(w, document, reader)
}

/* ---- Funds ---- */

// ListFundsHandler GET /api/funds?status=&type=
func ListFundsHandler(w http.ResponseWriter, r *http.Request) {
	funds, err := services.ListFunds(r.URL.Query().Get("status"), r.URL.Query().Get("type"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, funds)
}

// CreateFundHandler POST /api/funds
func CreateFundHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.FundInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	fund, err := services.CreateFund(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, fund)
}

// GetFundHandler GET /api/funds/{fundID}
func GetFundHandler(w http.ResponseWriter, r *http.Request) {
	fund, err := services.GetFund(chi.URLParam(r, "fundID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fund)
}

// UpdateFundHandler PATCH /api/funds/{fundID}
func UpdateFundHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.FundInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	fund, err := services.UpdateFund(actor, chi.URLParam(r, "fundID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fund)
}

// AdmitClientHandler POST /api/funds/{fundID}/clients
func AdmitClientHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.AdmitClientInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	participation, err := services.AdmitClientToFund(actor, chi.URLParam(r, "fundID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, participation)
}

// ExitFundHandler DELETE /api/funds/{fundID}/clients/{participationID}
func ExitFundHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	err = services.ExitFundParticipation(actor, chi.URLParam(r, "fundID"),
		chi.URLParam(r, "participationID"), r.URL.Query().Get("exited_on"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// SetFundAssetClassesHandler PUT /api/funds/{fundID}/asset-classes
func SetFundAssetClassesHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Lines []services.FundClassInput `json:"lines"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	fund, err := services.SetFundAssetClasses(actor, chi.URLParam(r, "fundID"), input.Lines)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fund)
}

/* ---- Valuations and holdings ---- */

// ListValuationsHandler GET /api/funds/{fundID}/valuations
func ListFundValuationsHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.ListFundValuations(chi.URLParam(r, "fundID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// StartValuationHandler POST /api/funds/{fundID}/valuations
func StartValuationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		ValuationDate string `json:"valuation_date"`
		// Seed the draft with what the fund already holds, so adding a security
		// adds to the position rather than restating it.
		CarryForward bool `json:"carry_forward"`
	}
	decode(r, &input)

	valuation, err := services.StartValuation(actor, chi.URLParam(r, "fundID"),
		input.ValuationDate, input.CarryForward)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, valuation)
}

// AddHoldingHandler POST /api/funds/{fundID}/valuations/{valuationID}/holdings
func AddHoldingHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.HoldingInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	holding, err := services.AddHolding(actor, chi.URLParam(r, "fundID"), chi.URLParam(r, "valuationID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, holding)
}

// AddHoldingsHandler POST /api/funds/{fundID}/valuations/{valuationID}/holdings/bulk
// — a keyed statement, every line in one pass. One refused line writes none of
// them, and the answer names each line that was refused.
func AddHoldingsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Lines []services.HoldingInput `json:"lines"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	summary, err := services.AddHoldings(actor, chi.URLParam(r, "fundID"),
		chi.URLParam(r, "valuationID"), input.Lines)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, summary)
}

// DeleteHoldingHandler DELETE /api/funds/{fundID}/valuations/{valuationID}/holdings/{holdingID}
func DeleteHoldingHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	err = services.DeleteHolding(actor, chi.URLParam(r, "fundID"),
		chi.URLParam(r, "valuationID"), chi.URLParam(r, "holdingID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// ImportHoldingsHandler POST /api/funds/{fundID}/valuations/{valuationID}/holdings/import
func ImportHoldingsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	upload, file, ok := readUpload(w, r)
	if !ok {
		return
	}
	defer file.Close()

	dryRun, _ := strconv.ParseBool(r.FormValue("dry_run"))
	summary, err := services.ImportHoldings(actor, chi.URLParam(r, "fundID"),
		chi.URLParam(r, "valuationID"), upload.Content, dryRun)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

// FinaliseValuationHandler POST /api/funds/{fundID}/valuations/{valuationID}/finalise
func FinaliseValuationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		UnsettledCreationsLiquidations float64 `json:"unsettled_creations_liquidations"`
	}
	decode(r, &input)

	report, err := services.FinaliseValuation(actor, chi.URLParam(r, "fundID"),
		chi.URLParam(r, "valuationID"), input.UnsettledCreationsLiquidations)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// FundHoldingsHandler GET /api/funds/{fundID}/holdings?valuation_date=
func FundHoldingsHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.FundHoldings(chi.URLParam(r, "fundID"), r.URL.Query().Get("valuation_date"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// FundUnitHoldersHandler GET /api/funds/{fundID}/unit-holders?from=&as_of=
// is the fund divided among the people who own it: units held, what a unit is
// worth at the last valuation, and each holder's share of what the fund
// earned. A from date has joins and exits inside that window flagged.
func FundUnitHoldersHandler(w http.ResponseWriter, r *http.Request) {
	statement, err := services.FundUnitHolderStatementFor(chi.URLParam(r, "fundID"),
		r.URL.Query().Get("from"), r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statement)
}

// FundHoldingsCSVHandler GET /api/funds/{fundID}/holdings.csv — the report in
// the columns the custodian extract uses, with profit-rate wording.
func FundHoldingsCSVHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.FundHoldings(chi.URLParam(r, "fundID"), r.URL.Query().Get("valuation_date"))
	if err != nil {
		writeError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="holdings-%s-%s.csv"`,
		strings.ToLower(report.FundCode), report.ValuationDate))
	w.Header().Set("X-Content-Type-Options", "nosniff")

	out := csv.NewWriter(w)
	defer out.Flush()
	out.Write(holdingsCSVColumns)

	number := func(value float64) string { return strconv.FormatFloat(value, 'f', 2, 64) }
	for _, region := range report.Regions {
		for _, class := range region.Classes {
			for _, holding := range class.Holdings {
				maturity := ""
				if holding.MaturityDate != nil {
					maturity = *holding.MaturityDate
				}
				out.Write([]string{
					holding.ClientName, holding.SecurityCode, holding.SecurityName, maturity,
					strconv.FormatFloat(holding.ProfitRatePct, 'f', 2, 64),
					strconv.FormatFloat(holding.Holding, 'f', 2, 64),
					strconv.FormatFloat(holding.MarketPrice, 'f', 4, 64),
					number(holding.MarketValue), number(holding.BookValue),
					number(holding.AccruedProfit),
					strconv.FormatFloat(holding.AverageCost, 'f', 4, 64),
					holding.Region, holding.Currency,
					strconv.FormatFloat(holding.ExchangeRate, 'f', 4, 64),
					strconv.FormatFloat(holding.PctOfMarketValue, 'f', 2, 64) + "%",
					statedShareText(holding.StatedPctOfMarketValue),
					strconv.FormatFloat(holding.PctByClass, 'f', 2, 64) + "%",
					holding.InstrumentType, holding.AssetClassName, holding.Counterparty,
				})
			}
			out.Write(totalRow("Total for class — "+class.AssetClassName,
				class.MarketValue, class.BookValue, class.AccruedProfit, class.PctOfTotal, "100.00%"))
		}
		out.Write(totalRow("Total for "+titleWord(region.Region),
			region.MarketValue, region.BookValue, region.AccruedProfit, region.PctOfTotal, ""))
	}
	out.Write(totalRow("Total for "+report.FundName, report.TotalMarketValue,
		report.TotalBookValue, report.TotalAccruedProfit, 100, ""))
	out.Write(totalRow("Unsettled Creations & Liquidations",
		report.UnsettledCreationsLiquidations, 0, 0, 0, ""))
	out.Write(totalRow("TOTAL ASSETS", report.TotalAssets, 0, 0, 0, ""))
}

// holdingsCSVColumns is the flat feed's own header. It is deliberately not
// the workbook's column list: the CSV carries the region as a column where
// the workbook carries it as a group heading, so a subtotal row sized from
// the wrong list comes out ragged.
var holdingsCSVColumns = []string{
	"Client", "Security Code", "Security Name", "Maturity Date", "Profit Rate %",
	"Holding", "Market Price", "Market Value", "Book Value", "Accrued Profit", "Average Cost",
	"Region", "Currency", "Exch Rate", "% Mkt Val", "% Mkt Val (stated)",
	"% of Mkt Val by Class", "Instrument Type", "Asset Class", "Counterparty",
}

// Where a subtotal's figures sit in that header.
const (
	csvLabelColumn   = 0
	csvMarketColumn  = 7
	csvBookColumn    = 8
	csvAccruedColumn = 9
	csvPctOfTotalCol = 14
	csvPctByClassCol = 16
)

// totalRow lays a subtotal under the right columns of the header, so the
// money lines up with the holdings above it.
func totalRow(label string, market, bookValue, accrued, pctOfTotal float64, byClass string) []string {
	row := make([]string, len(holdingsCSVColumns))
	row[csvLabelColumn] = label
	blank := func(value float64) string {
		if value == 0 {
			return ""
		}
		return strconv.FormatFloat(value, 'f', 2, 64)
	}
	row[csvMarketColumn] = strconv.FormatFloat(market, 'f', 2, 64)
	row[csvBookColumn] = blank(bookValue)
	row[csvAccruedColumn] = blank(accrued)
	if pctOfTotal != 0 {
		row[csvPctOfTotalCol] = strconv.FormatFloat(pctOfTotal, 'f', 2, 64) + "%"
	}
	row[csvPctByClassCol] = byClass
	return row
}

// statedShareText is the share the statement printed, blank where it did not.
func statedShareText(pct *float64) string {
	if pct == nil {
		return ""
	}
	return strconv.FormatFloat(*pct, 'f', 2, 64) + "%"
}
