package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMinioStorageRequiresExplicitEndpoint(t *testing.T) {
	cfg := StorageConfig{
		AccessKeyID: "access-key",
		SecretKey:   "secret-key",
		Bucket:      "uploads",
		UseMinio:    true,
	}
	request := httptest.NewRequest("POST", "http://attacker.example/upload", nil)

	_, err := cfg.presignPost(request, "workspace/spec.pdf", "application/pdf", 1024)
	if err == nil || !strings.Contains(err.Error(), "endpoint url is required") {
		t.Fatalf("presignPost() error = %v, want endpoint requirement", err)
	}
}
