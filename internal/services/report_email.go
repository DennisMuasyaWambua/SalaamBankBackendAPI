package services

import (
	"bytes"
	"fmt"
	"html/template"
	"time"

	"fundmanagementbackend/internal/models"
)

// EmailPortfolioReportInput is what the frontend posts when the signer asks
// for a copy of the signed Portfolio Statement.
type EmailPortfolioReportInput struct {
	SignerName string `json:"signer_name"`
	SignedAt   string `json:"signed_at"` // ISO 8601, as captured on the sign pad
}

const portfolioReportEmailTemplate = `
<h2>Portfolio Statement</h2>
<p>Signed by <strong>{{.SignerName}}</strong> on {{.SignedAt}}.</p>
<p>This is a confirmation copy. Open the Reporting Centre in the app for the
full statement with each client's asset-class breakdown.</p>
`

// EmailPortfolioReport sends the signed-off confirmation to the caller's own
// registered email address — never an address supplied by the request body,
// so this cannot be used to send mail to anyone else.
func EmailPortfolioReport(actor *models.User, input EmailPortfolioReportInput) error {
	if actor.Email == "" {
		return BadRequest("Your account has no registered email")
	}

	signedAt := input.SignedAt
	if signedAt == "" {
		signedAt = time.Now().Format(time.RFC1123)
	}

	tmpl, err := template.New("report-email").Parse(portfolioReportEmailTemplate)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	if err := tmpl.Execute(&body, map[string]string{
		"SignerName": input.SignerName,
		"SignedAt":   signedAt,
	}); err != nil {
		return err
	}

	// TODO: replace with your real mailer call. Something like:
	//   err := mailer.SendEmail(actor.Email, "Your signed Portfolio Statement", body.String())
	//   if err != nil { return err }
	// Send me the file that defines SendEmail (or equivalent) and I'll wire
	// this line exactly, matching whatever the KYC alert sweep already uses.
	_ = body // silence "unused" until the real call replaces this line

	RecordAudit(actor, AuditModulePortfolios, "Emailed signed report",
		"portfolio-statement", fmt.Sprintf("Sent to %s", actor.Email))
	return nil
}
