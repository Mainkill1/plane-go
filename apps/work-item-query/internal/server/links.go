package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"plane/work-item-query/internal/store"
)

type createLinkRequest struct {
	Title    *string         `json:"title"`
	URL      string          `json:"url"`
	Metadata json.RawMessage `json:"metadata"`
}

type updateLinkRequest struct {
	Title    store.OptionalString `json:"title"`
	URL      store.OptionalString `json:"url"`
	Metadata store.OptionalJSON   `json:"metadata"`
}

func (s *Server) workItemLinks(w http.ResponseWriter, r *http.Request, issueID string, rest []string) {
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			s.listLinks(w, r, issueID)
		case http.MethodPost:
			s.createLink(w, r, issueID)
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	if len(rest) == 1 {
		switch r.Method {
		case http.MethodPatch:
			s.updateLink(w, r, issueID, rest[0])
		case http.MethodDelete:
			s.deleteLink(w, r, issueID, rest[0])
		default:
			w.Header().Set("Allow", "PATCH, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		}
		return
	}

	writeError(w, http.StatusNotFound, "not_found", "link subresource is not supported")
}

func (s *Server) listLinks(w http.ResponseWriter, r *http.Request, issueID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	if _, _, ok := s.authorizeWorkItem(ctx, w, r, issueID); !ok {
		return
	}

	links, err := s.store.ListLinks(ctx, issueID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	if err != nil {
		s.logger.Error("link list failed", "error", err)
		writeError(w, http.StatusInternalServerError, "link_list_failed", "could not load links")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"items": links})
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request, issueID string) {
	var request createLinkRequest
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

	link, err := s.store.CreateLink(ctx, store.CreateLinkInput{
		IssueID:  issueID,
		ActorID:  userID,
		Title:    request.Title,
		URL:      request.URL,
		Metadata: request.Metadata,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, link)
}

func (s *Server) updateLink(w http.ResponseWriter, r *http.Request, issueID string, linkID string) {
	var request updateLinkRequest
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

	link, err := s.store.UpdateLink(ctx, store.UpdateLinkInput{
		ID:       linkID,
		IssueID:  issueID,
		ActorID:  userID,
		Title:    request.Title,
		URL:      request.URL,
		Metadata: request.Metadata,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, link)
}

func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request, issueID string, linkID string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, _, ok := s.authorizeWorkItemWrite(ctx, w, r, issueID)
	if !ok {
		return
	}

	if err := s.store.DeleteLink(ctx, issueID, linkID, userID); err != nil {
		writeMutationError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
