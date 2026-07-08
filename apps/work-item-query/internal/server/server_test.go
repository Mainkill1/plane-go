package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"plane/work-item-query/internal/store"
)

type fakeStore struct {
	boardQuery           store.BoardQuery
	createInput          store.CreateWorkItemInput
	commentInput         store.CreateCommentInput
	commentUpdate        store.UpdateCommentInput
	linkInput            store.CreateLinkInput
	linkUpdate           store.UpdateLinkInput
	attachmentInput      store.CreateAttachmentInput
	confirmedAttachment  string
	issueReactionInput   store.CreateIssueReactionInput
	commentReactionInput store.CreateCommentReactionInput
	denyWrite            bool
}

func (f *fakeStore) Ping(ctx context.Context) error { return nil }

func (f *fakeStore) APIUserID(ctx context.Context, token, workspaceID string) (string, error) {
	if token != "token" || workspaceID == "" {
		return "", store.ErrNotFound
	}
	return "00000000-0000-0000-0000-000000000010", nil
}

func (f *fakeStore) CanAccessProject(ctx context.Context, userID, workspaceID, projectID string) (bool, error) {
	return userID != "" && workspaceID != "" && projectID != "", nil
}

func (f *fakeStore) CanWriteProject(ctx context.Context, userID, workspaceID, projectID string) (bool, error) {
	return !f.denyWrite && userID != "" && workspaceID != "" && projectID != "", nil
}

func (f *fakeStore) WorkItemScope(ctx context.Context, id string) (string, string, error) {
	if id == "" {
		return "", "", store.ErrNotFound
	}
	return "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002", nil
}

func (f *fakeStore) GetWorkItem(ctx context.Context, id string) (*store.WorkItem, error) {
	return nil, store.ErrNotFound
}

func (f *fakeStore) ListWorkItems(ctx context.Context, q store.ListQuery) (store.ListResult, error) {
	return store.ListResult{}, errors.New("not implemented in fake")
}

func (f *fakeStore) BoardWorkItems(ctx context.Context, q store.BoardQuery) (store.BoardResult, error) {
	f.boardQuery = q
	subKey := "high"
	return store.BoardResult{
		Groups: []store.BoardGroup{
			{
				Key:    "started",
				SubKey: &subKey,
				Count:  1,
				Items:  []store.WorkItem{{ID: "00000000-0000-0000-0000-000000000011", Name: "fast path"}},
			},
		},
	}, nil
}

func (f *fakeStore) CreateWorkItem(ctx context.Context, input store.CreateWorkItemInput) (*store.WorkItem, error) {
	f.createInput = input
	return &store.WorkItem{ID: "00000000-0000-0000-0000-000000000012", WorkspaceID: input.WorkspaceID, ProjectID: input.ProjectID, Name: input.Name, Priority: input.Priority}, nil
}

func (f *fakeStore) UpdateWorkItem(ctx context.Context, input store.UpdateWorkItemInput) (*store.WorkItem, error) {
	return &store.WorkItem{ID: input.ID, Name: "updated"}, nil
}

func (f *fakeStore) DeleteWorkItem(ctx context.Context, id, actorID string) error {
	return nil
}

func (f *fakeStore) ListComments(ctx context.Context, issueID string) ([]store.Comment, error) {
	return []store.Comment{{ID: "00000000-0000-0000-0000-000000000013", IssueID: issueID, CommentHTML: "<p>ok</p>"}}, nil
}

func (f *fakeStore) CreateComment(ctx context.Context, input store.CreateCommentInput) (*store.Comment, error) {
	f.commentInput = input
	return &store.Comment{ID: "00000000-0000-0000-0000-000000000013", IssueID: input.IssueID, CommentHTML: input.CommentHTML}, nil
}

func (f *fakeStore) UpdateComment(ctx context.Context, input store.UpdateCommentInput) (*store.Comment, error) {
	f.commentUpdate = input
	return &store.Comment{ID: input.ID, IssueID: input.IssueID, CommentHTML: "updated"}, nil
}

func (f *fakeStore) DeleteComment(ctx context.Context, issueID, commentID, actorID string) error {
	return nil
}

func (f *fakeStore) ListLinks(ctx context.Context, issueID string) ([]store.IssueLink, error) {
	return []store.IssueLink{{ID: "00000000-0000-0000-0000-000000000014", IssueID: issueID, URL: "https://example.com"}}, nil
}

func (f *fakeStore) CreateLink(ctx context.Context, input store.CreateLinkInput) (*store.IssueLink, error) {
	f.linkInput = input
	return &store.IssueLink{ID: "00000000-0000-0000-0000-000000000014", IssueID: input.IssueID, URL: input.URL}, nil
}

func (f *fakeStore) UpdateLink(ctx context.Context, input store.UpdateLinkInput) (*store.IssueLink, error) {
	f.linkUpdate = input
	return &store.IssueLink{ID: input.ID, IssueID: input.IssueID, URL: "https://updated.example.com"}, nil
}

func (f *fakeStore) DeleteLink(ctx context.Context, issueID, linkID, actorID string) error {
	return nil
}

func (f *fakeStore) ListAttachments(ctx context.Context, issueID string) ([]store.IssueAttachment, error) {
	return []store.IssueAttachment{{ID: "00000000-0000-0000-0000-000000000017", IssueID: issueID, Asset: "workspace/spec.pdf", IsUploaded: true}}, nil
}

func (f *fakeStore) CreateAttachment(ctx context.Context, input store.CreateAttachmentInput) (*store.IssueAttachment, error) {
	f.attachmentInput = input
	return &store.IssueAttachment{
		ID:          "00000000-0000-0000-0000-000000000017",
		WorkspaceID: "00000000-0000-0000-0000-000000000001",
		ProjectID:   "00000000-0000-0000-0000-000000000002",
		IssueID:     input.IssueID,
		Asset:       input.AssetKey,
		Attributes:  []byte(`{"name":"spec.pdf","type":"application/pdf","size":1234}`),
		Size:        float64(input.Size),
		EntityType:  "ISSUE_ATTACHMENT",
		AssetURL:    "/api/assets/v2/workspaces/acme/projects/00000000-0000-0000-0000-000000000002/issues/" + input.IssueID + "/attachments/00000000-0000-0000-0000-000000000017/",
	}, nil
}

func (f *fakeStore) GetAttachment(ctx context.Context, issueID, attachmentID string) (*store.IssueAttachment, error) {
	return &store.IssueAttachment{
		ID:         attachmentID,
		IssueID:    issueID,
		Asset:      "00000000-0000-0000-0000-000000000001/spec.pdf",
		Attributes: []byte(`{"name":"spec.pdf","type":"application/pdf","size":1234}`),
		IsUploaded: true,
	}, nil
}

func (f *fakeStore) ConfirmAttachmentUploaded(ctx context.Context, issueID, attachmentID, actorID string) (*store.IssueAttachment, error) {
	f.confirmedAttachment = attachmentID
	return f.GetAttachment(ctx, issueID, attachmentID)
}

func (f *fakeStore) DeleteAttachment(ctx context.Context, issueID, attachmentID, actorID string) error {
	return nil
}

func (f *fakeStore) ListIssueReactions(ctx context.Context, issueID string) ([]store.IssueReaction, error) {
	return []store.IssueReaction{{ID: "00000000-0000-0000-0000-000000000015", IssueID: issueID, ActorID: "00000000-0000-0000-0000-000000000010", Reaction: "thumbsup"}}, nil
}

func (f *fakeStore) CreateIssueReaction(ctx context.Context, input store.CreateIssueReactionInput) (*store.IssueReaction, error) {
	f.issueReactionInput = input
	return &store.IssueReaction{ID: "00000000-0000-0000-0000-000000000015", IssueID: input.IssueID, ActorID: input.ActorID, Reaction: input.Reaction}, nil
}

func (f *fakeStore) DeleteIssueReaction(ctx context.Context, issueID, actorID, reaction string) error {
	return nil
}

func (f *fakeStore) ListCommentReactions(ctx context.Context, issueID, commentID string) ([]store.CommentReaction, error) {
	return []store.CommentReaction{{ID: "00000000-0000-0000-0000-000000000016", IssueID: issueID, CommentID: commentID, ActorID: "00000000-0000-0000-0000-000000000010", Reaction: "eyes"}}, nil
}

func (f *fakeStore) CreateCommentReaction(ctx context.Context, input store.CreateCommentReactionInput) (*store.CommentReaction, error) {
	f.commentReactionInput = input
	return &store.CommentReaction{ID: "00000000-0000-0000-0000-000000000016", IssueID: input.IssueID, CommentID: input.CommentID, ActorID: input.ActorID, Reaction: input.Reaction}, nil
}

func (f *fakeStore) DeleteCommentReaction(ctx context.Context, issueID, commentID, actorID, reaction string) error {
	return nil
}

func TestWorkItemBoardRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
	})

	request := httptest.NewRequest(http.MethodGet, "/api/v2/work-items/board?workspace_id=00000000-0000-0000-0000-000000000001&project_id=00000000-0000-0000-0000-000000000002&group_by=state_group&subgroup_by=priority&limit_per_group=10", nil)
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.boardQuery.GroupBy != "state_group" {
		t.Fatalf("group_by = %q, want state_group", fake.boardQuery.GroupBy)
	}
	if fake.boardQuery.SubgroupBy != "priority" {
		t.Fatalf("subgroup_by = %q, want priority", fake.boardQuery.SubgroupBy)
	}
	if fake.boardQuery.LimitPerGroup != 10 {
		t.Fatalf("limit_per_group = %d, want 10", fake.boardQuery.LimitPerGroup)
	}
}

func TestPageLimitClampsToMax(t *testing.T) {
	if got := pageLimit("500", 25, 100); got != 100 {
		t.Fatalf("pageLimit() = %d, want 100", got)
	}
}

func TestCreateWorkItemRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
	})

	body := []byte(`{"workspace_id":"00000000-0000-0000-0000-000000000001","project_id":"00000000-0000-0000-0000-000000000002","name":"Created in Go","priority":"high","assignee_ids":["00000000-0000-0000-0000-000000000003"]}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items", bytes.NewReader(body))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.createInput.ActorID == "" {
		t.Fatal("create input did not receive authenticated actor id")
	}
	if fake.createInput.Name != "Created in Go" {
		t.Fatalf("name = %q, want Created in Go", fake.createInput.Name)
	}
	if len(fake.createInput.AssigneeIDs) != 1 {
		t.Fatalf("len(assignee_ids) = %d, want 1", len(fake.createInput.AssigneeIDs))
	}
}

func TestCreateCommentRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
	})

	body := []byte(`{"comment_html":"<p>Fast comment</p>","comment_json":{"type":"doc"},"attachments":["https://example.com/a.png"]}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/comments", bytes.NewReader(body))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.commentInput.ActorID == "" {
		t.Fatal("comment input did not receive authenticated actor id")
	}
	if fake.commentInput.IssueID != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("issue_id = %q", fake.commentInput.IssueID)
	}
	if fake.commentInput.CommentHTML != "<p>Fast comment</p>" {
		t.Fatalf("comment_html = %q", fake.commentInput.CommentHTML)
	}
	if len(fake.commentInput.Attachments) != 1 {
		t.Fatalf("len(attachments) = %d, want 1", len(fake.commentInput.Attachments))
	}
}

func TestCreateLinkRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
	})

	body := []byte(`{"title":"Spec","url":"example.com/spec","metadata":{"source":"test"}}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/links", bytes.NewReader(body))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.linkInput.ActorID == "" {
		t.Fatal("link input did not receive authenticated actor id")
	}
	if fake.linkInput.IssueID != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("issue_id = %q", fake.linkInput.IssueID)
	}
	if fake.linkInput.URL != "example.com/spec" {
		t.Fatalf("url = %q", fake.linkInput.URL)
	}
	if fake.linkInput.Title == nil || *fake.linkInput.Title != "Spec" {
		t.Fatalf("title = %v, want Spec", fake.linkInput.Title)
	}
}

func TestCreateAttachmentRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
		Storage: StorageConfig{
			AccessKeyID:   "access-key",
			SecretKey:     "secret-key",
			Bucket:        "uploads",
			Region:        "us-east-1",
			EndpointURL:   "http://storage.example",
			FileSizeLimit: 2048,
			Clock: func() time.Time {
				return time.Date(2026, 7, 7, 12, 0, 0, 0, time.UTC)
			},
		},
	})

	body := []byte(`{"name":"spec.pdf","type":"application/pdf","size":1234}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/attachments", bytes.NewReader(body))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.attachmentInput.ActorID == "" {
		t.Fatal("attachment input did not receive authenticated actor id")
	}
	if fake.attachmentInput.IssueID != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("issue_id = %q", fake.attachmentInput.IssueID)
	}
	if fake.attachmentInput.Name != "spec.pdf" || fake.attachmentInput.ContentType != "application/pdf" || fake.attachmentInput.Size != 1234 {
		t.Fatalf("attachment input = %#v", fake.attachmentInput)
	}
	if !strings.HasPrefix(fake.attachmentInput.AssetKey, "00000000-0000-0000-0000-000000000001/") || !strings.HasSuffix(fake.attachmentInput.AssetKey, "-spec.pdf") {
		t.Fatalf("asset key = %q", fake.attachmentInput.AssetKey)
	}

	var response map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("response JSON error = %v", err)
	}
	uploadData, ok := response["upload_data"].(map[string]any)
	if !ok {
		t.Fatalf("upload_data = %#v", response["upload_data"])
	}
	if uploadData["url"] != "http://storage.example/uploads" {
		t.Fatalf("upload url = %#v", uploadData["url"])
	}
	fields, ok := uploadData["fields"].(map[string]any)
	if !ok || fields["x-amz-signature"] == "" || fields["policy"] == "" {
		t.Fatalf("upload fields = %#v", uploadData["fields"])
	}
}

func TestCreateAttachmentRejectsOversize(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
		Storage: StorageConfig{
			AccessKeyID:   "access-key",
			SecretKey:     "secret-key",
			Bucket:        "uploads",
			Region:        "us-east-1",
			EndpointURL:   "http://storage.example",
			FileSizeLimit: 2048,
		},
	})

	body := []byte(`{"name":"spec.pdf","type":"application/pdf","size":4096}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/attachments", bytes.NewReader(body))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.attachmentInput.IssueID != "" {
		t.Fatalf("attachment input should not be populated: %#v", fake.attachmentInput)
	}
}

func TestCreateAttachmentRequiresWritePermission(t *testing.T) {
	fake := &fakeStore{denyWrite: true}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
		Storage: StorageConfig{
			AccessKeyID:   "access-key",
			SecretKey:     "secret-key",
			Bucket:        "uploads",
			Region:        "us-east-1",
			EndpointURL:   "http://storage.example",
			FileSizeLimit: 2048,
		},
	})

	body := []byte(`{"name":"spec.pdf","type":"application/pdf","size":1234}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/attachments", bytes.NewReader(body))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.attachmentInput.IssueID != "" {
		t.Fatalf("attachment input should not be populated: %#v", fake.attachmentInput)
	}
}

func TestConfirmAttachmentUploadRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
	})

	request := httptest.NewRequest(http.MethodPatch, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/attachments/00000000-0000-0000-0000-000000000017", bytes.NewReader([]byte(`{"is_uploaded":true}`)))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.confirmedAttachment != "00000000-0000-0000-0000-000000000017" {
		t.Fatalf("confirmed attachment = %q", fake.confirmedAttachment)
	}
}

func TestCreateIssueReactionRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
	})

	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/reactions", bytes.NewReader([]byte(`{"reaction":"thumbsup"}`)))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.issueReactionInput.ActorID == "" {
		t.Fatal("reaction input did not receive authenticated actor id")
	}
	if fake.issueReactionInput.Reaction != "thumbsup" {
		t.Fatalf("reaction = %q, want thumbsup", fake.issueReactionInput.Reaction)
	}
}

func TestCreateCommentReactionRoute(t *testing.T) {
	fake := &fakeStore{}
	handler := New(Config{
		Store:             fake,
		Logger:            slog.New(slog.NewTextHandler(ioDiscard{}, nil)),
		QueryTimeout:      time.Second,
		MaxPageSize:       100,
		DefaultPageSize:   25,
		DjangoInternalURL: "http://api:8000",
		HTTPClient:        http.DefaultClient,
	})

	request := httptest.NewRequest(http.MethodPost, "/api/v2/work-items/00000000-0000-0000-0000-000000000011/comments/00000000-0000-0000-0000-000000000013/reactions", bytes.NewReader([]byte(`{"reaction":"eyes"}`)))
	request.Header.Set("X-Api-Key", "token")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.commentReactionInput.ActorID == "" {
		t.Fatal("comment reaction input did not receive authenticated actor id")
	}
	if fake.commentReactionInput.CommentID != "00000000-0000-0000-0000-000000000013" {
		t.Fatalf("comment_id = %q", fake.commentReactionInput.CommentID)
	}
	if fake.commentReactionInput.Reaction != "eyes" {
		t.Fatalf("reaction = %q, want eyes", fake.commentReactionInput.Reaction)
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) {
	return len(p), nil
}
