package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The Part D documents checklist: the copies the bank keeps on file for a
// client. An individual supplies a KRA PIN certificate and a copy of their
// national ID or passport; a company or pension scheme supplies its KRA PIN
// certificate, its CR12 and the ID of each director and beneficial owner.
// "Other" takes anything else with a description saying what it is. Input is
// matched the same loose way as the Section 4 tick-boxes.
const (
	KycDocKRAPINCertificate  = "KRA PIN Certificate"
	KycDocNationalIDPassport = "National ID / Passport"
	KycDocCR12               = "CR12"
	KycDocDirectorID         = "Director / Beneficial Owner ID"
	KycDocOther              = "Other"
	// A company registered outside Kenya has no CR12 — the registry that
	// issues one is Kenyan. Its own registrar's certificate stands in its
	// place, which is the document that proves the same thing.
	KycDocCertificateOfIncorporation = "Certificate of Incorporation"
)

// The checklist a client's file is held to. A foreign client is not asked for
// a KRA PIN certificate: the PIN is a Kenyan tax registration, and holding a
// file open for one a client has no way to obtain would leave them permanently
// incomplete rather than properly scrutinised. What they are asked for
// instead — a passport, their own registrar's certificate — is on the list.
var (
	individualKycDocuments        = []string{KycDocKRAPINCertificate, KycDocNationalIDPassport, KycDocOther}
	foreignIndividualKycDocuments = []string{KycDocNationalIDPassport, KycDocOther}
	corporateKycDocuments         = []string{KycDocKRAPINCertificate, KycDocCR12, KycDocDirectorID, KycDocOther}
	foreignCorporateKycDocuments  = []string{
		KycDocCertificateOfIncorporation, KycDocDirectorID, KycDocOther,
	}
)

// KycDocumentTypesFor lists the checklist for a client of this type and
// origin — what a Kenyan company is asked for is not what a foreign one can
// produce.
func KycDocumentTypesFor(clientType, origin string) []string {
	foreign := origin == OriginForeign
	if clientType == ClientTypeIndividual {
		if foreign {
			return foreignIndividualKycDocuments
		}
		return individualKycDocuments
	}
	if foreign {
		return foreignCorporateKycDocuments
	}
	return corporateKycDocuments
}

// matchKycDocumentType returns the canonical checklist entry for a typed
// document type, refusing one that is not on the client's checklist.
func matchKycDocumentType(clientType, origin, documentType string) (string, error) {
	choices := KycDocumentTypesFor(clientType, origin)
	match, ok := matchChoice(documentType, choices)
	if !ok {
		return "", BadRequest(fmt.Sprintf("Document type must be one of: %s", strings.Join(choices, ", ")))
	}
	return match, nil
}

var clientDocuments = documentOwner{
	Type:        models.DocumentOwnerClient,
	StoragePath: "clients",
	AuditModule: AuditModuleClients,
	NotFound:    "Document not found on this client",
	Exists: func(clientID string) error {
		_, err := getClientProfile(clientID)
		return err
	},
}

// getClientProfile loads the bare profile row, without the related records
// GetClient carries, for callers that only need to know the client exists
// and what type it is.
func getClientProfile(clientID string) (*models.ClientProfile, error) {
	var profile models.ClientProfile
	if err := DB.Where("client_id = ?", clientID).First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Client not found")
		}
		return nil, err
	}
	return &profile, nil
}

// ListKycDocuments returns the client's checklist items with their files.
func ListKycDocuments(clientID string) ([]models.KycDocumentChecklist, error) {
	if _, err := getClientProfile(clientID); err != nil {
		return nil, err
	}
	items := []models.KycDocumentChecklist{}
	err := DB.Preload("Document").Where("client_id = ?", clientID).
		Order("document_type, description").Find(&items).Error
	if err != nil {
		return nil, err
	}
	for i := range items {
		normaliseKycDocumentDates(&items[i])
	}
	return items, nil
}

// normaliseKycDocumentDates trims the driver's timestamp on the item's expiry
// and on the stored file's to the plain dates the API documents.
func normaliseKycDocumentDates(item *models.KycDocumentChecklist) {
	if item.ExpiresAt != nil {
		trimmed := normaliseDate(*item.ExpiresAt)
		item.ExpiresAt = &trimmed
	}
	if item.Document != nil {
		normaliseDocumentDates(item.Document)
	}
}

// UploadKycDocument files a copy of a checklist document — dragged onto the
// onboarding form or uploaded later — against the client. The bytes go to
// the document store under the client, then the checklist item that points
// at them is written; if that fails the file is removed again so the
// checklist and the store agree.
func UploadKycDocument(ctx context.Context, actor *models.User, clientID string, upload DocumentUpload) (*models.KycDocumentChecklist, error) {
	profile, err := getClientProfile(clientID)
	if err != nil {
		return nil, err
	}
	documentType, err := matchKycDocumentType(profile.ClientType, profile.ClientOrigin, upload.Category)
	if err != nil {
		return nil, err
	}
	description := strings.TrimSpace(upload.Description)
	if documentType == KycDocOther && description == "" {
		return nil, BadRequest("Say what the document is when the type is Other")
	}
	expiresAt, err := optionalDate(upload.ExpiresAt)
	if err != nil {
		return nil, err
	}

	upload.Category = documentType
	upload.Description = description
	document, err := attachDocument(ctx, actor, clientDocuments, clientID, upload)
	if err != nil {
		return nil, err
	}

	item := models.KycDocumentChecklist{
		ChecklistID:  uuid.NewString(),
		ClientID:     clientID,
		DocumentType: documentType,
		Description:  description,
		DocumentID:   &document.ID,
		ExpiresAt:    expiresAt,
	}
	if err := DB.Create(&item).Error; err != nil {
		if removeErr := DB.Delete(&models.Document{}, "id = ?", document.ID).Error; removeErr != nil {
			slog.Error("Document row could not be removed after checklist write failed",
				"document", document.ID, "error", removeErr)
		}
		if removeErr := Documents.Delete(ctx, document.StorageKey); removeErr != nil {
			slog.Error("Stored bytes could not be removed after checklist write failed",
				"key", document.StorageKey, "error", removeErr)
		}
		return nil, err
	}
	item.Document = document
	normaliseKycDocumentDates(&item)
	return &item, nil
}

// KycDocumentUpdate corrects what was recorded about a copy: whose it is,
// and when it expires. Neither changes the file itself.
type KycDocumentUpdate struct {
	Description string `json:"description"`
	ExpiresAt   string `json:"expires_at"` // YYYY-MM-DD; "none" clears it
}

// UpdateKycDocument amends a checklist item's description or expiry — the
// usual case being an ID whose expiry was not captured at upload, which
// monitoring cannot watch until it is.
func UpdateKycDocument(clientID, checklistID string, input KycDocumentUpdate) (*models.KycDocumentChecklist, error) {
	item, err := getKycDocument(clientID, checklistID)
	if err != nil {
		return nil, err
	}
	updates := map[string]any{}
	if description := strings.TrimSpace(input.Description); description != "" {
		updates["description"] = description
	}
	switch expires := strings.TrimSpace(input.ExpiresAt); {
	case strings.EqualFold(expires, "none"):
		updates["expires_at"] = nil
	case expires != "":
		date, err := optionalDate(expires)
		if err != nil {
			return nil, err
		}
		updates["expires_at"] = *date
	}
	if len(updates) > 0 {
		if err := DB.Model(&models.KycDocumentChecklist{}).
			Where("checklist_id = ?", item.ChecklistID).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	var saved models.KycDocumentChecklist
	if err := DB.Preload("Document").Where("checklist_id = ?", item.ChecklistID).First(&saved).Error; err != nil {
		return nil, err
	}
	normaliseKycDocumentDates(&saved)
	return &saved, nil
}

// OpenKycDocument returns a checklist item's file and a reader over its
// bytes. The caller closes the reader.
func OpenKycDocument(ctx context.Context, clientID, checklistID string) (*models.Document, io.ReadCloser, error) {
	item, err := getKycDocument(clientID, checklistID)
	if err != nil {
		return nil, nil, err
	}
	if item.DocumentID == nil {
		return nil, nil, NotFound("This checklist item has no uploaded copy")
	}
	return openDocument(ctx, clientDocuments, clientID, *item.DocumentID)
}

// DeleteKycDocument removes a checklist item and the file behind it. A
// verified item stays: it has been signed off, and the sign-off is what the
// KYC figures on the register count.
func DeleteKycDocument(ctx context.Context, actor *models.User, clientID, checklistID string) error {
	item, err := getKycDocument(clientID, checklistID)
	if err != nil {
		return err
	}
	if item.IsVerified {
		return Conflict("A verified document cannot be removed")
	}
	if err := DB.Delete(&models.KycDocumentChecklist{}, "checklist_id = ?", item.ChecklistID).Error; err != nil {
		return err
	}
	if item.DocumentID != nil {
		if err := deleteDocument(ctx, actor, clientDocuments, clientID, *item.DocumentID); err != nil {
			return err
		}
	} else {
		RecordAudit(actor, AuditModuleClients, "Removed KYC checklist item", clientID, item.DocumentType)
	}
	return nil
}

func getKycDocument(clientID, checklistID string) (*models.KycDocumentChecklist, error) {
	var item models.KycDocumentChecklist
	err := DB.Where("checklist_id = ? AND client_id = ?", checklistID, clientID).First(&item).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Document not found for this client")
		}
		return nil, err
	}
	return &item, nil
}
