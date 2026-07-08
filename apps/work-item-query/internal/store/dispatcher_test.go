package store

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExtractHTMLTitle(t *testing.T) {
	title := extractHTMLTitle(`
		<!doctype html>
		<html>
			<head><title> Plane &amp; Work Items
			</title></head>
			<body></body>
		</html>
	`)
	if title != "Plane & Work Items" {
		t.Fatalf("title = %q, want Plane & Work Items", title)
	}
}

func TestExtractHTMLTitleTruncatesToColumnLimit(t *testing.T) {
	longTitle := strings.Repeat("a", 300)
	title := extractHTMLTitle("<title>" + longTitle + "</title>")
	if len([]rune(title)) != 255 {
		t.Fatalf("len(title) = %d, want 255", len([]rune(title)))
	}
}

func TestExtractFaviconHrefResolvesRelativeIcon(t *testing.T) {
	body := `<html><head><link rel="shortcut icon" href="/assets/favicon.png"></head></html>`
	href := extractFaviconHref("https://example.com/docs/page", body)
	if href != "https://example.com/assets/favicon.png" {
		t.Fatalf("href = %q, want https://example.com/assets/favicon.png", href)
	}
}

func TestCrawlIssueLinkMetadataIncludesFaviconDataURI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>Plane Local</title><link rel="icon" href="/favicon.png"></head></html>`))
		case "/favicon.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{1, 2, 3})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	originalClient := linkMetadataHTTPClient
	linkMetadataHTTPClient = server.Client()
	defer func() {
		linkMetadataHTTPClient = originalClient
	}()

	title, metadataBytes, err := crawlIssueLinkMetadata(context.Background(), server.URL+"/")
	if err != nil {
		t.Fatalf("crawlIssueLinkMetadata() error = %v", err)
	}
	if title != "Plane Local" {
		t.Fatalf("title = %q, want Plane Local", title)
	}

	var metadata map[string]any
	if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
		t.Fatalf("metadata JSON error = %v", err)
	}
	if metadata["title"] != "Plane Local" {
		t.Fatalf("metadata title = %#v, want Plane Local", metadata["title"])
	}
	if metadata["url"] != server.URL+"/" {
		t.Fatalf("metadata url = %#v, want %q", metadata["url"], server.URL+"/")
	}
	if metadata["favicon_url"] != server.URL+"/favicon.png" {
		t.Fatalf("metadata favicon_url = %#v, want %q", metadata["favicon_url"], server.URL+"/favicon.png")
	}
	if metadata["favicon"] != "data:image/png;base64,AQID" {
		t.Fatalf("metadata favicon = %#v, want data:image/png;base64,AQID", metadata["favicon"])
	}
}

func TestLinkMetadataRequestedQueuesMetadataWithoutActivity(t *testing.T) {
	event := mutationDispatchEvent{
		EventType: "link.metadata_requested",
		Payload: map[string]any{
			"link_id": "00000000-0000-0000-0000-000000000001",
		},
	}

	if shouldInsertIssueActivity(event) {
		t.Fatal("link.metadata_requested should not create an issue activity")
	}
	metadataEvent, ok := linkMetadataEventFromMutation(event)
	if !ok {
		t.Fatal("link.metadata_requested should queue link metadata work")
	}
	if metadataEvent.LinkID != "00000000-0000-0000-0000-000000000001" {
		t.Fatalf("metadataEvent.LinkID = %q", metadataEvent.LinkID)
	}
}

func TestLinkCreatedDoesNotQueueMetadataDirectly(t *testing.T) {
	event := mutationDispatchEvent{
		EventType: "link.created",
		Payload: map[string]any{
			"link_id": "00000000-0000-0000-0000-000000000001",
		},
	}
	if !shouldInsertIssueActivity(event) {
		t.Fatal("link.created should create an issue activity")
	}
	if _, ok := linkMetadataEventFromMutation(event); ok {
		t.Fatal("link.created should not queue metadata directly")
	}
}

func TestMutationRetryDelaySeconds(t *testing.T) {
	tests := map[int]int{
		0:  5,
		1:  5,
		2:  30,
		3:  120,
		4:  600,
		5:  1800,
		6:  3600,
		99: 3600,
	}
	for attempt, want := range tests {
		if got := mutationRetryDelaySeconds(attempt); got != want {
			t.Fatalf("mutationRetryDelaySeconds(%d) = %d, want %d", attempt, got, want)
		}
	}
}

func TestBlockedLinkFetchIP(t *testing.T) {
	blocked := []string{
		"0.0.0.0",
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"::1",
		"fc00::1",
		"fe80::1",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("invalid test IP %q", raw)
		}
		if !isBlockedLinkFetchIP(ip) {
			t.Fatalf("isBlockedLinkFetchIP(%s) = false, want true", raw)
		}
	}

	public := net.ParseIP("8.8.8.8")
	if public == nil {
		t.Fatal("invalid public test IP")
	}
	if isBlockedLinkFetchIP(public) {
		t.Fatal("isBlockedLinkFetchIP(8.8.8.8) = true, want false")
	}
}
