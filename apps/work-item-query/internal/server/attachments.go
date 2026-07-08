package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"plane/work-item-query/internal/store"
)

type createAttachmentRequest struct {
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	Size           int64   `json:"size"`
	ExternalID     *string `json:"external_id"`
	ExternalSource *string `json:"external_source"`
}

type attachmentUploadResponse struct {
	UploadData presignedPost          `json:"upload_data"`
	AssetID    string                 `json:"asset_id"`
	AssetURL   string                 `json:"asset_url"`
	Attachment *store.IssueAttachment `json:"attachment"`
}

func (s *Server) workItemAttachments(w http.ResponseWriter, r *http.Request, issueID string, rest []string) {
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			s.listAttachments(w, r, issueID)
		case http.MethodPost:
			s.createAttachment(w, r, issueID)
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	if len(rest) == 1 {
		switch r.Method {
		case http.MethodGet:
			s.downloadAttachment(w, r, issueID, rest[0])
		case http.MethodPatch:
			s.confirmAttachmentUpload(w, r, issueID, rest[0])
		case http.MethodDelete:
			s.deleteAttachment(w, r, issueID, rest[0])
		default:
			w.Header().Set("Allow", "GET, PATCH, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	writeError(w, http.StatusNotFound, "not_found", "attachment subresource is not supported")
}

func (s *Server) listAttachments(w http.ResponseWriter, r *http.Request, issueID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	if _, _, ok := s.authorizeWorkItem(ctx, w, r, issueID); !ok {
		return
	}
	attachments, err := s.store.ListAttachments(ctx, issueID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	if err != nil {
		s.logger.Error("attachment list failed", "error", err)
		writeError(w, http.StatusInternalServerError, "attachment_list_failed", "could not load attachments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": attachments})
}

func (s *Server) createAttachment(w http.ResponseWriter, r *http.Request, issueID string) {
	var request createAttachmentRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}
	name := sanitizeUploadName(request.Name)
	if name == "" || request.Size < 1 {
		writeError(w, http.StatusBadRequest, "invalid_attachment", "name and positive size are required")
		return
	}
	if request.Size > s.storage.withDefaults().FileSizeLimit {
		writeError(w, http.StatusBadRequest, "file_too_large", "file size exceeds the configured limit")
		return
	}
	if !s.allowedAttachmentType(request.Type) {
		writeError(w, http.StatusBadRequest, "invalid_file_type", "file type is not allowed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, workspaceID, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}
	assetKey, err := randomAssetKey(workspaceID, name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "asset_key_failed", "could not allocate asset key")
		return
	}
	attachment, err := s.store.CreateAttachment(ctx, store.CreateAttachmentInput{
		IssueID:        issueID,
		ActorID:        userID,
		Name:           name,
		ContentType:    request.Type,
		Size:           request.Size,
		AssetKey:       assetKey,
		ExternalID:     request.ExternalID,
		ExternalSource: request.ExternalSource,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}
	upload, err := s.storage.presignPost(r, attachment.Asset, request.Type, int64(attachment.Size))
	if err != nil {
		s.logger.Error("attachment upload signature failed", "error", err)
		writeError(w, http.StatusInternalServerError, "upload_signature_failed", "could not create upload signature")
		return
	}
	writeJSON(w, http.StatusOK, attachmentUploadResponse{
		UploadData: upload,
		AssetID:    attachment.ID,
		AssetURL:   attachment.AssetURL,
		Attachment: attachment,
	})
}

func (s *Server) confirmAttachmentUpload(w http.ResponseWriter, r *http.Request, issueID, attachmentID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}
	if _, err := s.store.ConfirmAttachmentUploaded(ctx, issueID, attachmentID, userID); err != nil {
		writeMutationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request, issueID, attachmentID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	if _, _, ok := s.authorizeWorkItem(ctx, w, r, issueID); !ok {
		return
	}
	attachment, err := s.store.GetAttachment(ctx, issueID, attachmentID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "attachment was not found")
		return
	}
	if err != nil {
		s.logger.Error("attachment lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "attachment_lookup_failed", "could not load attachment")
		return
	}
	if !attachment.IsUploaded {
		writeError(w, http.StatusBadRequest, "asset_not_uploaded", "the asset is not uploaded")
		return
	}
	filename := attachmentFilename(attachment)
	signedURL, err := s.storage.presignGet(r, attachment.Asset, "attachment", filename)
	if err != nil {
		s.logger.Error("attachment download signature failed", "error", err)
		writeError(w, http.StatusInternalServerError, "download_signature_failed", "could not create download signature")
		return
	}
	http.Redirect(w, r, signedURL, http.StatusFound)
}

func (s *Server) deleteAttachment(w http.ResponseWriter, r *http.Request, issueID, attachmentID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}
	if err := s.store.DeleteAttachment(ctx, issueID, attachmentID, userID); err != nil {
		writeMutationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) allowedAttachmentType(contentType string) bool {
	_, ok := s.storage.withDefaults().AllowedMIMEs[contentType]
	return ok
}

func randomAssetKey(workspaceID, name string) (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return workspaceID + "/" + hex.EncodeToString(random) + "-" + name, nil
}

func sanitizeUploadName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == '/' || r == '\\' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "." || name == string(filepath.Separator) {
		return ""
	}
	return name
}

func attachmentFilename(attachment *store.IssueAttachment) string {
	var attributes map[string]any
	if err := json.Unmarshal(attachment.Attributes, &attributes); err != nil {
		return ""
	}
	value, _ := attributes["name"].(string)
	return sanitizeUploadName(value)
}

func defaultAllowedAttachmentMIMEs() map[string]struct{} {
	values := []string{
		"image/jpeg", "image/png", "image/gif", "image/svg+xml", "image/webp", "image/tiff", "image/bmp",
		"application/pdf", "application/msword", "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.ms-excel", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"application/vnd.ms-powerpoint", "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		"text/plain", "text/markdown", "application/rtf", "application/vnd.oasis.opendocument.spreadsheet",
		"application/vnd.oasis.opendocument.text", "application/vnd.oasis.opendocument.presentation", "application/vnd.oasis.opendocument.graphics",
		"application/vnd.visio", "image/x-portable-graymap", "image/x-portable-bitmap", "image/x-portable-pixmap",
		"application/vnd.oasis.opendocument.database", "audio/mpeg", "audio/wav", "audio/ogg", "audio/midi",
		"audio/x-midi", "audio/aac", "audio/flac", "audio/x-m4a", "video/mp4", "video/mpeg", "video/ogg",
		"video/webm", "video/quicktime", "video/x-msvideo", "video/x-ms-wmv", "application/zip", "application/x-rar",
		"application/x-rar-compressed", "application/x-tar", "application/gzip", "application/x-zip",
		"application/x-zip-compressed", "application/x-7z-compressed", "application/x-compressed",
		"application/x-compressed-tar", "application/x-compressed-tar-gz", "application/x-compressed-tar-bz2",
		"application/x-compressed-tar-zip", "application/x-compressed-tar-7z", "application/x-compressed-tar-rar",
		"model/gltf-binary", "model/gltf+json", "application/octet-stream", "font/ttf", "font/otf", "font/woff",
		"font/woff2", "text/css", "text/javascript", "application/json", "text/xml",
	}
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}
