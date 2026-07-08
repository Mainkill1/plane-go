package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"plane/work-item-query/internal/store"
)

type createReactionRequest struct {
	Reaction string `json:"reaction"`
}

func (s *Server) workItemReactions(w http.ResponseWriter, r *http.Request, issueID string, rest []string) {
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			s.listIssueReactions(w, r, issueID)
		case http.MethodPost:
			s.createIssueReaction(w, r, issueID)
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	if len(rest) == 1 && r.Method == http.MethodDelete {
		s.deleteIssueReaction(w, r, issueID, rest[0])
		return
	}

	w.Header().Set("Allow", "GET, POST, DELETE")
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
}

func (s *Server) commentReactions(w http.ResponseWriter, r *http.Request, issueID string, commentID string, rest []string) {
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			s.listCommentReactions(w, r, issueID, commentID)
		case http.MethodPost:
			s.createCommentReaction(w, r, issueID, commentID)
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	if len(rest) == 1 && r.Method == http.MethodDelete {
		s.deleteCommentReaction(w, r, issueID, commentID, rest[0])
		return
	}

	w.Header().Set("Allow", "GET, POST, DELETE")
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
}

func (s *Server) listIssueReactions(w http.ResponseWriter, r *http.Request, issueID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	if _, _, ok := s.authorizeWorkItem(ctx, w, r, issueID); !ok {
		return
	}

	reactions, err := s.store.ListIssueReactions(ctx, issueID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	if err != nil {
		s.logger.Error("issue reaction list failed", "error", err)
		writeError(w, http.StatusInternalServerError, "reaction_list_failed", "could not load reactions")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"items": reactions})
}

func (s *Server) createIssueReaction(w http.ResponseWriter, r *http.Request, issueID string) {
	var request createReactionRequest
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

	reaction, err := s.store.CreateIssueReaction(ctx, store.CreateIssueReactionInput{
		IssueID:  issueID,
		ActorID:  userID,
		Reaction: request.Reaction,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, reaction)
}

func (s *Server) deleteIssueReaction(w http.ResponseWriter, r *http.Request, issueID string, reactionCode string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}

	if err := s.store.DeleteIssueReaction(ctx, issueID, userID, reactionCode); err != nil {
		writeMutationError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listCommentReactions(w http.ResponseWriter, r *http.Request, issueID string, commentID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	if _, _, ok := s.authorizeWorkItem(ctx, w, r, issueID); !ok {
		return
	}

	reactions, err := s.store.ListCommentReactions(ctx, issueID, commentID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "comment was not found")
		return
	}
	if err != nil {
		s.logger.Error("comment reaction list failed", "error", err)
		writeError(w, http.StatusInternalServerError, "reaction_list_failed", "could not load reactions")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"items": reactions})
}

func (s *Server) createCommentReaction(w http.ResponseWriter, r *http.Request, issueID string, commentID string) {
	var request createReactionRequest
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

	reaction, err := s.store.CreateCommentReaction(ctx, store.CreateCommentReactionInput{
		IssueID:   issueID,
		CommentID: commentID,
		ActorID:   userID,
		Reaction:  request.Reaction,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, reaction)
}

func (s *Server) deleteCommentReaction(w http.ResponseWriter, r *http.Request, issueID string, commentID string, reactionCode string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}

	if err := s.store.DeleteCommentReaction(ctx, issueID, commentID, userID, reactionCode); err != nil {
		writeMutationError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
