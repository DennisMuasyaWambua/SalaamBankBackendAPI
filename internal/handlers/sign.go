package handlers

import (
	"encoding/json"
	"net/http"
)

type CreateSignSessionRequest struct {
	DocumentKind string `json:"document_kind"`
}

type CreateSignSessionResponse struct {
	SubmissionID string `json:"submission_id"`
	SigningURL   string `json:"signing_url"`
}

// CreateSignSessionHandler initiates a DocuSeal signing session for authorized users.
func CreateSignSessionHandler(w http.ResponseWriter, r *http.Request) {
	var req CreateSignSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request payload", http.StatusBadRequest)
		return
	}

	if req.DocumentKind == "" {
		http.Error(w, "Document kind is required", http.StatusBadRequest)
		return
	}

	// TODO: Integrate DocuSeal API creation logic here using your API key and document templates.
	// For now, we return a mock signing session structure.
	resp := CreateSignSessionResponse{
		SubmissionID: "sub_mock_" + req.DocumentKind,
		SigningURL:   "https://docuseal.co/s/mock-signing-token",
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(resp)
}
