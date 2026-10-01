package services

import (
	"fmt"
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

	signedAt := input.SignedAt
	if signedAt == "" {
		signedAt = time.Now().Format(time.RFC1123)
	}
	signerName := input.SignerName
	if signerName == "" {
		signerName = actor.Name
	}

	// "" lists every portfolio, same scope PortfolioStatementPDFHandler uses
	// for the on-demand download of this same statement.
	portfolios, err := ListPortfolios("")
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
	document, err := pdf.BuildPortfolioStatementPDF(pdf.StatementData{
		ClientName:  actor.Name,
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
