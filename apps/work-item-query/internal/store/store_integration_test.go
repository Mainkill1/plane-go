package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestBoardWorkItemsIntegration(t *testing.T) {
	databaseURL := os.Getenv("PLANE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PLANE_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer s.Close()

	_, err = s.pool.Exec(ctx, `
		DROP TABLE IF EXISTS work_item_read_models;
		CREATE TABLE work_item_read_models (
			id uuid PRIMARY KEY,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			parent_id uuid NULL,
			state_id uuid NULL,
			sequence_id integer NOT NULL,
			name varchar(255) NOT NULL,
			priority varchar(30) NOT NULL,
			state_group varchar(20) NULL,
			assignee_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
			label_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
			cycle_id uuid NULL,
			module_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
			attachment_count integer NOT NULL DEFAULT 0,
			link_count integer NOT NULL DEFAULT 0,
			sub_issue_count integer NOT NULL DEFAULT 0,
			sort_order double precision NOT NULL DEFAULT 65535,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			archived_at date NULL,
			is_draft boolean NOT NULL DEFAULT false,
			deleted_at timestamptz NULL,
			version bigint NOT NULL DEFAULT 1
		);
		INSERT INTO work_item_read_models (
			id,
			workspace_id,
			project_id,
			state_id,
			sequence_id,
			name,
			priority,
			state_group,
			assignee_ids,
			sort_order,
			created_at,
			updated_at
		)
		VALUES
			(
				'00000000-0000-0000-0000-000000000011',
				'00000000-0000-0000-0000-000000000001',
				'00000000-0000-0000-0000-000000000002',
				'00000000-0000-0000-0000-000000000003',
				1,
				'first',
				'high',
				'started',
				ARRAY['00000000-0000-0000-0000-000000000005'::uuid],
				100,
				now(),
				now()
			),
			(
				'00000000-0000-0000-0000-000000000012',
				'00000000-0000-0000-0000-000000000001',
				'00000000-0000-0000-0000-000000000002',
				'00000000-0000-0000-0000-000000000004',
				2,
				'second',
				'low',
				'started',
				ARRAY[]::uuid[],
				200,
				now(),
				now()
			);
	`)
	if err != nil {
		t.Fatalf("fixture setup error = %v", err)
	}

	result, err := s.BoardWorkItems(ctx, BoardQuery{
		ListQuery: ListQuery{
			WorkspaceID: "00000000-0000-0000-0000-000000000001",
			ProjectID:   "00000000-0000-0000-0000-000000000002",
			Sort:        "sort_order",
		},
		GroupBy:       "state_group",
		SubgroupBy:    "priority",
		LimitPerGroup: 5,
	})
	if err != nil {
		t.Fatalf("BoardWorkItems() error = %v", err)
	}

	if len(result.Groups) != 2 {
		t.Fatalf("len(groups) = %d, want 2", len(result.Groups))
	}
	for _, group := range result.Groups {
		if group.Key != "started" {
			t.Fatalf("group key = %q, want started", group.Key)
		}
		if group.Count != 1 {
			t.Fatalf("group count = %d, want 1", group.Count)
		}
		if len(group.Items) != 1 {
			t.Fatalf("len(group.Items) = %d, want 1", len(group.Items))
		}
	}
}

func TestCreateUpdateDeleteWorkItemIntegration(t *testing.T) {
	databaseURL := os.Getenv("PLANE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PLANE_TEST_DATABASE_URL is not set")
	}

	originalCrawler := issueLinkMetadataCrawler
	issueLinkMetadataCrawler = func(_ context.Context, rawURL string) (string, []byte, error) {
		metadata, err := json.Marshal(map[string]any{
			"title":       "Crawled Spec",
			"url":         rawURL,
			"favicon":     "data:image/png;base64,AQID",
			"favicon_url": "http://example.com/favicon.png",
		})
		return "Crawled Spec", metadata, err
	}
	defer func() {
		issueLinkMetadataCrawler = originalCrawler
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer s.Close()

	if err := setupMutationSchema(ctx, s); err != nil {
		t.Fatalf("setupMutationSchema() error = %v", err)
	}

	descriptionBinary := base64.StdEncoding.EncodeToString([]byte{0x50, 0x4b, 0x03, 0x04, 0x01})
	item, err := s.CreateWorkItem(ctx, CreateWorkItemInput{
		WorkspaceID:       "00000000-0000-0000-0000-000000000001",
		ProjectID:         "00000000-0000-0000-0000-000000000002",
		ActorID:           "00000000-0000-0000-0000-000000000010",
		Name:              "created by go",
		DescriptionHTML:   "<p>Created <strong>description</strong></p>",
		DescriptionJSON:   []byte(`{"type":"doc","content":[{"type":"paragraph"}]}`),
		DescriptionBinary: &descriptionBinary,
		Priority:          "high",
		AssigneeIDs:       []string{"00000000-0000-0000-0000-000000000010"},
		LabelIDs:          []string{"00000000-0000-0000-0000-000000000020"},
		ModuleIDs:         []string{"00000000-0000-0000-0000-000000000040"},
	})
	if err != nil {
		t.Fatalf("CreateWorkItem() error = %v", err)
	}
	if item.SequenceID != 1 {
		t.Fatalf("sequence_id = %d, want 1", item.SequenceID)
	}
	if item.StateGroup == nil || *item.StateGroup != "started" {
		t.Fatalf("state_group = %v, want started", item.StateGroup)
	}
	if len(item.AssigneeIDs) != 1 {
		t.Fatalf("len(assignee_ids) = %d, want 1", len(item.AssigneeIDs))
	}
	var createdDescriptionHTML, createdDescriptionStripped, createdDescriptionJSON string
	var createdDescriptionBinary []byte
	if err := s.pool.QueryRow(ctx, `
		SELECT description_html, description_stripped, description_json::text, description_binary
		FROM issues
		WHERE id = $1::uuid
	`, item.ID).Scan(&createdDescriptionHTML, &createdDescriptionStripped, &createdDescriptionJSON, &createdDescriptionBinary); err != nil {
		t.Fatalf("created description query error = %v", err)
	}
	if createdDescriptionHTML != "<p>Created <strong>description</strong></p>" {
		t.Fatalf("created description_html = %q", createdDescriptionHTML)
	}
	if createdDescriptionStripped != "Created description" {
		t.Fatalf("created description_stripped = %q", createdDescriptionStripped)
	}
	if createdDescriptionJSON == "" {
		t.Fatal("created description_json was empty")
	}
	if len(createdDescriptionBinary) != 5 {
		t.Fatalf("len(created description_binary) = %d, want 5", len(createdDescriptionBinary))
	}
	var descriptionVersions int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_description_versions WHERE issue_id = $1::uuid`, item.ID).Scan(&descriptionVersions); err != nil {
		t.Fatalf("description version count error = %v", err)
	}
	if descriptionVersions != 1 {
		t.Fatalf("description versions after create = %d, want 1", descriptionVersions)
	}

	low := "low"
	updatedName := "updated by go"
	updatedDescriptionHTML := "<p>Updated <em>description</em></p>"
	updated, err := s.UpdateWorkItem(ctx, UpdateWorkItemInput{
		ID:              item.ID,
		ActorID:         "00000000-0000-0000-0000-000000000010",
		Name:            OptionalString{Set: true, Value: &updatedName},
		DescriptionHTML: OptionalString{Set: true, Value: &updatedDescriptionHTML},
		DescriptionJSON: OptionalJSON{Set: true, Value: []byte(`{"type":"doc","content":[{"type":"updated"}]}`)},
		Priority:        OptionalString{Set: true, Value: &low},
		AssigneeIDs: OptionalStringList{
			Set:    true,
			Values: []string{},
		},
	})
	if err != nil {
		t.Fatalf("UpdateWorkItem() error = %v", err)
	}
	if updated.Name != updatedName {
		t.Fatalf("updated name = %q, want %q", updated.Name, updatedName)
	}
	if updated.Priority != "low" {
		t.Fatalf("updated priority = %q, want low", updated.Priority)
	}
	if len(updated.AssigneeIDs) != 0 {
		t.Fatalf("len(updated assignees) = %d, want 0", len(updated.AssigneeIDs))
	}
	var updatedDescriptionStripped, latestVersionHTML string
	if err := s.pool.QueryRow(ctx, `
		SELECT i.description_stripped, v.description_html
		FROM issues i
		JOIN issue_description_versions v ON v.issue_id = i.id
		WHERE i.id = $1::uuid
		ORDER BY v.last_saved_at DESC
		LIMIT 1
	`, item.ID).Scan(&updatedDescriptionStripped, &latestVersionHTML); err != nil {
		t.Fatalf("updated description query error = %v", err)
	}
	if updatedDescriptionStripped != "Updated description" {
		t.Fatalf("updated description_stripped = %q", updatedDescriptionStripped)
	}
	if latestVersionHTML != updatedDescriptionHTML {
		t.Fatalf("latest version description_html = %q, want %q", latestVersionHTML, updatedDescriptionHTML)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_description_versions WHERE issue_id = $1::uuid`, item.ID).Scan(&descriptionVersions); err != nil {
		t.Fatalf("description version count after update error = %v", err)
	}
	if descriptionVersions != 1 {
		t.Fatalf("description versions after same-user update = %d, want 1", descriptionVersions)
	}

	comment, err := s.CreateComment(ctx, CreateCommentInput{
		IssueID:     item.ID,
		ActorID:     "00000000-0000-0000-0000-000000000010",
		CommentHTML: "<p>Hello from Go</p>",
		CommentJSON: []byte(`{"type":"doc","content":[]}`),
		Attachments: []string{"https://example.com/comment.png"},
	})
	if err != nil {
		t.Fatalf("CreateComment() error = %v", err)
	}
	if comment.CommentStripped != "Hello from Go" {
		t.Fatalf("comment_stripped = %q, want Hello from Go", comment.CommentStripped)
	}
	if len(comment.Attachments) != 1 {
		t.Fatalf("len(comment.Attachments) = %d, want 1", len(comment.Attachments))
	}

	comments, err := s.ListComments(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListComments() error = %v", err)
	}
	if len(comments) != 1 {
		t.Fatalf("len(comments) = %d, want 1", len(comments))
	}

	editedHTML := "<p>Edited from Go</p>"
	updatedComment, err := s.UpdateComment(ctx, UpdateCommentInput{
		ID:          comment.ID,
		IssueID:     item.ID,
		ActorID:     "00000000-0000-0000-0000-000000000010",
		CommentHTML: OptionalString{Set: true, Value: &editedHTML},
	})
	if err != nil {
		t.Fatalf("UpdateComment() error = %v", err)
	}
	if updatedComment.CommentStripped != "Edited from Go" {
		t.Fatalf("updated comment_stripped = %q, want Edited from Go", updatedComment.CommentStripped)
	}
	if updatedComment.EditedAt == nil {
		t.Fatal("updated comment did not set edited_at")
	}

	issueReaction, err := s.CreateIssueReaction(ctx, CreateIssueReactionInput{
		IssueID:  item.ID,
		ActorID:  "00000000-0000-0000-0000-000000000010",
		Reaction: "thumbsup",
	})
	if err != nil {
		t.Fatalf("CreateIssueReaction() error = %v", err)
	}
	if issueReaction.Reaction != "thumbsup" {
		t.Fatalf("issue reaction = %q, want thumbsup", issueReaction.Reaction)
	}
	issueReactions, err := s.ListIssueReactions(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListIssueReactions() error = %v", err)
	}
	if len(issueReactions) != 1 {
		t.Fatalf("len(issueReactions) = %d, want 1", len(issueReactions))
	}
	if err := s.DeleteIssueReaction(ctx, item.ID, "00000000-0000-0000-0000-000000000010", "thumbsup"); err != nil {
		t.Fatalf("DeleteIssueReaction() error = %v", err)
	}
	issueReactions, err = s.ListIssueReactions(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListIssueReactions(after delete) error = %v", err)
	}
	if len(issueReactions) != 0 {
		t.Fatalf("len(issueReactions after delete) = %d, want 0", len(issueReactions))
	}

	commentReaction, err := s.CreateCommentReaction(ctx, CreateCommentReactionInput{
		IssueID:   item.ID,
		CommentID: comment.ID,
		ActorID:   "00000000-0000-0000-0000-000000000010",
		Reaction:  "eyes",
	})
	if err != nil {
		t.Fatalf("CreateCommentReaction() error = %v", err)
	}
	if commentReaction.CommentID != comment.ID {
		t.Fatalf("comment reaction comment_id = %q, want %q", commentReaction.CommentID, comment.ID)
	}
	commentReactions, err := s.ListCommentReactions(ctx, item.ID, comment.ID)
	if err != nil {
		t.Fatalf("ListCommentReactions() error = %v", err)
	}
	if len(commentReactions) != 1 {
		t.Fatalf("len(commentReactions) = %d, want 1", len(commentReactions))
	}
	if err := s.DeleteCommentReaction(ctx, item.ID, comment.ID, "00000000-0000-0000-0000-000000000010", "eyes"); err != nil {
		t.Fatalf("DeleteCommentReaction() error = %v", err)
	}
	commentReactions, err = s.ListCommentReactions(ctx, item.ID, comment.ID)
	if err != nil {
		t.Fatalf("ListCommentReactions(after delete) error = %v", err)
	}
	if len(commentReactions) != 0 {
		t.Fatalf("len(commentReactions after delete) = %d, want 0", len(commentReactions))
	}

	if err := s.DeleteComment(ctx, item.ID, comment.ID, "00000000-0000-0000-0000-000000000010"); err != nil {
		t.Fatalf("DeleteComment() error = %v", err)
	}
	comments, err = s.ListComments(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListComments(after delete) error = %v", err)
	}
	if len(comments) != 0 {
		t.Fatalf("len(comments after delete) = %d, want 0", len(comments))
	}

	linkTitle := "Spec"
	link, err := s.CreateLink(ctx, CreateLinkInput{
		IssueID:  item.ID,
		ActorID:  "00000000-0000-0000-0000-000000000010",
		Title:    &linkTitle,
		URL:      "example.com/spec",
		Metadata: []byte(`{"source":"test"}`),
	})
	if err != nil {
		t.Fatalf("CreateLink() error = %v", err)
	}
	if link.URL != "http://example.com/spec" {
		t.Fatalf("link URL = %q, want http://example.com/spec", link.URL)
	}
	linkedItem, err := s.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem(after link) error = %v", err)
	}
	if linkedItem.LinkCount != 1 {
		t.Fatalf("link_count after create = %d, want 1", linkedItem.LinkCount)
	}

	titleLink, err := s.CreateLink(ctx, CreateLinkInput{
		IssueID:  item.ID,
		ActorID:  "00000000-0000-0000-0000-000000000010",
		URL:      "example.com/crawled",
		Metadata: []byte(`{"source":"test"}`),
	})
	if err != nil {
		t.Fatalf("CreateLink(title crawl target) error = %v", err)
	}
	linkedItem, err = s.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem(after title link) error = %v", err)
	}
	if linkedItem.LinkCount != 2 {
		t.Fatalf("link_count after title link create = %d, want 2", linkedItem.LinkCount)
	}

	updatedURL := "https://example.com/spec-v2"
	updatedLink, err := s.UpdateLink(ctx, UpdateLinkInput{
		ID:      link.ID,
		IssueID: item.ID,
		ActorID: "00000000-0000-0000-0000-000000000010",
		URL:     OptionalString{Set: true, Value: &updatedURL},
	})
	if err != nil {
		t.Fatalf("UpdateLink() error = %v", err)
	}
	if updatedLink.URL != updatedURL {
		t.Fatalf("updated link URL = %q, want %q", updatedLink.URL, updatedURL)
	}

	if err := s.DeleteLink(ctx, item.ID, link.ID, "00000000-0000-0000-0000-000000000010"); err != nil {
		t.Fatalf("DeleteLink() error = %v", err)
	}
	linkedItem, err = s.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem(after link delete) error = %v", err)
	}
	if linkedItem.LinkCount != 1 {
		t.Fatalf("link_count after delete = %d, want 1", linkedItem.LinkCount)
	}
	links, err := s.ListLinks(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListLinks() error = %v", err)
	}
	if len(links) != 1 {
		t.Fatalf("len(links after delete) = %d, want 1", len(links))
	}
	if links[0].ID != titleLink.ID {
		t.Fatalf("remaining link id = %q, want %q", links[0].ID, titleLink.ID)
	}

	if err := s.DeleteWorkItem(ctx, item.ID, "00000000-0000-0000-0000-000000000010"); err != nil {
		t.Fatalf("DeleteWorkItem() error = %v", err)
	}
	deleted, err := s.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem(deleted) error = %v", err)
	}
	if deleted.DeletedAt == nil {
		t.Fatal("deleted work item projection did not get deleted_at")
	}

	rows, err := s.pool.Query(ctx, `
		SELECT event_type
		FROM work_item_mutation_events
		WHERE issue_id = $1::uuid
		ORDER BY created_at, event_type
	`, item.ID)
	if err != nil {
		t.Fatalf("event query error = %v", err)
	}
	defer rows.Close()

	events := []string{}
	for rows.Next() {
		var eventType string
		if err := rows.Scan(&eventType); err != nil {
			t.Fatalf("event scan error = %v", err)
		}
		events = append(events, eventType)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("event rows error = %v", err)
	}
	eventCounts := map[string]int{}
	for _, event := range events {
		eventCounts[event]++
	}
	wantEventCounts := map[string]int{
		"comment.created":          1,
		"comment.deleted":          1,
		"comment.updated":          1,
		"comment_reaction.created": 1,
		"comment_reaction.deleted": 1,
		"issue.created":            1,
		"issue.deleted":            1,
		"issue.updated":            1,
		"issue_reaction.created":   1,
		"issue_reaction.deleted":   1,
		"link.created":             2,
		"link.deleted":             1,
		"link.metadata_requested":  3,
		"link.updated":             1,
	}
	if len(events) != 17 {
		t.Fatalf("events = %#v, want 17 events", events)
	}
	for eventType, wantCount := range wantEventCounts {
		if eventCounts[eventType] != wantCount {
			t.Fatalf("eventCounts[%s] = %d, want %d; events = %#v", eventType, eventCounts[eventType], wantCount, events)
		}
	}

	processed, err := s.DispatchMutationEvents(ctx, 40)
	if err != nil {
		t.Fatalf("DispatchMutationEvents() error = %v", err)
	}
	if processed != 27 {
		t.Fatalf("processed = %d, want 27", processed)
	}

	var processedEvents, notificationEvents, activities, commentActivities, reactionActivities int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM work_item_mutation_events WHERE issue_id = $1::uuid AND processed_at IS NOT NULL`, item.ID).Scan(&processedEvents); err != nil {
		t.Fatalf("processed event count error = %v", err)
	}
	if processedEvents != 27 {
		t.Fatalf("processed events = %d, want 27", processedEvents)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM work_item_mutation_events WHERE issue_id = $1::uuid AND event_type = 'notification.delivery_requested' AND processed_at IS NOT NULL`, item.ID).Scan(&notificationEvents); err != nil {
		t.Fatalf("processed notification event count error = %v", err)
	}
	if notificationEvents != 10 {
		t.Fatalf("notification events = %d, want 10", notificationEvents)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_activities WHERE issue_id = $1::uuid`, item.ID).Scan(&activities); err != nil {
		t.Fatalf("activity count error = %v", err)
	}
	if activities != 14 {
		t.Fatalf("activities = %d, want 14", activities)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_activities WHERE issue_comment_id = $1::uuid`, comment.ID).Scan(&commentActivities); err != nil {
		t.Fatalf("comment activity count error = %v", err)
	}
	if commentActivities != 5 {
		t.Fatalf("comment activities = %d, want 5", commentActivities)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_activities WHERE issue_id = $1::uuid AND field = 'reaction'`, item.ID).Scan(&reactionActivities); err != nil {
		t.Fatalf("reaction activity count error = %v", err)
	}
	if reactionActivities != 4 {
		t.Fatalf("reaction activities = %d, want 4", reactionActivities)
	}

	var crawledTitle string
	var crawledMetadata []byte
	if err := s.pool.QueryRow(ctx, `
		SELECT title, metadata::text
		FROM issue_links
		WHERE id = $1::uuid
	`, titleLink.ID).Scan(&crawledTitle, &crawledMetadata); err != nil {
		t.Fatalf("crawled link query error = %v", err)
	}
	if crawledTitle != "Crawled Spec" {
		t.Fatalf("crawled title = %q, want Crawled Spec", crawledTitle)
	}
	var crawled map[string]any
	if err := json.Unmarshal(crawledMetadata, &crawled); err != nil {
		t.Fatalf("crawled metadata JSON error = %v", err)
	}
	if crawled["title"] != "Crawled Spec" || crawled["source"] != "test" || crawled["favicon"] != "data:image/png;base64,AQID" || crawled["favicon_url"] != "http://example.com/favicon.png" {
		t.Fatalf("crawled metadata = %#v, want merged title and source", crawled)
	}
}

func TestDispatchMutationEventRetriesMetadataFailure(t *testing.T) {
	databaseURL := os.Getenv("PLANE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PLANE_TEST_DATABASE_URL is not set")
	}

	failCrawler := true
	originalCrawler := issueLinkMetadataCrawler
	issueLinkMetadataCrawler = func(_ context.Context, rawURL string) (string, []byte, error) {
		if failCrawler {
			return "", nil, errors.New("temporary metadata failure")
		}
		metadata, err := json.Marshal(map[string]any{
			"title":       "Retried Spec",
			"url":         rawURL,
			"favicon":     "data:image/png;base64,AQID",
			"favicon_url": "http://example.com/retried.png",
		})
		return "Retried Spec", metadata, err
	}
	defer func() {
		issueLinkMetadataCrawler = originalCrawler
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer s.Close()

	if err := setupMutationSchema(ctx, s); err != nil {
		t.Fatalf("setupMutationSchema() error = %v", err)
	}

	item, err := s.CreateWorkItem(ctx, CreateWorkItemInput{
		WorkspaceID: "00000000-0000-0000-0000-000000000001",
		ProjectID:   "00000000-0000-0000-0000-000000000002",
		ActorID:     "00000000-0000-0000-0000-000000000010",
		Name:        "retry target",
		Priority:    "high",
	})
	if err != nil {
		t.Fatalf("CreateWorkItem() error = %v", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM work_item_mutation_events`); err != nil {
		t.Fatalf("clear events error = %v", err)
	}

	link, err := s.CreateLink(ctx, CreateLinkInput{
		IssueID: item.ID,
		ActorID: "00000000-0000-0000-0000-000000000010",
		URL:     "example.com/retry",
	})
	if err != nil {
		t.Fatalf("CreateLink() error = %v", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM work_item_mutation_events WHERE event_type <> 'link.metadata_requested'`); err != nil {
		t.Fatalf("trim events error = %v", err)
	}

	processed, err := s.DispatchMutationEvents(ctx, 10)
	if err != nil {
		t.Fatalf("DispatchMutationEvents(first) error = %v", err)
	}
	if processed != 0 {
		t.Fatalf("processed after failed metadata = %d, want 0", processed)
	}

	var attemptCount int
	var lastError string
	var pending, delayed bool
	if err := s.pool.QueryRow(ctx, `
		SELECT attempt_count, last_error, processed_at IS NULL, available_at > now()
		FROM work_item_mutation_events
		WHERE event_type = 'link.metadata_requested'
	`).Scan(&attemptCount, &lastError, &pending, &delayed); err != nil {
		t.Fatalf("retry event query error = %v", err)
	}
	if attemptCount != 1 || !pending || !delayed || !strings.Contains(lastError, "temporary metadata failure") {
		t.Fatalf("retry state attempt=%d pending=%t delayed=%t last_error=%q", attemptCount, pending, delayed, lastError)
	}
	var activities int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_activities`).Scan(&activities); err != nil {
		t.Fatalf("activity count error = %v", err)
	}
	if activities != 0 {
		t.Fatalf("activities after metadata retry failure = %d, want 0", activities)
	}

	failCrawler = false
	if _, err := s.pool.Exec(ctx, `
		UPDATE work_item_mutation_events
		SET available_at = now()
		WHERE event_type = 'link.metadata_requested'
	`); err != nil {
		t.Fatalf("make retry available error = %v", err)
	}
	processed, err = s.DispatchMutationEvents(ctx, 10)
	if err != nil {
		t.Fatalf("DispatchMutationEvents(retry) error = %v", err)
	}
	if processed != 1 {
		t.Fatalf("processed after retry = %d, want 1", processed)
	}

	var processedNow, lastErrorCleared bool
	if err := s.pool.QueryRow(ctx, `
		SELECT processed_at IS NOT NULL, last_error IS NULL, attempt_count
		FROM work_item_mutation_events
		WHERE event_type = 'link.metadata_requested'
	`).Scan(&processedNow, &lastErrorCleared, &attemptCount); err != nil {
		t.Fatalf("processed retry event query error = %v", err)
	}
	if !processedNow || !lastErrorCleared || attemptCount != 2 {
		t.Fatalf("processed retry state processed=%t lastErrorCleared=%t attempt=%d", processedNow, lastErrorCleared, attemptCount)
	}

	var crawledTitle string
	var crawledMetadata []byte
	if err := s.pool.QueryRow(ctx, `
		SELECT title, metadata::text
		FROM issue_links
		WHERE id = $1::uuid
	`, link.ID).Scan(&crawledTitle, &crawledMetadata); err != nil {
		t.Fatalf("crawled link query error = %v", err)
	}
	if crawledTitle != "Retried Spec" {
		t.Fatalf("crawled title after retry = %q, want Retried Spec", crawledTitle)
	}
	var crawled map[string]any
	if err := json.Unmarshal(crawledMetadata, &crawled); err != nil {
		t.Fatalf("crawled metadata JSON error = %v", err)
	}
	if crawled["title"] != "Retried Spec" || crawled["favicon_url"] != "http://example.com/retried.png" {
		t.Fatalf("crawled metadata after retry = %#v", crawled)
	}
}

func TestDispatchNotificationDeliveryForWorkItemActivity(t *testing.T) {
	databaseURL := os.Getenv("PLANE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PLANE_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer s.Close()

	if err := setupMutationSchema(ctx, s); err != nil {
		t.Fatalf("setupMutationSchema() error = %v", err)
	}

	const assigneeID = "00000000-0000-0000-0000-000000000011"
	const subscriberID = "00000000-0000-0000-0000-000000000012"
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO project_members VALUES
			('00000000-0000-0000-0000-000000000002'::uuid, $1::uuid, 15, true, NULL),
			('00000000-0000-0000-0000-000000000002'::uuid, $2::uuid, 15, true, NULL)
	`, assigneeID, subscriberID); err != nil {
		t.Fatalf("seed notification project members error = %v", err)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO user_notification_preferences (
			id, user_id, property_change, state_change, comment, mention, issue_completed
		)
		VALUES
			('00000000-0000-0000-0000-000000000071'::uuid, $1::uuid, false, false, false, false, false),
			('00000000-0000-0000-0000-000000000072'::uuid, $2::uuid, true, true, true, true, true);
	`, assigneeID, subscriberID); err != nil {
		t.Fatalf("seed notification preferences error = %v", err)
	}

	item, err := s.CreateWorkItem(ctx, CreateWorkItemInput{
		WorkspaceID: "00000000-0000-0000-0000-000000000001",
		ProjectID:   "00000000-0000-0000-0000-000000000002",
		ActorID:     "00000000-0000-0000-0000-000000000010",
		Name:        "notify target",
		Priority:    "high",
		AssigneeIDs: []string{assigneeID},
	})
	if err != nil {
		t.Fatalf("CreateWorkItem() error = %v", err)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO issue_subscribers (
			id, created_at, updated_at, workspace_id, project_id, issue_id, subscriber_id
		)
		VALUES
			('00000000-0000-0000-0000-000000000073'::uuid, now(), now(), '00000000-0000-0000-0000-000000000001'::uuid, '00000000-0000-0000-0000-000000000002'::uuid, $1::uuid, $2::uuid),
			('00000000-0000-0000-0000-000000000074'::uuid, now(), now(), '00000000-0000-0000-0000-000000000001'::uuid, '00000000-0000-0000-0000-000000000002'::uuid, $1::uuid, $3::uuid)
	`, item.ID, assigneeID, subscriberID); err != nil {
		t.Fatalf("seed issue subscribers error = %v", err)
	}

	processed, err := s.DispatchMutationEvents(ctx, 10)
	if err != nil {
		t.Fatalf("DispatchMutationEvents() error = %v", err)
	}
	if processed != 2 {
		t.Fatalf("processed = %d, want 2", processed)
	}

	var notificationEvents, notifications, emailLogs, actorSubscriptions int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM work_item_mutation_events WHERE event_type = 'notification.delivery_requested' AND processed_at IS NOT NULL`).Scan(&notificationEvents); err != nil {
		t.Fatalf("notification event count error = %v", err)
	}
	if notificationEvents != 1 {
		t.Fatalf("notificationEvents = %d, want 1", notificationEvents)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE entity_identifier = $1::uuid`, item.ID).Scan(&notifications); err != nil {
		t.Fatalf("notification count error = %v", err)
	}
	if notifications != 2 {
		t.Fatalf("notifications = %d, want 2", notifications)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM email_notification_logs WHERE entity_identifier = $1::uuid`, item.ID).Scan(&emailLogs); err != nil {
		t.Fatalf("email log count error = %v", err)
	}
	if emailLogs != 1 {
		t.Fatalf("emailLogs = %d, want 1", emailLogs)
	}
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM issue_subscribers
		WHERE issue_id = $1::uuid
			AND subscriber_id = '00000000-0000-0000-0000-000000000010'::uuid
			AND deleted_at IS NULL
	`, item.ID).Scan(&actorSubscriptions); err != nil {
		t.Fatalf("actor subscriber count error = %v", err)
	}
	if actorSubscriptions != 1 {
		t.Fatalf("actorSubscriptions = %d, want 1", actorSubscriptions)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT receiver_id::text, sender, title, data::text
		FROM notifications
		WHERE entity_identifier = $1::uuid
		ORDER BY receiver_id
	`, item.ID)
	if err != nil {
		t.Fatalf("notification rows error = %v", err)
	}
	defer rows.Close()
	senders := map[string]string{}
	for rows.Next() {
		var receiver, sender, title, dataText string
		if err := rows.Scan(&receiver, &sender, &title, &dataText); err != nil {
			t.Fatalf("notification scan error = %v", err)
		}
		if title != "created the issue" || !strings.Contains(dataText, "notify target") || !strings.Contains(dataText, "FAST") {
			t.Fatalf("notification row receiver=%s title=%q data=%s", receiver, title, dataText)
		}
		senders[receiver] = sender
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("notification rows iteration error = %v", err)
	}
	if senders[assigneeID] != "in_app:issue_activities:assigned" {
		t.Fatalf("assignee sender = %q", senders[assigneeID])
	}
	if senders[subscriberID] != "in_app:issue_activities:subscribed" {
		t.Fatalf("subscriber sender = %q", senders[subscriberID])
	}

	var emailReceiver, emailData string
	if err := s.pool.QueryRow(ctx, `
		SELECT receiver_id::text, data::text
		FROM email_notification_logs
		WHERE entity_identifier = $1::uuid
	`, item.ID).Scan(&emailReceiver, &emailData); err != nil {
		t.Fatalf("email log query error = %v", err)
	}
	if emailReceiver != subscriberID || !strings.Contains(emailData, "workspace_slug") || !strings.Contains(emailData, "activity_time") {
		t.Fatalf("email log receiver=%q data=%s", emailReceiver, emailData)
	}
}

func TestWorkItemAttachmentLifecycleIntegration(t *testing.T) {
	databaseURL := os.Getenv("PLANE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PLANE_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer s.Close()

	if err := setupMutationSchema(ctx, s); err != nil {
		t.Fatalf("setupMutationSchema() error = %v", err)
	}

	item, err := s.CreateWorkItem(ctx, CreateWorkItemInput{
		WorkspaceID: "00000000-0000-0000-0000-000000000001",
		ProjectID:   "00000000-0000-0000-0000-000000000002",
		ActorID:     "00000000-0000-0000-0000-000000000010",
		Name:        "attachment target",
		Priority:    "high",
	})
	if err != nil {
		t.Fatalf("CreateWorkItem() error = %v", err)
	}

	externalID := "asset-1"
	externalSource := "importer"
	attachment, err := s.CreateAttachment(ctx, CreateAttachmentInput{
		IssueID:        item.ID,
		ActorID:        "00000000-0000-0000-0000-000000000010",
		Name:           "spec.pdf",
		ContentType:    "application/pdf",
		Size:           1234,
		AssetKey:       "00000000-0000-0000-0000-000000000001/spec.pdf",
		ExternalID:     &externalID,
		ExternalSource: &externalSource,
	})
	if err != nil {
		t.Fatalf("CreateAttachment() error = %v", err)
	}
	if attachment.IsUploaded {
		t.Fatal("new attachment should not be uploaded")
	}
	if attachment.AssetURL == "" || !strings.Contains(attachment.AssetURL, "/attachments/"+attachment.ID+"/") {
		t.Fatalf("asset_url = %q", attachment.AssetURL)
	}
	attachments, err := s.ListAttachments(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListAttachments(before upload) error = %v", err)
	}
	if len(attachments) != 0 {
		t.Fatalf("attachments before upload = %d, want 0", len(attachments))
	}
	updatedItem, err := s.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem(before upload) error = %v", err)
	}
	if updatedItem.AttachmentCount != 0 {
		t.Fatalf("attachment_count before upload = %d, want 0", updatedItem.AttachmentCount)
	}

	uploaded, err := s.ConfirmAttachmentUploaded(ctx, item.ID, attachment.ID, "00000000-0000-0000-0000-000000000010")
	if err != nil {
		t.Fatalf("ConfirmAttachmentUploaded() error = %v", err)
	}
	if !uploaded.IsUploaded {
		t.Fatal("uploaded attachment did not get is_uploaded")
	}
	attachments, err = s.ListAttachments(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListAttachments(after upload) error = %v", err)
	}
	if len(attachments) != 1 || attachments[0].ID != attachment.ID {
		t.Fatalf("attachments after upload = %#v", attachments)
	}
	updatedItem, err = s.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem(after upload) error = %v", err)
	}
	if updatedItem.AttachmentCount != 1 {
		t.Fatalf("attachment_count after upload = %d, want 1", updatedItem.AttachmentCount)
	}

	processed, err := s.DispatchMutationEvents(ctx, 10)
	if err != nil {
		t.Fatalf("DispatchMutationEvents(upload) error = %v", err)
	}
	if processed != 4 {
		t.Fatalf("processed after upload = %d, want 4", processed)
	}
	var attachmentActivities int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_activities WHERE issue_id = $1::uuid AND field = 'attachment' AND verb = 'created'`, item.ID).Scan(&attachmentActivities); err != nil {
		t.Fatalf("attachment activity count error = %v", err)
	}
	if attachmentActivities != 1 {
		t.Fatalf("attachmentActivities = %d, want 1", attachmentActivities)
	}

	if err := s.DeleteAttachment(ctx, item.ID, attachment.ID, "00000000-0000-0000-0000-000000000010"); err != nil {
		t.Fatalf("DeleteAttachment() error = %v", err)
	}
	attachments, err = s.ListAttachments(ctx, item.ID)
	if err != nil {
		t.Fatalf("ListAttachments(after delete) error = %v", err)
	}
	if len(attachments) != 0 {
		t.Fatalf("attachments after delete = %d, want 0", len(attachments))
	}
	updatedItem, err = s.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetWorkItem(after delete) error = %v", err)
	}
	if updatedItem.AttachmentCount != 0 {
		t.Fatalf("attachment_count after delete = %d, want 0", updatedItem.AttachmentCount)
	}
	processed, err = s.DispatchMutationEvents(ctx, 10)
	if err != nil {
		t.Fatalf("DispatchMutationEvents(delete) error = %v", err)
	}
	if processed != 2 {
		t.Fatalf("processed after delete = %d, want 2", processed)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issue_activities WHERE issue_id = $1::uuid AND field = 'attachment' AND verb = 'deleted'`, item.ID).Scan(&attachmentActivities); err != nil {
		t.Fatalf("attachment delete activity count error = %v", err)
	}
	if attachmentActivities != 1 {
		t.Fatalf("deleted attachmentActivities = %d, want 1", attachmentActivities)
	}
}

func TestDispatchWebhookDeliveryForWorkItemActivity(t *testing.T) {
	databaseURL := os.Getenv("PLANE_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PLANE_TEST_DATABASE_URL is not set")
	}

	type capturedWebhook struct {
		body      []byte
		signature string
		event     string
	}
	requests := make(chan capturedWebhook, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- capturedWebhook{
			body:      body,
			signature: r.Header.Get("X-Plane-Signature"),
			event:     r.Header.Get("X-Plane-Event"),
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("accepted"))
	}))
	defer server.Close()

	originalClient := webhookHTTPClient
	webhookHTTPClient = server.Client()
	defer func() {
		webhookHTTPClient = originalClient
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer s.Close()

	if err := setupMutationSchema(ctx, s); err != nil {
		t.Fatalf("setupMutationSchema() error = %v", err)
	}

	const webhookID = "00000000-0000-0000-0000-000000000060"
	const webhookSecret = "test-secret"
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO webhooks (
			id,
			workspace_id,
			url,
			is_active,
			secret_key,
			issue
		)
		VALUES ($1::uuid, '00000000-0000-0000-0000-000000000001'::uuid, $2, true, $3, true)
	`, webhookID, server.URL, webhookSecret); err != nil {
		t.Fatalf("insert webhook error = %v", err)
	}

	item, err := s.CreateWorkItem(ctx, CreateWorkItemInput{
		WorkspaceID: "00000000-0000-0000-0000-000000000001",
		ProjectID:   "00000000-0000-0000-0000-000000000002",
		ActorID:     "00000000-0000-0000-0000-000000000010",
		Name:        "webhook target",
		Priority:    "high",
	})
	if err != nil {
		t.Fatalf("CreateWorkItem() error = %v", err)
	}

	processed, err := s.DispatchMutationEvents(ctx, 10)
	if err != nil {
		t.Fatalf("DispatchMutationEvents() error = %v", err)
	}
	if processed != 3 {
		t.Fatalf("processed = %d, want 3", processed)
	}

	var captured capturedWebhook
	select {
	case captured = <-requests:
	case <-ctx.Done():
		t.Fatal("timed out waiting for webhook request")
	}
	if captured.event != "issue" {
		t.Fatalf("X-Plane-Event = %q, want issue", captured.event)
	}
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	_, _ = mac.Write(captured.body)
	if wantSignature := hex.EncodeToString(mac.Sum(nil)); captured.signature != wantSignature {
		t.Fatalf("signature = %q, want %q", captured.signature, wantSignature)
	}

	var payload map[string]any
	if err := json.Unmarshal(captured.body, &payload); err != nil {
		t.Fatalf("webhook payload JSON error = %v", err)
	}
	if payload["event"] != "issue" || payload["action"] != "created" || payload["webhook_id"] != webhookID {
		t.Fatalf("webhook payload = %#v", payload)
	}
	data, ok := payload["data"].(map[string]any)
	if !ok || data["id"] != item.ID || data["name"] != "webhook target" {
		t.Fatalf("webhook data = %#v", payload["data"])
	}

	var deliveryEvents, logs int
	var responseStatus, requestBody string
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM work_item_mutation_events WHERE event_type = 'webhook.delivery_requested' AND processed_at IS NOT NULL`).Scan(&deliveryEvents); err != nil {
		t.Fatalf("webhook delivery event count error = %v", err)
	}
	if deliveryEvents != 1 {
		t.Fatalf("deliveryEvents = %d, want 1", deliveryEvents)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*), max(response_status), max(request_body) FROM webhook_logs`).Scan(&logs, &responseStatus, &requestBody); err != nil {
		t.Fatalf("webhook log query error = %v", err)
	}
	if logs != 1 || responseStatus != "202" || !strings.Contains(requestBody, "webhook target") {
		t.Fatalf("webhook log logs=%d responseStatus=%q requestBody=%q", logs, responseStatus, requestBody)
	}
}

func setupMutationSchema(ctx context.Context, s *Store) error {
	_, err := s.pool.Exec(ctx, `
		DROP TABLE IF EXISTS module_issues;
		DROP TABLE IF EXISTS cycle_issues;
		DROP TABLE IF EXISTS issue_labels;
		DROP TABLE IF EXISTS issue_assignees;
		DROP TABLE IF EXISTS issue_subscribers;
		DROP TABLE IF EXISTS issue_sequences;
		DROP TABLE IF EXISTS issue_activities;
		DROP TABLE IF EXISTS file_assets;
		DROP TABLE IF EXISTS email_notification_logs;
		DROP TABLE IF EXISTS notifications;
		DROP TABLE IF EXISTS user_notification_preferences;
		DROP TABLE IF EXISTS webhook_logs;
		DROP TABLE IF EXISTS webhooks;
		DROP TABLE IF EXISTS issue_comments;
		DROP TABLE IF EXISTS comment_reactions;
		DROP TABLE IF EXISTS issue_reactions;
		DROP TABLE IF EXISTS issue_links;
		DROP TABLE IF EXISTS issue_description_versions;
		DROP TABLE IF EXISTS descriptions;
		DROP TABLE IF EXISTS work_item_mutation_events;
		DROP TABLE IF EXISTS work_item_read_models;
		DROP TABLE IF EXISTS issues;
		DROP TABLE IF EXISTS modules;
		DROP TABLE IF EXISTS cycles;
		DROP TABLE IF EXISTS labels;
		DROP TABLE IF EXISTS project_members;
		DROP TABLE IF EXISTS states;
		DROP TABLE IF EXISTS projects;
		DROP TABLE IF EXISTS workspaces;

		CREATE TABLE workspaces (
			id uuid PRIMARY KEY,
			name varchar(80) NOT NULL DEFAULT 'Workspace',
			slug varchar(48) NOT NULL DEFAULT 'workspace'
		);
		CREATE TABLE webhooks (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now(),
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			url text NOT NULL,
			is_active boolean NOT NULL DEFAULT true,
			secret_key varchar(255) NOT NULL DEFAULT '',
			project boolean NOT NULL DEFAULT false,
			issue boolean NOT NULL DEFAULT false,
			module boolean NOT NULL DEFAULT false,
			cycle boolean NOT NULL DEFAULT false,
			issue_comment boolean NOT NULL DEFAULT false,
			is_internal boolean NOT NULL DEFAULT false,
			version varchar(50) NOT NULL DEFAULT 'v1'
		);
		CREATE TABLE webhook_logs (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now(),
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			webhook uuid NOT NULL,
			event_type varchar(255) NULL,
			request_method varchar(10) NULL,
			request_headers text NULL,
			request_body text NULL,
			response_status text NULL,
			response_headers text NULL,
			response_body text NULL,
			retry_count integer NOT NULL DEFAULT 0
		);
		CREATE TABLE projects (
			id uuid PRIMARY KEY,
			workspace_id uuid NOT NULL,
			name varchar(255) NOT NULL DEFAULT 'Project',
			identifier varchar(12) NOT NULL DEFAULT 'PRJ',
			default_assignee_id uuid NULL,
			deleted_at timestamptz NULL,
			archived_at timestamptz NULL
		);
		CREATE TABLE states (
			id uuid PRIMARY KEY,
			project_id uuid NOT NULL,
			name varchar(255) NOT NULL DEFAULT 'Started',
			"group" varchar(20) NOT NULL,
			"default" boolean NOT NULL DEFAULT false,
			sequence double precision NOT NULL DEFAULT 65535,
			created_at timestamptz NOT NULL DEFAULT now(),
			is_triage boolean NOT NULL DEFAULT false,
			deleted_at timestamptz NULL
		);
		CREATE TABLE project_members (
			project_id uuid NOT NULL,
			member_id uuid NOT NULL,
			role integer NOT NULL,
			is_active boolean NOT NULL,
			deleted_at timestamptz NULL
		);
		CREATE TABLE user_notification_preferences (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now(),
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			user_id uuid NOT NULL,
			workspace_id uuid NULL,
			project_id uuid NULL,
			property_change boolean NOT NULL DEFAULT true,
			state_change boolean NOT NULL DEFAULT true,
			comment boolean NOT NULL DEFAULT true,
			mention boolean NOT NULL DEFAULT true,
			issue_completed boolean NOT NULL DEFAULT true
		);
		CREATE TABLE notifications (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now(),
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NULL,
			data jsonb NULL,
			entity_identifier uuid NULL,
			entity_name varchar(255) NOT NULL,
			title text NOT NULL,
			message jsonb NULL,
			message_html text NOT NULL DEFAULT '<p></p>',
			message_stripped text NULL,
			sender varchar(255) NOT NULL,
			triggered_by_id uuid NULL,
			receiver_id uuid NOT NULL,
			read_at timestamptz NULL,
			snoozed_till timestamptz NULL,
			archived_at timestamptz NULL
		);
		CREATE TABLE email_notification_logs (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL DEFAULT now(),
			updated_at timestamptz NOT NULL DEFAULT now(),
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			receiver_id uuid NOT NULL,
			triggered_by_id uuid NOT NULL,
			entity_identifier uuid NULL,
			entity_name varchar(255) NOT NULL,
			data jsonb NULL,
			processed_at timestamptz NULL,
			sent_at timestamptz NULL,
			entity varchar(200) NOT NULL,
			old_value varchar(300) NULL,
			new_value varchar(300) NULL
		);
		CREATE TABLE labels (id uuid PRIMARY KEY, project_id uuid NOT NULL, deleted_at timestamptz NULL);
		CREATE TABLE cycles (id uuid PRIMARY KEY, project_id uuid NOT NULL, deleted_at timestamptz NULL, archived_at timestamptz NULL);
		CREATE TABLE modules (id uuid PRIMARY KEY, project_id uuid NOT NULL, deleted_at timestamptz NULL, archived_at timestamptz NULL);
		CREATE TABLE issues (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			parent_id uuid NULL,
			state_id uuid NULL,
			name varchar(255) NOT NULL,
			description_json jsonb NOT NULL DEFAULT '{}'::jsonb,
			description_html text NOT NULL DEFAULT '<p></p>',
			description_stripped text NULL,
			description_binary bytea NULL,
			priority varchar(30) NOT NULL,
			start_date date NULL,
			target_date date NULL,
			sequence_id integer NOT NULL,
			sort_order double precision NOT NULL,
			completed_at timestamptz NULL,
			archived_at date NULL,
			is_draft boolean NOT NULL DEFAULT false,
			deleted_at timestamptz NULL
		);
		CREATE TABLE issue_description_versions (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			owned_by_id uuid NOT NULL,
			description_json jsonb NOT NULL DEFAULT '{}'::jsonb,
			description_html text NOT NULL DEFAULT '<p></p>',
			description_binary bytea NULL,
			description_stripped text NULL,
			last_saved_at timestamptz NOT NULL DEFAULT now()
		);
		CREATE TABLE descriptions (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NULL,
			description_json jsonb NOT NULL DEFAULT '{}'::jsonb,
			description_html text NOT NULL DEFAULT '<p></p>',
			description_binary bytea NULL,
			description_stripped text NULL
		);
		CREATE TABLE issue_comments (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			actor_id uuid NULL,
			description_id uuid NULL,
			parent_id uuid NULL,
			comment_stripped text NOT NULL DEFAULT '',
			comment_json jsonb NOT NULL DEFAULT '{}'::jsonb,
			comment_html text NOT NULL DEFAULT '<p></p>',
			attachments varchar[] NOT NULL DEFAULT ARRAY[]::varchar[],
			access varchar(100) NOT NULL DEFAULT 'INTERNAL',
			external_source varchar(255) NULL,
			external_id varchar(255) NULL,
			edited_at timestamptz NULL
		);
		CREATE TABLE issue_reactions (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			actor_id uuid NOT NULL,
			reaction text NOT NULL
		);
		CREATE TABLE comment_reactions (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			comment_id uuid NOT NULL,
			actor_id uuid NOT NULL,
			reaction text NOT NULL
		);
		CREATE TABLE issue_links (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			title varchar(255) NULL,
			url text NOT NULL,
			metadata jsonb NOT NULL DEFAULT '{}'::jsonb
		);
		CREATE TABLE file_assets (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			deleted_at timestamptz NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			user_id uuid NULL,
			workspace_id uuid NULL,
			draft_issue_id uuid NULL,
			project_id uuid NULL,
			issue_id uuid NULL,
			comment_id uuid NULL,
			page_id uuid NULL,
			attributes jsonb NOT NULL DEFAULT '{}'::jsonb,
			asset varchar(800) NOT NULL,
			entity_type varchar(255) NULL,
			entity_identifier varchar(255) NULL,
			is_deleted boolean NOT NULL DEFAULT false,
			is_archived boolean NOT NULL DEFAULT false,
			external_id varchar(255) NULL,
			external_source varchar(255) NULL,
			size double precision NOT NULL DEFAULT 0,
			is_uploaded boolean NOT NULL DEFAULT false,
			storage_metadata jsonb NULL DEFAULT '{}'::jsonb
		);
		CREATE TABLE issue_sequences (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NULL,
			sequence integer NOT NULL,
			deleted boolean NOT NULL DEFAULT false
		);
		CREATE TABLE issue_activities (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NULL,
			actor_id uuid NULL,
			verb varchar(255) NOT NULL DEFAULT 'created',
			field varchar(255) NULL,
			old_value text NULL,
			new_value text NULL,
			comment text NOT NULL DEFAULT '',
			attachments varchar[] NOT NULL DEFAULT ARRAY[]::varchar[],
			issue_comment_id uuid NULL,
			old_identifier uuid NULL,
			new_identifier uuid NULL,
			epoch double precision NULL,
			deleted_at timestamptz NULL
		);
		CREATE TABLE issue_assignees (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			assignee_id uuid NOT NULL,
			deleted_at timestamptz NULL
		);
		CREATE TABLE issue_subscribers (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			subscriber_id uuid NOT NULL,
			deleted_at timestamptz NULL
		);
		CREATE UNIQUE INDEX issue_subscriber_unique_issue_subscriber_when_deleted_at_null
			ON issue_subscribers(issue_id, subscriber_id)
			WHERE deleted_at IS NULL;
		CREATE TABLE issue_labels (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			label_id uuid NOT NULL,
			deleted_at timestamptz NULL
		);
		CREATE TABLE cycle_issues (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			cycle_id uuid NOT NULL,
			deleted_at timestamptz NULL
		);
		CREATE TABLE module_issues (
			id uuid PRIMARY KEY,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			created_by_id uuid NULL,
			updated_by_id uuid NULL,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			module_id uuid NOT NULL,
			deleted_at timestamptz NULL
		);
		CREATE TABLE work_item_read_models (
			id uuid PRIMARY KEY,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			parent_id uuid NULL,
			state_id uuid NULL,
			sequence_id integer NOT NULL,
			name varchar(255) NOT NULL,
			priority varchar(30) NOT NULL,
			state_group varchar(20) NULL,
			assignee_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
			label_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
			cycle_id uuid NULL,
			module_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
			attachment_count integer NOT NULL DEFAULT 0,
			link_count integer NOT NULL DEFAULT 0,
			sub_issue_count integer NOT NULL DEFAULT 0,
			sort_order double precision NOT NULL DEFAULT 65535,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL,
			archived_at date NULL,
			is_draft boolean NOT NULL DEFAULT false,
			deleted_at timestamptz NULL,
			version bigint NOT NULL DEFAULT 1
		);
		CREATE TABLE work_item_mutation_events (
			id uuid PRIMARY KEY,
			workspace_id uuid NOT NULL,
			project_id uuid NOT NULL,
			issue_id uuid NOT NULL,
			actor_id uuid NULL,
			event_type varchar(80) NOT NULL,
			source varchar(80) NOT NULL DEFAULT 'work-item-query',
			payload jsonb NOT NULL DEFAULT '{}'::jsonb,
			created_at timestamptz NOT NULL DEFAULT now(),
			available_at timestamptz NOT NULL DEFAULT now(),
			processed_at timestamptz NULL,
			attempt_count integer NOT NULL DEFAULT 0,
			last_error text NULL
		);

		CREATE OR REPLACE FUNCTION test_refresh_work_item(p_issue_id uuid)
		RETURNS void
		LANGUAGE plpgsql
		AS $$
		BEGIN
			INSERT INTO work_item_read_models (
				id, workspace_id, project_id, parent_id, state_id, sequence_id, name, priority, state_group,
				assignee_ids, label_ids, cycle_id, module_ids, attachment_count, link_count, sub_issue_count,
				sort_order, created_at, updated_at, archived_at, is_draft, deleted_at, version
			)
			SELECT
				i.id,
				i.workspace_id,
				i.project_id,
				i.parent_id,
				i.state_id,
				i.sequence_id,
				i.name,
				i.priority,
				s."group",
				COALESCE((SELECT array_agg(ia.assignee_id ORDER BY ia.assignee_id) FROM issue_assignees ia WHERE ia.issue_id = i.id AND ia.deleted_at IS NULL), ARRAY[]::uuid[]),
				COALESCE((SELECT array_agg(il.label_id ORDER BY il.label_id) FROM issue_labels il WHERE il.issue_id = i.id AND il.deleted_at IS NULL), ARRAY[]::uuid[]),
				(SELECT ci.cycle_id FROM cycle_issues ci WHERE ci.issue_id = i.id AND ci.deleted_at IS NULL ORDER BY ci.created_at DESC LIMIT 1),
				COALESCE((SELECT array_agg(mi.module_id ORDER BY mi.module_id) FROM module_issues mi WHERE mi.issue_id = i.id AND mi.deleted_at IS NULL), ARRAY[]::uuid[]),
				(SELECT count(*)::integer FROM file_assets att WHERE att.issue_id = i.id AND att.entity_type = 'ISSUE_ATTACHMENT' AND att.is_uploaded = true AND att.is_deleted = false AND att.deleted_at IS NULL),
				(SELECT count(*)::integer FROM issue_links link WHERE link.issue_id = i.id AND link.deleted_at IS NULL),
				(SELECT count(*)::integer FROM issues child WHERE child.parent_id = i.id AND child.deleted_at IS NULL),
				i.sort_order,
				i.created_at,
				i.updated_at,
				i.archived_at,
				i.is_draft,
				i.deleted_at,
				(EXTRACT(EPOCH FROM clock_timestamp()) * 1000000)::bigint
			FROM issues i
			LEFT JOIN states s ON s.id = i.state_id
			WHERE i.id = p_issue_id
			ON CONFLICT (id) DO UPDATE SET
				name = EXCLUDED.name,
				priority = EXCLUDED.priority,
				state_id = EXCLUDED.state_id,
				state_group = EXCLUDED.state_group,
				assignee_ids = EXCLUDED.assignee_ids,
				label_ids = EXCLUDED.label_ids,
				cycle_id = EXCLUDED.cycle_id,
				module_ids = EXCLUDED.module_ids,
				attachment_count = EXCLUDED.attachment_count,
				link_count = EXCLUDED.link_count,
				updated_at = EXCLUDED.updated_at,
				archived_at = EXCLUDED.archived_at,
				is_draft = EXCLUDED.is_draft,
				deleted_at = EXCLUDED.deleted_at,
				version = EXCLUDED.version;
		END;
		$$;

		CREATE OR REPLACE FUNCTION test_refresh_issue_trigger()
		RETURNS trigger
		LANGUAGE plpgsql
		AS $$
		BEGIN
			IF TG_OP = 'DELETE' THEN
				PERFORM test_refresh_work_item(OLD.id);
				RETURN OLD;
			END IF;
			PERFORM test_refresh_work_item(NEW.id);
			RETURN NEW;
		END;
		$$;

		CREATE OR REPLACE FUNCTION test_refresh_relation_trigger()
		RETURNS trigger
		LANGUAGE plpgsql
		AS $$
		BEGIN
			IF TG_OP = 'DELETE' THEN
				PERFORM test_refresh_work_item(OLD.issue_id);
				RETURN OLD;
			END IF;
			PERFORM test_refresh_work_item(NEW.issue_id);
			RETURN NEW;
		END;
		$$;

		CREATE TRIGGER refresh_issue AFTER INSERT OR UPDATE ON issues FOR EACH ROW EXECUTE FUNCTION test_refresh_issue_trigger();
		CREATE TRIGGER refresh_assignees AFTER INSERT OR UPDATE ON issue_assignees FOR EACH ROW EXECUTE FUNCTION test_refresh_relation_trigger();
		CREATE TRIGGER refresh_labels AFTER INSERT OR UPDATE ON issue_labels FOR EACH ROW EXECUTE FUNCTION test_refresh_relation_trigger();
		CREATE TRIGGER refresh_cycles AFTER INSERT OR UPDATE ON cycle_issues FOR EACH ROW EXECUTE FUNCTION test_refresh_relation_trigger();
		CREATE TRIGGER refresh_modules AFTER INSERT OR UPDATE ON module_issues FOR EACH ROW EXECUTE FUNCTION test_refresh_relation_trigger();
		CREATE TRIGGER refresh_links AFTER INSERT OR UPDATE ON issue_links FOR EACH ROW EXECUTE FUNCTION test_refresh_relation_trigger();
		CREATE TRIGGER refresh_assets AFTER INSERT OR UPDATE ON file_assets FOR EACH ROW EXECUTE FUNCTION test_refresh_relation_trigger();

		INSERT INTO workspaces (id, name, slug) VALUES ('00000000-0000-0000-0000-000000000001', 'Acme', 'acme');
		INSERT INTO projects (id, workspace_id, name, identifier, default_assignee_id, deleted_at, archived_at)
			VALUES ('00000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000001', 'Fast Project', 'FAST', NULL, NULL, NULL);
		INSERT INTO states (id, project_id, name, "group", "default", sequence, created_at, is_triage, deleted_at)
			VALUES ('00000000-0000-0000-0000-000000000003', '00000000-0000-0000-0000-000000000002', 'Started', 'started', true, 100, now(), false, NULL);
		INSERT INTO project_members VALUES ('00000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000010', 20, true, NULL);
		INSERT INTO labels VALUES ('00000000-0000-0000-0000-000000000020', '00000000-0000-0000-0000-000000000002', NULL);
		INSERT INTO cycles VALUES ('00000000-0000-0000-0000-000000000030', '00000000-0000-0000-0000-000000000002', NULL, NULL);
		INSERT INTO modules VALUES ('00000000-0000-0000-0000-000000000040', '00000000-0000-0000-0000-000000000002', NULL, NULL);
	`)
	return err
}
