package services

// Folding a superseded asset class into the one that replaced it.
//
// Private credit went by "Private Financing" before it was renamed. A
// deployment that had already created a class under the old name, and then
// received PRIVATE_CREDIT from EnsureAssetClassesBackfilled, ends up
// carrying both — two lines in the investment universe, two entries in its
// sidebar, and the book's private credit split between them, since a class's
// total is found by matching its name against the orders tagged with it.
//
// This folds the old one into the new: the orders move onto the surviving
// class's name, the live configuration that pointed at the old class points
// at the new one, and the old class is retired rather than deleted.
//
// Why retire and not delete: a portfolio allocation copies in the rule it
// was judged against so that history stands after the IPS moves on, and
// those rows reference the class by id. Deleting the class would orphan
// them; deactivating it leaves every past allocation readable exactly as it
// was decided, while taking the class out of the universe, out of the
// sidebar and out of everything an order can newly be raised in — all of
// which list active classes only.
//
// Idempotent by construction rather than by a revision marker: each step is
// gated on the state it changes, so a second boot finds nothing to do.

import (
	"fmt"
	"log/slog"
	"strings"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// legacyPrivateCreditCodes are the codes a private credit class may have
// been created under before PRIVATE_CREDIT became its code. Matched by code
// rather than by name, since the name is exactly what a user may have
// already changed.
var legacyPrivateCreditCodes = []string{"PRIVATE_FINANCING", "PRIVATE_CREDIT_OLD", "FINANCING"}

// ConsolidatePrivateCreditAssetClass folds a superseded private-financing
// class into PRIVATE_CREDIT, so the universe carries exactly one.
//
// A no-op unless both exist: where the only class on the register is the old
// one, it is the live class and nothing may be taken away from it — a
// deployment in that state is caught up by EnsureAssetClassesBackfilled
// creating PRIVATE_CREDIT first, which is why this runs after it.
func ConsolidatePrivateCreditAssetClass() {
	var surviving models.AssetClass
	if err := DB.Where("code = ?", "PRIVATE_CREDIT").First(&surviving).Error; err != nil {
		return
	}

	var legacies []models.AssetClass
	if err := DB.Where("code IN ? AND id <> ?", legacyPrivateCreditCodes, surviving.ID).
		Find(&legacies).Error; err != nil {
		return
	}
	// A class carrying the old *name* under some other code is folded in
	// too: the name is what an order was tagged with, so two classes named
	// "Private Financing" and "Private Credit" split the book however they
	// are coded.
	var byName []models.AssetClass
	if err := DB.Where("LOWER(name) = ? AND id <> ?", "private financing", surviving.ID).
		Find(&byName).Error; err == nil {
		for _, class := range byName {
			if !containsClass(legacies, class.ID) {
				legacies = append(legacies, class)
			}
		}
	}

	for _, legacy := range legacies {
		foldAssetClass(legacy, surviving)
	}
}

func containsClass(classes []models.AssetClass, id string) bool {
	for _, class := range classes {
		if class.ID == id {
			return true
		}
	}
	return false
}

// foldAssetClass moves one superseded class's orders and live configuration
// onto the surviving class, then retires it.
//
// Each move reports what it touched, so a deployment's log says exactly what
// was reclassified rather than leaving a silent change to real records to be
// discovered later.
func foldAssetClass(legacy, surviving models.AssetClass) {
	if strings.EqualFold(legacy.Name, surviving.Name) {
		// Two classes under one name: the orders already read as the
		// surviving class's, so only the duplicate row itself has to go.
		retireAssetClass(legacy, surviving, 0)
		return
	}

	var orders int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		// The orders themselves. An order is tagged with its class's name at
		// capture, so this is what makes the universe's total find them —
		// and it moves no money and changes no posting: both names already
		// resolve to the same ledger accounts through
		// isPrivateFinancingClass, so a facility's principal and profit were
		// always booked where they are now.
		result := tx.Model(&models.Order{}).
			Where("asset_class = ?", legacy.Name).
			Update("asset_class", surviving.Name)
		if result.Error != nil {
			return result.Error
		}
		orders = result.RowsAffected

		// Live configuration: a fund's band for the class, an IPS version's
		// band, and a fund's own holding lines. These say what may be held
		// now, so they must follow the surviving class or a fund keeps a
		// band for a class the universe no longer offers.
		//
		// A band for the surviving class may already exist alongside the
		// legacy one — both carry a unique index on (parent, class) — in
		// which case the legacy band is the superseded one and is dropped
		// rather than merged: two bands for one class have no meaning, and
		// the surviving class's own is the one the desk last set.
		if err := foldBands(tx, legacy.ID, surviving.ID,
			func(band models.FundAssetClass) (string, string) { return band.ID, band.FundID },
		); err != nil {
			return err
		}
		if err := foldBands(tx, legacy.ID, surviving.ID,
			func(rule models.IPSAllocationRule) (string, string) { return rule.ID, rule.IPSDocumentID },
		); err != nil {
			return err
		}
		// Holdings carry no uniqueness over the class, so they simply move.
		if err := tx.Model(&models.FundHolding{}).
			Where("asset_class_id = ?", legacy.ID).
			Update("asset_class_id", surviving.ID).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		// Left exactly as it was — the whole fold is one transaction — and
		// said out loud, since a silent failure here would leave the
		// universe carrying two private credit classes with no clue why.
		slog.Error("Failed to consolidate duplicate asset class",
			"legacy", legacy.Code, "surviving", surviving.Code, "error", err)
		return
	}

	retireAssetClass(legacy, surviving, orders)
}

// foldBands moves rows keyed on (owner, asset class) from the legacy class
// to the surviving one, dropping any whose owner already carries a row for
// the surviving class — which the unique index on that pair would otherwise
// refuse.
//
// `identify` returns a row's own id and its owner's, so this says nothing
// about column names: the owner of an IPS rule is its IPSDocumentID, which
// GORM stores in a column named ip_s_document_id, and naming that by hand is
// exactly the sort of guess that compiles and then does nothing. Every row
// here is addressed by primary key.
func foldBands[T any](tx *gorm.DB, legacyID, survivingID string,
	identify func(T) (id string, owner string)) error {

	var legacy, kept []T
	if err := tx.Where("asset_class_id = ?", legacyID).Find(&legacy).Error; err != nil {
		return err
	}
	if len(legacy) == 0 {
		return nil
	}
	if err := tx.Where("asset_class_id = ?", survivingID).Find(&kept).Error; err != nil {
		return err
	}

	alreadyKept := make(map[string]bool, len(kept))
	for _, row := range kept {
		_, owner := identify(row)
		alreadyKept[owner] = true
	}

	var supersededIDs, movingIDs []string
	for _, row := range legacy {
		id, owner := identify(row)
		if alreadyKept[owner] {
			supersededIDs = append(supersededIDs, id)
			continue
		}
		movingIDs = append(movingIDs, id)
	}

	var zero T
	if len(supersededIDs) > 0 {
		if err := tx.Where("id IN ?", supersededIDs).Delete(&zero).Error; err != nil {
			return err
		}
	}
	if len(movingIDs) > 0 {
		if err := tx.Model(&zero).Where("id IN ?", movingIDs).
			Update("asset_class_id", survivingID).Error; err != nil {
			return err
		}
	}
	return nil
}

// retireAssetClass takes a superseded class out of the universe without
// deleting it, and says so in the log and the audit trail.
func retireAssetClass(legacy, surviving models.AssetClass, orders int64) {
	if !legacy.Active {
		// Already retired on an earlier boot. The moves above are each
		// gated on their own state, so re-running them found nothing; there
		// is nothing to announce either.
		return
	}
	if err := DB.Model(&models.AssetClass{}).Where("id = ?", legacy.ID).
		Update("active", false).Error; err != nil {
		return
	}

	detail := fmt.Sprintf(
		"%s (%s) folded into %s (%s): %d order(s) reclassified, bands and holdings moved, class retired rather than deleted so past allocations still read as they were decided",
		legacy.Name, legacy.Code, surviving.Name, surviving.Code, orders)

	// Written as the system, since nobody asked for it: it is a boot-time
	// catch-up on a deployment that carried the class under both names.
	RecordAudit(nil, AuditModulePortfolios, "Consolidated duplicate asset class", legacy.Code, detail)
	slog.Info("Consolidated duplicate asset class",
		"retired", legacy.Code, "into", surviving.Code, "orders_reclassified", orders)
}
