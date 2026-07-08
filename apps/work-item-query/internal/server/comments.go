package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"plane/work-item-query/internal/store"
)

type createCommentRequest struct {
	CommentHTML string          `json:"comment_html"`
	CommentJSON json.RawMessage `json:"comment_json"`
	Attachments []string        `json:"attachments"`
	Access      string          `json:"access"`
	ParentID    *string         `json:"parent_id"`
}

type updateCommentRequest struct {
	CommentHTML store.OptionalString     `json:"comment_html"`
	CommentJSON store.OptionalJSON       `json:"comment_json"`
	Attachments store.OptionalStringList `json:"attachments"`
	Access      store.OptionalString     `json:"access"`
}

func (s *Server) workItemComments(w http.ResponseWriter, r *http.Request, issueID string, rest []string) {
	if len(rest) >= 2 && rest[1] == "reactions" {
		s.commentReactions(w, r, issueID, rest[0], rest[2:])
		return
	}

	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			s.listComments(w, r, issueID)
		case http.MethodPost:
			s.createComment(w, r, issueID)
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	if len(rest) == 1 {
		switch r.Method {
		case http.MethodPatch:
			s.updateComment(w, r, issueID, rest[0])
		case http.MethodDelete:
			s.deleteComment(w, r, issueID, rest[0])
		default:
			w.Header().Set("Allow", "PATCH, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	writeError(w, http.StatusNotFound, "not_found", "comment subresource is not supported")
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request, issueID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	if _, _, ok := s.authorizeWorkItem(ctx, w, r, issueID); !ok {
		return
	}

	comments, err := s.store.ListComments(ctx, issueID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	if err != nil {
		s.logger.Error("comment list failed", "error", err)
		writeError(w, http.StatusInternalServerError, "comment_list_failed", "could not load comments")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"items": comments})
}

func (s *Server) createComment(w http.ResponseWriter, r *http.Request, issueID string) {
	var request createCommentRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}

	comment, err := s.store.CreateComment(ctx, store.CreateCommentInput{
		IssueID:     issueID,
		ActorID:     userID,
		CommentHTML: request.CommentHTML,
		CommentJSON: request.CommentJSON,
		Attachments: request.Attachments,
		Access:      request.Access,
		ParentID:    request.ParentID,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, comment)
}

func (s *Server) updateComment(w http.ResponseWriter, r *http.Request, issueID string, commentID string) {
	var request updateCommentRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}

	comment, err := s.store.UpdateComment(ctx, store.UpdateCommentInput{
		ID:          commentID,
		IssueID:     issueID,
		ActorID:     userID,
		CommentHTML: request.CommentHTML,
		CommentJSON: request.CommentJSON,
		Attachments: request.Attachments,
		Access:      request.Access,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, comment)
}

func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request, issueID string, commentID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}

	if err := s.store.DeleteComment(ctx, issueID, commentID, userID); err != nil {
		writeMutationError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) authorizeWorkItem(ctx context.Context, w http.ResponseWriter, r *http.Request, issueID string) (string, string, bool) {
	return s.authorizeWorkItemAccess(ctx, w, r, issueID, false)
}

func (s *Server) authorizeWorkItemWrite(ctx context.Context, w http.ResponseWriter, r *http.Request, issueID string) (string, string, bool) {
	return s.authorizeWorkItemAccess(ctx, w, r, issueID, true)
}

func (s *Server) authorizeWorkItemAccess(ctx context.Context, w http.ResponseWriter, r *http.Request, issueID string, write bool) (string, string, bool) {
	workspaceID, projectID, err := s.store.WorkItemScope(ctx, issueID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return "", "", false
	}
	if err != nil {
		s.logger.Error("scope lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "scope_lookup_failed", "could not load work item scope")
		return "", "", false
	}

	userID, err := s.authenticate(ctx, r, workspaceID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication failed")
		return "", "", false
	}

	if write && !s.validateMutationCSRF(w, r) {
		return "", "", false
	}

	var allowed bool
	if write {
		allowed, err = s.store.CanWriteProject(ctx, userID, workspaceID, projectID)
	} else {
		allowed, err = s.store.CanAccessProject(ctx, userID, workspaceID, projectID)
	}
	if err != nil {
		s.logger.Error("permission check failed", "error", err)
		writeError(w, http.StatusInternalServerError, "permission_check_failed", "could not verify project access")
		return "", "", false
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "user cannot access this project")
		return "", "", false
	}

	return userID, workspaceID, true
}
