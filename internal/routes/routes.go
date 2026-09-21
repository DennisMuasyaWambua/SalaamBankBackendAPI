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
		registerPortfolioRoutes(r)
		registerCustodianRoutes(r)
		registerOrderRoutes(r)
		registerPropertyRoutes(r)
		registerOperationsRoutes(r)
		registerAccountingRoutes(r)
		registerFXRoutes(r)
		registerSearchRoutes(r)
		registerAuditRoutes(r)
		registerAdminRoutes(r)
	})
}

func registerOperationsRoutes(r chi.Router) {
	r.Route("/reports", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Get("/", handlers.ListReportsHandler)
		r.With(auth.RequirePermission(services.PermReportsGenerate)).
			Get("/{kind}", handlers.GenerateReportHandler)
	})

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

// registerAccountingRoutes wires the accounting hub. Reading the ledger, writing
// a movement and posting one to the ledger are three separate permissions, so a
// maker cannot also be the checker that lets an entry reach the statements.
func registerAccountingRoutes(r chi.Router) {
	r.Route("/accounting", func(r chi.Router) {
		r.Use(auth.Authenticate)

		read := auth.RequirePermission(services.PermAccountingRead)
		write := auth.RequirePermission(services.PermAccountingWrite)
		post := auth.RequirePermission(services.PermAccountingPost)

		r.With(read).Get("/summary", handlers.AccountingSummaryHandler)

		r.With(read).Get("/accounts", handlers.ListLedgerAccountsHandler)
		r.With(write).Post("/accounts", handlers.CreateLedgerAccountHandler)

		r.With(read).Get("/transactions", handlers.ListTransactionsHandler)
		r.With(write).Post("/transactions", handlers.CreateTransactionHandler)
		r.With(post).Post("/transactions/{transactionID}/post", handlers.PostTransactionHandler)
		r.With(post).Post("/transactions/{transactionID}/reverse", handlers.ReverseTransactionHandler)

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

		r.With(read).Get("/client-funds", handlers.FundsLedgerHandler)
		r.With(read).Get("/statement", handlers.ClientStatementHandler)
		r.With(read).Get("/investments", handlers.InvestmentAccountingHandler)
		r.With(read).Get("/journal", handlers.GeneralLedgerHandler)
		r.With(read).Get("/trial-balance", handlers.TrialBalanceHandler)
		r.With(read).Get("/profit-and-loss", handlers.ProfitAndLossHandler)
		r.With(read).Get("/balance-sheet", handlers.BalanceSheetHandler)
		r.With(read).Get("/reconciliation", handlers.AccountingReconciliationHandler)
	})
}

// registerFXRoutes exposes the published exchange rates.
//
// This is the one authenticated route that names no permission, and
// deliberately: the figures are a central bank's public daily publication, not
// client or position data, and every screen that renders money may need them.
// Gating them behind a domain permission would only mean a role could see an
// amount but not the rate it was converted at.
func registerFXRoutes(r chi.Router) {
	r.Route("/fx", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.Get("/rates", handlers.ExchangeRatesHandler)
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

		// Password reset: request a link, then redeem it. Both are public — the
		// token in the second call is the credential.
		r.Post("/forgot-password", handlers.ForgotPasswordHandler)
		r.Post("/reset-password", handlers.ResetPasswordHandler)

		// Microsoft (Entra ID) sign-in: the browser is redirected through these
		// two, then the frontend server redeems the handoff code over a back
		// channel.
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
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Post("/", handlers.CreatePortfolioHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/{portfolioID}", handlers.GetPortfolioHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Put("/{portfolioID}/ips", handlers.UpsertIPSHandler)
	})

	r.Route("/ips", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermPortfoliosRead)).
			Get("/", handlers.ListIPSHandler)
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
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Post("/", handlers.CreateCustodianHandler)
		r.With(auth.RequirePermission(services.PermPortfoliosWrite)).
			Patch("/{custodianID}", handlers.UpdateCustodianHandler)
	})
}

func registerOrderRoutes(r chi.Router) {
	r.Route("/orders", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermOrdersRead)).
			Get("/", handlers.ListOrdersHandler)
		r.With(auth.RequirePermission(services.PermOrdersCreate)).
			Post("/", handlers.CreateOrderHandler)

		// Maker, checker and approver are separate permissions on purpose; the
		// service layer additionally refuses to let one person hold two of the
		// three roles on the same order.
		r.With(auth.RequirePermission(services.PermOrdersCheck)).
			Post("/{orderID}/check", handlers.CheckOrderHandler)
		r.With(auth.RequirePermission(services.PermOrdersApprove)).
			Post("/{orderID}/approve", handlers.ApproveOrderHandler)
		r.With(auth.RequireAnyPermission(services.PermOrdersCheck, services.PermOrdersApprove)).
			Post("/{orderID}/reject", handlers.RejectOrderHandler)

		// Supporting documents — facility agreements, security, board
		// resolutions. Whoever may raise an order may file its paperwork;
		// whoever may read the blotter may read it.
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
		r.With(read).Get("/properties/{propertyID}/documents", handlers.ListPropertyDocumentsHandler)
		r.With(write).Post("/properties/{propertyID}/documents", handlers.UploadPropertyDocumentHandler)
		r.With(read).Get("/properties/{propertyID}/documents/{documentID}/download", handlers.DownloadPropertyDocumentHandler)
		r.With(write).Delete("/properties/{propertyID}/documents/{documentID}", handlers.DeletePropertyDocumentHandler)
		r.With(read).Get("/documents", handlers.ListAllPropertyDocumentsHandler)

		r.With(read).Get("/tenants", handlers.ListTenantsHandler)
		r.With(write).Post("/tenants", handlers.CreateTenantHandler)
		r.With(read).Get("/leases", handlers.ListLeasesHandler)
		r.With(write).Post("/leases", handlers.CreateLeaseHandler)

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
	})
}
