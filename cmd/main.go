package main

import (
	"fmt"
	"fundmanagementbackend/internal/auth"
	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/routes"
	"fundmanagementbackend/internal/services"
	"fundmanagementbackend/internal/storage"
	"log/slog"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"go.uber.org/zap"
)

// bootGate is what the server listens behind from the moment the process
// binds its port until the migration and seed chain below has actually
// finished. A platform like Render assigns the port this process listens on
// and judges the deploy healthy the moment something answers on it — not
// once every route is registered — so a slow migration pass against a
// high-latency database (a pooled connection to a managed Postgres
// instance, say, every round trip costing what a local one does not) must
// never be what that health check is timed against. Binding the port first
// and answering every request with a plain 503 until boot finishes
// decouples the two: the deploy is marked healthy right away, and a request
// that arrives in that brief window gets a clean, honest answer instead of
// a hung connection or a reset one.
type bootGate struct {
	ready atomic.Pointer[http.Handler]
}

func (g *bootGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := g.ready.Load(); h != nil {
		(*h).ServeHTTP(w, r)
		return
	}
	w.Header().Set("Retry-After", "5")
	http.Error(w, "Starting up — try again shortly", http.StatusServiceUnavailable)
}

func loggingMiddleware(logger *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

			start := time.Now()

			next.ServeHTTP(w, r)

			duration := time.Since(start)

			logger.Info("HTTP request",
				zap.String("method", r.Method),
				zap.String("path", r.URL.Path),
				zap.String("remote_ip", r.RemoteAddr),
				zap.Duration("duration", duration),
			)
		})
	}
}

func main() {

	services.LoadConfiguration()

	// Refuse to serve without a signing key rather than failing on first login.
	if err := auth.CheckConfiguration(); err != nil {
		slog.Error("Authentication is not configured", "error", err)
		return
	}
	// Likewise a malformed sender address, rather than on the first reset request.
	if err := mail.CheckConfiguration(); err != nil {
		slog.Error("Outbound mail is not configured correctly", "error", err)
		return
	}

	// creating logger
	logger, err := zap.NewProduction()
	if err != nil {
		slog.Error("Failed to create logger", "error", err)
		return
	}
	defer logger.Sync()

	// Bound and listening before anything below runs — see bootGate's own
	// comment for why. Render (and most other platforms-as-a-service)
	// assign the port to listen on through this env var and health-check
	// that one specifically; local development sets nothing, so 8080 stays
	// the default there.
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	gate := &bootGate{}
	go func() {
		slog.Info("Listening", "port", port)
		if err := http.ListenAndServe(":"+port, gate); err != nil {
			slog.Error("Server stopped", "error", err)
		}
	}()

	// flushes buffer, if any
	services.ConnectToDatabase()
	services.SynchronizeDatabase()
	services.SeedRolesAndUser()
	services.SeedPermissions()
	// The Board's risk appetite limits and the firm's investment universe,
	// seeded on a fresh install and thereafter maintained through the UI.
	services.EnsureRiskAppetiteSeeded()
	// Catches up a deployment seeded before the CMA capital-adequacy limits
	// existed.
	services.EnsureCMALimitsBackfilled()
	services.EnsureAssetClassesSeeded()
	// Catches up a deployment seeded before the class was renamed.
	services.RenameCashAssetClass()
	// Catches up a deployment seeded before Private Credit existed.
	services.EnsureAssetClassesBackfilled()
	// Folds a class created under the old "Private Financing" name into
	// Private Credit, on a deployment that ended up carrying both — two
	// lines in the universe for one asset class, with the book split
	// between them. Must run after the backfill above, which is what
	// guarantees the surviving class exists.
	services.ConsolidatePrivateCreditAssetClass()
	// Retires Equity and Unit trusts from the universe, on a deployment that
	// seeded them before the firm dropped both classes — skipped for either
	// one a portfolio allocation or fund holding still references.
	services.DeactivateRetiredAssetClasses()
	// The customer AML/CFT/CPF risk grid, laid down from the firm's
	// assessment template and thereafter retuned by the risk desk.
	services.EnsureAmlRiskFactorsSeeded()
	// Replaces the single-country placeholder with the firm's own country
	// risk table, on a deployment that seeded the grid before that table
	// existed. A no-op once the risk desk has built either factor out.
	services.BackfillCountryRiskRules()
	// Catches up any client already past capture whose assessment was never
	// computed — the grid above has to exist first.
	services.BackfillMissingAmlAssessments()
	// Clears any account left over from the system's old, flat chart that
	// would otherwise block the firm's own chart from seeding a Class or
	// Group at the same code — only ever one with no history behind it.
	services.ClearSupersededLegacyChartOfAccounts()
	// The firm's own chart of accounts, laid down from its Chart of Accounts
	// workbook and thereafter retuned through the Chart of Accounts screen.
	services.EnsureChartOfAccountsSeeded()
	// Marks the sub-ledger accounts client onboarding requires a holding
	// reference against, on a deployment whose chart was seeded before
	// NeedsHolding existed.
	services.EnsureNeedsHoldingBackfilled()
	// Before the profit monitor starts below: a cutover order must have its
	// cursor seeded first, or its pre-cutover months would be accrued again.
	services.BackfillCutoverOrders()
	// Relabels the two custody fee accounts on a deployment seeded before
	// excise duty and VAT were dropped from the fixed deposit schedule — a
	// no-op everywhere else. Has to run after the seed above, which is what
	// creates the accounts on a deployment with neither yet.
	services.RenameCustodyFeeAccountsOffVATAndExcise()
	// Carries any history posted before the firm's chart existed onto its
	// real accounts — which frees the codes it was posted under (1000,
	// 1100), so the seed runs once more to lay the firm's own Class/Group
	// definitions down at those same codes in this same boot, rather than
	// leaving them missing until a second restart.
	services.MigrateLegacyFlatChartOfAccounts()
	services.EnsureChartOfAccountsSeeded()

	// The document store is opened now so an unwritable directory stops the
	// boot rather than the first upload.
	documents, err := storage.New()
	if err != nil {
		slog.Error("Document store is not usable", "error", err)
		return
	}
	services.Documents = documents
	// KYC monitoring: score every client's file daily and alert the account
	// officer to documents missing, expiring or expired.
	services.StartKycMonitor(24 * time.Hour)
	services.StartGovernanceMonitor(24 * time.Hour)
	// Rebuilds the position cache and then proves it against the ledger.
	// Hourly rather than daily: a late capture dated to yesterday changes a
	// figure the cache already holds, and the verification is what notices.
	services.StartPositionMonitor(time.Hour)
	// A fixed deposit rolled over or pushed monthly by hand already earns
	// its profit as it goes; one placed for a year and left to run earns
	// nothing the books recognise until somebody remembers to push it. This
	// catches every open placement up, one month at a time, without that.
	services.StartFixedDepositProfitMonitor(24 * time.Hour)
	// The chart of accounts is no longer pre-seeded: each deployment defines
	// its own ledger accounts through the Chart of Accounts screen. The posting
	// engine still addresses accounts by code, so nothing posts until the codes
	// it needs exist — CreateLedgerAccount is the way in.
	services.EnsureBootstrapAdmin()

	router := chi.NewRouter()
	router.Use(loggingMiddleware(logger))

	router.Get("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "Hello, World!")
		slog.Info("Received request", "method", r.Method, "path", r.URL.Path)
	})
	routes.RegisterRoutes(router)

	// Everything above has finished — the gate now answers every request the
	// same way it would have all along without it.
	var handler http.Handler = router
	gate.ready.Store(&handler)
	slog.Info("Ready to serve")

	select {}
}
