package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// The papers behind a financial risk assessment.
//
// Submitting refuses a critical item marked PASS with nothing attached — the
// audited accounts, the tax compliance certificate, the bank statements are
// what the answer rests on, and an assessment that only asserts them is not
// evidence of anything. This is where that copy is filed, against the item it
// answers, so a reviewer can open what the preparer was looking at.

var booksDocuments = documentOwner{
	Type:        models.DocumentOwnerBooks,
	StoragePath: "financial-risk",
	AuditModule: AuditModuleRisk,
	NotFound:    "Document not found on this assessment",
	Exists: func(assessmentID string) error {
		var assessment models.FinancialRiskAssessment
		if err := DB.Where("id = ?", assessmentID).First(&assessment).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NotFound("Assessment not found")
			}
			return err
		}
		return nil
	},
}

// checkIndex finds a checklist item by its key on an assessment's answers.
func checkIndex(checks []FinancialCheck, key string) (int, error) {
	key = strings.TrimSpace(key)
	for i, check := range checks {
		if check.Key == key {
			return i, nil
		}
	}
	return 0, BadRequest("Unknown checklist item " + key)
}

// AttachFinancialEvidence files a copy against one checklist item.
//
// The document replaces whatever was attached to that item before: an item
// answers to one paper, and a correction is a new copy of it rather than a
// second file the reviewer has to choose between.
func AttachFinancialEvidence(ctx context.Context, actor *models.User, assessmentID, key string,
	upload DocumentUpload) (*FinancialRiskView, error) {

	assessment, err := editableAssessment(assessmentID)
	if err != nil {
		return nil, err
	}

	checks := decodeChecks(assessment.Checks)
	index, err := checkIndex(checks, key)
	if err != nil {
		return nil, err
	}
	if checks[index].Auto {
		return nil, BadRequest(checks[index].Label +
			" follows the figures rather than a document; there is nothing to attach to it")
	}

	if strings.TrimSpace(upload.Category) == "" {
		upload.Category = checks[index].Label
	}
	if strings.TrimSpace(upload.Description) == "" {
		upload.Description = checks[index].Label
	}

	document, err := attachDocument(ctx, actor, booksDocuments, assessmentID, upload)
	if err != nil {
		return nil, err
	}

	checks[index].EvidenceDocumentID = document.ID
	encoded, _ := json.Marshal(checks)
	assessment.Checks = string(encoded)
	if err := DB.Save(assessment).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Attached financial risk evidence", assessmentID,
		checks[index].Label+": "+document.FileName)
	return viewFinancialRisk(assessment)
}

// OpenFinancialEvidence returns the copy filed against one checklist item.
func OpenFinancialEvidence(ctx context.Context, assessmentID, key string) (*models.Document, io.ReadCloser, error) {
	var assessment models.FinancialRiskAssessment
	if err := DB.Where("id = ?", assessmentID).First(&assessment).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, NotFound("Assessment not found")
		}
		return nil, nil, err
	}

	checks := decodeChecks(assessment.Checks)
	index, err := checkIndex(checks, key)
	if err != nil {
		return nil, nil, err
	}
	if checks[index].EvidenceDocumentID == "" {
		return nil, nil, NotFound("Nothing is attached to " + checks[index].Label)
	}
	return openDocument(ctx, booksDocuments, assessmentID, checks[index].EvidenceDocumentID)
}

// RemoveFinancialEvidence detaches the copy filed against one item, for a
// paper attached to the wrong line.
func RemoveFinancialEvidence(actor *models.User, assessmentID, key string) (*FinancialRiskView, error) {
	assessment, err := editableAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	checks := decodeChecks(assessment.Checks)
	index, err := checkIndex(checks, key)
	if err != nil {
		return nil, err
	}
	if checks[index].EvidenceDocumentID == "" {
		return viewFinancialRisk(assessment)
	}

	documentID := checks[index].EvidenceDocumentID
	checks[index].EvidenceDocumentID = ""
	encoded, _ := json.Marshal(checks)
	assessment.Checks = string(encoded)
	if err := DB.Save(assessment).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Removed financial risk evidence", assessmentID,
		checks[index].Label+" ("+documentID+")")
	return viewFinancialRisk(assessment)
}
