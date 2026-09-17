package handlers

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// readUpload parses a multipart request into the upload the service takes:
// a "file" part plus "category", "description" and the optional "version" and
// "expires_at" fields. The body is capped a little above the service limit so
// the size error comes from the service with a clear message. It writes the
// error response itself and returns ok=false when the request is unusable;
// the caller closes the returned file.
func readUpload(w http.ResponseWriter, r *http.Request) (upload services.DocumentUpload, file io.Closer, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, services.MaxDocumentBytes+(1<<20))
	// Parts up to this size stay in memory; anything larger spills to a
	// temp file that ParseMultipartForm cleans up when the request ends.
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeMessage(w, http.StatusRequestEntityTooLarge, "Files must be 20 MB or smaller")
			return upload, nil, false
		}
		writeMessage(w, http.StatusBadRequest, "Expected a multipart upload with a file part")
		return upload, nil, false
	}

	part, header, err := r.FormFile("file")
	if err != nil {
		writeMessage(w, http.StatusBadRequest, "Attach the file in a part named \"file\"")
		return upload, nil, false
	}

	return services.DocumentUpload{
		FileName:    header.Filename,
		Category:    r.FormValue("category"),
		Description: r.FormValue("description"),
		Version:     r.FormValue("version"),
		ExpiresAt:   r.FormValue("expires_at"),
		Size:        header.Size,
		Content:     part,
	}, part, true
}

// sendDocument streams a document as an attachment, never inline, and with
// sniffing disabled: the store holds whatever staff uploaded, and the browser
// must not be tempted to run any of it.
func sendDocument(w http.ResponseWriter, document *models.Document, reader io.ReadCloser) {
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

/* ---- Orders ---- */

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
func UploadOrderDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	upload, file, ok := readUpload(w, r)
	if !ok {
		return
	}
	defer file.Close()

	document, err := services.AttachOrderDocument(r.Context(), actor, chi.URLParam(r, "orderID"), upload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, document)
}

// DownloadOrderDocumentHandler GET /api/orders/{orderID}/documents/{documentID}/download
func DownloadOrderDocumentHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenOrderDocument(r.Context(),
		chi.URLParam(r, "orderID"), chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	sendDocument(w, document, reader)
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

/* ---- Properties ---- */

// ListPropertyDocumentsHandler GET /api/property/properties/{propertyID}/documents
func ListPropertyDocumentsHandler(w http.ResponseWriter, r *http.Request) {
	documents, err := services.ListPropertyDocuments(chi.URLParam(r, "propertyID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, documents)
}

// UploadPropertyDocumentHandler POST /api/property/properties/{propertyID}/documents
func UploadPropertyDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	upload, file, ok := readUpload(w, r)
	if !ok {
		return
	}
	defer file.Close()

	document, err := services.AttachPropertyDocument(r.Context(), actor, chi.URLParam(r, "propertyID"), upload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, document)
}

// DownloadPropertyDocumentHandler GET /api/property/properties/{propertyID}/documents/{documentID}/download
func DownloadPropertyDocumentHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenPropertyDocument(r.Context(),
		chi.URLParam(r, "propertyID"), chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	sendDocument(w, document, reader)
}

// DeletePropertyDocumentHandler DELETE /api/property/properties/{propertyID}/documents/{documentID}
func DeletePropertyDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	err = services.DeletePropertyDocument(r.Context(), actor,
		chi.URLParam(r, "propertyID"), chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}
