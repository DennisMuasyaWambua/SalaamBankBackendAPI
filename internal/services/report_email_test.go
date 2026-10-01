package services

import (
	"errors"
	"net/http"
	"testing"

	"fundmanagementbackend/internal/models"
)

// Emailing a signed report is a foreground request: somebody typed an address
// and is waiting for the document to arrive at it. The mail package logs and
// returns success when SMTP is unset — right for the password-reset sweep,
// wrong here — so what is pinned below is that this path refuses instead of
// reporting a delivery that never happened.
//
// Both refusals land before the database is touched, so no connection is
// needed to check them.

func signer() *models.User {
	return &models.User{Name: "A Signer", Email: "signer@example.com"}
}

func TestEmailPortfolioReportRefusesWhenOutboundMailIsNotConfigured(t *testing.T) {
	t.Setenv("SMTP_HOST", "")

	err := EmailPortfolioReport(signer(), EmailPortfolioReportInput{
		RecipientEmail: "client@example.com",
	})
	if err == nil {
		t.Fatal("reported the report as sent with no mailer configured — it never left the building")
	}

	var problem *Error
	if !errors.As(err, &problem) {
		t.Fatalf("err = %v, want a service error carrying a status", err)
	}
	if problem.Status != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d: the server cannot carry the request out as configured, "+
			"which is not the caller asking for something wrong",
			problem.Status, http.StatusServiceUnavailable)
	}
}

func TestEmailPortfolioReportRequiresAnAddressItCanSendTo(t *testing.T) {
	t.Setenv("SMTP_HOST", "")

	for _, recipient := range []string{"", "   ", "not-an-address", "@example.com"} {
		err := EmailPortfolioReport(signer(), EmailPortfolioReportInput{RecipientEmail: recipient})

		var problem *Error
		if !errors.As(err, &problem) {
			t.Errorf("recipient %q: err = %v, want a service error", recipient, err)
			continue
		}
		// A bad address is the caller's to fix, so it must not be reported as
		// the server being unable to send.
		if problem.Status != http.StatusBadRequest {
			t.Errorf("recipient %q: status = %d, want %d", recipient, problem.Status, http.StatusBadRequest)
		}
	}
}
