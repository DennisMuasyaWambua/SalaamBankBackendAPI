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
		registerPortfolioRoutes(r)
		registerOrderRoutes(r)
		registerOperationsRoutes(r)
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

func registerAuthRoutes(r chi.Router) {
	r.Route("/auth", func(r chi.Router) {
		r.Post("/register", handlers.ManualRegistrationHandler)
		r.Post("/login", handlers.LoginHandler)

		// Microsoft (Entra ID) sign-in: the browser is redirected through these
		// two, then the frontend server redeems the handoff code over a back
		// channel.
		r.Get("/oauth/microsoft", handlers.OauthStartHandler)
		r.Get("/oauth/microsoft/callback", handlers.OauthCallbackHandler)
		r.Post("/oauth/exchange", handlers.OauthExchangeHandler)

		r.With(auth.Authenticate).Get("/me", handlers.MeHandler)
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
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Post("/documents", handlers.AddDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsVerifyKYC)).
				Post("/documents/{checklistID}/verify", handlers.VerifyDocumentHandler)
			r.With(auth.RequirePermission(services.PermClientsWrite)).
				Put("/objectives", handlers.SetObjectivesHandler)
		})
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
	})

	r.Route("/approvals", func(r chi.Router) {
		r.Use(auth.Authenticate)
		r.With(auth.RequirePermission(services.PermApprovalsRead)).
			Get("/", handlers.ListApprovalsHandler)
	})
}

func registerAdminRoutes(r chi.Router) {
	r.Route("/admin", func(r chi.Router) {
		r.Use(auth.Authenticate)

		r.With(auth.RequirePermission(services.PermAdminUsers)).
			Get("/users", handlers.ListUsersHandler)
		r.With(auth.RequirePermission(services.PermAdminUsers)).
			Patch("/users/{userID}/role", handlers.AssignRoleHandler)
		r.With(auth.RequirePermission(services.PermAdminRoles)).
			Get("/roles", handlers.ListRolesHandler)
		r.With(auth.RequirePermission(services.PermAdminRoles)).
			Get("/permissions", handlers.ListPermissionsHandler)
	})
}
