package handlers

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListOrderDocumentsHandler GET /api/orders/{orderID}/documents
func ListOrderDocumentsHandler(w http.ResponseWriter, r *http.Request) {
	documents, err := services.ListOrderDocuments(chi.URLParam(r, "orderID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, documents)
}

// UploadOrderDocumentHandler POST /api/orders/{orderID}/documents
//
// Accepts multipart/form-data with a "file" part and "category" and optional
// "description" fields. The body is capped a little above the service limit
// so the size error comes from the service with a clear message.
func UploadOrderDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, services.MaxDocumentBytes+(1<<20))
	// Parts up to this size stay in memory; anything larger spills to a
	// temp file that ParseMultipartForm cleans up when the request ends.
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeMessage(w, http.StatusRequestEntityTooLarge, "Files must be 20 MB or smaller")
			return
		}
		writeMessage(w, http.StatusBadRequest, "Expected a multipart upload with a file part")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeMessage(w, http.StatusBadRequest, "Attach the file in a part named \"file\"")
		return
	}
	defer file.Close()

	document, err := services.AttachOrderDocument(r.Context(), actor, chi.URLParam(r, "orderID"),
		services.DocumentUpload{
			FileName:    header.Filename,
			Category:    r.FormValue("category"),
			Description: r.FormValue("description"),
			Size:        header.Size,
			Content:     file,
		})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, document)
}

// DownloadOrderDocumentHandler GET /api/orders/{orderID}/documents/{documentID}/download
//
// Always an attachment, never inline, and with sniffing disabled: the store
// holds whatever staff uploaded, and the browser must not be tempted to run
// any of it.
func DownloadOrderDocumentHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenOrderDocument(r.Context(),
		chi.URLParam(r, "orderID"), chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	defer reader.Close()

	w.Header().Set("Content-Type", document.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(document.SizeBytes, 10))
	w.Header().Set("Content-Disposition",
		mime.FormatMediaType("attachment", map[string]string{"filename": document.FileName}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	io.Copy(w, reader)
}

// DeleteOrderDocumentHandler DELETE /api/orders/{orderID}/documents/{documentID}
func DeleteOrderDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	err = services.DeleteOrderDocument(r.Context(), actor,
		chi.URLParam(r, "orderID"), chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}
