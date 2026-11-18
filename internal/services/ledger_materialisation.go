package services

// Materialising positions, and proving the cache right.
//
// The second half is the point. A cache beside a book of record is a second
// source of truth unless something continuously demonstrates it is not, and
// "we rebuild it nightly" is not that demonstration — it is a hope. So the
// rebuild is cheap and idempotent, and VerifyMaterialisation re-derives from
// the ledger and compares row by row, with every disagreement recorded as a
// row the day close can gate on.
//
// docs/PHASE_3_4_SPEC.md §7.3 F3: zero divergence for twenty consecutive
// business days is one of the conditions for cutover.

import (
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MaterialisationResult is what one rebuild or verification did.
type MaterialisationResult struct {
	AsOf       string `json:"as_of"`
	Basis      string `json:"basis"`
	Portfolios int    `json:"portfolios"`
	Positions  int    `json:"positions"`
	Watermark  int64  `json:"watermark"`
	// A real disagreement: a figure that differs, a position the cache is
	// missing, or one it holds that the ledger does not. This is what the
	// day close gates on.
	Divergences int `json:"divergences"`
	// Rows whose figures agree but which were built before a later posting to
	// the same portfolio. Not a disagreement — the cache is right, just
	// earlier — but it is what a reader who does not re-derive needs to know.
	Stale  int       `json:"stale"`
	Agreed int       `json:"agreed"`
	RanAt  time.Time `json:"ran_at"`
	// Every disagreement found, so a caller sees what is wrong rather than
	// only that something is.
	Detail []PositionDivergenceView `json:"detail,omitempty"`
}

// PositionDivergenceView is one disagreement, with the portfolio named.
type PositionDivergenceView struct {
	models.PositionDivergence
	PortfolioName string `json:"portfolio_name,omitempty"`
	SecurityCode  string `json:"security_code,omitempty"`
}

// RebuildPositions recomputes the cache for one date and basis.
//
// Idempotent: running it twice leaves the same rows, and running it after a
// late posting corrects them. Positions that have gone to zero are removed
// rather than left at zero, so the cache holds what is held — the entries
// behind a closed-out holding are still in the ledger, which is where history
// belongs.
func RebuildPositions(asOf, basis string) (*MaterialisationResult, error) {
	basis = normaliseBasis(basis)
	asOf = normaliseDate(asOf)

	watermark, err := ledgerWatermark()
	if err != nil {
		return nil, err
	}

	portfolios, err := portfoliosWithLedgerActivity(asOf)
	if err != nil {
		return nil, err
	}

	result := &MaterialisationResult{
		AsOf: asOf, Basis: basis, Watermark: watermark,
		Portfolios: len(portfolios), RanAt: time.Now(),
	}

	for _, portfolioID := range portfolios {
		positions, err := DerivePositions(portfolioID, asOf, basis)
		if err != nil {
			return nil, err
		}
		// Stamped with this portfolio's own watermark, which is what
		// staleness is measured against.
		portfolioWatermark, err := portfolioLedgerWatermark(portfolioID)
		if err != nil {
			return nil, err
		}

		err = DB.Transaction(func(tx *gorm.DB) error {
			// Cleared and rewritten per portfolio rather than upserted row by
			// row: a holding that has gone to zero has to disappear, and
			// working out which rows to delete is the same work as replacing
			// the set.
			if err := tx.Where("portfolio_id = ? AND as_of = ? AND basis = ?",
				portfolioID, asOf, basis).Delete(&models.PositionSnapshot{}).Error; err != nil {
				return err
			}
			if len(positions) == 0 {
				return nil
			}
			rows := make([]models.PositionSnapshot, 0, len(positions))
			for _, position := range positions {
				if position.Quantity.IsZero() {
					continue
				}
				rows = append(rows, models.PositionSnapshot{
					PortfolioID: portfolioID, SecurityID: position.SecurityID,
					AsOf: asOf, Basis: basis,
					Quantity: position.Quantity, CostBase: position.CostBase,
					AverageCost: position.AverageCost, RealisedPnL: position.RealisedPnL,
					SecurityCode:    position.SecurityCode,
					AssetClassCode:  position.AssetClassCode,
					Currency:        position.Currency,
					SourceWatermark: portfolioWatermark, Lines: position.Lines,
					DerivedAt: time.Now(),
				})
			}
			if len(rows) == 0 {
				return nil
			}
			result.Positions += len(rows)
			return tx.Create(&rows).Error
		})
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// VerifyMaterialisation re-derives every cached row and compares.
//
// This is the control, not the rebuild. It reads the cache, derives the same
// figures from the ledger, and records every disagreement — a cached row the
// ledger no longer supports, a holding the ledger has that the cache does
// not, a figure that simply differs, and a row built before a later posting.
//
// Divergences are written as rows and the previous ones for the same date are
// closed off, so "is the cache sound today" is one query.
func VerifyMaterialisation(asOf, basis string) (*MaterialisationResult, error) {
	basis = normaliseBasis(basis)
	asOf = normaliseDate(asOf)

	watermark, err := ledgerWatermark()
	if err != nil {
		return nil, err
	}

	var cached []models.PositionSnapshot
	if err := DB.Where("as_of = ? AND basis = ?", asOf, basis).Find(&cached).Error; err != nil {
		return nil, err
	}

	// Every portfolio either side of the comparison: one with a cached row,
	// and one the ledger has activity for. A portfolio missing from the cache
	// entirely is the divergence most worth catching.
	portfolioIDs := map[string]bool{}
	for _, row := range cached {
		portfolioIDs[row.PortfolioID] = true
	}
	active, err := portfoliosWithLedgerActivity(asOf)
	if err != nil {
		return nil, err
	}
	for _, portfolioID := range active {
		portfolioIDs[portfolioID] = true
	}

	cachedByKey := make(map[string]models.PositionSnapshot, len(cached))
	for _, row := range cached {
		cachedByKey[row.PortfolioID+"|"+row.SecurityID] = row
	}

	result := &MaterialisationResult{
		AsOf: asOf, Basis: basis, Watermark: watermark,
		Portfolios: len(portfolioIDs), RanAt: time.Now(),
	}
	divergences := []models.PositionDivergence{}
	seen := map[string]bool{}

	for portfolioID := range portfolioIDs {
		derived, err := DerivePositions(portfolioID, asOf, basis)
		if err != nil {
			return nil, err
		}
		// Per portfolio, not global. A posting to one portfolio must not mark
		// every other portfolio's cache stale: with a single global
		// watermark, any activity anywhere would flood the gate with false
		// positives and the gate would be turned off within a week.
		portfolioWatermark, err := portfolioLedgerWatermark(portfolioID)
		if err != nil {
			return nil, err
		}
		for _, position := range derived {
			if position.Quantity.IsZero() {
				continue
			}
			key := portfolioID + "|" + position.SecurityID
			seen[key] = true
			row, ok := cachedByKey[key]
			if !ok {
				divergences = append(divergences, divergence(
					portfolioID, position.SecurityID, asOf, basis,
					models.MaterialisationMissing,
					money.Numeric{}, position.Quantity,
					money.Numeric{}, position.CostBase,
					"The ledger holds this position and the cache does not"))
				continue
			}
			switch {
			case !row.Quantity.Equal(position.Quantity) || !row.CostBase.Equal(position.CostBase):
				divergences = append(divergences, divergence(
					portfolioID, position.SecurityID, asOf, basis,
					models.MaterialisationDiverged,
					row.Quantity, position.Quantity, row.CostBase, position.CostBase,
					"The cached figures do not match what the ledger derives"))
			default:
				// The figures agree, so the cache is correct whatever its
				// watermark says. Staleness is counted but is not a
				// disagreement: a row built earlier that still derives the
				// same answer is right, and gating a day close on it would
				// be gating on nothing.
				result.Agreed++
				if row.SourceWatermark < portfolioWatermark {
					result.Stale++
				}
			}
		}
	}

	// A cached row the ledger no longer supports.
	for key, row := range cachedByKey {
		if seen[key] {
			continue
		}
		divergences = append(divergences, divergence(
			row.PortfolioID, row.SecurityID, asOf, basis,
			models.MaterialisationOrphaned,
			row.Quantity, money.Numeric{}, row.CostBase, money.Numeric{},
			"The cache holds this position and the ledger does not"))
	}

	result.Divergences = len(divergences)
	if err := recordDivergences(asOf, basis, divergences); err != nil {
		return nil, err
	}
	if len(divergences) > 0 {
		result.Detail, err = decorateDivergences(divergences)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// OpenPositionDivergences is what the day close reads: every unresolved
// disagreement, newest first.
func OpenPositionDivergences(asOf string) ([]PositionDivergenceView, error) {
	query := DB.Where("resolved_at IS NULL")
	if stated := strings.TrimSpace(asOf); stated != "" {
		query = query.Where("as_of = ?", normaliseDate(stated))
	}

	var rows []models.PositionDivergence
	if err := query.Order("detected_at DESC").Limit(500).Find(&rows).Error; err != nil {
		return nil, err
	}
	return decorateDivergences(rows)
}

// StartPositionMonitor rebuilds and verifies yesterday and today on a timer.
//
// Yesterday as well as today, because a trade captured this morning with a
// value date of yesterday changes a figure the cache already holds — and the
// verification is what notices.
func StartPositionMonitor(interval time.Duration) {
	run := func() {
		for _, offset := range []int{-1, 0} {
			asOf := time.Now().AddDate(0, 0, offset).Format(dateLayout)
			for _, basis := range []string{BasisTradeDate, BasisSettlementDate} {
				if _, err := RebuildPositions(asOf, basis); err != nil {
					slog.Error("Position rebuild failed",
						"as_of", asOf, "basis", basis, "error", err)
					continue
				}
				result, err := VerifyMaterialisation(asOf, basis)
				if err != nil {
					slog.Error("Position verification failed",
						"as_of", asOf, "basis", basis, "error", err)
					continue
				}
				if result.Divergences > 0 {
					// Loud: a cache that disagrees with the book of record is
					// the condition the day close exists to refuse.
					slog.Error("The position cache disagrees with the ledger",
						"as_of", asOf, "basis", basis,
						"divergences", result.Divergences,
						"agreed", result.Agreed, "stale", result.Stale)
				}
			}
		}
	}
	go func() {
		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
	slog.Info("Position materialisation monitor scheduled", "interval", interval)
}

/* ---- internals -------------------------------------------------------- */

// ledgerWatermark is the highest line sequence written. A cached row built at
// this watermark has seen everything the ledger holds.
func ledgerWatermark() (int64, error) {
	var watermark *int64
	if err := DB.Raw(`SELECT MAX(sequence_no) FROM transaction_lines`).Scan(&watermark).Error; err != nil {
		return 0, err
	}
	if watermark == nil {
		return 0, nil
	}
	return *watermark, nil
}

// portfolioLedgerWatermark is the highest line sequence written for one
// portfolio. Scoped deliberately — see the note in VerifyMaterialisation.
func portfolioLedgerWatermark(portfolioID string) (int64, error) {
	var watermark *int64
	err := DB.Raw(`SELECT MAX(sequence_no) FROM transaction_lines
	                WHERE portfolio_id = ?`, portfolioID).Scan(&watermark).Error
	if err != nil {
		return 0, err
	}
	if watermark == nil {
		return 0, nil
	}
	return *watermark, nil
}

func portfoliosWithLedgerActivity(asOf string) ([]string, error) {
	var ids []string
	err := DB.Raw(`
		SELECT DISTINCT portfolio_id FROM transaction_lines
		 WHERE value_date <= ? ORDER BY portfolio_id`, normaliseDate(asOf)).Scan(&ids).Error
	return ids, err
}

func divergence(portfolioID, securityID, asOf, basis, status string,
	cachedQuantity, derivedQuantity, cachedCost, derivedCost money.Numeric,
	detail string) models.PositionDivergence {
	return models.PositionDivergence{
		ID: uuid.NewString(), PortfolioID: portfolioID, SecurityID: securityID,
		AsOf: asOf, Basis: basis, Status: status,
		CachedQuantity: cachedQuantity, DerivedQuantity: derivedQuantity,
		CachedCost: cachedCost, DerivedCost: derivedCost,
		Detail: detail, DetectedAt: time.Now(),
	}
}

// recordDivergences closes off the previous pass for the same date and basis
// before writing this one, so the open set is always the latest answer rather
// than an accumulation of every run.
func recordDivergences(asOf, basis string, divergences []models.PositionDivergence) error {
	now := time.Now()
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.PositionDivergence{}).
			Where("as_of = ? AND basis = ? AND resolved_at IS NULL", asOf, basis).
			Update("resolved_at", now).Error; err != nil {
			return err
		}
		if len(divergences) == 0 {
			return nil
		}
		return tx.Create(&divergences).Error
	})
}

func decorateDivergences(rows []models.PositionDivergence) ([]PositionDivergenceView, error) {
	views := make([]PositionDivergenceView, 0, len(rows))
	if len(rows) == 0 {
		return views, nil
	}

	portfolioIDs := map[string]bool{}
	securityIDs := map[string]bool{}
	for _, row := range rows {
		portfolioIDs[row.PortfolioID] = true
		securityIDs[row.SecurityID] = true
	}

	portfolioNames := map[string]string{}
	var portfolios []models.Portfolio
	if err := DB.Where("id IN ?", keysOf(portfolioIDs)).Find(&portfolios).Error; err == nil {
		for _, portfolio := range portfolios {
			portfolioNames[portfolio.ID] = portfolio.Name
		}
	}
	securityCodes := map[string]string{}
	var securities []models.Security
	if err := DB.Where("id IN ?", keysOf(securityIDs)).Find(&securities).Error; err == nil {
		for _, security := range securities {
			securityCodes[security.ID] = security.Code
		}
	}

	for _, row := range rows {
		views = append(views, PositionDivergenceView{
			PositionDivergence: row,
			PortfolioName:      portfolioNames[row.PortfolioID],
			SecurityCode:       securityCodes[row.SecurityID],
		})
	}
	return views, nil
}

func keysOf(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	return keys
}
