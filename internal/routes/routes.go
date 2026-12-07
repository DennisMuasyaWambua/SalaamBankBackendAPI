// Package routes wires the HTTP surface. Every route below the /auth group
// requires a bearer token, and each one names the permission its caller's role
// must grant.
package routes

import (
	"fundmanagementbackend/internal/auth"
	"fundmanagementbackend/internal/docs"
	"fundmanagementbackend/internal/handlers"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

func RegisterRoutes(r *chi.Mux) {
	// API documentation, off in production.
	if docs.Enabled() {
		r.Get("/docs", docs.UIHandler)																									
		r.Get(docs.SpecPath, docs.SpecHandler)
	}

	r.Route("/api", func(r chi.Router) {
		registerAuthRoutes(r)
		registerDashboardRoutes(r)
		registerClientRoutes(r)
		registerKycRoutes(r)
		registerRiskRoutes(r)
		registerFundRoutes(r)
		registerPortfolioRoutes(r)
		registerCustodianRoutes(r)
		registerOrderRoutes(r)
		registerSpecialFundRoutes(r)
		registerPropertyRoutes(r)
		registerOperationsRoutes(r)
		registerAccountingRoutes(r)
		registerClientCutoverRoutes(r)
		registerNotificationRoutes(r)
		registerFXRoutes(r)
		registerSearchRoutes(r)
		registerAuditRoutes(r)
		registerGovernanceRoutes(r)
		registerMarketDataRoutes(r)
		registerLedgerRoutes(r)
		registerValuationRoutes(r)
		registerDayCloseRoutes(r)
		registerPreTradeRoutes(r)
		registerClientCashFlowRoutes(r)
		registerCashAccountRoutes(r)
		registerAdminRoutes(r)
		registerSignRoutes(r) // <--- Added DocuSeal signing routes
	})
}

func registerOperationsRoutes(r chi.Router) {
	r.Route("/reports", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Get("/", handlers.ListReportsHandler)
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Get("/{kind}", handlers.GenerateReportHandler)

		// New: the portfolio statement PDF, built server-side.
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Get("/portfolios/pdf", handlers.PortfolioStatementPDFHandler)

		// Email the signed statement to whichever address the signer enters.
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Post("/portfolios/email", handlers.EmailPortfolioReportHandler)

		// The profit the holdings generated, by month, quarter, half or year.
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Get("/portfolios/profit", handlers.PortfolioProfitReportHandler)

		// The CMA Risk-Based Capital Adequacy return: Finance opens a period,
		// the system states every figure on it from the ledger and the limits
		// register, the approver (never the preparer) signs it off, and either
		// can export it in the firm's own template layout. There is no write
		// route for its figures — see handlers/cma_reports.go.
		r.Route("/cma", func(r chi.Router) {
			r.With(auth.RequirePermission(services.PermCMAReportsRead)).
				Get("/", handlers.ListCMAReportsHandler)
			r.With(auth.RequirePermission(services.PermCMAReportsWrite)).
				Post("/", handlers.CreateCMAReportHandler)
			r.With(auth.RequirePermission(services.PermCMAReportsRead)).
				Get("/{id}", handlers.GetCMAReportHandler)
			r.With(auth.RequirePermission(services.PermCMAReportsApprove)).
				Post("/{id}/approve", handlers.ApproveCMAReportHandler)
			r.With(auth.RequirePermission(services.PermCMAReportsApprove)).
				Post("/{id}/reopen", handlers.ReopenCMAReportHandler)
			r.With(auth.RequirePermission(services.PermCMAReportsRead)).
				Get("/{id}/export", handlers.ExportCMAReportHandler)

			// The returns calendar, reg 40: when each of the six returns the
			// Licensing Regulations list is due, who owns it, and whether it
			// has gone. Rebuilding writes a schedule and nothing else, so it
			// takes the write right; submitting and signing off close an
			// obligation out, so each takes the approve right, the same as
			// approving a capital adequacy report does.
			r.Route("/calendar", func(r chi.Router) {
				r.With(auth.RequirePermission(services.PermCMAReportsRead)).
					Get("/", handlers.CMAReturnsCalendarHandler)
				r.With(auth.RequirePermission(services.PermCMAReportsRead)).
					Get("/return-types", handlers.ListCMAReturnTypesHandler)
				r.With(auth.RequirePermission(services.PermCMAReportsWrite)).
					Post("/rebuild", handlers.RebuildCMAReturnsCalendarHandler)
				r.With(auth.RequirePermission(services.PermCMAReportsWrite)).
					Post("/{id}/owner", handlers.SetCMAReturnOwnerHandler)
				r.With(auth.RequirePermission(services.PermCMAReportsWrite)).
					Post("/{id}/start", handlers.StartCMAReturnHandler)
				r.With(auth.RequirePermission(services.PermCMAReportsApprove)).
					Post("/{id}/submit", handlers.SubmitCMAReturnHandler)
				r.With(auth.RequirePermission(services.PermCMAReportsApprove)).
					Post("/{id}/sign-off", handlers.SignOffCMAReturnHandler)
			})
		})
	})
	// ...rest unchanged
	r.Route("/reconciliation", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Post("/run", handlers.RunReconciliationHandler)
	})

	r.Route("/valuation", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Post("/run", handlers.RunValuationHandler)
	})
}

// registerSignRoutes wires DocuSeal signature session endpoints for reports and documents.
func registerSignRoutes(r chi.Router) {
	r.Route("/sign", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Post("/sessions", handlers.CreateSignSessionHandler)
	})
}

// registerAccountingRoutes wires the accounting hub. Reading the ledger, writing
// a movement and posting one to the ledger are three separate permissions, so a
// maker cannot also be the checker that lets an entry reach the statements.
func registerAccountingRoutes(r chi.Router) {
	r.Route("/accounting", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermAccountingRead)
		write := auth.RequirePermission(services.PermAccountingWrite)
		post := auth.RequirePermission(services.PermAccountingPost)
		writeOrPost := auth.RequireAnyPermission(services.PermAccountingWrite, services.PermAccountingPost)

		r.With(read).Get("/summary", handlers.AccountingSummaryHandler)

		r.With(read).Get("/accounts", handlers.ListLedgerAccountsHandler)
		r.With(write).Post("/accounts", handlers.CreateLedgerAccountHandler)
		r.With(write).Patch("/accounts/{code}", handlers.UpdateLedgerAccountHandler)
		r.With(write).Delete("/accounts/{code}", handlers.DeleteLedgerAccountHandler)

		r.With(read).Get("/transactions", handlers.ListTransactionsHandler)
		r.With(write).Post("/transactions", handlers.CreateTransactionHandler)
		// Editing is the maker's own correction before anything reaches the
		// ledger; the service refuses once a checker has posted it.
		r.With(write).Patch("/transactions/{transactionID}", handlers.UpdateTransactionHandler)
		r.With(write).Delete("/transactions/{transactionID}", handlers.DeleteTransactionHandler)
		r.With(post).Post("/transactions/{transactionID}/post", handlers.PostTransactionHandler)
		// The template's journal lifecycle. A draft is submitted by its
		// maker; a pending journal is rejected by a checker, or withdrawn by
		// its maker; a reversal is raised by either and then approved like
		// any other journal while maker-checker is on.
		r.With(write).Post("/transactions/{transactionID}/submit", handlers.SubmitTransactionHandler)
		r.With(writeOrPost).Post("/transactions/{transactionID}/reject", handlers.RejectTransactionHandler)
		r.With(writeOrPost).Post("/transactions/{transactionID}/reverse", handlers.ReverseTransactionHandler)
		r.With(write).Post("/journals", handlers.CreateJournalHandler)
		r.With(read).Get("/journals/{journalID}", handlers.GetJournalHandler)
		r.With(write).Put("/journals/{journalID}", handlers.UpdateJournalHandler)
		r.With(post).Post("/transactions/{transactionID}/correct", handlers.CorrectTransactionHandler)
		// Redating a profit receipt alone, deliberately open to any signed-in
		// user — no permission check, unlike the general correction above.
		// See CorrectProfitReceivedDate.
		r.Post("/transactions/{transactionID}/correct-date", handlers.CorrectProfitReceivedDateHandler)

		// Accounts receivable, accounts payable and the banking feed. Raising an
		// invoice or bill and applying a payment post straight to the ledger, so
		// they need the write permission; the lists and overview only read.
		r.With(read).Get("/overview", handlers.BillingOverviewHandler)
		r.With(read).Get("/invoices", handlers.ListInvoicesHandler)
		r.With(write).Post("/invoices", handlers.CreateInvoiceHandler)
		r.With(write).Post("/invoices/{invoiceID}/payments", handlers.ReceiveInvoicePaymentHandler)
		r.With(read).Get("/bills", handlers.ListBillsHandler)
		r.With(write).Post("/bills", handlers.CreateBillHandler)
		r.With(write).Post("/bills/{billID}/payments", handlers.PayBillHandler)
		r.With(read).Get("/banking", handlers.BankMovementsHandler)
		// Clearing the payables a profit-share accrual raises (SIBK's own
		// fee, the custodian's fee, the final withholding tax) out of
		// custody cash — the client's own share is already a real balance
		// on their Client Trust Funds account the moment it accrues, so
		// there is nothing to settle for it here; see profit_settlement.go.
		r.With(read).Get("/profit-share-payables", handlers.OutstandingPayablesHandler)
		r.With(post).Post("/profit-share-payables/settle", handlers.SettlePayablesHandler)

		r.With(read).Get("/client-funds", handlers.FundsLedgerHandler)
		r.With(read).Get("/statement", handlers.ClientStatementHandler)
		r.With(read).Get("/statement/periods", handlers.ClientPeriodStatementHandler)
		r.With(read).Get("/balance-breakdown", handlers.BalanceBreakdownHandler)
		r.With(read).Get("/firm-statement", handlers.FirmStatementHandler)
		r.With(read).Get("/comparison", handlers.PeriodComparisonHandler)
		r.With(read).Get("/drilldown", handlers.DrilldownHandler)
		r.With(read).Get("/investments", handlers.InvestmentAccountingHandler)
		r.With(read).Get("/journal", handlers.GeneralLedgerHandler)
		r.With(read).Get("/cash-statements", handlers.CashStatementsHandler)
		// The Cash segment's control account: every custody cash account
		// consolidated from a stated opening position, each movement
		// labelled with the asset class that caused it.
		r.With(read).Get("/cash-control", handlers.CashControlAccountHandler)
		r.With(read).Get("/trial-balance", handlers.TrialBalanceHandler)
		r.With(read).Get("/profit-and-loss", handlers.ProfitAndLossHandler)
		r.With(read).Get("/balance-sheet", handlers.BalanceSheetHandler)
		// Month-end: re-marking foreign-currency custody cash to today's
		// rate and posting the delta — posts to the ledger, so the write
		// permission, the same as every other posting action above.
		r.With(write).Post("/fx-revaluation", handlers.RunFXRevaluationHandler)
		r.With(read).Get("/reconciliation", handlers.AccountingReconciliationHandler)
		// Whether every figure still traces back to the transaction that
		// made it. Reconciliation above asks whether the books agree with
		// each other; this asks whether anything on them has lost its
		// lineage altogether — see services.BuildLineageIntegrityReport.
		r.With(read).Get("/lineage-integrity", handlers.LineageIntegrityHandler)

		// A client's historical position, captured as a batch of balanced
		// lines before any of it reaches the ledger — see
		// services.OpeningBalanceBatch. Capturing, listing and deleting a
		// still-unposted draft takes the legacy-import grant, the same one
		// portfolios:write's own legacy capture reads; posting (and
		// reversing a posted batch) takes the posting right instead, the
		// same reasoning as backfill-opening-cash above. Self-approval is
		// allowed here — unlike every other posting flow — so one holder of
		// both grants may do every step alone.
		legacyImport := auth.RequirePermission(services.PermPortfoliosLegacyImport)
		r.With(legacyImport).Get("/opening-balance-batches", handlers.ListOpeningBalanceBatchesHandler)
		r.With(legacyImport).Post("/opening-balance-batches", handlers.CreateOpeningBalanceBatchHandler)
		// Reads an uploaded workbook into a preview only — nothing posts
		// here, so the legacy-import grant alone is enough, the same as
		// capturing a batch by hand.
		r.With(legacyImport).Post("/opening-balance-batches/parse-excel", handlers.ParseOpeningBalanceWorkbookHandler)
		// A downloadable example of the shape parse-excel above actually
		// reads, for someone keying a batch in by hand for the first time.
		r.With(legacyImport).Get("/opening-balance-batches/template.xlsx", handlers.OpeningBalanceTemplateHandler)
		r.With(legacyImport).Get("/opening-balance-batches/{batchID}", handlers.GetOpeningBalanceBatchHandler)
		r.With(legacyImport).Delete("/opening-balance-batches/{batchID}", handlers.DeleteOpeningBalanceBatchHandler)
		r.With(post).Post("/opening-balance-batches/{batchID}/post", handlers.PostOpeningBalanceBatchHandler)
		// Draft or Posted — UpdateOpeningBalanceBatch itself requires the
		// post permission additionally once the batch has actually posted.
		r.With(legacyImport).Put("/opening-balance-batches/{batchID}", handlers.UpdateOpeningBalanceBatchHandler)
	})
}

// registerClientCutoverRoutes exposes the four-CSV client onboarding
// wizard — holdings.csv, lines.csv, custodian_balances.csv,
// custodian_positions.csv — that replaces opening-balance-batches above.
// Validating and submitting take the same legacy-import grant capturing an
// opening balance always has; approving and rejecting take the posting
// right instead, since that is the point a journal actually reaches the
// ledger and a holding is raised as a live order or property record.
// Self-approval is allowed, the same exception opening-balance-batches
// already carries — see services.ApproveOnboardingBatch.
func registerClientCutoverRoutes(r chi.Router) {
	r.Route("/onboarding", func(r chi.Router) {
		r.Use(auth.Authenticate)

		legacyImport := auth.RequirePermission(services.PermPortfoliosLegacyImport)
		post := auth.RequirePermission(services.PermAccountingPost)

		r.With(legacyImport).Post("/validate", handlers.ValidateOnboardingBatchHandler)
		r.With(legacyImport).Post("/batches", handlers.SubmitOnboardingBatchHandler)
		r.With(legacyImport).Get("/batches", handlers.ListOnboardingBatchesHandler)
		r.With(legacyImport).Get("/batches/{batchID}", handlers.GetOnboardingBatchHandler)
		r.With(legacyImport).Delete("/batches/{batchID}", handlers.DeleteOnboardingBatchHandler)
		r.With(post).Post("/batches/{batchID}/approve", handlers.ApproveOnboardingBatchHandler)
		r.With(post).Post("/batches/{batchID}/reject", handlers.RejectOnboardingBatchHandler)
		// No permission beyond being signed in — a blank template carries
		// nothing of this firm's own data.
		r.Get("/templates/{file}", handlers.OnboardingTemplateHandler)
	})
}

// registerNotificationRoutes exposes what the desks have handed the caller.
// Notifications are the caller's own, so being signed in is the whole of the
// permission: there is no route here that reads anyone else's.
func registerNotificationRoutes(r chi.Router) {
	r.Route("/notifications", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.Get("/", handlers.ListNotificationsHandler)
		r.Post("/read-all", handlers.MarkAllNotificationsReadHandler)
		r.Post("/clear-read", handlers.ClearReadNotificationsHandler)
		r.Post("/{notificationID}/read", handlers.MarkNotificationReadHandler)
		r.Delete("/{notificationID}", handlers.DeleteNotificationHandler)
	})
}

// registerFXRoutes exposes the published exchange rates.
func registerFXRoutes(r chi.Router) {
	r.Route("/fx", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.Get("/rates", handlers.ExchangeRatesHandler)
		// The dated rate a valuation reads. Same reasoning as the price
		// master: a figure already reported must not move because the
		// valuation was re-run.
		r.Get("/rate", handlers.RateAsAtHandler)
	})
}

// registerSearchRoutes mounts the global search box's endpoint. Like the FX
// rates it names no permission at the route: the service checks the caller's
// grants per register and returns only the groups they may read, so the box
// works for every role without ever showing a role a record it cannot open.
func registerSearchRoutes(r chi.Router) {
	r.Route("/search", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.Get("/", handlers.SearchHandler)
	})
}

// registerLedgerRoutes wires the client-portfolio ledger — Phase 3 of
// docs/PHASE_3_4_SPEC.md.
//
// The permission split is the accounting module's: a desk captures a draft,
// a different desk commits it to the book. Holding both grants is not enough
// on its own — the service refuses a posting by whoever captured the draft,
// so one person cannot move client money through the ledger unaided.
//
// Nothing here writes to the ledger directly. The only path in is approving
// a draft, which is what lets the posted tables be insert-only.
func registerLedgerRoutes(r chi.Router) {
	r.Route("/ledger", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermLedgerRead)
		write := auth.RequirePermission(services.PermLedgerWrite)
		post := auth.RequirePermission(services.PermLedgerPost)
		reverse := auth.RequirePermission(services.PermLedgerReverse)

		r.With(read).Get("/accounts", handlers.ClientChartHandler)

		r.Route("/drafts", func(r chi.Router) {
			r.With(read).Get("/", handlers.ListLedgerDraftsHandler)
			r.With(write).Post("/", handlers.CaptureLedgerDraftHandler)
			r.With(read).Get("/{draftID}", handlers.GetLedgerDraftHandler)
			// Amending, submitting and withdrawing are the maker's own; the
			// service refuses each of them from anyone else.
			r.With(write).Patch("/{draftID}", handlers.AmendLedgerDraftHandler)
			r.With(write).Post("/{draftID}/submit", handlers.SubmitLedgerDraftHandler)
			r.With(write).Post("/{draftID}/withdraw", handlers.WithdrawLedgerDraftHandler)
			// The only way an entry reaches the ledger.
			r.With(post).Post("/{draftID}/approve", handlers.ApproveLedgerDraftHandler)
			r.With(post).Post("/{draftID}/reject", handlers.RejectLedgerDraftHandler)
		})

		r.Route("/transactions", func(r chi.Router) {
			r.With(read).Get("/", handlers.ListLedgerTransactionsHandler)
			r.With(read).Get("/{transactionID}", handlers.GetLedgerTransactionHandler)
			// A posted entry is never edited. The only thing that can be done
			// to one is back it out with its exact contra.
			r.With(reverse).Post("/{transactionID}/reverse",
				handlers.ReverseLedgerTransactionHandler)
		})

		// Derived, never stored: holdings and cash are sums over the lines,
		// so they cannot disagree with the entries behind them.
		r.With(read).Get("/portfolios/{portfolioID}/positions", handlers.LedgerPositionsHandler)
		r.With(read).Get("/portfolios/{portfolioID}/cash", handlers.LedgerCashHandler)
		r.With(read).Get("/trial-balance", handlers.LedgerTrialBalanceHandler)

		// The cache, and the control that proves it. Rebuilding is a read of
		// the ledger and a write of a cache that can be thrown away, so it
		// needs no posting right — but it is not a public read either.
		r.Route("/positions", func(r chi.Router) {
			r.With(write).Post("/rebuild", handlers.RebuildPositionsHandler)
			r.With(read).Post("/verify", handlers.VerifyPositionsHandler)
			r.With(read).Get("/divergences", handlers.PositionDivergencesHandler)
		})

		// Accrued profit, and the distributions that settle it. Running an
		// accrual recognises income, so committing one is a posting and takes
		// the posting right plus a second signature.
		r.Route("/accruals", func(r chi.Router) {
			r.With(read).Get("/", handlers.ListAccrualStateHandler)
			r.With(post).Post("/run", handlers.RunProfitAccrualHandler)
		})
		r.With(post).Post("/distributions", handlers.DistributeProfitHandler)
		// What is still to be paid, and when. The rebuild derives it from
		// each placement's own schedule and writes a forecast — no money
		// moves — so it takes the write right rather than the posting one,
		// the same as the positions rebuild above.
		r.Route("/expected-income", func(r chi.Router) {
			r.With(read).Get("/", handlers.ExpectedIncomeCalendarHandler)
			r.With(write).Post("/rebuild", handlers.RebuildExpectedIncomeHandler)
		})
		// One placement's reach-back, where its profit was already collected
		// into cash without ever being accrued — see
		// services.BackfillMissingFixedDepositAccrual.
		r.With(post).
			Post("/fixed-deposits/{orderID}/backfill-accrual", handlers.BackfillFixedDepositAccrualHandler)

		// The cutover gate. Read-only by design: a comparison must not be
		// able to be the thing that broke what it was measuring.
		r.With(read).Get("/parity", handlers.LedgerParityHandler)

		// The migration. Both of these report rather than write unless the
		// body says commit, and committing needs a named second signature —
		// posting a client position is a posting whoever asked for it.
		r.With(post).Post("/backfill", handlers.BackfillLedgerHandler)
		r.With(post).Post("/accept-legacy-balances", handlers.AcceptLegacyBalancesHandler)
	})
}

// registerCashAccountRoutes wires the register of bank accounts client money
// moves through — Conduct of Business regs 28 to 30.
//
// Reading the register is held with reading the ledger, because a cash flow
// has to be able to name an account from it. Reading an account number in
// full is separate and narrow: it is the control that stands in for
// encryption at rest here, and every read of one is audited.
func registerCashAccountRoutes(r chi.Router) {
	r.Route("/portfolios/{portfolioID}/cash-accounts", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermCashAccountsRead)).
			Get("/", handlers.ListPortfolioCashAccountsHandler)
		r.With(auth.RequirePermission(services.PermCashAccountsWrite)).
			Post("/", handlers.CreatePortfolioCashAccountHandler)
	})

	r.Route("/cash-accounts", func(r chi.Router) {
		r.Use(auth.Authenticate)
		// The account number is not amendable: a number typed wrong is a
		// different account, closed and replaced, so the movements that named
		// the wrong one still point at what they were told at the time.
		r.With(auth.RequirePermission(services.PermCashAccountsWrite)).
			Patch("/{accountID}", handlers.UpdatePortfolioCashAccountHandler)
		r.With(auth.RequirePermission(services.PermCashAccountsReveal)).
			Get("/{accountID}/number", handlers.RevealCashAccountNumberHandler)
	})
}

// registerClientCashFlowRoutes wires money in and out of client portfolios,
// with the source of funds Conduct of Business reg 26 requires captured
// against each movement.
//
// Recording a cash flow raises a ledger draft, so it needs the right to
// capture an entry; it does not post one, which still takes a checker.
func registerClientCashFlowRoutes(r chi.Router) {
	r.Route("/client-cash-flows", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermLedgerRead)
		write := auth.RequirePermission(services.PermLedgerWrite)

		r.With(read).Get("/", handlers.ListClientCashFlowsHandler)
		r.With(write).Post("/", handlers.RecordClientCashFlowHandler)
		r.With(read).Get("/{cashFlowID}", handlers.GetClientCashFlowHandler)
	})
}

// registerMarketDataRoutes wires the security master, the issuer register and
// the business calendar — Phase 1 of docs/PHASE_3_4_SPEC.md.
//
// The split that matters: a desk that wants to trade an instrument may add it
// to the master, and a different desk admits it to the tradeable universe.
// The service refuses an approval by whoever added the instrument, on top of
// the permission the route checks here.
func registerMarketDataRoutes(r chi.Router) {
	r.Route("/issuers", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermSecuritiesRead)
		write := auth.RequirePermission(services.PermSecuritiesWrite)

		r.With(read).Get("/", handlers.ListIssuersHandler)
		r.With(write).Post("/", handlers.CreateIssuerHandler)
		r.With(write).Patch("/{issuerID}", handlers.UpdateIssuerHandler)
	})

	r.Route("/securities", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermSecuritiesRead)
		write := auth.RequirePermission(services.PermSecuritiesWrite)
		approve := auth.RequirePermission(services.PermSecuritiesApprove)

		r.With(read).Get("/", handlers.ListSecuritiesHandler)
		r.With(write).Post("/", handlers.CreateSecurityHandler)
		r.With(read).Get("/{securityID}", handlers.GetSecurityHandler)
		// Amending the terms of an approved instrument returns it for
		// approval — the approval on file was given for the old terms.
		r.With(write).Patch("/{securityID}", handlers.UpdateSecurityHandler)
		r.With(approve).Post("/{securityID}/approve", handlers.ApproveSecurityHandler)
		r.With(approve).Post("/{securityID}/suspend", handlers.SuspendSecurityHandler)
		r.With(approve).Post("/{securityID}/retire", handlers.RetireSecurityHandler)
		// The Shariah screen is the Shariah desk's own gate, not the
		// universe approver's, so it is held under shariah:review.
		r.With(auth.RequirePermission(services.PermShariahReview)).
			Post("/{securityID}/shariah", handlers.SetShariahStatusHandler)

		// An instrument's prices hang off the instrument, where whoever is
		// looking at it would expect them. Gated on prices:read rather than
		// securities:read: knowing what an instrument is and knowing what it
		// is worth are different grants.
		priceRead := auth.RequirePermission(services.PermPricesRead)
		r.With(priceRead).Get("/{securityID}/prices", handlers.ListPricesHandler)
		r.With(priceRead).Get("/{securityID}/price", handlers.PriceAsAtHandler)
	})

	r.Route("/calendars", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermCalendarRead)
		write := auth.RequirePermission(services.PermCalendarWrite)

		r.With(read).Get("/{code}", handlers.GetBusinessCalendarHandler)
		r.With(write).Post("/{code}/holidays", handlers.AddHolidayHandler)
		r.With(write).Delete("/{code}/holidays/{date}", handlers.RemoveHolidayHandler)
	})

	// Contract notes and the settlements they carry — Conduct of Business
	// reg 14, whose deadline is the end of the next trading day. Generating
	// raises notes from trades the desk already approved, so it takes the
	// order-write right; issuing and logging delivery are the acts the
	// regulation actually measures, and each records who did it.
	r.Route("/settlements", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/", handlers.SettlementsHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/generate", handlers.GenerateContractNotesHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{id}/issue", handlers.IssueContractNoteHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{id}/delivery", handlers.RecordContractNoteDeliveryHandler)
	})

	r.Route("/settlement-rules", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermCalendarWrite)).
			Post("/", handlers.SetSettlementRuleHandler)
	})

	// Worked out for the order screen as the operator types, so no client
	// reimplements a business-day walk. Read-only, and needs only a signed-in
	// caller who can see the calendar.
	r.Route("/settlement-date", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermCalendarRead)).
			Get("/", handlers.SettlementDateHandler)
	})

	// The price master — Sprint 5. Three grants rather than the usual two,
	// because setting a price by hand is not the same act as loading a feed:
	// one desk asks and another agrees, and the service refuses the two being
	// the same person on top of the permissions checked here.
	//
	// The staleness windows sit under the approver's grant. Widening a window
	// is how a stale book stops looking stale, so it is held with the
	// signing-off grant rather than with the one that loads prices.
	r.Route("/prices", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermPricesRead)
		write := auth.RequirePermission(services.PermPricesWrite)
		override := auth.RequirePermission(services.PermPricesOverride)
		approve := auth.RequirePermission(services.PermPricesOverrideApprove)

		r.With(write).Post("/", handlers.IngestPricesHandler)
		// A delimited file from the NSE, the CBK or the custodian. ?preview
		// parses without storing, so a file can be checked before it lands.
		r.With(write).Post("/feed", handlers.LoadPriceFeedHandler)
		r.With(read).Get("/feed-layouts", handlers.ListPriceFeedLayoutsHandler)
		// What the book cannot value. Read-only, and wide, because this is
		// the report somebody has to look at before the day closes.
		r.With(read).Get("/exceptions", handlers.PriceExceptionsHandler)

		r.With(read).Get("/staleness-rules", handlers.ListStalenessRulesHandler)
		r.With(approve).Put("/staleness-rules/{assetClass}", handlers.SetStalenessRuleHandler)

		r.With(read).Get("/overrides", handlers.ListPriceOverridesHandler)
		r.With(override).Post("/overrides", handlers.RequestPriceOverrideHandler)
		r.With(approve).Post("/overrides/{requestID}/approve", handlers.ApprovePriceOverrideHandler)
		r.With(approve).Post("/overrides/{requestID}/reject", handlers.RejectPriceOverrideHandler)
	})

	// Benchmarks. Captured now so the series exists when the performance
	// reporting that compares against it is built — a level nobody recorded
	// on the day cannot be recovered later.
	r.Route("/benchmarks", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermPricesRead)
		write := auth.RequirePermission(services.PermPricesWrite)

		r.With(read).Get("/", handlers.ListBenchmarksHandler)
		r.With(write).Post("/", handlers.CreateBenchmarkHandler)
		// Retires the index and keeps its levels, the same as every other
		// deactivation in this system.
		r.With(write).Delete("/{benchmarkID}", handlers.DeactivateBenchmarkHandler)
		r.With(read).Get("/{benchmarkID}/levels", handlers.ListBenchmarkLevelsHandler)
		r.With(write).Post("/{benchmarkID}/levels", handlers.IngestBenchmarkLevelsHandler)
	})

	// Model portfolios, drift and rebalancing. A model is a target many
	// mandates follow, so writing one takes the portfolio-write right and
	// approving it takes the approve right — the service refuses the
	// author. Drift and the rebalancing proposal are reads: nothing in this
	// group places an order, deliberately.
	r.Route("/models", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermPortfoliosRead)
		write := auth.RequirePermission(services.PermPortfoliosWrite)
		// The same right that signs off a portfolio's own allocation: a
		// model is the same decision taken once for many mandates.
		approve := auth.RequirePermission(services.PermPortfoliosPartialApprove)

		// Named before "/{modelID}" so the static paths win the match.
		r.With(read).Get("/drift", handlers.ListPortfolioDriftHandler)
		r.With(read).Get("/rebalance", handlers.RebalanceProposalHandler)

		r.With(read).Get("/", handlers.ListModelPortfoliosHandler)
		r.With(write).Post("/", handlers.CreateModelPortfolioHandler)
		r.With(read).Get("/{modelID}", handlers.GetModelPortfolioHandler)
		r.With(write).Put("/{modelID}/allocation", handlers.ReplaceModelAllocationHandler)
		r.With(approve).Post("/{modelID}/approve", handlers.ApproveModelPortfolioHandler)
		r.With(approve).Post("/{modelID}/retire", handlers.RetireModelPortfolioHandler)
	})

	// What a mandate actually returned, against the index it is measured
	// on. Read-only and derived — the valuations, cash flows and benchmark
	// levels behind it were each approved elsewhere — so it needs only the
	// right to generate a report.
	r.Route("/performance", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Get("/portfolios/{portfolioID}", handlers.PortfolioPerformanceHandler)
	})
}

// registerValuationRoutes wires the per-portfolio NAV engine and the fee
// schedules it is struck after -- Sprint 6 of docs/PHASE_3_4_SPEC.md.
//
// Distinct from the firm-wide control totals under registerOperationsRoutes'
// /reconciliation and /valuation (RunReconciliationHandler, RunValuationHandler):
// those total the firm's own book, these strike one NAV per portfolio per
// date with every input it was worked out from stored on the line.
func registerValuationRoutes(r chi.Router) {
	// Running a NAV and signing it off are separate grants, because a draft
	// gets run repeatedly while prices are chased and only one of those runs
	// is the figure a client statement is printed from. The service refuses a
	// sign-off by whoever ran it, and a run that posts its revaluation
	// journal needs a named checker on top of that.
	r.Route("/valuations", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermValuationRead)
		run := auth.RequirePermission(services.PermValuationRun)
		finalise := auth.RequirePermission(services.PermValuationFinalise)

		r.With(read).Get("/", handlers.ListPortfolioValuationsHandler)
		r.With(run).Post("/run", handlers.RunPortfolioValuationHandler)
		r.With(read).Get("/{valuationID}", handlers.GetPortfolioValuationHandler)
		r.With(finalise).Post("/{valuationID}/finalise", handlers.FinalisePortfolioValuationHandler)
	})

	// The fee schedules, and the accrual that makes a fee a liability as it is
	// earned. Setting what a client is charged is a commercial decision held
	// with finance; accruing against it is operational and needs a checker to
	// post, like every other entry.
	r.Route("/fees", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermFeesRead)
		write := auth.RequirePermission(services.PermFeesWrite)
		accrue := auth.RequirePermission(services.PermFeesAccrue)

		r.With(read).Get("/terms", handlers.ListFeeTermsHandler)
		r.With(write).Post("/terms", handlers.SetFeeTermsHandler)
		r.With(read).Get("/accruals", handlers.ListFeeAccrualStateHandler)
		r.With(accrue).Post("/accruals/run", handlers.RunFeeAccrualHandler)
	})
}

// registerDayCloseRoutes wires what makes a day's figures final -- Sprint 7
// of docs/PHASE_3_4_SPEC.md: the lock itself, the trust reconciliation
// Conduct of Business regs 28 to 30 require, and the mandate-rule breaches
// the lock waits on being reviewed.
//
// The trust reconciliation mounts at /trust-reconciliation rather than
// /reconciliation: that path already serves the firm-wide control-total check
// under registerOperationsRoutes (RunReconciliationHandler), and chi panics
// mounting a second sub-router on a path already taken. The two are genuinely
// different things -- one totals the firm's own book, this proves one trust
// account's statement against the ledger -- so the separate name is also the
// honest one.
func registerDayCloseRoutes(r chi.Router) {
	// Three grants, widening inward: reading the preflight is open to every
	// desk with something outstanding on it, locking is narrow, and reopening
	// a locked day needs both the grant and an approved request, because it
	// is the one act that lets figures already published change.
	//
	// The reopen-requests routes are declared before the "/{date}" ones so
	// chi does not read the literal segment as a date.
	r.Route("/day-close", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermDayCloseRead)
		lock := auth.RequirePermission(services.PermDayCloseLock)
		reopen := auth.RequirePermission(services.PermDayCloseReopen)
		approveReopen := auth.RequirePermission(services.PermDayCloseReopenApprove)

		r.With(read).Get("/", handlers.DayCloseCalendarHandler)
		r.With(read).Get("/reopen-requests", handlers.ListDayReopenRequestsHandler)
		r.With(approveReopen).
			Post("/reopen-requests/{requestID}/decide", handlers.DecideDayReopenHandler)

		r.With(read).Get("/{date}", handlers.DayLockHandler)
		r.With(read).Get("/{date}/attempts", handlers.DayCloseAttemptsHandler)
		// The preflight writes an attempt but never the lock, so it sits
		// under the reading grant: it is the report of what is outstanding.
		r.With(read).Post("/{date}/preflight", handlers.DayClosePreflightHandler)
		r.With(lock).Post("/{date}/lock", handlers.LockDayHandler)
		r.With(reopen).Post("/{date}/reopen-requests", handlers.RequestDayReopenHandler)
		r.With(reopen).Post("/{date}/reopen", handlers.ReopenDayHandler)
	})

	// The trust reconciliation -- Conduct of Business regs 28 to 30. Preparing
	// one and signing it off are separate grants, and the service refuses a
	// sign-off by whoever prepared it on top of that: a reconciliation signed
	// by its own preparer is not evidence of anything.
	r.Route("/trust-reconciliation", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermReconRead)
		prepare := auth.RequirePermission(services.PermReconPrepare)
		signOff := auth.RequirePermission(services.PermReconSignOff)

		r.With(read).Get("/", handlers.ListReconciliationsHandler)
		r.With(read).Get("/statements", handlers.ListBankStatementsHandler)
		r.With(prepare).Post("/statements", handlers.LoadBankStatementHandler)
		r.With(read).Get("/statements/{statementID}", handlers.GetBankStatementHandler)
		r.With(prepare).Post("/cash/run", handlers.RunCashReconciliationHandler)

		// The break worklist. Working a break is the preparer's job; closing
		// one needs a written resolution, which the service insists on.
		r.With(read).Get("/breaks", handlers.ListBreaksHandler)
		r.With(prepare).Post("/breaks/{breakID}/assign", handlers.AssignBreakHandler)
		r.With(prepare).Post("/breaks/{breakID}/resolve", handlers.ResolveBreakHandler)

		r.With(read).Get("/{reconciliationID}", handlers.GetReconciliationHandler)
		r.With(signOff).Post("/{reconciliationID}/sign-off", handlers.SignOffReconciliationHandler)
	})

	// What a portfolio may hold, and the breaches when it does not. Writing a
	// rule belongs to whoever owns the mandate; reviewing a breach is the risk
	// desk's judgement, and the day cannot close while one is unreviewed.
	r.Route("/mandate-rules", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermMandateRulesRead)
		write := auth.RequirePermission(services.PermMandateRulesWrite)
		review := auth.RequirePermission(services.PermMandateBreachReview)

		r.With(read).Get("/", handlers.ListMandateRulesHandler)
		r.With(write).Post("/", handlers.SetMandateRuleHandler)
		r.With(read).Get("/breaches", handlers.ListMandateBreachesHandler)
		r.With(review).Post("/breaches/{breachID}/review", handlers.ReviewMandateBreachHandler)
		// The sweep raises breaches, so it sits with the grant that writes
		// rules rather than the one that reads them.
		r.With(write).Post("/sweep", handlers.RunMandateSweepHandler)
	})
}

// registerPreTradeRoutes wires the pre-trade simulation and the suitability
// matrix it reads — Conduct of Business reg 4, Sprint 8 of
// docs/PHASE_3_4_SPEC.md.
//
// The per-order convenience route (POST /orders/{id}/pre-trade-check) is
// wired in registerOrderRoutes, where a reader looking at the orders group
// would expect it; this is the standalone path the specification names, for
// a check run before an order exists at all.
func registerPreTradeRoutes(r chi.Router) {
	r.Route("/compliance", func(r chi.Router) {
		r.Use(auth.Authenticate)

		// Held with orders:create: a check is what a trader runs before
		// committing to the order it precedes, the same act under a
		// different name.
		check := auth.RequirePermission(services.PermOrdersCreate)
		r.With(check).Post("/pre-trade-check", handlers.RunPreTradeCheckHandler)
		r.With(check).Get("/pre-trade-checks", handlers.ListPreTradeChecksHandler)
		r.With(check).Get("/pre-trade-checks/{checkID}", handlers.GetPreTradeCheckHandler)

		matrixRead := auth.RequirePermission(services.PermSuitabilityMatrixRead)
		matrixWrite := auth.RequirePermission(services.PermSuitabilityMatrixWrite)
		r.With(matrixRead).Get("/suitability-matrix", handlers.ListSuitabilityMatrixHandler)
		r.With(matrixWrite).Put("/suitability-matrix/{riskTolerance}/{instrumentType}",
			handlers.SetSuitabilityCellHandler)
	})
}

// registerGovernanceRoutes wires the two registers the CMA requires a market
// intermediary to keep: complaints (Conduct of Business reg 16) and conflicts
// of interest (reg 12).
//
// The split of permissions is the point of the wiring. Logging a complaint is
// open to every desk that could take one, because a complaint turned away at
// the front door for want of a permission is the worst outcome available.
// Closing one, and reporting one to the regulator, are not: those sit with
// compliance and legal, and the service refuses a closure by the complaint's
// own owner on top of the permission the route checks.
func registerGovernanceRoutes(r chi.Router) {
	r.Route("/complaints", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermComplaintsRead)
		write := auth.RequirePermission(services.PermComplaintsWrite)
		signoff := auth.RequirePermission(services.PermComplaintsClose)
		escalate := auth.RequirePermission(services.PermComplaintsEscalate)

		r.With(read).Get("/", handlers.ListComplaintsHandler)
		r.With(read).Get("/overview", handlers.ComplaintsOverviewHandler)
		r.With(write).Post("/", handlers.LogComplaintHandler)
		// The reg 16 clock, re-read on demand rather than waiting for the
		// daily pass. Whoever has to act on an escalation may run it.
		r.With(escalate).Post("/sweep", handlers.RunComplaintSweepHandler)

		r.With(read).Get("/{complaintID}", handlers.GetComplaintHandler)
		r.With(write).Post("/{complaintID}/updates", handlers.AddComplaintUpdateHandler)
		r.With(write).Post("/{complaintID}/status", handlers.SetComplaintStatusHandler)
		r.With(write).Post("/{complaintID}/resolve", handlers.ResolveComplaintHandler)
		r.With(write).Post("/{complaintID}/owner", handlers.ReassignComplaintHandler)
		r.With(signoff).Post("/{complaintID}/close", handlers.CloseComplaintHandler)
		r.With(signoff).Post("/{complaintID}/reopen", handlers.ReopenComplaintHandler)
		r.With(escalate).Post("/{complaintID}/escalate", handlers.EscalateComplaintHandler)
	})

	r.Route("/conflicts", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermConflictsRead)
		write := auth.RequirePermission(services.PermConflictsWrite)
		review := auth.RequirePermission(services.PermConflictsReview)

		r.With(read).Get("/", handlers.ListConflictsHandler)
		r.With(read).Get("/overview", handlers.ConflictsOverviewHandler)
		// Anyone who can declare a conflict may record one: most conflicts are
		// spotted by the person who is in them.
		r.With(write).Post("/", handlers.RecordConflictHandler)

		r.With(read).Get("/{conflictID}", handlers.GetConflictHandler)
		r.With(write).Post("/{conflictID}/mitigate", handlers.MitigateConflictHandler)
		r.With(write).Post("/{conflictID}/disclose", handlers.DiscloseConflictHandler)
		// Reviewing and retiring an entry is a second pair of eyes, never the
		// pair that raised it — see services.ReviewConflict.
		r.With(review).Post("/{conflictID}/review", handlers.ReviewConflictHandler)
		r.With(review).Post("/{conflictID}/close", handlers.CloseConflictHandler)
	})
}

func registerAuditRoutes(r chi.Router) {
	r.Route("/audit", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermAuditRead)).
			Get("/", handlers.ListAuditHandler)
	})
}

func registerAuthRoutes(r chi.Router) {
	r.Route("/auth", func(r chi.Router) {
		r.Post("/register", handlers.ManualRegistrationHandler)
		r.Post("/login", handlers.LoginHandler)

		r.Post("/forgot-password", handlers.ForgotPasswordHandler)
		r.Post("/reset-password", handlers.ResetPasswordHandler)

		r.Get("/oauth/microsoft", handlers.OauthStartHandler)
		r.Get("/oauth/microsoft/callback", handlers.OauthCallbackHandler)
		r.Post("/oauth/exchange", handlers.OauthExchangeHandler)

		r.With(auth.Authenticate).Get("/me", handlers.MeHandler)
		r.With(auth.Authenticate).Post("/change-password", handlers.ChangePasswordHandler)
	})
}

func registerDashboardRoutes(r chi.Router) {
	r.Route("/dashboard", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermDashboardRead)).
			Get("/summary", handlers.DashboardSummaryHandler)
		r.With(auth.RequirePermission(services.PermDashboardRead)).
			Get("/drilldown", handlers.DashboardDrilldownHandler)
		r.With(auth.RequirePermission(services.PermDashboardRead)).
			Get("/profit-trend", handlers.ProfitTrendRangeHandler)
	})
}

func registerClientRoutes(r chi.Router) {
	r.Route("/clients", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermClientsRead)).
			Get("/", handlers.ListClientsHandler)
		r.With(auth.RequirePermission(services.PermClientsWrite)).
			Post("/", handlers.CreateClientHandler)

		r.Route("/{clientID}", func(r chi.Router) {
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/", handlers.GetClientHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Patch("/", handlers.UpdateClientHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Delete("/", handlers.DeleteClientHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Post("/bank-accounts", handlers.AddBankAccountHandler)
			// Part D documents checklist. A copy is uploaded into the
			// document store or recorded by link; verification is a
			// separate permission so the person filing a copy need not be
			// the one attesting to it.
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/documents", handlers.ListClientDocumentsHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Post("/documents", handlers.AddDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/documents/{checklistID}/download", handlers.DownloadClientDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/documents/{checklistID}/preview", handlers.PreviewClientDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Patch("/documents/{checklistID}", handlers.UpdateClientDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Delete("/documents/{checklistID}", handlers.DeleteClientDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsVerifyKYC)).
				Post("/documents/{checklistID}/verify", handlers.VerifyDocumentHandler)
			// The file scored against the KYC checklist, with open alerts.
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/kyc", handlers.ClientKycHandler)
			// The portfolio gate's verdict for this client, against an
			// optional placement.
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/eligibility", handlers.ClientEligibilityHandler)
			// The onboarding chain. Each move sits with the desk that owns it,
			// so no one role carries a client from capture to live: the clerk
			// captures and submits, the risk officer decides on the score,
			// legal approves and that approval puts the client on the books.
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Post("/onboarding/submit", handlers.SubmitClientOnboardingHandler)
			r.With(auth.RequirePermission(services.PermOnboardingRiskDecide)).
				Post("/onboarding/risk-decision", handlers.DecideClientRiskHandler)
			r.With(auth.RequirePermission(services.PermOnboardingApprove)).
				Post("/onboarding/decision", handlers.DecideClientOnboardingHandler)
			r.With(auth.RequirePermission(services.PermOnboardingActivate)).
				Post("/onboarding/agreement", handlers.RecordClientAgreementHandler)
			// The signed paper itself, filed against the reference numbers
			// above. Readable by anyone who can read the client's file;
			// attaching or removing a copy is finance's, the same as
			// recording the reference numbers is.
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/agreement-documents", handlers.ListAgreementDocumentsHandler)
			r.With(auth.RequirePermission(services.PermOnboardingActivate)).
				Post("/agreement-documents", handlers.UploadAgreementDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsRead)).
				Get("/agreement-documents/{documentID}/download", handlers.DownloadAgreementDocumentHandler)
			r.With(auth.RequirePermission(services.PermOnboardingActivate)).
				Delete("/agreement-documents/{documentID}", handlers.DeleteAgreementDocumentHandler)
			r.With(auth.RequirePermission(services.PermOnboardingActivate)).
				Post("/onboarding/activate", handlers.ActivateClientHandler)

			r.With(auth.RequirePermission(services.PermKycExceptionRequest)).
				Post("/kyc-exceptions", handlers.RequestKycExceptionHandler)

			// Compliance risk: the screening run in the portal and recorded here.
			r.With(auth.RequirePermission(services.PermComplianceRiskRead)).
				Get("/screenings", handlers.ListClientScreeningsHandler)
			r.With(auth.RequirePermission(services.PermComplianceRiskScreen)).
				Post("/screenings", handlers.StartScreeningHandler)

			// Financial risk: the books-of-accounts assessment.
			r.With(auth.RequirePermission(services.PermFinancialRiskRead)).
				Get("/financial-risk", handlers.ListClientFinancialRiskHandler)
			r.With(auth.RequirePermission(services.PermFinancialRiskAssess)).
				Post("/financial-risk", handlers.StartFinancialRiskHandler)

			// The customer AML/CFT/CPF assessment. Computed from the client's
			// own file on every save; this read-only history is the record
			// of that, and the POST is a manual recompute — a refresh
			// against today's rules, not a hand-rated assessment.
			r.With(auth.RequirePermission(services.PermAmlRiskRead)).
				Get("/aml-risk", handlers.ListClientAmlAssessmentsHandler)
			r.With(auth.RequirePermission(services.PermAmlRiskAssess)).
				Post("/aml-risk", handlers.RecomputeAmlAssessmentHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Put("/objectives", handlers.SetObjectivesHandler)
		})
	})
}

// KYC monitoring: every client's completeness in one table, the alerts the
// sweep has raised, and a way to run the sweep now. Running it is a
// compliance act, so it sits with the verification permission.
func registerKycRoutes(r chi.Router) {
	r.Route("/kyc", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermClientsRead)).
			Get("/monitor", handlers.KycMonitorHandler)
		r.With(auth.RequirePermission(services.PermClientsRead)).
			Get("/alerts", handlers.KycAlertsHandler)
		r.With(auth.RequirePermission(services.PermClientsVerifyKYC)).
			Post("/alerts/run", handlers.RunKycSweepHandler)
	})
}

func registerPortfolioRoutes(r chi.Router) {
	r.Route("/portfolios", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/", handlers.ListPortfoliosHandler)
		// Every portfolio's asset-class mix at once, for the card view's donuts.
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/allocation-breakdown", handlers.AllPortfoliosAllocationBreakdownHandler)
		// The creation wizard: client, mandate, allocation and whether to
		// activate, in one call. The gate is re-run here server-side.
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Post("/", handlers.NewPortfolioHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/{portfolioID}", handlers.GetPortfolioHandler)
		// Reach-back for a portfolio raised before its own placement posted
		// an opening cash receipt automatically — see
		// services.BackfillPortfolioOpeningCashReceipts. Takes the posting
		// right, not the portfolio-write one: it puts a client position on
		// the books the same as any other ledger entry does.
		r.With(auth.RequirePermission(services.PermAccountingPost)).
			Post("/backfill-opening-cash", handlers.BackfillPortfolioOpeningCashHandler)
		// What the mandate is worth, and what it is being charged. Both hang
		// off the portfolio because that is where a reader looking at one
		// would expect them, and both are gated on their own grants rather
		// than on portfolios:read — a NAV and a fee rate are not the same
		// thing as a portfolio's details.
		r.With(auth.RequirePermission(services.PermValuationRead)).
			Get("/{portfolioID}/valuation", handlers.LatestPortfolioValuationHandler)
		r.With(auth.RequirePermission(services.PermFeesRead)).
			Get("/{portfolioID}/fee-terms", handlers.FeeTermsInForceHandler)
		// Every rule in force measured against what the portfolio holds.
		// Read-only: the sweep is what raises breaches.
		r.With(auth.RequirePermission(services.PermMandateRulesRead)).
			Get("/{portfolioID}/mandate", handlers.EvaluateMandateHandler)
		// Activation is the Finance Manager's act, separate from creating the
		// record, because it is what admits client money.
		r.With(auth.RequirePermission(services.PermPortfoliosActivate)).
			Post("/{portfolioID}/activate", handlers.ActivatePortfolioHandler)
		// The descriptive and administrative fields of a portfolio already
		// opened — its currency and placement amount included, while nothing
		// has been placed against them yet.
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Patch("/{portfolioID}", handlers.UpdatePortfolioHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Patch("/{portfolioID}/status", handlers.SetPortfolioStatusHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Patch("/{portfolioID}/auto-profit", handlers.SetPortfolioAutoProfitHandler)
		// Removing a portfolio raised in error. One that carries a record is
		// refused, and closed through the status route instead.
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Delete("/{portfolioID}", handlers.DeletePortfolioHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosAssign)).
			Post("/{portfolioID}/assignments", handlers.AssignPortfolioHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosAssign)).
			Delete("/{portfolioID}/assignments/{userID}", handlers.UnassignPortfolioHandler)

		// The actual asset-class mix, from approved orders — what a single
		// portfolio's card and detail views chart.
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/{portfolioID}/allocation-breakdown", handlers.PortfolioAllocationBreakdownHandler)

		// Allocation versions, validated against the IPS bands in force.
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/{portfolioID}/allocations", handlers.ListAllocationsHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosAllocate)).
			Post("/{portfolioID}/allocations", handlers.SaveAllocationHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosAllocate)).
			Post("/{portfolioID}/allocations/suggest", handlers.SuggestAllocationHandler)
		// A partial allocation leaves money uninvested, so a second person
		// signs it off.
		r.With(auth.RequirePermission(services.PermPortfoliosPartialApprove)).
			Post("/{portfolioID}/allocations/{versionID}/approve", handlers.ApproveAllocationHandler)

		// Which model this mandate follows, and how far it has drifted from
		// whatever target governs it — the model's, or its own allocation.
		r.With(auth.RequirePermission(services.PermPortfoliosAllocate)).
			Put("/{portfolioID}/model", handlers.AssignPortfolioModelHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/{portfolioID}/drift", handlers.PortfolioDriftHandler)

		// The numeric mandate that predates the IPS register.
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Put("/{portfolioID}/ips", handlers.UpsertIPSHandler)
	})

	// The Investment Policy Statement register: upload a draft, set its
	// bands, publish it. Publishing is restricted to Admin, CEO and the
	// Finance Manager, and the uploader may not be the publisher.
	r.Route("/ips", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermIPSRead)).
			Get("/", handlers.ListIPSHandler)
		r.With(auth.RequirePermission(services.PermIPSWrite)).
			Post("/", handlers.UploadIPSHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/mandates", handlers.ListIPSMandatesHandler)
		r.With(auth.RequirePermission(services.PermIPSRead)).
			Get("/{ipsID}", handlers.GetIPSHandler)
		r.With(auth.RequirePermission(services.PermIPSWrite)).
			Put("/{ipsID}/rules", handlers.SetIPSRulesHandler)
		r.With(auth.RequirePermission(services.PermIPSPublish)).
			Post("/{ipsID}/publish", handlers.PublishIPSHandler)
		r.With(auth.RequirePermission(services.PermIPSRead)).
			Get("/{ipsID}/preview", handlers.PreviewIPSHandler)
		r.With(auth.RequirePermission(services.PermIPSRead)).
			Get("/{ipsID}/download", handlers.DownloadIPSHandler)
	})

	// The firm's investment universe.
	r.Route("/asset-classes", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/", handlers.ListAssetClassesHandler)
		r.With(auth.RequirePermission(services.PermAssetClassesWrite)).
			Post("/", handlers.SaveAssetClassHandler)
		r.With(auth.RequirePermission(services.PermAssetClassesWrite)).
			Patch("/{classID}", handlers.SaveAssetClassHandler)

		// The universe's Cash Control segment — every debit and credit on
		// the custody cash accounts, consolidated. Not a class on the
		// register (see services.UniverseSegments), so it is addressed by
		// its own stable key rather than through {classID}.
		//
		// Read under orders:read, the permission every other segment's
		// detail is read under (see /orders/asset-class-summary), not the
		// accounting hub's own: this is the universe, and whoever can open
		// the Cash segment beside it already reads these very postings
		// there as that segment's custody cash statements. The same control
		// account stays on the accounting hub under accounting:read, where
		// it is read as a ledger control rather than as a segment.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/"+services.UniverseSegmentCashControl, handlers.CashControlAccountHandler)

		// Each class's default client/firm split: proposed by one user,
		// approved by another — the same maker-checker as every other
		// financial control, gated by the same permission the register
		// itself is edited under.
		r.With(auth.RequirePermission(services.PermAssetClassesWrite)).
			Get("/profit-share", handlers.ListAssetClassProfitSharesHandler)
		r.With(auth.RequirePermission(services.PermAssetClassesWrite)).
			Post("/profit-share", handlers.ProposeAssetClassProfitShareHandler)
		r.With(auth.RequirePermission(services.PermAssetClassesWrite)).
			Post("/profit-share/{id}/approve", handlers.ApproveAssetClassProfitShareHandler)
		r.With(auth.RequirePermission(services.PermAssetClassesWrite)).
			Post("/profit-share/{id}/reject", handlers.RejectAssetClassProfitShareHandler)
	})
}

// registerRiskRoutes covers the two risk assessments and the Board's risk
// appetite register. The owners are deliberately separate: Compliance screens
// the entity and decides on it, the Accountant prepares the books assessment
// and the Finance Manager reviews it, and neither rates the other's risk.
func registerRiskRoutes(r chi.Router) {
	r.Route("/risk-appetite", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermRiskAppetiteRead)).
			Get("/", handlers.RiskAppetiteHandler)
		r.With(auth.RequirePermission(services.PermRiskAppetiteRead)).
			Get("/versions", handlers.RiskAppetiteVersionsHandler)
		r.With(auth.RequirePermission(services.PermRiskAppetiteRead)).
			Get("/dashboard", handlers.RiskAppetiteDashboardHandler)
		// Editing works on a draft; the published version the gates read is
		// never touched in place.
		r.With(auth.RequirePermission(services.PermRiskAppetiteWrite)).
			Post("/draft", handlers.StartRiskAppetiteDraftHandler)
		r.With(auth.RequirePermission(services.PermRiskAppetiteWrite)).
			Patch("/limits/{limitID}", handlers.UpdateRiskLimitHandler)
		r.With(auth.RequirePermission(services.PermRiskAppetitePublish)).
			Post("/versions/{versionID}/publish", handlers.PublishRiskAppetiteHandler)
		r.With(auth.RequirePermission(services.PermRiskAppetiteWrite)).
			Post("/measurements", handlers.RecordMeasurementHandler)
	})

	r.Route("/screenings", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermComplianceRiskRead)).
			Get("/{screeningID}", handlers.GetScreeningHandler)
		r.With(auth.RequirePermission(services.PermComplianceRiskScreen)).
			Put("/{screeningID}/findings", handlers.RecordScreeningFindingsHandler)
		r.With(auth.RequirePermission(services.PermComplianceRiskScreen)).
			Post("/{screeningID}/complete", handlers.CompleteScreeningHandler)
		r.With(auth.RequirePermission(services.PermComplianceRiskDecide)).
			Post("/{screeningID}/decision", handlers.DecideScreeningHandler)
		r.With(auth.RequirePermission(services.PermComplianceRiskScreen)).
			Post("/{screeningID}/evidence", handlers.UploadScreeningEvidenceHandler)
		r.With(auth.RequirePermission(services.PermComplianceRiskRead)).
			Get("/{screeningID}/evidence/{evidenceID}/download", handlers.DownloadScreeningEvidenceHandler)
	})

	r.Route("/financial-risk", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermFinancialRiskRead)).
			Get("/{assessmentID}", handlers.GetFinancialRiskHandler)
		r.With(auth.RequirePermission(services.PermFinancialRiskAssess)).
			Put("/{assessmentID}/figures", handlers.UpdateFinancialFiguresHandler)
		r.With(auth.RequirePermission(services.PermFinancialRiskAssess)).
			Put("/{assessmentID}/checks", handlers.UpdateFinancialChecksHandler)
		// The copy behind a checklist item: submitting refuses a critical item
		// marked PASS with nothing attached to it.
		r.With(auth.RequirePermission(services.PermFinancialRiskAssess)).
			Post("/{assessmentID}/checks/{key}/evidence", handlers.UploadFinancialEvidenceHandler)
		r.With(auth.RequirePermission(services.PermFinancialRiskRead)).
			Get("/{assessmentID}/checks/{key}/evidence", handlers.DownloadFinancialEvidenceHandler)
		r.With(auth.RequirePermission(services.PermFinancialRiskAssess)).
			Delete("/{assessmentID}/checks/{key}/evidence", handlers.RemoveFinancialEvidenceHandler)
		r.With(auth.RequirePermission(services.PermFinancialRiskAssess)).
			Post("/{assessmentID}/submit", handlers.SubmitFinancialRiskHandler)
		// The reviewer is never the preparer; the service enforces that too.
		r.With(auth.RequirePermission(services.PermFinancialRiskReview)).
			Post("/{assessmentID}/review", handlers.ReviewFinancialRiskHandler)
	})

	r.Route("/risk", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermComplianceRiskRead)).
			Get("/compliance-queue", handlers.ComplianceQueueHandler)
		r.With(auth.RequirePermission(services.PermFinancialRiskRead)).
			Get("/financial-queue", handlers.FinancialQueueHandler)
	})

	// The customer AML/CFT/CPF risk model: the weighted factor grid, and the
	// assessments scored against it.
	//
	// Reading the grid rides on aml_risk:read, because an assessor has to see
	// what each factor counts for to rate it honestly. Changing it is held
	// apart under aml_risk:configure — administrators and the risk/compliance
	// desk — since the weights decide what every score means.
	r.Route("/aml-risk", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermAmlRiskRead)).
			Get("/factors", handlers.ListAmlRiskFactorsHandler)
		r.With(auth.RequirePermission(services.PermAmlRiskConfigure)).
			Post("/factors", handlers.CreateAmlRiskFactorHandler)
		r.With(auth.RequirePermission(services.PermAmlRiskConfigure)).
			Patch("/factors/{factorID}", handlers.UpdateAmlRiskFactorHandler)
		r.With(auth.RequirePermission(services.PermAmlRiskConfigure)).
			Put("/factors/{factorID}/rules", handlers.SetAmlRiskFactorRulesHandler)

		// What the onboarding form must ask beyond the template's own fields.
		// The onboarding clerk reads this to render the form, and holds
		// aml_risk:read for exactly that — they are told what to collect,
		// never what any answer counts for.
		r.With(auth.RequirePermission(services.PermAmlRiskRead)).
			Get("/questions", handlers.AmlOnboardingQuestionsHandler)

		// Scores the onboarding form as it stands, writing nothing — what the
		// capture form tabulates while the clerk is still filling it in.
		// Reads the grid and computes, so it rides on the read permission.
		r.With(auth.RequirePermission(services.PermAmlRiskRead)).
			Post("/preview", handlers.PreviewAmlAssessmentHandler)

		r.With(auth.RequirePermission(services.PermAmlRiskRead)).
			Get("/assessments/{assessmentID}", handlers.GetAmlAssessmentHandler)
		r.With(auth.RequirePermission(services.PermAmlRiskAssess)).
			Patch("/assessments/{assessmentID}", handlers.UpdateAmlAssessmentHandler)
		r.With(auth.RequirePermission(services.PermAmlRiskAssess)).
			Post("/assessments/{assessmentID}/submit", handlers.SubmitAmlAssessmentHandler)
		// The reviewer is never the preparer; the service enforces that too.
		r.With(auth.RequirePermission(services.PermAmlRiskReview)).
			Post("/assessments/{assessmentID}/review", handlers.ReviewAmlAssessmentHandler)
	})

	// The KYC override for a new client below the threshold. A historical
	// client needs none — they are outside the gate.
	r.Route("/kyc-exceptions", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermClientsRead)).
			Get("/", handlers.ListKycExceptionsHandler)
		r.With(auth.RequirePermission(services.PermKycExceptionApprove)).
			Post("/{exceptionID}/approve", handlers.ApproveKycExceptionHandler)
		r.With(auth.RequirePermission(services.PermKycExceptionApprove)).
			Post("/{exceptionID}/reject", handlers.RejectKycExceptionHandler)
		// A CEO or Finance Manager acknowledges what Compliance approved.
		r.With(auth.RequirePermission(services.PermPortfoliosActivate)).
			Post("/{exceptionID}/acknowledge", handlers.AcknowledgeKycExceptionHandler)
	})
}

// registerFundRoutes covers the funds: the vehicle, its participating
// clients, the asset classes it may hold and its holdings by valuation date.
func registerFundRoutes(r chi.Router) {
	r.Route("/funds", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/", handlers.ListFundsHandler)
		r.With(auth.RequirePermission(services.PermFundsWrite)).
			Post("/", handlers.CreateFundHandler)
		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/{fundID}", handlers.GetFundHandler)
		r.With(auth.RequirePermission(services.PermFundsWrite)).
			Patch("/{fundID}", handlers.UpdateFundHandler)

		// Admitting a client runs the same eligibility gate a portfolio does:
		// joining a fund is placing money.
		r.With(auth.RequirePermission(services.PermFundsAssignClients)).
			Post("/{fundID}/clients", handlers.AdmitClientHandler)
		r.With(auth.RequirePermission(services.PermFundsAssignClients)).
			Delete("/{fundID}/clients/{participationID}", handlers.ExitFundHandler)
		r.With(auth.RequirePermission(services.PermFundsWrite)).
			Put("/{fundID}/asset-classes", handlers.SetFundAssetClassesHandler)

		// Valuations and holdings. A valuation is a draft until it is
		// finalised, and a finalised one is never edited.
		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/{fundID}/valuations", handlers.ListFundValuationsHandler)
		r.With(auth.RequirePermission(services.PermFundsHoldingsWrite)).
			Post("/{fundID}/valuations", handlers.StartValuationHandler)
		r.With(auth.RequirePermission(services.PermFundsHoldingsWrite)).
			Post("/{fundID}/valuations/{valuationID}/holdings", handlers.AddHoldingHandler)
		// A statement keyed row by row, recorded as a whole.
		r.With(auth.RequirePermission(services.PermFundsHoldingsWrite)).
			Post("/{fundID}/valuations/{valuationID}/holdings/bulk", handlers.AddHoldingsHandler)
		r.With(auth.RequirePermission(services.PermFundsHoldingsWrite)).
			Post("/{fundID}/valuations/{valuationID}/holdings/import", handlers.ImportHoldingsHandler)
		r.With(auth.RequirePermission(services.PermFundsHoldingsWrite)).
			Delete("/{fundID}/valuations/{valuationID}/holdings/{holdingID}", handlers.DeleteHoldingHandler)
		r.With(auth.RequirePermission(services.PermFundsHoldingsWrite)).
			Post("/{fundID}/valuations/{valuationID}/finalise", handlers.FinaliseValuationHandler)

		// The holdings report, in the shape the custodian extract prints.
		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/{fundID}/holdings", handlers.FundHoldingsHandler)
		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/{fundID}/holdings.csv", handlers.FundHoldingsCSVHandler)
		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/{fundID}/holdings.xlsx", handlers.FundHoldingsExcelHandler)
		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/{fundID}/holdings.pdf", handlers.FundHoldingsPDFHandler)

		// The fund divided among the people who own it: units held, what a
		// unit is worth at the last valuation, and each holder's share of
		// what the fund earned.
		r.With(auth.RequirePermission(services.PermFundsRead)).
			Get("/{fundID}/unit-holders", handlers.FundUnitHoldersHandler)
	})
}

// registerCustodianRoutes exposes the custodian register. It sits under the
// portfolio permissions because a custodian only exists to be named on a
// portfolio, and whoever may set one up may name where its assets are held.
func registerCustodianRoutes(r chi.Router) {
	r.Route("/custodians", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/", handlers.ListCustodiansHandler)
		// Where a placement in a given custodian and currency actually
		// lands — ahead of posting anything, for the portfolio edit dialog
		// to show against the placement amount.
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/cash-account", handlers.ResolveCustodyCashAccountHandler)
		// Every account that lookup could ever land on, so a picker can
		// offer the account itself as a direct choice.
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/cash-accounts", handlers.ListCustodyCashAccountsHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Post("/", handlers.CreateCustodianHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Patch("/{custodianID}", handlers.UpdateCustodianHandler)

		// The custodian's own daily cash statement, reconciled against the
		// ledger on upload so a disagreement is caught the day it appears
		// rather than at the next valuation.
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Post("/{custodianID}/cash-statements", handlers.UploadCustodianCashStatementHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/{custodianID}/cash-statements", handlers.ListCustodianCashStatementsHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/{custodianID}/cash-statements/{statementID}", handlers.GetCustodianCashStatementHandler)
	})
}

func registerOrderRoutes(r chi.Router) {
	r.Route("/orders", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/", handlers.ListOrdersHandler)
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/asset-class-summary", handlers.AssetClassSummaryHandler)
		// Reach-back for an order raised before its own approval posted a
		// principal draw-down automatically — see
		// services.BackfillOrderPlacementJournals. Takes the posting right,
		// not the order-create one: it puts a placement's cash movement on
		// the books the same as any other ledger entry does.
		r.With(auth.RequirePermission(services.PermAccountingPost)).
			Post("/backfill-placements", handlers.BackfillOrderPlacementsHandler)
		// The profit a placement earns over its own term, month by month:
		// one deposit's schedule, and every deposit one client holds rolled
		// up into a single calendar. Both are reading the blotter, so both
		// sit behind the same permission as the rest of it.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/fixed-deposit-schedule", handlers.ClientFixedDepositScheduleHandler)
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}/activity", handlers.FixedDepositPlacementActivityHandler)
		// One order exactly as it is on file — what an edit form seeds
		// itself from.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}", handlers.OrderDetailHandler)
		// What the capture form needs to raise an order in any one class.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/capture-spec", handlers.OrderCaptureSpecsHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/", handlers.CreateOrderHandler)
		// Corrects an order's own terms — refused once anything has posted
		// against it or it has rolled over; see UpdateOrder.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Patch("/{orderID}", handlers.UpdateOrderHandler)

		// The pre-trade simulation, against one order's own terms — Sprint 8.
		// Held at the same grant as raising the order it precedes, since
		// running a check is exactly that: looking before committing to it.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/pre-trade-check", handlers.RunOrderPreTradeCheckHandler)

		r.With(auth.RequirePermission(services.PermOrdersCheck)).
			Post("/{orderID}/check", handlers.CheckOrderHandler)
		r.With(auth.RequirePermission(services.PermOrdersApprove)).
			Post("/{orderID}/approve", handlers.ApproveOrderHandler)
		r.With(auth.RequireAnyPermission(services.PermOrdersCheck, services.PermOrdersApprove)).
			Post("/{orderID}/reject", handlers.RejectOrderHandler)
		// Ordinary management of a placement over its life, the same
		// authority as raising one in the first place.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/rollover", handlers.RolloverOrderHandler)
		// Stricter than raising a rollover: it reverses ledger postings and
		// deletes the successor outright, the same authority DeleteOrder
		// itself demands.
		r.With(auth.RequirePermission(services.PermOrdersApprove)).
			Post("/{orderID}/reverse-rollover", handlers.ReverseRolloverHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/liquidate", handlers.LiquidateOrderHandler)
		// Every still-posted profit receipt against this one order — see
		// ListProfitReceivedHandler for why this carries no permission check.
		r.Get("/{orderID}/profit-received", handlers.ListProfitReceivedHandler)
		// Crediting what a fixed deposit has earned so far, without closing
		// it out — the same authority as the two above.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/push-profit", handlers.PushFixedDepositProfitHandler)
		// Accruing without receiving: the income and its fee and tax payables
		// are raised when the period ends, the cash is recorded when it lands.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/accrue-profit", handlers.AccrueProfitHandler)
		// Seeding a historical placement's already-accrued profit at
		// cutover — a one-time figure, so the same authority that can place
		// and correct an order in the first place.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/opening-accrued-profit", handlers.SetOpeningAccruedProfitHandler)
		// A sukuk's own equivalent: collecting a coupon as it falls due,
		// one at a time or the whole backlog in one go.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/collect-coupon", handlers.CollectSukukCouponHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/collect-all-coupons", handlers.CollectAllSukukCouponsHandler)
		// A special fund has no equivalent here on purpose. Its profit is
		// declared by the fund manager for the whole holding, one month at a
		// time, never against a single subscription — so it is recorded and
		// posted through the fund's own monthly schedule under
		// /api/special-fund, not through an order.
		//
		// The same three moves over a financing facility's life: collecting a
		// repayment as it falls due, closing the facility out once it is
		// settled early or written off, and renegotiating how its profit
		// divides. A facility runs for years where a deposit runs for months,
		// so unlike a deposit's its split may change while it is open — which
		// is why that last one is an endpoint at all.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/record-repayment", handlers.RecordPrivateFinancingRepaymentHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/close-facility", handlers.LiquidatePrivateFinancingHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Patch("/{orderID}/profit-split", handlers.UpdatePrivateFinancingSplitHandler)
		// The same day-one correction a fixed deposit's rate gets (below),
		// for a facility's own rate — wrong from the start, not renegotiated
		// from some repayment onward.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Patch("/{orderID}/private-financing-rate", handlers.CorrectPrivateFinancingRateHandler)
		// A Wakala deposit rolling over monthly to an annual maturity can be
		// repriced between legs without being closed out and raised afresh
		// each time — the same dated-change pattern a facility's own split
		// and a lease's own rent rate use.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/rate-changes", handlers.AddFixedDepositRateChangeHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Delete("/{orderID}/rate-changes/{month}", handlers.RemoveFixedDepositRateChangeHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Patch("/{orderID}/fixed-deposit-rate", handlers.CorrectFixedDepositRateHandler)
		// A deposit's own client/bank split, renegotiated from the month
		// named onward — the same dated-change pattern as the rate changes
		// just above and a facility's own profit split (profit-split). Months
		// already scheduled or posted keep the split they were struck at.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/share-changes", handlers.AddFixedDepositShareChangeHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Delete("/{orderID}/share-changes/{month}", handlers.RemoveFixedDepositShareChangeHandler)
		// A sukuk holding's own client/bank split — the same dated-change
		// pattern as the deposit split just above. Coupons already
		// collected keep the split they were struck at.
		//
		// A special fund's split is not here: it is one of the four rates
		// its own schedule is worked out under, held per fund under
		// /api/special-fund/settings, where a change reaches only the
		// months not yet closed.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/sukuk-share-changes", handlers.AddSukukShareChangeHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Delete("/{orderID}/sukuk-share-changes/{month}", handlers.RemoveSukukShareChangeHandler)
		// A sukuk's own day-one rate correction — the same mechanics as a
		// fixed deposit's own fixed-deposit-rate above.
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Patch("/{orderID}/sukuk-rate", handlers.CorrectSukukRateHandler)
		// Stricter than reject: removes the record entirely rather than
		// leaving it on file with a decision against it.
		r.With(auth.RequirePermission(services.PermOrdersApprove)).
			Delete("/{orderID}", handlers.DeleteOrderHandler)

		// Supporting documents — facility agreements, security, board
		// resolutions. Whoever may raise an order may file its paperwork;
		// whoever may read the blotter may read it.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}/profit-schedule", handlers.FixedDepositProfitScheduleHandler)
		// A sukuk's own equivalent: the coupon calendar, what each date
		// pays, and which of them have already been collected.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}/coupon-schedule", handlers.SukukCouponScheduleHandler)
		// A facility's own equivalent: what it amortises on, period by period.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}/repayment-schedule", handlers.PrivateFinancingScheduleHandler)
		// The pricing breakdown behind one sukuk order — what the investment
		// universe opens into when a sukuk placement is clicked.
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}/sukuk", handlers.SukukOrderDetailHandler)
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}/documents", handlers.ListOrderDocumentsHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/{orderID}/documents", handlers.UploadOrderDocumentHandler)
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/{orderID}/documents/{documentID}/download", handlers.DownloadOrderDocumentHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Delete("/{orderID}/documents/{documentID}", handlers.DeleteOrderDocumentHandler)
	})

	r.Route("/approvals", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermApprovalsRead)).
			Get("/", handlers.ListApprovalsHandler)
	})
}

// registerSpecialFundRoutes wires the special fund register and its monthly
// schedule.
//
// A special fund is the one class whose profit the firm does not compute:
// the fund manager declares what the holding earned and what it is worth,
// and the custodian charges on that declared value. So the two figures are
// recorded against the fund month by month rather than derived from an
// order, which is why this is its own group and not another verb on the
// blotter.
//
// Three permissions, deliberately apart. Reading is the blotter's own, since
// a schedule is a view of placements already on it. Recording a month is
// desk capture, so it takes the same permission raising an order does.
// Closing a month posts to the general ledger — income recognised, the
// custodian's charge accrued, SIBK's share taken — so it takes the ledger's
// own posting permission, and whoever records a month cannot thereby sign it
// off. The four rates a fund is worked out under are commercial terms, so
// they sit behind the same permission as the asset-class profit-share
// register they mirror.
func registerSpecialFundRoutes(r chi.Router) {
	r.Route("/special-fund", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/", handlers.ListSpecialFundsHandler)
		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/schedule", handlers.SpecialFundScheduleHandler)

		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/months", handlers.RecordSpecialFundMonthHandler)
		// Closing is an accounting act, not a capture: it posts the month
		// and freezes it. A month already closed is never reopened here —
		// undoing one is reversing a posted entry, which the ledger's own
		// reversal is for.
		r.With(auth.RequirePermission(services.PermAccountingPost)).
			Post("/months/close", handlers.CloseSpecialFundMonthHandler)

		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/settings", handlers.SpecialFundSettingsHandler)
		r.With(auth.RequirePermission(services.PermAssetClassesWrite)).
			Put("/settings", handlers.SaveSpecialFundSettingsHandler)
	})
}

// registerPropertyRoutes wires the investment property module. The register —
// properties, tenants, leases, valuations, paperwork — is portfolio data and
// takes the portfolio permissions. Rent invoices, rent receipts and property
// costs post to the ledger the moment they are entered, so they take the
// accounting write permission the invoice and bill screens demand.
func registerPropertyRoutes(r chi.Router) {
	r.Route("/property", func(r chi.Router) {
		r.Use(auth.Authenticate)
		read := auth.RequirePermission(services.PermPortfoliosRead)
		write := auth.RequirePermission(services.PermPortfoliosWrite)
		post := auth.RequirePermission(services.PermAccountingWrite)

		r.With(read).Get("/summary", handlers.PropertySummaryHandler)

		r.With(read).Get("/properties", handlers.ListPropertiesHandler)
		r.With(write).Post("/properties", handlers.CreatePropertyHandler)
		r.With(write).Patch("/properties/{propertyID}", handlers.UpdatePropertyHandler)
		r.With(read).Get("/properties/{propertyID}/documents", handlers.ListPropertyDocumentsHandler)
		r.With(write).Post("/properties/{propertyID}/documents", handlers.UploadPropertyDocumentHandler)
		r.With(read).Get("/properties/{propertyID}/documents/{documentID}/download", handlers.DownloadPropertyDocumentHandler)
		r.With(write).Delete("/properties/{propertyID}/documents/{documentID}", handlers.DeletePropertyDocumentHandler)
		r.With(read).Get("/documents", handlers.ListAllPropertyDocumentsHandler)

		r.With(read).Get("/tenants", handlers.ListTenantsHandler)
		r.With(write).Post("/tenants", handlers.CreateTenantHandler)
		r.With(read).Get("/leases", handlers.ListLeasesHandler)
		r.With(write).Post("/leases", handlers.CreateLeaseHandler)
		// What one lease bills over its whole term — the quarterly invoices
		// it escalates through, and how the rent in each divides. Reading
		// the register, so the same permission as the rest of it.
		r.With(read).Get("/leases/{leaseID}/rent-schedule", handlers.RentScheduleHandler)
		// Dated renegotiations of a lease's rent share and rent rate — the
		// same pattern a facility's split uses — plus the base share in
		// force before any of them.
		r.With(write).Post("/leases/{leaseID}/share-changes", handlers.AddLeaseShareChangeHandler)
		r.With(write).Delete("/leases/{leaseID}/share-changes/{month}", handlers.RemoveLeaseShareChangeHandler)
		r.With(write).Patch("/leases/{leaseID}/share", handlers.UpdateLeaseBaseShareHandler)
		r.With(write).Post("/leases/{leaseID}/rate-changes", handlers.AddLeaseRateChangeHandler)
		r.With(write).Delete("/leases/{leaseID}/rate-changes/{month}", handlers.RemoveLeaseRateChangeHandler)

		r.With(read).Get("/rent-invoices", handlers.ListRentInvoicesHandler)
		r.With(post).Post("/rent-invoices", handlers.CreateRentInvoiceHandler)
		r.With(post).Post("/rent-invoices/{invoiceID}/payments", handlers.ReceiveRentPaymentHandler)

		r.With(read).Get("/expenses", handlers.ListPropertyExpensesHandler)
		r.With(post).Post("/expenses", handlers.CreatePropertyExpenseHandler)

		r.With(read).Get("/valuations", handlers.ListValuationsHandler)
		r.With(write).Post("/valuations", handlers.RecordValuationHandler)
	})
}

func registerAdminRoutes(r chi.Router) {
	r.Route("/admin", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermAdminUsers)).
			Get("/users", handlers.ListUsersHandler)
		r.With(auth.RequirePermission(services.PermAdminUsers)).
			Patch("/users/{userID}/role", handlers.AssignRoleHandler)

		// Account control. Suspension is the everyday lever — it locks the
		// account out at once and is reversible; deletion is refused for any
		// account the business data still refers to.
		r.With(auth.RequirePermission(services.PermAdminUsers)).
			Post("/users/{userID}/suspend", handlers.SuspendUserHandler)
		r.With(auth.RequirePermission(services.PermAdminUsers)).
			Post("/users/{userID}/reinstate", handlers.ReinstateUserHandler)
		r.With(auth.RequirePermission(services.PermAdminUsers)).
			Delete("/users/{userID}", handlers.DeleteUserHandler)
		r.With(auth.RequirePermission(services.PermAdminRoles)).
			Get("/roles", handlers.ListRolesHandler)
		// Replaces the role's whole grant set, so one call assigns and revokes.
		// ADMIN and DEFAULT USER are fixed and refused.
		r.With(auth.RequirePermission(services.PermAdminRoles)).
			Put("/roles/{roleID}/permissions", handlers.SetRolePermissionsHandler)
		r.With(auth.RequirePermission(services.PermAdminRoles)).
			Get("/permissions", handlers.ListPermissionsHandler)

		// Maker-checker and the figures source. Read by every screen that
		// captures money; changed by an administrator only.
		r.Get("/settings", handlers.SystemSettingsHandler)
		r.With(auth.RequirePermission(services.PermAdminSettings)).
			Put("/settings", handlers.UpdateSystemSettingsHandler)
	})
}
