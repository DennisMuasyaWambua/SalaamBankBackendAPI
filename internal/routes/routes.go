package routes

import (
	"fundmanagementbackend/internal/handlers"

	"github.com/go-chi/chi/v5"
)

func RegisterRoutes(r *chi.Mux) {

	r.Route("/api", func(r chi.Router) {
		RegisterAuthenticationRoutes(r)
	})

}

func RegisterAuthenticationRoutes(r chi.Router) {
	r.Route("/auth", func(r chi.Router) {
		r.Post("/register", handlers.ManualRegistrationHandler)

	})
}
