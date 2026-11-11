package handlers

// Performance — the guide's §6, which asks for a time-weighted return to
// measure the manager against the benchmark and a money-weighted return to
// show the client their own experience.
//
// Read-only: a return is derived from valuations, cash flows and benchmark
// levels that were each approved somewhere else, and there is nothing here
// to post.

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// PortfolioPerformanceHandler GET /api/portfolios/{portfolioID}/performance
//
// ?from= &to= bound the window, and ?benchmark_id= adds the comparison.
// Where the window cannot carry a return this answers with the reason
// rather than a zero — see services.BuildPortfolioPerformance.
func PortfolioPerformanceHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	performance, err := services.BuildPortfolioPerformance(services.PerformanceQuery{
		PortfolioID: chi.URLParam(r, "portfolioID"),
		From:        query.Get("from"),
		To:          query.Get("to"),
		BenchmarkID: query.Get("benchmark_id"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, performance)
}
