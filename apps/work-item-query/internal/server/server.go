package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"plane/work-item-query/internal/store"
)

type Config struct {
	Store             workItemStore
	Logger            *slog.Logger
	QueryTimeout      time.Duration
	MaxPageSize       int
	DefaultPageSize   int
	DjangoInternalURL string
	HTTPClient        *http.Client
	Storage           StorageConfig
}

type Server struct {
	store             workItemStore
	logger            *slog.Logger
	queryTimeout      time.Duration
	maxPageSize       int
	defaultPageSize   int
	djangoInternalURL string
	httpClient        *http.Client
	storage           StorageConfig
	mux               *http.ServeMux
}

type workItemStore interface {
	Ping(ctx context.Context) error
	APIUserID(ctx context.Context, token, workspaceID string) (string, error)
	CanAccessProject(ctx context.Context, userID, workspaceID, projectID string) (bool, error)
	CanWriteProject(ctx context.Context, userID, workspaceID, projectID string) (bool, error)
	WorkItemScope(ctx context.Context, id string) (workspaceID string, projectID string, err error)
	GetWorkItem(ctx context.Context, id string) (*store.WorkItem, error)
	ListWorkItems(ctx context.Context, q store.ListQuery) (store.ListResult, error)
	BoardWorkItems(ctx context.Context, q store.BoardQuery) (store.BoardResult, error)
	CreateWorkItem(ctx context.Context, input store.CreateWorkItemInput) (*store.WorkItem, error)
	UpdateWorkItem(ctx context.Context, input store.UpdateWorkItemInput) (*store.WorkItem, error)
	DeleteWorkItem(ctx context.Context, id, actorID string) error
	ListComments(ctx context.Context, issueID string) ([]store.Comment, error)
	CreateComment(ctx context.Context, input store.CreateCommentInput) (*store.Comment, error)
	UpdateComment(ctx context.Context, input store.UpdateCommentInput) (*store.Comment, error)
	DeleteComment(ctx context.Context, issueID, commentID, actorID string) error
	ListLinks(ctx context.Context, issueID string) ([]store.IssueLink, error)
	CreateLink(ctx context.Context, input store.CreateLinkInput) (*store.IssueLink, error)
	UpdateLink(ctx context.Context, input store.UpdateLinkInput) (*store.IssueLink, error)
	DeleteLink(ctx context.Context, issueID, linkID, actorID string) error
	ListAttachments(ctx context.Context, issueID string) ([]store.IssueAttachment, error)
	CreateAttachment(ctx context.Context, input store.CreateAttachmentInput) (*store.IssueAttachment, error)
	GetAttachment(ctx context.Context, issueID, attachmentID string) (*store.IssueAttachment, error)
	ConfirmAttachmentUploaded(ctx context.Context, issueID, attachmentID, actorID string) (*store.IssueAttachment, error)
	DeleteAttachment(ctx context.Context, issueID, attachmentID, actorID string) error
	ListIssueReactions(ctx context.Context, issueID string) ([]store.IssueReaction, error)
	CreateIssueReaction(ctx context.Context, input store.CreateIssueReactionInput) (*store.IssueReaction, error)
	DeleteIssueReaction(ctx context.Context, issueID, actorID, reaction string) error
	ListCommentReactions(ctx context.Context, issueID, commentID string) ([]store.CommentReaction, error)
	CreateCommentReaction(ctx context.Context, input store.CreateCommentReactionInput) (*store.CommentReaction, error)
	DeleteCommentReaction(ctx context.Context, issueID, commentID, actorID, reaction string) error
}

func New(cfg Config) http.Handler {
	s := &Server{
		store:             cfg.Store,
		logger:            cfg.Logger,
		queryTimeout:      cfg.QueryTimeout,
		maxPageSize:       cfg.MaxPageSize,
		defaultPageSize:   cfg.DefaultPageSize,
		djangoInternalURL: cfg.DjangoInternalURL,
		httpClient:        cfg.HTTPClient,
		storage:           cfg.Storage,
		mux:               http.NewServeMux(),
	}

	s.mux.HandleFunc("/healthz", s.health)
	s.mux.HandleFunc("/readyz", s.ready)
	s.mux.HandleFunc("/api/v2/work-items", s.workItems)
	s.mux.HandleFunc("/api/v2/work-items/board", s.workItemBoard)
	s.mux.HandleFunc("/api/v2/work-items/", s.workItemDetail)

	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	s.mux.ServeHTTP(w, r)
	s.logger.Info("request complete", "method", r.Method, "path", r.URL.Path, "duration_ms", time.Since(start).Milliseconds())
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	if err := s.store.Ping(ctx); err != nil {
		s.logger.Error("database readiness check failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "database_unavailable", "database is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) workItems(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listWorkItems(w, r)
	case http.MethodPost:
		s.createWorkItem(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
	}
}

func (s *Server) workItemDetail(w http.ResponseWriter, r *http.Request) {
	suffix := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v2/work-items/"), "/")
	if suffix == "" {
		writeError(w, http.StatusNotFound, "not_found", "work item id is required")
		return
	}
	parts := strings.Split(suffix, "/")
	id := parts[0]
	if len(parts) > 1 {
		if parts[1] == "comments" {
			s.workItemComments(w, r, id, parts[2:])
			return
		}
		if parts[1] == "links" {
			s.workItemLinks(w, r, id, parts[2:])
			return
		}
		if parts[1] == "attachments" {
			s.workItemAttachments(w, r, id, parts[2:])
			return
		}
		if parts[1] == "reactions" {
			s.workItemReactions(w, r, id, parts[2:])
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "work item subresource is not supported")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.getWorkItem(w, r, id)
	case http.MethodPatch:
		s.updateWorkItem(w, r, id)
	case http.MethodDelete:
		s.deleteWorkItem(w, r, id)
	default:
		w.Header().Set("Allow", "GET, PATCH, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
	}
}

func (s *Server) workItemBoard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not supported")
		return
	}

	params := r.URL.Query()
	workspaceID := params.Get("workspace_id")
	projectID := params.Get("project_id")
	if workspaceID == "" || projectID == "" {
		writeError(w, http.StatusBadRequest, "missing_scope", "workspace_id and project_id are required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, err := s.authenticate(ctx, r, workspaceID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication failed")
		return
	}

	allowed, err := s.store.CanAccessProject(ctx, userID, workspaceID, projectID)
	if err != nil {
		s.logger.Error("permission check failed", "error", err)
		writeError(w, http.StatusInternalServerError, "permission_check_failed", "could not verify project access")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "user cannot access this project")
		return
	}

	archived, err := optionalBool(params.Get("archived"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_archived", err.Error())
		return
	}

	result, err := s.store.BoardWorkItems(ctx, store.BoardQuery{
		ListQuery: store.ListQuery{
			WorkspaceID:    workspaceID,
			ProjectID:      projectID,
			StateID:        params.Get("state_id"),
			StateGroup:     params.Get("state_group"),
			Priority:       params.Get("priority"),
			AssigneeID:     params.Get("assignee_id"),
			LabelID:        params.Get("label_id"),
			CycleID:        params.Get("cycle_id"),
			ModuleID:       params.Get("module_id"),
			Archived:       archived,
			IncludeDrafts:  params.Get("include_drafts") == "true",
			IncludeDeleted: params.Get("include_deleted") == "true",
			Sort:           params.Get("sort"),
			Limit:          pageLimit(params.Get("limit_per_group"), s.defaultPageSize, s.maxPageSize),
		},
		GroupBy:       params.Get("group_by"),
		SubgroupBy:    params.Get("subgroup_by"),
		LimitPerGroup: pageLimit(params.Get("limit_per_group"), s.defaultPageSize, s.maxPageSize),
	})
	if err != nil {
		s.logger.Error("board query failed", "error", err)
		writeError(w, http.StatusBadRequest, "query_failed", "could not query work items")
		return
	}

	writeJSON(w, http.StatusOK, result)
}

func (s *Server) listWorkItems(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	workspaceID := params.Get("workspace_id")
	projectID := params.Get("project_id")
	if workspaceID == "" || projectID == "" {
		writeError(w, http.StatusBadRequest, "missing_scope", "workspace_id and project_id are required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.queryTimeout)
	defer cancel()

	userID, err := s.authenticate(ctx, r, workspaceID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication failed")
		return
	}

	allowed, err := s.store.CanAccessProject(ctx, userID, workspaceID, projectID)
	if err != nil {
		s.logger.Error("permission check failed", "error", err)
		writeError(w, http.StatusInternalServerError, "permission_check_failed", "could not verify project access")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "user cannot access this project")
		return
	}

	archived, err := optionalBool(params.Get("archived"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_archived", err.Error())
		return
	}

	cursor, err := decodeCursor(params.Get("cursor"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cursor", err.Error())
		return
	}

	result, err := s.store.ListWorkItems(ctx, store.ListQuery{
		WorkspaceID:    workspaceID,
		ProjectID:      projectID,
		StateID:        params.Get("state_id"),
		StateGroup:     params.Get("state_group"),
		Priority:       params.Get("priority"),
		AssigneeID:     params.Get("assignee_id"),
		LabelID:        params.Get("label_id"),
		CycleID:        params.Get("cycle_id"),
		ModuleID:       params.Get("module_id"),
		Archived:       archived,
		IncludeDrafts:  params.Get("include_drafts") == "true",
		IncludeDeleted: params.Get("include_deleted") == "true",
		Sort:           params.Get("sort"),
		Limit:          pageLimit(params.Get("limit"), s.defaultPageSize, s.maxPageSize),
		Cursor:         cursor,
	})
	if err != nil {
		s.logger.Error("work item list query failed", "error", err)
		writeError(w, http.StatusBadRequest, "query_failed", "could not query work items")
		return
	}

	response := map[string]any{"items": result.Items}
	if result.NextCursor != nil {
		response["next_cursor"] = encodeCursor(*result.NextCursor)
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) getWorkItem(w http.ResponseWriter, r *http.Request, id string) {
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

	allowed, err := s.store.CanAccessProject(ctx, userID, workspaceID, projectID)
	if err != nil {
		s.logger.Error("permission check failed", "error", err)
		writeError(w, http.StatusInternalServerError, "permission_check_failed", "could not verify project access")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "user cannot access this project")
		return
	}

	item, err := s.store.GetWorkItem(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item was not found")
		return
	}
	if err != nil {
		s.logger.Error("work item lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "work_item_lookup_failed", "could not load work item")
		return
	}

	writeJSON(w, http.StatusOK, item)
}

func (s *Server) authenticate(ctx context.Context, r *http.Request, workspaceID string) (string, error) {
	if token := r.Header.Get("X-Api-Key"); token != "" {
		userID, err := s.store.APIUserID(ctx, token, workspaceID)
		if errors.Is(err, store.ErrNotFound) {
			return "", errors.New("invalid API token")
		}
		return userID, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.djangoInternalURL+"/api/users/me/", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "plane-work-item-query/1")
	if cookie := r.Header.Get("Cookie"); cookie != "" {
		req.Header.Set("Cookie", cookie)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", errors.New("invalid session")
	}

	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	if body.ID == "" {
		return "", errors.New("session response did not include a user id")
	}
	return body.ID, nil
}

func (s *Server) validateMutationCSRF(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("X-Api-Key") != "" {
		return true
	}

	headerToken := r.Header.Get("X-CSRFToken")
	if headerToken == "" {
		headerToken = r.Header.Get("X-CSRF-Token")
	}
	if headerToken == "" {
		writeError(w, http.StatusForbidden, "csrf_required", "CSRF token is required")
		return false
	}

	cookie, err := r.Cookie("csrftoken")
	if err != nil || cookie.Value == "" || headerToken != cookie.Value {
		writeError(w, http.StatusForbidden, "csrf_failed", "CSRF token is invalid")
		return false
	}

	return true
}

func pageLimit(raw string, fallback, maxValue int) int {
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return fallback
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func optionalBool(raw string) (*bool, error) {
	switch raw {
	case "":
		return nil, nil
	case "true":
		value := true
		return &value, nil
	case "false":
		value := false
		return &value, nil
	default:
		return nil, errors.New("archived must be true or false")
	}
}

func encodeCursor(cursor store.PageCursor) string {
	payload, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeCursor(raw string) (*store.PageCursor, error) {
	if raw == "" {
		return nil, nil
	}

	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}

	var cursor store.PageCursor
	if err := json.Unmarshal(payload, &cursor); err != nil {
		return nil, err
	}
	return &cursor, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{
		"error":   code,
		"message": message,
	})
}
