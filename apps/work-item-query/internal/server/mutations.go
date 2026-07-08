package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"plane/work-item-query/internal/store"
)

type createWorkItemRequest struct {
	WorkspaceID       string          `json:"workspace_id"`
	ProjectID         string          `json:"project_id"`
	Name              string          `json:"name"`
	DescriptionHTML   string          `json:"description_html"`
	DescriptionJSON   json.RawMessage `json:"description_json"`
	DescriptionBinary *string         `json:"description_binary"`
	Priority          string          `json:"priority"`
	StateID           *string         `json:"state_id"`
	ParentID          *string         `json:"parent_id"`
	StartDate         *string         `json:"start_date"`
	TargetDate        *string         `json:"target_date"`
	IsDraft           bool            `json:"is_draft"`
	AssigneeIDs       []string        `json:"assignee_ids"`
	LabelIDs          []string        `json:"label_ids"`
	CycleID           *string         `json:"cycle_id"`
	ModuleIDs         []string        `json:"module_ids"`
}

type updateWorkItemRequest struct {
	Name              store.OptionalString     `json:"name"`
	DescriptionHTML   store.OptionalString     `json:"description_html"`
	DescriptionJSON   store.OptionalJSON       `json:"description_json"`
	DescriptionBinary store.OptionalString     `json:"description_binary"`
	Priority          store.OptionalString     `json:"priority"`
	StateID           store.OptionalString     `json:"state_id"`
	ParentID          store.OptionalString     `json:"parent_id"`
	StartDate         store.OptionalString     `json:"start_date"`
	TargetDate        store.OptionalString     `json:"target_date"`
	Archived          store.OptionalBool       `json:"archived"`
	IsDraft           store.OptionalBool       `json:"is_draft"`
	AssigneeIDs       store.OptionalStringList `json:"assignee_ids"`
	LabelIDs          store.OptionalStringList `json:"label_ids"`
	CycleID           store.OptionalString     `json:"cycle_id"`
	ModuleIDs         store.OptionalStringList `json:"module_ids"`
}

func (s *Server) createWorkItem(w http.ResponseWriter, r *http.Request) {
	var request createWorkItemRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}

	if request.WorkspaceID == "" {
		request.WorkspaceID = r.URL.Query().Get("workspace_id")
	}
	if request.ProjectID == "" {
		request.ProjectID = r.URL.Query().Get("project_id")
	}
	if request.WorkspaceID == "" || request.ProjectID == "" {
		writeError(w, http.StatusBadRequest, "missing_scope", "workspace_id and project_id are required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, err := s.authenticate(ctx, r, request.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication failed")
		return
	}

	if !s.validateMutationCSRF(w, r) {
		return
	}

	allowed, err := s.store.CanWriteProject(ctx, userID, request.WorkspaceID, request.ProjectID)
	if err != nil {
		s.logger.Error("permission check failed", "error", err)
		writeError(w, http.StatusInternalServerError, "permission_check_failed", "could not verify project access")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "user cannot access this project")
		return
	}

	item, err := s.store.CreateWorkItem(ctx, store.CreateWorkItemInput{
		WorkspaceID:       request.WorkspaceID,
		ProjectID:         request.ProjectID,
		ActorID:           userID,
		Name:              request.Name,
		DescriptionHTML:   request.DescriptionHTML,
		DescriptionJSON:   request.DescriptionJSON,
		DescriptionBinary: request.DescriptionBinary,
		Priority:          request.Priority,
		StateID:           request.StateID,
		ParentID:          request.ParentID,
		StartDate:         request.StartDate,
		TargetDate:        request.TargetDate,
		IsDraft:           request.IsDraft,
		AssigneeIDs:       request.AssigneeIDs,
		LabelIDs:          request.LabelIDs,
		CycleID:           request.CycleID,
		ModuleIDs:         request.ModuleIDs,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) updateWorkItem(w http.ResponseWriter, r *http.Request, id string) {
	var request updateWorkItemRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	workspaceID, projectID, err := s.store.WorkItemScope(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	if err != nil {
		s.logger.Error("scope lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "scope_lookup_failed", "could not load work item scope")
		return
	}

	userID, err := s.authenticate(ctx, r, workspaceID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication failed")
		return
	}

	if !s.validateMutationCSRF(w, r) {
		return
	}

	allowed, err := s.store.CanWriteProject(ctx, userID, workspaceID, projectID)
	if err != nil {
		s.logger.Error("permission check failed", "error", err)
		writeError(w, http.StatusInternalServerError, "permission_check_failed", "could not verify project access")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "user cannot access this project")
		return
	}

	item, err := s.store.UpdateWorkItem(ctx, store.UpdateWorkItemInput{
		ID:                id,
		ActorID:           userID,
		Name:              request.Name,
		DescriptionHTML:   request.DescriptionHTML,
		DescriptionJSON:   request.DescriptionJSON,
		DescriptionBinary: request.DescriptionBinary,
		Priority:          request.Priority,
		StateID:           request.StateID,
		ParentID:          request.ParentID,
		StartDate:         request.StartDate,
		TargetDate:        request.TargetDate,
		Archived:          request.Archived,
		IsDraft:           request.IsDraft,
		AssigneeIDs:       request.AssigneeIDs,
		LabelIDs:          request.LabelIDs,
		CycleID:           request.CycleID,
		ModuleIDs:         request.ModuleIDs,
	})
	if err != nil {
		writeMutationError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, item)
}

func (s *Server) deleteWorkItem(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	workspaceID, projectID, err := s.store.WorkItemScope(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	if err != nil {
		s.logger.Error("scope lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "scope_lookup_failed", "could not load work item scope")
		return
	}

	userID, err := s.authenticate(ctx, r, workspaceID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication failed")
		return
	}

	if !s.validateMutationCSRF(w, r) {
		return
	}

	allowed, err := s.store.CanWriteProject(ctx, userID, workspaceID, projectID)
	if err != nil {
		s.logger.Error("permission check failed", "error", err)
		writeError(w, http.StatusInternalServerError, "permission_check_failed", "could not verify project access")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "user cannot access this project")
		return
	}

	if err := s.store.DeleteWorkItem(ctx, id, userID); err != nil {
		writeMutationError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeMutationError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	writeError(w, http.StatusBadRequest, "mutation_failed", "mutation could not be applied")
}
