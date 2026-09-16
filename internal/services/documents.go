package services

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/storage"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Documents is the store the service files bytes in. Set once at boot.
var Documents storage.Store

// MaxDocumentBytes caps one upload. nginx in front of the API allows 25 MB;
// staying under it means an oversized file gets this service's message
// rather than nginx's bare 413 page.
const MaxDocumentBytes = 20 << 20

// allowedDocumentTypes maps the file extensions the store accepts onto the
// content type a download is served with. The extension decides the type —
// Office files sniff as generic zip archives — and the sniff below only has
// to rule out something executable dressed up as one of these.
var allowedDocumentTypes = map[string]string{
	".pdf":  "application/pdf",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}

// DocumentUpload is one file arriving from a multipart request.
type DocumentUpload struct {
	FileName    string
	Category    string
	Description string
	Size        int64
	Content     io.Reader
}

// ListOrderDocuments returns an order's files, newest first.
func ListOrderDocuments(orderID string) ([]models.Document, error) {
	if _, err := getOrder(orderID); err != nil {
		return nil, err
	}
	var documents []models.Document
	err := DB.Where("owner_type = ? AND owner_id = ?", models.DocumentOwnerOrder, orderID).
		Order("created_at DESC").Find(&documents).Error
	if err != nil {
		return nil, err
	}
	if documents == nil {
		documents = []models.Document{}
	}
	return documents, nil
}

// AttachOrderDocument files an upload against an order. The bytes go to the
// store first and the index row is written only once they are safely there;
// if the row cannot be written the bytes are removed again, so the store and
// the table never disagree about what exists.
func AttachOrderDocument(ctx context.Context, actor *models.User, orderID string, upload DocumentUpload) (*models.Document, error) {
	if Documents == nil {
		return nil, NewError(http.StatusServiceUnavailable, "The document store is not configured")
	}
	if _, err := getOrder(orderID); err != nil {
		return nil, err
	}

	category := strings.TrimSpace(upload.Category)
	if category == "" {
		return nil, BadRequest("Document category is required")
	}
	if len(category) > 100 {
		return nil, BadRequest("Document category must be 100 characters or fewer")
	}

	fileName := path.Base(strings.ReplaceAll(strings.TrimSpace(upload.FileName), "\\", "/"))
	if fileName == "" || fileName == "." || fileName == "/" {
		return nil, BadRequest("The upload has no file name")
	}
	if len(fileName) > 255 {
		return nil, BadRequest("File name must be 255 characters or fewer")
	}
	contentType, ok := allowedDocumentTypes[strings.ToLower(path.Ext(fileName))]
	if !ok {
		return nil, BadRequest("Only PDF, Word, Excel, PNG and JPEG files can be uploaded")
	}
	if upload.Size > MaxDocumentBytes {
		return nil, BadRequest("Files must be 20 MB or smaller")
	}

	// Read the first bytes to sniff, then hand the whole stream on.
	head := make([]byte, 512)
	n, err := io.ReadFull(upload.Content, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	head = head[:n]
	if n == 0 {
		return nil, BadRequest("The file is empty")
	}
	if sniffed := http.DetectContentType(head); isRefusedSniff(sniffed) {
		return nil, BadRequest("The file's contents do not match its type")
	}
	content := io.MultiReader(bytes.NewReader(head), upload.Content)

	document := models.Document{
		ID:             uuid.NewString(),
		OwnerType:      models.DocumentOwnerOrder,
		OwnerID:        orderID,
		Category:       category,
		Description:    strings.TrimSpace(upload.Description),
		FileName:       fileName,
		ContentType:    contentType,
		UploadedByID:   actor.ID,
		UploadedByName: actor.Name,
		CreatedAt:      time.Now(),
	}
	document.StorageKey = path.Join("orders", orderID, document.ID)

	size, sum, err := Documents.Put(ctx, document.StorageKey, io.LimitReader(content, MaxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if size > MaxDocumentBytes {
		_ = Documents.Delete(ctx, document.StorageKey)
		return nil, BadRequest("Files must be 20 MB or smaller")
	}
	document.SizeBytes = size
	document.SHA256 = sum

	if err := DB.Create(&document).Error; err != nil {
		if removeErr := Documents.Delete(ctx, document.StorageKey); removeErr != nil {
			slog.Error("Stored bytes could not be removed after index write failed",
				"key", document.StorageKey, "error", removeErr)
		}
		return nil, err
	}

	RecordAudit(actor, AuditModuleOrders, "Uploaded document", orderID, category+": "+fileName)
	return &document, nil
}

// OpenOrderDocument returns a document's index row and a reader over its
// bytes. The caller closes the reader.
func OpenOrderDocument(ctx context.Context, orderID, documentID string) (*models.Document, io.ReadCloser, error) {
	if Documents == nil {
		return nil, nil, NewError(http.StatusServiceUnavailable, "The document store is not configured")
	}
	document, err := getOrderDocument(orderID, documentID)
	if err != nil {
		return nil, nil, err
	}
	reader, err := Documents.Open(ctx, document.StorageKey)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			slog.Error("Document indexed but missing from store",
				"document", document.ID, "key", document.StorageKey)
			return nil, nil, NotFound("The file is missing from the document store")
		}
		return nil, nil, err
	}
	return document, reader, nil
}

// DeleteOrderDocument removes the index row, then the bytes. Done in that
// order so a failure leaves at worst an orphaned file, never a row pointing
// at nothing.
func DeleteOrderDocument(ctx context.Context, actor *models.User, orderID, documentID string) error {
	if Documents == nil {
		return NewError(http.StatusServiceUnavailable, "The document store is not configured")
	}
	document, err := getOrderDocument(orderID, documentID)
	if err != nil {
		return err
	}
	if err := DB.Delete(&models.Document{}, "id = ?", document.ID).Error; err != nil {
		return err
	}
	if err := Documents.Delete(ctx, document.StorageKey); err != nil {
		slog.Error("Document row deleted but bytes remain in store",
			"document", document.ID, "key", document.StorageKey, "error", err)
	}
	RecordAudit(actor, AuditModuleOrders, "Deleted document", orderID,
		document.Category+": "+document.FileName)
	return nil
}

func getOrderDocument(orderID, documentID string) (*models.Document, error) {
	var document models.Document
	err := DB.Where("id = ? AND owner_type = ? AND owner_id = ?",
		documentID, models.DocumentOwnerOrder, orderID).First(&document).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Document not found on this order")
		}
		return nil, err
	}
	return &document, nil
}

func getOrder(orderID string) (*models.Order, error) {
	var order models.Order
	if err := DB.Where("id = ?", orderID).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Order not found")
		}
		return nil, err
	}
	return &order, nil
}

// isRefusedSniff rejects content that is plainly not a document: markup or
// script that a browser might run if it were ever served inline, and
// executables. Everything the allowlist accepts sniffs as a PDF, an image,
// a zip archive, an OLE container or a generic binary.
func isRefusedSniff(contentType string) bool {
	contentType = strings.ToLower(contentType)
	for _, refused := range []string{"text/html", "text/xml", "application/xml", "text/javascript",
		"application/javascript", "application/x-msdownload", "application/x-executable",
		"application/x-sh", "application/x-mach-binary", "application/vnd.microsoft.portable-executable"} {
		if strings.HasPrefix(contentType, refused) {
			return true
		}
	}
	return false
}
