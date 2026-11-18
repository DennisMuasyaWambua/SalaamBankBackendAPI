package services

import (
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
)

// Configuring the investment universe's profit split.
//
// A fixed deposit and a private financing facility have always divided
// their profit on some client/firm split — DefaultClientSharePct and
// DefaultPrivateFinancingClientSharePct, until now a figure fixed in code
// and only ever moved by a release. This file lets an asset class's own
// default be proposed and approved instead, dated from the month it takes
// effect, so a placement captured before the change keeps reading whatever
// split applied when it was placed.
//
// It never overrides what a placement already states for itself: the
// per-order detail a desk sets at capture, and a private financing
// facility's own dated ShareChanges, both still win over this. This is the
// floor a placement falls back to when it states no split of its own, not a
// ceiling over one that does.

// ProposeAssetClassProfitShare starts a change to one asset class's default
// split. Pending until a different user approves it; the class's current
// default is whatever was last approved, untouched until then.
func ProposeAssetClassProfitShare(actor *models.User, assetClass string, clientSharePct float64,
	effectiveFrom, notes string) (*models.AssetClassProfitShare, error) {

	class, err := assetClassByName(assetClass)
	if err != nil {
		return nil, err
	}
	if clientSharePct < 0 || clientSharePct > 100 {
		return nil, BadRequest("The client's share must be between 0 and 100 per cent")
	}
	month, err := resolveShareChangeMonth(effectiveFrom)
	if err != nil {
		return nil, err
	}

	var pending int64
	if err := DB.Model(&models.AssetClassProfitShare{}).
		Where("asset_class = ? AND status = ?", class.Name, models.AssetClassProfitSharePending).
		Count(&pending).Error; err != nil {
		return nil, err
	}
	if pending > 0 {
		return nil, Conflict("A split change for " + class.Name + " is already awaiting approval")
	}

	proposal := &models.AssetClassProfitShare{
		ID: uuid.NewString(), AssetClass: class.Name, ClientSharePct: round2(clientSharePct),
		EffectiveFrom: month, Status: models.AssetClassProfitSharePending,
		Notes: strings.TrimSpace(notes),
		ProposedByUserID: actor.ID, ProposedByName: actor.Name, ProposedAt: time.Now(),
	}
	if err := DB.Create(proposal).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAssetClasses, "Proposed profit-share change", class.Name,
		formatPct(clientSharePct)+"% to the client from "+month)
	return proposal, nil
}

// ApproveAssetClassProfitShare puts a proposed split into effect. Whoever
// proposed it may not also approve it.
func ApproveAssetClassProfitShare(actor *models.User, id string) (*models.AssetClassProfitShare, error) {
	proposal, err := getAssetClassProfitShare(id)
	if err != nil {
		return nil, err
	}
	if proposal.Status != models.AssetClassProfitSharePending {
		return nil, Conflict("This proposal has already been decided")
	}
	if proposal.ProposedByUserID == actor.ID {
		return nil, Forbidden("Whoever proposed this split cannot also approve it")
	}

	now := time.Now()
	proposal.Status = models.AssetClassProfitShareApproved
	proposal.ApprovedByUserID = &actor.ID
	proposal.ApprovedByName = actor.Name
	proposal.ApprovedAt = &now
	if err := DB.Save(proposal).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAssetClasses, "Approved profit-share change", proposal.AssetClass,
		formatPct(proposal.ClientSharePct)+"% to the client from "+proposal.EffectiveFrom)
	return proposal, nil
}

// RejectAssetClassProfitShare declines a proposed split. The asset class's
// default is unaffected — whatever was last approved keeps applying.
func RejectAssetClassProfitShare(actor *models.User, id, reason string) (*models.AssetClassProfitShare, error) {
	proposal, err := getAssetClassProfitShare(id)
	if err != nil {
		return nil, err
	}
	if proposal.Status != models.AssetClassProfitSharePending {
		return nil, Conflict("This proposal has already been decided")
	}
	if proposal.ProposedByUserID == actor.ID {
		return nil, Forbidden("Whoever proposed this split cannot also reject it")
	}

	now := time.Now()
	proposal.Status = models.AssetClassProfitShareRejected
	proposal.RejectedByUserID = &actor.ID
	proposal.RejectedByName = actor.Name
	proposal.RejectedAt = &now
	proposal.RejectionReason = strings.TrimSpace(reason)
	if err := DB.Save(proposal).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAssetClasses, "Rejected profit-share change", proposal.AssetClass,
		strings.TrimSpace(reason))
	return proposal, nil
}

func getAssetClassProfitShare(id string) (*models.AssetClassProfitShare, error) {
	var proposal models.AssetClassProfitShare
	if err := DB.Where("id = ?", id).First(&proposal).Error; err != nil {
		return nil, NotFound("Profit-share proposal not found")
	}
	return &proposal, nil
}

// ListAssetClassProfitShares is one class's whole history, or every class's
// where none is named — newest proposal first.
func ListAssetClassProfitShares(assetClass string) ([]models.AssetClassProfitShare, error) {
	shares := []models.AssetClassProfitShare{}
	query := DB.Order("effective_from DESC, proposed_at DESC")
	if assetClass = strings.TrimSpace(assetClass); assetClass != "" {
		query = query.Where("asset_class = ?", assetClass)
	}
	if err := query.Find(&shares).Error; err != nil {
		return nil, err
	}
	return shares, nil
}

// currentAssetClassProfitSharePct is the approved default in effect for an
// asset class as of a given month — the latest approved row whose
// EffectiveFrom is not after it. Returns found=false where nothing has ever
// been approved for the class, which tells the caller to keep its own
// hardcoded default rather than treat a blank asOf as "waive the split".
func currentAssetClassProfitSharePct(assetClass, asOfMonth string) (pct float64, found bool, err error) {
	assetClass = strings.TrimSpace(assetClass)
	asOfMonth = strings.TrimSpace(asOfMonth)
	if assetClass == "" || asOfMonth == "" {
		return 0, false, nil
	}

	var approved []models.AssetClassProfitShare
	if err := DB.Where("asset_class = ? AND status = ? AND effective_from <= ?",
		assetClass, models.AssetClassProfitShareApproved, asOfMonth).Find(&approved).Error; err != nil {
		return 0, false, err
	}
	if len(approved) == 0 {
		return 0, false, nil
	}
	sort.SliceStable(approved, func(i, j int) bool {
		return approved[i].EffectiveFrom > approved[j].EffectiveFrom
	})
	return approved[0].ClientSharePct, true, nil
}

// asOfMonthFor is the month a placement's own split should be read as of —
// the month it was placed, so a class-wide default that only started
// applying afterwards never reaches back into an already-captured order. A
// placement naming no date of its own reads as of today, the month it is
// actually being captured in.
func asOfMonthFor(date string) string {
	date = strings.TrimSpace(date)
	if date == "" {
		return time.Now().UTC().Format("2006-01")
	}
	if parsed, err := time.Parse(dateLayout, normaliseDate(date)); err == nil {
		return parsed.Format("2006-01")
	}
	return time.Now().UTC().Format("2006-01")
}

// configuredClientSharePctFor is the database lookup a placement's own
// profit-schedule calculation is kept clear of: the asset class's approved
// default as of the month the placement started, or nil where none has
// ever been approved for it — in which case the calculation's own hardcoded
// default stands. A lookup failure is logged and treated the same as
// nothing configured, rather than refusing a schedule a placement's own
// figures are otherwise ready to produce.
func configuredClientSharePctFor(assetClass string, placementDate *string) *float64 {
	date := ""
	if placementDate != nil {
		date = *placementDate
	}
	pct, found, err := currentAssetClassProfitSharePct(assetClass, asOfMonthFor(date))
	if err != nil {
		slog.Error("Could not read the asset class's configured profit share",
			"asset_class", assetClass, "error", err)
		return nil
	}
	if !found {
		return nil
	}
	return &pct
}

func formatPct(value float64) string {
	return strconv.FormatFloat(round2(value), 'f', -1, 64)
}
