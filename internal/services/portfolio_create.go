package services

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Creating a portfolio. The wizard's four steps land here as one call: the
// client, the mandate, the allocation and whether to activate. The gate is
// re-run server-side — the screen's answer is never trusted — and the state
// of the client's file at activation is frozen onto the portfolio so a later
// change never rewrites the decision that was taken.

type AssignmentInput struct {
	UserID int64  `json:"user_id"`
	Role   string `json:"role"`
}

// NewPortfolioInput is the wizard in one payload.
type NewPortfolioInput struct {
	ClientID        string  `json:"client_id"`
	Name            string  `json:"name"`
	MandateType     string  `json:"mandate_type"`
	PlacementAmount float64 `json:"placement_amount"`
	Currency        string  `json:"currency"`
	CustodianID     string  `json:"custodian_id"`
	Custodian       string  `json:"custodian"`
	ManagerID       int64   `json:"manager_id"`
	IPSDocumentID   string  `json:"ips_document_id"`
	FundID          string  `json:"fund_id"`
	// A legacy capture records what the firm already holds.
	InceptionDate   string `json:"inception_date"`
	LegacyReference string `json:"legacy_reference"`

	Assignments []AssignmentInput `json:"assignments"`
	Allocation  *AllocationInput  `json:"allocation"`
	Activate    bool              `json:"activate"`
}

// PortfolioResult is what the caller gets back: the portfolio, the gate's
// verdict and anything the allocation flagged.
type PortfolioResult struct {
	models.Portfolio
	ClientName  string                             `json:"client_name"`
	Eligibility *Eligibility                       `json:"eligibility"`
	Allocation  *models.PortfolioAllocationVersion `json:"allocation,omitempty"`
	Warnings    []string                           `json:"warnings"`
}

// NewPortfolio creates a portfolio, and activates it when the gate allows.
func NewPortfolio(actor *models.User, input NewPortfolioInput) (*PortfolioResult, error) {
	profile, err := loadClient(DB, input.ClientID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, BadRequest("A portfolio needs a name")
	}
	if input.PlacementAmount < 0 {
		return nil, BadRequest("The placement cannot be negative")
	}

	legacy := profile.OnboardingSource == OnboardingSourceHardCopy
	eligibility, err := evaluateEligibility(profile, input.PlacementAmount)
	if err != nil {
		return nil, err
	}
	// Portfolio activation carries no KYC, compliance-screening or
	// financial-risk restriction, adverse findings included — the one thing
	// still required is that the client has been approved at all.
	if eligibility.State == EligibilityBlocked && eligibility.Code == CodeClientNotActive {
		return nil, &Error{Status: 400, Message: eligibility.Reason}
	}
	if legacy {
		if strings.TrimSpace(input.InceptionDate) == "" {
			return nil, BadRequest("A historical portfolio needs the date it was taken on")
		}
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	inception, err := optionalDate(input.InceptionDate)
	if err != nil {
		return nil, err
	}
	if inception != nil && *inception > time.Now().Format(dateLayout) {
		return nil, BadRequest("The inception date cannot be in the future")
	}
	custodian, err := resolveCustodian(input.CustodianID, input.Custodian)
	if err != nil {
		return nil, err
	}

	managerID := input.ManagerID
	if managerID == 0 {
		managerID = actor.ID
	}

	portfolio := models.Portfolio{
		ID:               uuid.NewString(),
		ClientID:         profile.ClientID,
		ManagerID:        managerID,
		Name:             strings.TrimSpace(input.Name),
		MandateType:      strings.TrimSpace(input.MandateType),
		PlacementAmount:  input.PlacementAmount,
		Currency:         currency,
		FXRateAtCreation: 1,
		Status:           PortfolioPendingActivation,
		IsLegacy:         legacy,
		LegacyReference:  strings.TrimSpace(input.LegacyReference),
		InceptionDate:    inception,
		CreatedBy:        actor.ID,
		CreatedAt:        time.Now(),
	}
	if custodian != nil {
		portfolio.CustodianID, portfolio.Custodian = &custodian.ID, custodian.Name
	}
	if currency != baseCurrency {
		rate, err := holdingExchangeRate(currency, time.Now().Format(dateLayout))
		if err != nil {
			return nil, err
		}
		portfolio.FXRateAtCreation = rate
	}

	// The policy the allocation is judged against: the one chosen, or the
	// firm's published statement.
	if id := strings.TrimSpace(input.IPSDocumentID); id != "" {
		ips, err := GetIPS(id)
		if err != nil {
			return nil, err
		}
		portfolio.IPSDocumentID = &ips.ID
	} else if published, err := PublishedIPS(""); err == nil && published != nil {
		portfolio.IPSDocumentID = &published.ID
	}
	if id := strings.TrimSpace(input.FundID); id != "" {
		fund, err := getFund(id)
		if err != nil {
			return nil, err
		}
		portfolio.FundID = &fund.ID
	}

	// A legacy portfolio is active from the moment it is captured: it records
	// money the firm already holds. A new one activates on request — the gate
	// above has already confirmed the client is at least approved, and
	// nothing past that point holds activation back.
	activate := legacy || input.Activate
	if activate {
		now := time.Now()
		portfolio.Status = PortfolioActive
		portfolio.ActivatedBy = &actor.ID
		portfolio.ActivatedAt = &now
		portfolio.KycScoreAtCreation = eligibility.KYC.Score
		portfolio.ComplianceRiskAtCreation = eligibility.Compliance.Rating
		portfolio.FinancialRiskAtCreation = eligibility.Financial.Rating
		portfolio.OverallRiskAtCreation = eligibility.OverallRating
		portfolio.RiskAppetiteVersion = eligibility.RiskAppetiteVersionID
		if eligibility.Compliance.ScreeningID != "" {
			id := eligibility.Compliance.ScreeningID
			portfolio.ScreeningRecordID = &id
		}
		if eligibility.Financial.AssessmentID != "" {
			id := eligibility.Financial.AssessmentID
			portfolio.FinancialRiskID = &id
		}
		if eligibility.Exception != nil && eligibility.Exception.Status == models.ExceptionApproved {
			id := eligibility.Exception.ID
			portfolio.KycExceptionID = &id
		}
	}

	// The allocation, judged against the rules in force. A legacy capture is
	// stored as it stands, with the breaches kept as warnings.
	var check *AllocationCheck
	if input.Allocation != nil && len(input.Allocation.Lines) > 0 {
		check, err = validateAllocation(&portfolio, *input.Allocation, legacy)
		if err != nil {
			return nil, err
		}
		if len(check.Violations) > 0 {
			return nil, allocationError(check)
		}
	}

	assignments, err := buildAssignments(portfolio.ID, managerID, actor.ID, input.Assignments)
	if err != nil {
		return nil, err
	}

	// The date the opening receipt is struck on: the date given — a legacy
	// capture's own inception date, or any other portfolio's own chosen
	// as-of date — or today when none was given at all.
	openingDate := time.Now().Format(dateLayout)
	if inception != nil {
		openingDate = *inception
	}

	var version *models.PortfolioAllocationVersion
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("IPS", "Orders", "Assignments").Create(&portfolio).Error; err != nil {
			return err
		}
		custodianName := ""
		if custodian != nil {
			custodianName = custodian.Name
		}
		if _, err := recordPortfolioOpeningCashReceipt(tx, actor.ID, &portfolio, custodianName, openingDate); err != nil {
			return err
		}
		if len(assignments) > 0 {
			if err := tx.Create(&assignments).Error; err != nil {
				return err
			}
		}
		if check == nil {
			return nil
		}

		today := time.Now().Format(dateLayout)
		version = &models.PortfolioAllocationVersion{
			ID:            uuid.NewString(),
			PortfolioID:   portfolio.ID,
			Version:       1,
			Status:        models.AllocationActive,
			TotalPct:      check.TotalPct,
			IsPartial:     input.Allocation.IsPartial,
			Justification: strings.TrimSpace(input.Allocation.Justification),
			Warnings:      strings.Join(check.Warnings, "\n"),
			CreatedBy:     actor.ID,
			EffectiveFrom: &today,
		}
		if input.Allocation.IsPartial && !legacy {
			version.Status = models.AllocationDraft
		}
		if err := tx.Omit("Lines").Create(version).Error; err != nil {
			return err
		}
		for i := range check.Lines {
			check.Lines[i].AllocationVersionID = version.ID
		}
		if len(check.Lines) > 0 {
			if err := tx.Create(&check.Lines).Error; err != nil {
				return err
			}
		}
		if version.Status == models.AllocationActive {
			return tx.Model(&models.Portfolio{}).Where("id = ?", portfolio.ID).
				Update("current_allocation_version", 1).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	action := "Created portfolio"
	if legacy {
		action = "Captured legacy portfolio"
	}
	detail := fmt.Sprintf("%s — %s %.2f %s, status %s", clientDisplayName(*profile),
		portfolio.Name, portfolio.PlacementAmount, portfolio.Currency, portfolio.Status)
	RecordAudit(actor, AuditModulePortfolios, action, portfolio.ID, detail)

	result := &PortfolioResult{
		Portfolio:   portfolio,
		ClientName:  clientDisplayName(*profile),
		Eligibility: eligibility,
		Warnings:    []string{},
	}
	if check != nil {
		result.Warnings = check.Warnings
		if version != nil {
			result.Allocation, _ = GetAllocation(version.ID)
		}
	}
	if !activate && !legacy {
		result.Warnings = append(result.Warnings, "Saved as pending activation: "+eligibility.Reason)
	}
	return result, nil
}

// recordPortfolioOpeningCashReceipt posts the placement a new portfolio
// opens with straight into the selected custodian's own cash account — the
// opening balance that account's own statement starts from, before a
// single order has put any of it to work. Without this, placement_amount
// is a figure the portfolio carries and the ledger has never seen: the
// custody cash statement for that bank would open at zero for money the
// client has, in fact, already placed.
//
// A zero placement or no custodian named posts nothing — there is nothing
// to receive, or nowhere to receive it into, and a portfolio may be raised
// before either is settled; both return a blank reference, not an error.
// Run inside the caller's own transaction, so the portfolio and its
// opening receipt are created together or not at all.
func recordPortfolioOpeningCashReceipt(tx *gorm.DB, actorID int64, portfolio *models.Portfolio,
	custodianName string, date string) (string, error) {
	custodianName = strings.TrimSpace(custodianName)
	if round2(portfolio.PlacementAmount) <= 0 || custodianName == "" {
		return "", nil
	}

	cashAccount, err := cashAccountFor(custodianName, portfolio.Currency)
	if err != nil {
		return "", err
	}
	clientAccount, err := clientFundsAccount(portfolio.ClientID)
	if err != nil {
		return "", err
	}
	if err := requireAccount(cashAccount); err != nil {
		return "", err
	}
	if err := requireAccount(clientAccount); err != nil {
		return "", err
	}

	// Not portfolio.FXRateAtCreation: that field is a snapshot taken once,
	// at whatever moment the portfolio record was created, and can be
	// stale or simply wrong on an older row seeded before correct FX
	// handling existed. Every other posting in this package — a profit
	// receipt, a principal repayment, an investment draw-down — looks up
	// its own rate fresh rather than trusting a cached field, and this is
	// no different.
	currency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	fxRate := 1.0
	if currency != baseCurrency {
		rate, err := holdingExchangeRate(currency, date)
		if err != nil {
			return "", err
		}
		fxRate = rate
	}

	now := time.Now()
	narration := fmt.Sprintf("Opening cash balance for %s on %s", portfolio.Name, custodianName)
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(models.TxnTypeReceipt),
		TxnType:       models.TxnTypeReceipt,
		TxnDate:       date,
		PortfolioID:   &portfolio.ID,
		ClientID:      &portfolio.ClientID,
		Currency:      currency,
		Amount:        round2(portfolio.PlacementAmount),
		FXRate:        fxRate,
		BaseAmount:    round2(portfolio.PlacementAmount * fxRate),
		DebitAccount:  cashAccount,
		CreditAccount: clientAccount,
		Narration:     narration,
		Status:        models.TxnPosted,
		MakerID:       actorID,
		CheckerID:     &actorID,
		PostedAt:      &now,
		CreatedAt:     now,
	}
	if err := tx.Create(txn).Error; err != nil {
		return "", err
	}
	if err := writeJournalPair(tx, txn, narration); err != nil {
		return "", err
	}
	return txn.Reference, nil
}

// buildAssignments always includes the manager, and never duplicates a user.
func buildAssignments(portfolioID string, managerID, actorID int64, inputs []AssignmentInput) ([]models.PortfolioAssignment, error) {
	seen := map[int64]bool{}
	rows := []models.PortfolioAssignment{{
		PortfolioID: portfolioID, UserID: managerID, Role: models.AssignmentManager,
		AssignedBy: actorID, AssignedAt: time.Now(),
	}}
	seen[managerID] = true

	for _, input := range inputs {
		if input.UserID == 0 || seen[input.UserID] {
			continue
		}
		role := models.AssignmentAllocated
		if match, ok := matchChoice(input.Role, []string{models.AssignmentManager, models.AssignmentAllocated, models.AssignmentViewer}); ok {
			role = match
		}
		var user models.User
		if err := DB.Where("id = ?", input.UserID).First(&user).Error; err != nil {
			return nil, BadRequest("Unknown user in the assignment list")
		}
		seen[input.UserID] = true
		rows = append(rows, models.PortfolioAssignment{
			PortfolioID: portfolioID, UserID: input.UserID, Role: role,
			AssignedBy: actorID, AssignedAt: time.Now(),
		})
	}
	return rows, nil
}

// ActivatePortfolio turns a pending portfolio on. It still refuses a client
// who was never approved, but carries no KYC, compliance-screening or
// financial-risk restriction beyond that — the eligibility snapshot below is
// recorded for the file regardless of what it found.
func ActivatePortfolio(actor *models.User, portfolioID string) (*PortfolioResult, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}
	if portfolio.Status == PortfolioActive {
		return nil, Conflict("This portfolio is already active")
	}
	if portfolio.Status == PortfolioClosed {
		return nil, Conflict("A closed portfolio cannot be reactivated")
	}

	profile, err := loadClient(DB, portfolio.ClientID)
	if err != nil {
		return nil, err
	}
	eligibility, err := evaluateEligibility(profile, portfolio.PlacementAmount)
	if err != nil {
		return nil, err
	}
	// Activation carries no KYC, compliance-screening or financial-risk
	// restriction, adverse findings included — the one thing still required
	// is that the client has been approved at all.
	if !eligibility.Eligible && eligibility.Code == CodeClientNotActive {
		return nil, &Error{Status: 400, Message: eligibility.Reason}
	}

	now := time.Now()
	updates := map[string]any{
		"status":                      PortfolioActive,
		"activated_by":                actor.ID,
		"activated_at":                now,
		"kyc_score_at_creation":       eligibility.KYC.Score,
		"compliance_risk_at_creation": eligibility.Compliance.Rating,
		"financial_risk_at_creation":  eligibility.Financial.Rating,
		"overall_risk_at_creation":    eligibility.OverallRating,
		"risk_appetite_version":       eligibility.RiskAppetiteVersionID,
	}
	if eligibility.Compliance.ScreeningID != "" {
		updates["screening_record_id"] = eligibility.Compliance.ScreeningID
	}
	if eligibility.Financial.AssessmentID != "" {
		updates["financial_risk_id"] = eligibility.Financial.AssessmentID
	}
	if eligibility.Exception != nil && eligibility.Exception.Status == models.ExceptionApproved {
		updates["kyc_exception_id"] = eligibility.Exception.ID
	}

	if err := DB.Model(&models.Portfolio{}).Where("id = ?", portfolio.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModulePortfolios, "Activated portfolio", portfolio.ID,
		fmt.Sprintf("KYC %.1f%%, compliance %s, financial %s", eligibility.KYC.Score,
			eligibility.Compliance.Rating, eligibility.Financial.Rating))

	updated, err := GetPortfolio(portfolio.ID)
	if err != nil {
		return nil, err
	}
	return &PortfolioResult{Portfolio: *updated, ClientName: eligibility.ClientName,
		Eligibility: eligibility, Warnings: []string{}}, nil
}

// SetPortfolioStatus suspends, reopens or closes a portfolio.
func SetPortfolioStatus(actor *models.User, portfolioID, status, note string) (*models.Portfolio, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}
	match, ok := matchChoice(status, []string{
		PortfolioDraft, PortfolioPendingActivation, PortfolioActive,
		PortfolioSuspendedReview, PortfolioKycLapsed, PortfolioClosed,
	})
	if !ok {
		return nil, BadRequest("Unknown portfolio status")
	}
	// Turning a portfolio back on goes through the gate, not through here.
	if match == PortfolioActive {
		result, err := ActivatePortfolio(actor, portfolioID)
		if err != nil {
			return nil, err
		}
		return &result.Portfolio, nil
	}

	before := portfolio.Status
	if err := DB.Model(&models.Portfolio{}).Where("id = ?", portfolio.ID).
		Update("status", match).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModulePortfolios, "Changed portfolio status", portfolio.ID,
		fmt.Sprintf("%s → %s. %s", before, match, strings.TrimSpace(note)))
	return GetPortfolio(portfolio.ID)
}

// AssignToPortfolio adds or re-roles a user on a portfolio.
func AssignToPortfolio(actor *models.User, portfolioID string, input AssignmentInput) (*models.PortfolioAssignment, error) {
	if _, err := GetPortfolio(portfolioID); err != nil {
		return nil, err
	}
	var user models.User
	if err := DB.Where("id = ?", input.UserID).First(&user).Error; err != nil {
		return nil, BadRequest("Unknown user")
	}
	role := models.AssignmentAllocated
	if match, ok := matchChoice(input.Role, []string{models.AssignmentManager, models.AssignmentAllocated, models.AssignmentViewer}); ok {
		role = match
	}

	assignment := models.PortfolioAssignment{
		PortfolioID: portfolioID, UserID: input.UserID, Role: role,
		AssignedBy: actor.ID, AssignedAt: time.Now(),
	}
	if err := DB.Save(&assignment).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModulePortfolios, "Assigned user to portfolio", portfolioID,
		fmt.Sprintf("%s as %s", user.Name, role))
	return &assignment, nil
}

// RemoveFromPortfolio takes a user off a portfolio. The manager stays.
func RemoveFromPortfolio(actor *models.User, portfolioID string, userID int64) error {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return err
	}
	if portfolio.ManagerID == userID {
		return BadRequest("The portfolio manager cannot be unassigned; set a new manager first")
	}
	if err := DB.Where("portfolio_id = ? AND user_id = ?", portfolioID, userID).
		Delete(&models.PortfolioAssignment{}).Error; err != nil {
		return err
	}
	RecordAudit(actor, AuditModulePortfolios, "Removed user from portfolio", portfolioID, "")
	return nil
}

// PortfolioVisibleTo reports whether a user may see a portfolio: everyone
// with portfolios:read sees the register, but a PORTFOLIO USER sees only
// what they are assigned to.
func PortfolioVisibleTo(user *models.User, portfolioID string) (bool, error) {
	if user.Role.Name != RolePortfolioUser {
		return true, nil
	}
	var count int64
	if err := DB.Model(&models.PortfolioAssignment{}).
		Where("portfolio_id = ? AND user_id = ?", portfolioID, user.ID).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}
