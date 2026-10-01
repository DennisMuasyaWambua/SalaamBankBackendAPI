package services

import (
	"fmt"
	"log/slog"
	"time"

	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services/pdf"
)

// EmailPortfolioReportInput is what the frontend posts once the signer has
// finished signing on the pad, asking the signed-off Portfolio Statement to
// be emailed to whichever address the user enters.
type EmailPortfolioReportInput struct {
	RecipientEmail string `json:"recipient_email"`
	SignerName     string `json:"signer_name"`
	SignedAt       string `json:"signed_at"` // ISO 8601, as captured on the sign pad
	// The client the report was scoped to on screen, blank for the whole
	// book. The attachment is built to match, so a client-scoped statement
	// cannot go out carrying every other client's portfolios.
	ClientID string `json:"client_id"`
}

// EmailPortfolioReport rebuilds the portfolio statement PDF and emails it to
// the caller-supplied recipient, with a short note recording who signed it
// and when.
func EmailPortfolioReport(actor *models.User, input EmailPortfolioReportInput) error {
	var recipient string
	if err := setEmail(&recipient, input.RecipientEmail, "Recipient email"); err != nil {
		return err
	}
	if recipient == "" {
		return BadRequest("Recipient email is required")
	}

	// Outbound mail logs the message and reports success when SMTP is not
	// configured. That suits the password-reset sweep, where nothing is
	// waiting on it, but not this: someone asked for a report to reach a
	// named recipient and would otherwise be told it had been sent when it
	// never left the building.
	if !mail.Configured() {
		slog.Error("Report email refused: outbound mail is not configured",
			"recipient", recipient, "actor", actor.Email)
		return ServiceUnavailable("Outbound email is not configured on this server, so the " +
			"report could not be sent. Set SMTP_HOST and the SMTP credentials, then try again.")
	}

	signedAt := input.SignedAt
	if signedAt == "" {
		signedAt = time.Now().Format(time.RFC1123)
	}
	signerName := input.SignerName
	if signerName == "" {
		signerName = actor.Name
	}

	// Scoped to the client the signer was looking at; "" is the whole book,
	// the same scope the on-demand download of this statement uses.
	portfolios, err := ListPortfolios(input.ClientID)
	if err != nil {
		return err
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
	// The statement is headed by whose holdings it covers — the client when
	// it is scoped to one, not whoever happened to sign it.
	heading := "All portfolios"
	if input.ClientID != "" {
		names, err := clientNameLookup()
		if err != nil {
			return err
		}
		if name := names[input.ClientID]; name != "" {
			heading = name
		} else if len(portfolios) > 0 {
			heading = portfolios[0].ClientName
		}
	}

	document, err := pdf.BuildPortfolioStatementPDF(pdf.StatementData{
		ClientName:  heading,
		GeneratedAt: time.Now(),
		Portfolios:  rows,
		Allocation:  []pdf.AllocationSlice{},
	})
	if err != nil {
		return err
	}

	body := fmt.Sprintf(
		"The Portfolio Statement signed by %s on %s is attached.\n\n"+
			"This is an automated message from the Reporting Centre.",
		signerName, signedAt,
	)
	attachment := mail.Attachment{
		Filename:    "portfolio-statement-" + time.Now().Format("2006-01-02") + ".pdf",
		ContentType: "application/pdf",
		Data:        document,
	}
	if err := mail.SendWithAttachment(recipient, "Your signed Portfolio Statement", body, attachment); err != nil {
		return err
	}

	RecordAudit(actor, AuditModulePortfolios, "Emailed signed report",
		"portfolio-statement", fmt.Sprintf("Sent to %s", recipient))
	return nil
}
