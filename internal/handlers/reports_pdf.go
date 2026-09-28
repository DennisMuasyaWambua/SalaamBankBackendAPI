package handlers

import (
	"net/http"
	"time"

	"fundmanagementbackend/internal/services"
	"fundmanagementbackend/internal/services/pdf"
)

// PortfolioStatementPDFHandler streams the portfolio statement as a real PDF,
// built server-side, instead of the browser screenshotting the report page.
// GET /api/reports/portfolios/pdf
func PortfolioStatementPDFHandler(w http.ResponseWriter, r *http.Request) {
	user, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	// "" lists every portfolio, same as ListPortfoliosHandler does for an
	// unfiltered call. Pass a client ID here instead if this statement is
	// meant to be scoped to one client's portfolios.
	portfolios, err := services.ListPortfolios("")
	if err != nil {
		writeError(w, err)
		return
	}

	rows := make([]pdf.PortfolioRow, 0, len(portfolios))
	for _, p := range portfolios {
		rows = append(rows, pdf.PortfolioRow{
			Name:       p.Name,
			ClientName: p.ClientName,
			Mandate:    p.MandateType,
			Status:     p.Status,
			Placed:     p.PlacementAmount,
			AUM:        p.AUM,
			Custodian:  p.Custodian,
		})
	}

	// TODO: wire the real asset-allocation source. I don't yet have the
	// service function that returns the Sukuk/Unit trusts/Wakala fixed
	// deposits percentages shown on the reports page — paste it and I'll
	// replace this stub with the real call.
	slices := []pdf.AllocationSlice{}

	bytes, err := pdf.BuildPortfolioStatementPDF(pdf.StatementData{
		ClientName:  user.Name,
		GeneratedAt: time.Now(),
		Portfolios:  rows,
		Allocation:  slices,
	})
	if err != nil {
		writeMessage(w, http.StatusInternalServerError, "Could not build the statement")
		return
	}

	filename := "portfolio-statement-" + time.Now().Format("2006-01-02") + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	w.Write(bytes)
}
