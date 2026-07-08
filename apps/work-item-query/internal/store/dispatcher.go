package store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	htmlstd "html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	linkMetadataRequestTimeout = 2 * time.Second
	linkMetadataMaxHTMLBytes   = 1 << 20
	linkMetadataMaxIconBytes   = 256 << 10
	linkMetadataMaxRedirects   = 5
	linkMetadataUserAgent      = "Plane-WorkItemQuery/1.0"
	defaultFaviconDataURI      = "data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9ImN1cnJlbnRDb2xvciIgc3Ryb2tlLXdpZHRoPSIyIiBzdHJva2UtbGluZWNhcD0icm91bmQiIHN0cm9rZS1saW5lam9pbj0icm91bmQiIGNsYXNzPSJsdWNpZGUgbHVjaWRlLWxpbmstaWNvbiBsdWNpZGUtbGluayI+PHBhdGggZD0iTTEwIDEzYTUgNSAwIDAgMCA3LjU0LjU0bDMtM2E1IDUgMCAwIDAtNy4wNy03LjA3bC0xLjcyIDEuNzEiLz48cGF0aCBkPSJNMTQgMTFhNSA1IDAgMCAwLTcuNTQtLjU0bC0zIDNhNSA1IDAgMCAwIDcuMDcgNy4wN2wxLjcxLTEuNzEiLz48L3N2Zz4="
	webhookRequestTimeout      = 10 * time.Second
	webhookMaxResponseBytes    = 64 << 10
)

var (
	linkTitlePattern         = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	linkTagPattern           = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	linkAttributePattern     = regexp.MustCompile(`(?is)\s([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>/]+))`)
	issueLinkMetadataCrawler = crawlIssueLinkMetadata
	linkMetadataHTTPClient   = &http.Client{
		Timeout: linkMetadataRequestTimeout,
		Transport: &http.Transport{
			DialContext:           dialPublicLinkHost,
			TLSHandshakeTimeout:   linkMetadataRequestTimeout,
			ResponseHeaderTimeout: linkMetadataRequestTimeout,
			ExpectContinueTimeout: 500 * time.Millisecond,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= linkMetadataMaxRedirects {
				return fmt.Errorf("too many redirects")
			}
			return validateLinkFetchURL(req.URL)
		},
	}
	webhookHTTPClient = &http.Client{
		Timeout: webhookRequestTimeout,
		Transport: &http.Transport{
			DialContext:           dialPublicLinkHost,
			TLSHandshakeTimeout:   webhookRequestTimeout,
			ResponseHeaderTimeout: webhookRequestTimeout,
			ExpectContinueTimeout: 500 * time.Millisecond,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

type mutationDispatchEvent struct {
	ID           string
	WorkspaceID  string
	ProjectID    string
	IssueID      string
	ActorID      *string
	EventType    string
	Payload      map[string]any
	AttemptCount int
}

type activityMutationFields struct {
	Verb          string
	Comment       string
	Field         *string
	OldValue      *string
	NewValue      *string
	OldIdentifier *string
	NewIdentifier *string
}

type linkMetadataDispatchEvent struct {
	LinkID  string
	ActorID *string
}

type webhookDispatchTarget struct {
	ID        string
	URL       string
	SecretKey string
}

type notificationActivity struct {
	ID            string
	Verb          string
	Comment       string
	Field         *string
	OldValue      *string
	NewValue      *string
	IssueComment  *string
	OldIdentifier *string
	NewIdentifier *string
	ActorID       *string
	CreatedAt     time.Time
}

type notificationIssueContext struct {
	WorkspaceID       string
	ProjectID         string
	IssueID           string
	IssueName         string
	ProjectIdentifier string
	SequenceID        int
	StateName         string
	StateGroup        string
	WorkspaceSlug     string
	CreatedByID       *string
}

type notificationRecipient struct {
	ReceiverID       string
	Sender           string
	PropertyChange   bool
	StateChange      bool
	Comment          bool
	Mention          bool
	IssueCompleted   bool
	StateIsCompleted bool
}

func (s *Store) DispatchMutationEvents(ctx context.Context, limit int) (int, error) {
	if limit < 1 {
		return 0, fmt.Errorf("%w: dispatch limit must be positive", errInvalidMutation)
	}

	processed := 0
	for attempts := 0; attempts < limit; attempts++ {
		claimed, eventProcessed, err := s.dispatchNextMutationEvent(ctx)
		if err != nil {
			return processed, err
		}
		if !claimed {
			break
		}
		if eventProcessed {
			processed++
		}
	}
	return processed, nil
}

func (s *Store) dispatchNextMutationEvent(ctx context.Context) (claimed bool, processed bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, false, err
	}
	defer rollback(ctx, tx)

	event, found, err := claimNextMutationEvent(ctx, tx)
	if err != nil {
		return false, false, err
	}
	if !found {
		return false, false, nil
	}

	if _, err := tx.Exec(ctx, `SAVEPOINT dispatch_event`); err != nil {
		return true, false, err
	}
	if err := dispatchMutationEventSideEffects(ctx, tx, event); err != nil {
		if _, rollbackErr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT dispatch_event`); rollbackErr != nil {
			return true, false, rollbackErr
		}
		if err := scheduleMutationEventRetry(ctx, tx, event, err); err != nil {
			return true, false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return true, false, err
		}
		return true, false, nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE work_item_mutation_events
		SET processed_at = now(), attempt_count = attempt_count + 1, last_error = NULL
		WHERE id = $1::uuid
	`, event.ID); err != nil {
		return true, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return true, false, err
	}
	return true, true, nil
}

func claimNextMutationEvent(ctx context.Context, tx pgx.Tx) (mutationDispatchEvent, bool, error) {
	var event mutationDispatchEvent
	var actorID sql.NullString
	var payloadText string
	err := tx.QueryRow(ctx, `
		SELECT
			id::text,
			workspace_id::text,
			project_id::text,
			issue_id::text,
			actor_id::text,
			event_type,
			payload::text,
			attempt_count
		FROM work_item_mutation_events
		WHERE processed_at IS NULL
			AND available_at <= now()
		ORDER BY available_at, created_at, id
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	`).Scan(&event.ID, &event.WorkspaceID, &event.ProjectID, &event.IssueID, &actorID, &event.EventType, &payloadText, &event.AttemptCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return mutationDispatchEvent{}, false, nil
	}
	if err != nil {
		return mutationDispatchEvent{}, false, err
	}
	event.ActorID = nullString(actorID)
	if err := json.Unmarshal([]byte(payloadText), &event.Payload); err != nil {
		return mutationDispatchEvent{}, false, err
	}
	return event, true, nil
}

func dispatchMutationEventSideEffects(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent) error {
	if event.EventType == "notification.delivery_requested" {
		return processNotificationDeliveryEvent(ctx, tx, event)
	}
	if event.EventType == "webhook.delivery_requested" {
		return processWebhookDeliveryEvent(ctx, tx, event)
	}
	if linkMetadataEvent, ok := linkMetadataEventFromMutation(event); ok {
		if err := processLinkMetadataEvent(ctx, tx, linkMetadataEvent); err != nil {
			return err
		}
	}
	if shouldInsertIssueActivity(event) {
		activityID, err := insertIssueActivityForEvent(ctx, tx, event)
		if err != nil {
			return err
		}
		if err := enqueueNotificationDeliveryEvent(ctx, tx, event, activityID); err != nil {
			return err
		}
		return enqueueWebhookDeliveryEvent(ctx, tx, event, activityID)
	}
	return nil
}

func scheduleMutationEventRetry(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, cause error) error {
	delaySeconds := mutationRetryDelaySeconds(event.AttemptCount + 1)
	_, err := tx.Exec(ctx, `
		UPDATE work_item_mutation_events
		SET
			attempt_count = attempt_count + 1,
			last_error = $2,
			available_at = now() + ($3::integer * interval '1 second')
		WHERE id = $1::uuid
			AND processed_at IS NULL
	`, event.ID, truncateString(cause.Error(), 2000), delaySeconds)
	return err
}

func mutationRetryDelaySeconds(attempt int) int {
	if attempt <= 1 {
		return 5
	}
	delays := []int{5, 30, 120, 600, 1800, 3600}
	if attempt > len(delays) {
		return delays[len(delays)-1]
	}
	return delays[attempt-1]
}

func shouldInsertIssueActivity(event mutationDispatchEvent) bool {
	return event.EventType != "link.metadata_requested" && event.EventType != "notification.delivery_requested" && event.EventType != "webhook.delivery_requested"
}

func insertIssueActivityForEvent(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent) (string, error) {
	activityID, err := newUUID()
	if err != nil {
		return "", err
	}

	fields := activityFields(event)
	commentID := commentIDFromPayload(event.Payload)
	_, err = tx.Exec(ctx, `
		INSERT INTO issue_activities (
			id,
			created_at,
			updated_at,
			workspace_id,
			project_id,
			issue_id,
			actor_id,
			verb,
			comment,
			field,
			old_value,
			new_value,
			attachments,
			issue_comment_id,
			old_identifier,
			new_identifier,
			epoch
		)
		VALUES (
			$1::uuid,
			now(),
			now(),
			$2::uuid,
			$3::uuid,
			$4::uuid,
			$5::uuid,
			$6,
			$7,
			$8,
			$9,
			$10,
			ARRAY[]::varchar[],
			$11::uuid,
			$12::uuid,
			$13::uuid,
			EXTRACT(EPOCH FROM now())
		)
	`, activityID, event.WorkspaceID, event.ProjectID, event.IssueID, event.ActorID, fields.Verb, fields.Comment, fields.Field, fields.OldValue, fields.NewValue, commentID, fields.OldIdentifier, fields.NewIdentifier)
	if err != nil {
		return "", err
	}
	return activityID, nil
}

func enqueueNotificationDeliveryEvent(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, activityID string) error {
	if !shouldFanoutNotification(event.EventType) || event.ActorID == nil {
		return nil
	}
	fields := activityFields(event)
	payload := map[string]any{
		"source_event_id": event.ID,
		"activity_id":     activityID,
		"activity": map[string]any{
			"id":             activityID,
			"field":          fields.Field,
			"old_value":      fields.OldValue,
			"new_value":      fields.NewValue,
			"actor":          event.ActorID,
			"old_identifier": fields.OldIdentifier,
			"new_identifier": fields.NewIdentifier,
		},
	}
	if commentID := commentIDFromPayload(event.Payload); commentID != nil {
		payload["comment_id"] = *commentID
	}
	return insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: event.WorkspaceID,
		ProjectID:   event.ProjectID,
		IssueID:     event.IssueID,
		ActorID:     derefString(event.ActorID),
		EventType:   "notification.delivery_requested",
		Payload:     payload,
	})
}

func processNotificationDeliveryEvent(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent) error {
	actorID := derefString(event.ActorID)
	if actorID == "" {
		actorID = payloadStringFromNestedActivity(event.Payload, "actor")
	}
	if actorID == "" {
		return nil
	}
	if err := ensureActorIssueSubscriber(ctx, tx, event.WorkspaceID, event.ProjectID, event.IssueID, actorID); err != nil {
		return err
	}

	activityID := payloadString(event.Payload, "activity_id")
	if activityID == "" {
		return nil
	}
	activity, err := notificationActivityByID(ctx, tx, activityID, event.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if activity.ActorID == nil {
		activity.ActorID = &actorID
	}
	if activity.Field != nil && *activity.Field == "description" {
		return nil
	}

	issue, err := notificationIssueByID(ctx, tx, event.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	recipients, err := notificationRecipients(ctx, tx, event.WorkspaceID, event.ProjectID, event.IssueID, actorID, issue.CreatedByID)
	if err != nil {
		return err
	}
	if len(recipients) == 0 {
		return nil
	}

	commentText, err := notificationCommentText(ctx, tx, activity.IssueComment, event.WorkspaceID, event.ProjectID, event.IssueID)
	if err != nil {
		return err
	}
	data, emailData, err := notificationPayloads(issue, activity, commentText)
	if err != nil {
		return err
	}
	for _, recipient := range recipients {
		if err := insertNotification(ctx, tx, event, recipient, activity, data); err != nil {
			return err
		}
		if shouldCreateEmailNotificationLog(activity, recipient) {
			if err := insertEmailNotificationLog(ctx, tx, event, recipient, activity, emailData); err != nil {
				return err
			}
		}
	}
	return nil
}

func ensureActorIssueSubscriber(ctx context.Context, tx pgx.Tx, workspaceID, projectID, issueID, actorID string) error {
	subscriberID, err := newUUID()
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO issue_subscribers (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			issue_id,
			subscriber_id
		)
		SELECT
			$1::uuid,
			now(),
			now(),
			$5::uuid,
			$2::uuid,
			$3::uuid,
			$4::uuid,
			$5::uuid
		WHERE NOT EXISTS (
			SELECT 1
			FROM issue_subscribers
			WHERE issue_id = $4::uuid
				AND subscriber_id = $5::uuid
				AND deleted_at IS NULL
		)
		ON CONFLICT DO NOTHING
	`, subscriberID, workspaceID, projectID, issueID, actorID)
	return err
}

func notificationActivityByID(ctx context.Context, tx pgx.Tx, activityID, issueID string) (notificationActivity, error) {
	var activity notificationActivity
	var field, oldValue, newValue, issueComment, oldIdentifier, newIdentifier, actorID sql.NullString
	err := tx.QueryRow(ctx, `
		SELECT
			id::text,
			verb,
			comment,
			field,
			old_value,
			new_value,
			issue_comment_id::text,
			old_identifier::text,
			new_identifier::text,
			actor_id::text,
			created_at
		FROM issue_activities
		WHERE id = $1::uuid
			AND issue_id = $2::uuid
			AND deleted_at IS NULL
	`, activityID, issueID).Scan(
		&activity.ID,
		&activity.Verb,
		&activity.Comment,
		&field,
		&oldValue,
		&newValue,
		&issueComment,
		&oldIdentifier,
		&newIdentifier,
		&actorID,
		&activity.CreatedAt,
	)
	if err != nil {
		return notificationActivity{}, err
	}
	activity.Field = nullString(field)
	activity.OldValue = nullString(oldValue)
	activity.NewValue = nullString(newValue)
	activity.IssueComment = nullString(issueComment)
	activity.OldIdentifier = nullString(oldIdentifier)
	activity.NewIdentifier = nullString(newIdentifier)
	activity.ActorID = nullString(actorID)
	return activity, nil
}

func notificationIssueByID(ctx context.Context, tx pgx.Tx, issueID string) (notificationIssueContext, error) {
	var issue notificationIssueContext
	var stateName, stateGroup, workspaceSlug, createdByID sql.NullString
	err := tx.QueryRow(ctx, `
		SELECT
			i.workspace_id::text,
			i.project_id::text,
			i.id::text,
			i.name,
			p.identifier,
			i.sequence_id,
			s.name,
			s."group",
			w.slug,
			i.created_by_id::text
		FROM issues i
		JOIN projects p ON p.id = i.project_id
		JOIN workspaces w ON w.id = i.workspace_id
		LEFT JOIN states s ON s.id = i.state_id
		WHERE i.id = $1::uuid
	`, issueID).Scan(
		&issue.WorkspaceID,
		&issue.ProjectID,
		&issue.IssueID,
		&issue.IssueName,
		&issue.ProjectIdentifier,
		&issue.SequenceID,
		&stateName,
		&stateGroup,
		&workspaceSlug,
		&createdByID,
	)
	if err != nil {
		return notificationIssueContext{}, err
	}
	issue.StateName = derefString(nullString(stateName))
	issue.StateGroup = derefString(nullString(stateGroup))
	issue.WorkspaceSlug = derefString(nullString(workspaceSlug))
	issue.CreatedByID = nullString(createdByID)
	return issue, nil
}

func notificationRecipients(ctx context.Context, tx pgx.Tx, workspaceID, projectID, issueID, actorID string, createdByID *string) ([]notificationRecipient, error) {
	rows, err := tx.Query(ctx, `
		WITH creator_assigned AS (
			SELECT EXISTS (
				SELECT 1
				FROM issue_assignees
				WHERE issue_id = $3::uuid
					AND assignee_id = $5::uuid
					AND deleted_at IS NULL
			) AS value
		)
		SELECT DISTINCT ON (sub.subscriber_id)
			sub.subscriber_id::text,
			CASE
				WHEN $5::uuid IS NOT NULL AND sub.subscriber_id = $5::uuid
					THEN 'in_app:issue_activities:created'
				WHEN assignee.assignee_id IS NOT NULL AND NOT creator_assigned.value
					THEN 'in_app:issue_activities:assigned'
				ELSE 'in_app:issue_activities:subscribed'
			END AS sender,
			COALESCE(pref.property_change, true),
			COALESCE(pref.state_change, true),
			COALESCE(pref.comment, true),
			COALESCE(pref.mention, true),
			COALESCE(pref.issue_completed, true),
			COALESCE(state."group" = 'completed', false)
		FROM issue_subscribers sub
		JOIN project_members member ON member.project_id = sub.project_id
			AND member.member_id = sub.subscriber_id
			AND member.is_active = true
			AND member.deleted_at IS NULL
		CROSS JOIN creator_assigned
		LEFT JOIN issue_assignees assignee ON assignee.issue_id = sub.issue_id
			AND assignee.assignee_id = sub.subscriber_id
			AND assignee.deleted_at IS NULL
		LEFT JOIN LATERAL (
			SELECT property_change, state_change, comment, mention, issue_completed
			FROM user_notification_preferences
			WHERE user_id = sub.subscriber_id
				AND deleted_at IS NULL
			ORDER BY
				CASE
					WHEN project_id = $2::uuid THEN 0
					WHEN workspace_id = $1::uuid THEN 1
					ELSE 2
				END,
				created_at DESC
			LIMIT 1
		) pref ON true
		LEFT JOIN issues issue ON issue.id = sub.issue_id
		LEFT JOIN states state ON state.id = issue.state_id
		WHERE sub.workspace_id = $1::uuid
			AND sub.project_id = $2::uuid
			AND sub.issue_id = $3::uuid
			AND sub.deleted_at IS NULL
			AND sub.subscriber_id <> $4::uuid
		ORDER BY sub.subscriber_id
	`, workspaceID, projectID, issueID, actorID, createdByID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	recipients := []notificationRecipient{}
	for rows.Next() {
		var recipient notificationRecipient
		if err := rows.Scan(
			&recipient.ReceiverID,
			&recipient.Sender,
			&recipient.PropertyChange,
			&recipient.StateChange,
			&recipient.Comment,
			&recipient.Mention,
			&recipient.IssueCompleted,
			&recipient.StateIsCompleted,
		); err != nil {
			return nil, err
		}
		recipients = append(recipients, recipient)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return recipients, nil
}

func notificationCommentText(ctx context.Context, tx pgx.Tx, commentID *string, workspaceID, projectID, issueID string) (string, error) {
	if commentID == nil {
		return "", nil
	}
	var comment sql.NullString
	err := tx.QueryRow(ctx, `
		SELECT comment_stripped
		FROM issue_comments
		WHERE id = $1::uuid
			AND workspace_id = $2::uuid
			AND project_id = $3::uuid
			AND issue_id = $4::uuid
			AND deleted_at IS NULL
	`, *commentID, workspaceID, projectID, issueID).Scan(&comment)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return derefString(nullString(comment)), nil
}

func notificationPayloads(issue notificationIssueContext, activity notificationActivity, commentText string) (map[string]any, map[string]any, error) {
	issueData := map[string]any{
		"id":             issue.IssueID,
		"name":           issue.IssueName,
		"identifier":     issue.ProjectIdentifier,
		"project_id":     issue.ProjectID,
		"workspace_slug": issue.WorkspaceSlug,
		"sequence_id":    issue.SequenceID,
		"state_name":     issue.StateName,
		"state_group":    issue.StateGroup,
	}
	activityData := map[string]any{
		"id":             activity.ID,
		"verb":           activity.Verb,
		"field":          derefString(activity.Field),
		"actor":          derefString(activity.ActorID),
		"new_value":      derefString(activity.NewValue),
		"old_value":      derefString(activity.OldValue),
		"issue_comment":  commentText,
		"old_identifier": activity.OldIdentifier,
		"new_identifier": activity.NewIdentifier,
	}
	notificationData := map[string]any{
		"issue":          issueData,
		"issue_activity": activityData,
	}
	emailActivityData := map[string]any{}
	for key, value := range activityData {
		emailActivityData[key] = value
	}
	emailActivityData["activity_time"] = activity.CreatedAt
	emailData := map[string]any{
		"issue":          issueData,
		"issue_activity": emailActivityData,
	}
	return notificationData, emailData, nil
}

func insertNotification(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, recipient notificationRecipient, activity notificationActivity, data map[string]any) error {
	notificationID, err := newUUID()
	if err != nil {
		return err
	}
	dataJSON, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO notifications (
			id,
			created_at,
			updated_at,
			workspace_id,
			project_id,
			data,
			entity_identifier,
			entity_name,
			title,
			message,
			message_html,
			message_stripped,
			sender,
			triggered_by_id,
			receiver_id,
			read_at,
			snoozed_till,
			archived_at
		)
		VALUES (
			$1::uuid,
			now(),
			now(),
			$2::uuid,
			$3::uuid,
			$4::jsonb,
			$5::uuid,
			'issue',
			$6,
			NULL,
			'<p></p>',
			NULL,
			$7,
			$8::uuid,
			$9::uuid,
			NULL,
			NULL,
			NULL
		)
	`, notificationID, event.WorkspaceID, event.ProjectID, string(dataJSON), event.IssueID, activity.Comment, recipient.Sender, derefString(activity.ActorID), recipient.ReceiverID)
	return err
}

func shouldCreateEmailNotificationLog(activity notificationActivity, recipient notificationRecipient) bool {
	field := derefString(activity.Field)
	if field == "description" {
		return false
	}
	if field == "state" && recipient.StateChange {
		return true
	}
	if field == "state" && recipient.IssueCompleted && recipient.StateIsCompleted {
		return true
	}
	if field == "comment" && recipient.Comment {
		return true
	}
	return recipient.PropertyChange
}

func insertEmailNotificationLog(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, recipient notificationRecipient, activity notificationActivity, data map[string]any) error {
	logID, err := newUUID()
	if err != nil {
		return err
	}
	dataJSON, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO email_notification_logs (
			id,
			created_at,
			updated_at,
			receiver_id,
			triggered_by_id,
			entity_identifier,
			entity_name,
			data,
			processed_at,
			sent_at,
			entity,
			old_value,
			new_value
		)
		VALUES (
			$1::uuid,
			now(),
			now(),
			$2::uuid,
			$3::uuid,
			$4::uuid,
			'issue',
			$5::jsonb,
			NULL,
			NULL,
			'issue',
			$6,
			$7
		)
	`, logID, recipient.ReceiverID, derefString(activity.ActorID), event.IssueID, string(dataJSON), truncateOptionalString(activity.OldValue, 300), truncateOptionalString(activity.NewValue, 300))
	return err
}

func truncateOptionalString(value *string, maxRunes int) *string {
	if value == nil {
		return nil
	}
	truncated := truncateString(*value, maxRunes)
	return &truncated
}

func shouldFanoutNotification(eventType string) bool {
	switch eventType {
	case "issue.created", "issue.updated", "issue.deleted",
		"attachment.created", "attachment.deleted",
		"comment.created", "comment.updated", "comment.deleted",
		"link.created", "link.updated", "link.deleted":
		return true
	default:
		return false
	}
}

func enqueueWebhookDeliveryEvent(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, activityID string) error {
	webhookEvent := webhookEventName(event.EventType)
	if webhookEvent == "" {
		return nil
	}
	exists, err := activeWebhookExists(ctx, tx, event.WorkspaceID, webhookEvent)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}

	fields := activityFields(event)
	targetID := event.IssueID
	if webhookEvent == "issue_comment" {
		if commentID := commentIDFromPayload(event.Payload); commentID != nil {
			targetID = *commentID
		}
	}
	if targetID == "" {
		return nil
	}

	payload := map[string]any{
		"source_event_id": event.ID,
		"activity_id":     activityID,
		"event":           webhookEvent,
		"action":          webhookAction(event.EventType),
		"target_id":       targetID,
		"activity": map[string]any{
			"id":             activityID,
			"field":          fields.Field,
			"old_value":      fields.OldValue,
			"new_value":      fields.NewValue,
			"actor":          event.ActorID,
			"old_identifier": fields.OldIdentifier,
			"new_identifier": fields.NewIdentifier,
		},
	}
	return insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: event.WorkspaceID,
		ProjectID:   event.ProjectID,
		IssueID:     event.IssueID,
		ActorID:     derefString(event.ActorID),
		EventType:   "webhook.delivery_requested",
		Payload:     payload,
	})
}

func activeWebhookExists(ctx context.Context, tx pgx.Tx, workspaceID, eventName string) (bool, error) {
	filterColumn := webhookFilterColumn(eventName)
	if filterColumn == "" {
		return false, nil
	}
	var exists bool
	err := tx.QueryRow(ctx, fmt.Sprintf(`
		SELECT EXISTS (
			SELECT 1
			FROM webhooks
			WHERE workspace_id = $1::uuid
				AND is_active = true
				AND deleted_at IS NULL
				AND %s = true
		)
	`, filterColumn), workspaceID).Scan(&exists)
	return exists, err
}

func processWebhookDeliveryEvent(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent) error {
	eventName := payloadString(event.Payload, "event")
	if eventName == "" {
		return nil
	}
	targets, err := activeWebhookTargets(ctx, tx, event.WorkspaceID, eventName)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return nil
	}

	data, err := webhookEventData(ctx, tx, event, eventName)
	if err != nil {
		return err
	}
	action := payloadString(event.Payload, "action")
	if action == "" {
		action = "updated"
	}
	activity, _ := event.Payload["activity"].(map[string]any)

	for _, target := range targets {
		if err := sendWebhookDelivery(ctx, tx, event, target, eventName, action, data, activity); err != nil {
			return err
		}
	}
	return nil
}

func activeWebhookTargets(ctx context.Context, tx pgx.Tx, workspaceID, eventName string) ([]webhookDispatchTarget, error) {
	filterColumn := webhookFilterColumn(eventName)
	if filterColumn == "" {
		return nil, nil
	}
	rows, err := tx.Query(ctx, fmt.Sprintf(`
		SELECT id::text, url, secret_key
		FROM webhooks
		WHERE workspace_id = $1::uuid
			AND is_active = true
			AND deleted_at IS NULL
			AND %s = true
		ORDER BY created_at, id
	`, filterColumn), workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	targets := []webhookDispatchTarget{}
	for rows.Next() {
		var target webhookDispatchTarget
		if err := rows.Scan(&target.ID, &target.URL, &target.SecretKey); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return targets, nil
}

func sendWebhookDelivery(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, target webhookDispatchTarget, eventName, action string, data any, activity map[string]any) error {
	payload := map[string]any{
		"event":          eventName,
		"action":         action,
		"webhook_id":     target.ID,
		"workspace_id":   event.WorkspaceID,
		"workspace_slug": "",
		"data":           data,
		"activity":       activity,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	deliveryID, err := newUUID()
	if err != nil {
		return err
	}
	headers := map[string]string{
		"Content-Type":     "application/json",
		"User-Agent":       "Autopilot",
		"X-Plane-Delivery": deliveryID,
		"X-Plane-Event":    eventName,
	}
	if target.SecretKey != "" {
		mac := hmac.New(sha256.New, []byte(target.SecretKey))
		_, _ = mac.Write(body)
		headers["X-Plane-Signature"] = hex.EncodeToString(mac.Sum(nil))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := webhookHTTPClient.Do(req)
	if err != nil {
		logErr := insertWebhookLog(ctx, tx, event, target.ID, eventName, action, headers, body, "500", map[string][]string{}, []byte(err.Error()))
		if logErr != nil {
			return logErr
		}
		return err
	}
	defer resp.Body.Close()

	responseBody, readErr := io.ReadAll(io.LimitReader(resp.Body, webhookMaxResponseBytes))
	if readErr != nil {
		return readErr
	}
	return insertWebhookLog(ctx, tx, event, target.ID, eventName, action, headers, body, fmt.Sprintf("%d", resp.StatusCode), resp.Header, responseBody)
}

func insertWebhookLog(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, webhookID, eventName, action string, requestHeaders map[string]string, requestBody []byte, responseStatus string, responseHeaders map[string][]string, responseBody []byte) error {
	logID, err := newUUID()
	if err != nil {
		return err
	}
	requestHeadersJSON, err := json.Marshal(requestHeaders)
	if err != nil {
		return err
	}
	responseHeadersJSON, err := json.Marshal(responseHeaders)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO webhook_logs (
			id,
			created_at,
			updated_at,
			workspace_id,
			webhook,
			event_type,
			request_method,
			request_headers,
			request_body,
			response_status,
			response_headers,
			response_body,
			retry_count
		)
		VALUES (
			$1::uuid,
			now(),
			now(),
			$2::uuid,
			$3::uuid,
			$4,
			$5,
			$6,
			$7,
			$8,
			$9,
			$10,
			$11
		)
	`, logID, event.WorkspaceID, webhookID, eventName, action, string(requestHeadersJSON), string(requestBody), responseStatus, string(responseHeadersJSON), string(responseBody), event.AttemptCount)
	return err
}

func webhookEventData(ctx context.Context, tx pgx.Tx, event mutationDispatchEvent, eventName string) (any, error) {
	targetID := payloadString(event.Payload, "target_id")
	if targetID == "" {
		targetID = event.IssueID
	}
	if eventName == "issue_comment" {
		return map[string]any{
			"id":       targetID,
			"issue_id": event.IssueID,
		}, nil
	}
	action := payloadString(event.Payload, "action")
	if action == "deleted" {
		return map[string]any{"id": event.IssueID}, nil
	}

	item, err := webhookIssueData(ctx, tx, event.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]any{"id": event.IssueID}, nil
	}
	return item, err
}

func webhookIssueData(ctx context.Context, tx pgx.Tx, issueID string) (map[string]any, error) {
	var item WorkItem
	var parentID, stateID, stateGroup, cycleID, archivedAt, deletedAt sql.NullString
	err := tx.QueryRow(ctx, `
		SELECT
			id::text,
			workspace_id::text,
			project_id::text,
			parent_id::text,
			state_id::text,
			sequence_id,
			name,
			priority,
			state_group,
			assignee_ids::text[],
			label_ids::text[],
			cycle_id::text,
			module_ids::text[],
			attachment_count,
			link_count,
			sub_issue_count,
			sort_order,
			created_at,
			updated_at,
			archived_at::text,
			is_draft,
			deleted_at::text,
			version
		FROM work_item_read_models
		WHERE id = $1::uuid
	`, issueID).Scan(
		&item.ID,
		&item.WorkspaceID,
		&item.ProjectID,
		&parentID,
		&stateID,
		&item.SequenceID,
		&item.Name,
		&item.Priority,
		&stateGroup,
		&item.AssigneeIDs,
		&item.LabelIDs,
		&cycleID,
		&item.ModuleIDs,
		&item.AttachmentCount,
		&item.LinkCount,
		&item.SubIssueCount,
		&item.SortOrder,
		&item.CreatedAt,
		&item.UpdatedAt,
		&archivedAt,
		&item.IsDraft,
		&deletedAt,
		&item.Version,
	)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":               item.ID,
		"workspace_id":     item.WorkspaceID,
		"project_id":       item.ProjectID,
		"parent_id":        nullString(parentID),
		"state_id":         nullString(stateID),
		"sequence_id":      item.SequenceID,
		"name":             item.Name,
		"priority":         item.Priority,
		"state_group":      nullString(stateGroup),
		"assignee_ids":     item.AssigneeIDs,
		"label_ids":        item.LabelIDs,
		"cycle_id":         nullString(cycleID),
		"module_ids":       item.ModuleIDs,
		"attachment_count": item.AttachmentCount,
		"link_count":       item.LinkCount,
		"sub_issue_count":  item.SubIssueCount,
		"sort_order":       item.SortOrder,
		"created_at":       item.CreatedAt,
		"updated_at":       item.UpdatedAt,
		"archived_at":      nullString(archivedAt),
		"is_draft":         item.IsDraft,
		"deleted_at":       nullString(deletedAt),
		"version":          item.Version,
	}, nil
}

func webhookEventName(eventType string) string {
	if strings.HasPrefix(eventType, "comment.") || strings.HasPrefix(eventType, "comment_reaction.") {
		return "issue_comment"
	}
	switch eventType {
	case "issue.created", "issue.updated", "issue.deleted",
		"attachment.created", "attachment.deleted",
		"issue_reaction.created", "issue_reaction.deleted",
		"link.created", "link.updated", "link.deleted":
		return "issue"
	default:
		return ""
	}
}

func webhookAction(eventType string) string {
	if strings.HasSuffix(eventType, ".created") {
		return "created"
	}
	if strings.HasSuffix(eventType, ".deleted") {
		return "deleted"
	}
	return "updated"
}

func webhookFilterColumn(eventName string) string {
	switch eventName {
	case "issue":
		return "issue"
	case "issue_comment":
		return "issue_comment"
	default:
		return ""
	}
}

func linkMetadataEventFromMutation(event mutationDispatchEvent) (linkMetadataDispatchEvent, bool) {
	if event.EventType != "link.metadata_requested" {
		return linkMetadataDispatchEvent{}, false
	}

	linkID := stringFromPayload(event.Payload, "link_id")
	if linkID == nil {
		return linkMetadataDispatchEvent{}, false
	}
	return linkMetadataDispatchEvent{LinkID: *linkID, ActorID: event.ActorID}, true
}

func processLinkMetadataEvent(ctx context.Context, tx pgx.Tx, event linkMetadataDispatchEvent) error {
	var linkURL string
	err := tx.QueryRow(ctx, `
		SELECT url
		FROM issue_links
		WHERE id = $1::uuid
			AND deleted_at IS NULL
	`, event.LinkID).Scan(&linkURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	title, metadata, err := issueLinkMetadataCrawler(ctx, linkURL)
	if err != nil {
		return err
	}
	if len(metadata) == 0 {
		return nil
	}

	_, err = tx.Exec(ctx, `
		UPDATE issue_links
		SET
			title = CASE WHEN $2 <> '' AND (title IS NULL OR btrim(title) = '') THEN $2 ELSE title END,
			metadata = COALESCE(metadata, '{}'::jsonb) || $3::jsonb,
			updated_at = now(),
			updated_by_id = COALESCE($4::uuid, updated_by_id)
		WHERE id = $1::uuid
			AND deleted_at IS NULL
	`, event.LinkID, title, string(metadata), event.ActorID)
	return err
}

func crawlIssueLinkMetadata(ctx context.Context, rawURL string) (string, []byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", nil, err
	}
	if err := validateLinkFetchURL(parsed); err != nil {
		return "", nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("User-Agent", linkMetadataUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	resp, err := linkMetadataHTTPClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusBadRequest {
		return "", nil, fmt.Errorf("link title fetch failed with status %d", resp.StatusCode)
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if contentType != "" && contentType != "text/html" && contentType != "application/xhtml+xml" {
		return "", nil, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, linkMetadataMaxHTMLBytes))
	if err != nil {
		return "", nil, err
	}
	title := extractHTMLTitle(string(body))
	faviconURL := discoverFaviconURL(ctx, resp.Request.URL.String(), string(body))
	faviconData, fetchedFaviconURL := fetchFaviconDataURI(ctx, faviconURL)

	metadata, err := json.Marshal(map[string]any{
		"title":       nullableString(title),
		"url":         rawURL,
		"favicon":     faviconData,
		"favicon_url": fetchedFaviconURL,
	})
	if err != nil {
		return "", nil, err
	}
	return title, metadata, nil
}

func discoverFaviconURL(ctx context.Context, baseURL, body string) *string {
	if href := extractFaviconHref(baseURL, body); href != "" {
		return &href
	}

	fallback, err := fallbackFaviconURL(baseURL)
	if err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, fallback, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", linkMetadataUserAgent)
	resp, err := linkMetadataHTTPClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	return &fallback
}

func fetchFaviconDataURI(ctx context.Context, faviconURL *string) (string, *string) {
	if faviconURL == nil || *faviconURL == "" {
		return defaultFaviconDataURI, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, *faviconURL, nil)
	if err != nil {
		return defaultFaviconDataURI, nil
	}
	req.Header.Set("User-Agent", linkMetadataUserAgent)
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/svg+xml,image/*,*/*;q=0.8")
	resp, err := linkMetadataHTTPClient.Do(req)
	if err != nil {
		return defaultFaviconDataURI, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusBadRequest {
		return defaultFaviconDataURI, nil
	}

	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "image/x-icon"
	}
	if !strings.HasPrefix(contentType, "image/") {
		return defaultFaviconDataURI, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, linkMetadataMaxIconBytes))
	if err != nil || len(body) == 0 {
		return defaultFaviconDataURI, nil
	}
	dataURI := "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(body)
	return dataURI, faviconURL
}

func extractFaviconHref(baseURL, body string) string {
	for _, tag := range linkTagPattern.FindAllString(body, -1) {
		attrs := htmlAttributes(tag)
		rel := strings.ToLower(attrs["rel"])
		href := attrs["href"]
		if href == "" || !isFaviconRel(rel) {
			continue
		}
		resolved, err := resolveLinkURL(baseURL, href)
		if err != nil {
			continue
		}
		return resolved
	}
	return ""
}

func htmlAttributes(tag string) map[string]string {
	attrs := map[string]string{}
	for _, match := range linkAttributePattern.FindAllStringSubmatch(tag, -1) {
		if len(match) < 5 {
			continue
		}
		name := strings.ToLower(match[1])
		value := firstNonEmpty(match[2], match[3], match[4])
		attrs[name] = htmlstd.UnescapeString(value)
	}
	return attrs
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func isFaviconRel(rel string) bool {
	tokens := strings.Fields(rel)
	if len(tokens) == 0 {
		return false
	}
	for _, token := range tokens {
		switch token {
		case "icon", "apple-touch-icon", "apple-touch-icon-precomposed":
			return true
		}
	}
	return false
}

func fallbackFaviconURL(baseURL string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	if err := validateLinkFetchURL(parsed); err != nil {
		return "", err
	}
	parsed.Path = "/favicon.ico"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func resolveLinkURL(baseURL, rawHref string) (string, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	if err := validateLinkFetchURL(base); err != nil {
		return "", err
	}
	href, err := url.Parse(strings.TrimSpace(rawHref))
	if err != nil {
		return "", err
	}
	resolved := base.ResolveReference(href)
	if err := validateLinkFetchURL(resolved); err != nil {
		return "", err
	}
	return resolved.String(), nil
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func validateLinkFetchURL(parsed *url.URL) error {
	if parsed == nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return fmt.Errorf("invalid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("invalid URL scheme")
	}
	return nil
}

func dialPublicLinkHost(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ip, err := publicIPForHost(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: linkMetadataRequestTimeout}
	return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
}

func publicIPForHost(ctx context.Context, host string) (net.IP, error) {
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("hostname resolved to no addresses")
	}

	var selected net.IP
	for _, address := range addresses {
		ip := address.IP
		if ip == nil {
			return nil, fmt.Errorf("hostname resolved to invalid address")
		}
		if isBlockedLinkFetchIP(ip) {
			return nil, fmt.Errorf("hostname resolved to blocked address")
		}
		if selected == nil {
			selected = ip
		}
	}
	return selected, nil
}

func isBlockedLinkFetchIP(ip net.IP) bool {
	return ip.IsUnspecified() ||
		ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast()
}

func extractHTMLTitle(body string) string {
	match := linkTitlePattern.FindStringSubmatch(body)
	if len(match) < 2 {
		return ""
	}
	title := htmlstd.UnescapeString(match[1])
	title = strings.Join(strings.Fields(title), " ")
	return truncateString(title, 255)
}

func truncateString(value string, maxRunes int) string {
	if maxRunes < 1 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes])
}

func activityFields(event mutationDispatchEvent) activityMutationFields {
	switch event.EventType {
	case "attachment.created":
		fieldName := "attachment"
		asset := stringFromPayload(event.Payload, "asset")
		attachmentID := stringFromPayload(event.Payload, "attachment_id")
		return activityMutationFields{Verb: "created", Comment: "created an attachment", Field: &fieldName, NewValue: asset, NewIdentifier: attachmentID}
	case "attachment.deleted":
		fieldName := "attachment"
		attachmentID := stringFromPayload(event.Payload, "attachment_id")
		return activityMutationFields{Verb: "deleted", Comment: "deleted the attachment", Field: &fieldName, OldIdentifier: attachmentID}
	case "comment.created":
		return activityMutationFields{Verb: "created", Comment: "commented on the issue"}
	case "comment.deleted":
		fieldName := "comment"
		return activityMutationFields{Verb: "deleted", Comment: "deleted a comment", Field: &fieldName}
	case "comment.updated":
		fieldName := "comment"
		changed := changedFieldsFromPayload(event.Payload)
		if changed != "" {
			return activityMutationFields{Verb: "updated", Comment: "updated a comment", Field: &fieldName, NewValue: &changed}
		}
		return activityMutationFields{Verb: "updated", Comment: "updated a comment", Field: &fieldName}
	case "comment_reaction.created":
		fieldName := "reaction"
		reaction := stringFromPayload(event.Payload, "reaction")
		reactionID := stringFromPayload(event.Payload, "reaction_id")
		return activityMutationFields{Verb: "created", Comment: "added the reaction", Field: &fieldName, NewValue: reaction, NewIdentifier: reactionID}
	case "comment_reaction.deleted":
		fieldName := "reaction"
		reaction := stringFromPayload(event.Payload, "reaction")
		reactionID := stringFromPayload(event.Payload, "reaction_id")
		return activityMutationFields{Verb: "deleted", Comment: "removed the reaction", Field: &fieldName, OldValue: reaction, OldIdentifier: reactionID}
	case "link.created":
		return activityMutationFields{Verb: "created", Comment: "created a link"}
	case "link.deleted":
		fieldName := "link"
		return activityMutationFields{Verb: "deleted", Comment: "deleted a link", Field: &fieldName}
	case "link.updated":
		fieldName := "link"
		changed := changedFieldsFromPayload(event.Payload)
		if changed != "" {
			return activityMutationFields{Verb: "updated", Comment: "updated a link", Field: &fieldName, NewValue: &changed}
		}
		return activityMutationFields{Verb: "updated", Comment: "updated a link", Field: &fieldName}
	case "issue.created":
		return activityMutationFields{Verb: "created", Comment: "created the issue"}
	case "issue.deleted":
		return activityMutationFields{Verb: "deleted", Comment: "deleted the issue"}
	case "issue_reaction.created":
		fieldName := "reaction"
		reaction := stringFromPayload(event.Payload, "reaction")
		reactionID := stringFromPayload(event.Payload, "reaction_id")
		return activityMutationFields{Verb: "created", Comment: "added the reaction", Field: &fieldName, NewValue: reaction, NewIdentifier: reactionID}
	case "issue_reaction.deleted":
		fieldName := "reaction"
		reaction := stringFromPayload(event.Payload, "reaction")
		reactionID := stringFromPayload(event.Payload, "reaction_id")
		return activityMutationFields{Verb: "deleted", Comment: "removed the reaction", Field: &fieldName, OldValue: reaction, OldIdentifier: reactionID}
	case "issue.updated":
		fieldName := "work_item"
		changed := changedFieldsFromPayload(event.Payload)
		if changed != "" {
			return activityMutationFields{Verb: "updated", Comment: "updated the issue", Field: &fieldName, NewValue: &changed}
		}
		return activityMutationFields{Verb: "updated", Comment: "updated the issue", Field: &fieldName}
	default:
		fieldName := "event_type"
		return activityMutationFields{Verb: "updated", Comment: "processed work item mutation event", Field: &fieldName, NewValue: &event.EventType}
	}
}

func changedFieldsFromPayload(payload map[string]any) string {
	raw, ok := payload["changed_fields"].([]any)
	if !ok || len(raw) == 0 {
		return ""
	}
	values := make([]string, 0, len(raw))
	for _, value := range raw {
		text, ok := value.(string)
		if ok && text != "" {
			values = append(values, text)
		}
	}
	return strings.Join(values, ",")
}

func commentIDFromPayload(payload map[string]any) *string {
	return stringFromPayload(payload, "comment_id")
}

func stringFromPayload(payload map[string]any, key string) *string {
	raw, ok := payload[key].(string)
	if !ok || raw == "" {
		return nil
	}
	return &raw
}

func payloadString(payload map[string]any, key string) string {
	value := stringFromPayload(payload, key)
	if value == nil {
		return ""
	}
	return *value
}

func payloadStringFromNestedActivity(payload map[string]any, key string) string {
	rawActivity, ok := payload["activity"].(map[string]any)
	if !ok {
		return ""
	}
	raw, ok := rawActivity[key]
	if !ok || raw == nil {
		return ""
	}
	switch value := raw.(type) {
	case string:
		return value
	case *string:
		return derefString(value)
	default:
		return fmt.Sprint(value)
	}
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
