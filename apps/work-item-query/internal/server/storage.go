package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
)

type StorageConfig struct {
	AccessKeyID   string
	SecretKey     string
	Bucket        string
	Region        string
	EndpointURL   string
	UseMinio      bool
	MinioSSL      bool
	SignedURLTTL  time.Duration
	FileSizeLimit int64
	AllowedMIMEs  map[string]struct{}
	Clock         func() time.Time
}

type presignedPost struct {
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields"`
}

func (cfg StorageConfig) withDefaults() StorageConfig {
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.SignedURLTTL <= 0 {
		cfg.SignedURLTTL = time.Hour
	}
	if cfg.FileSizeLimit <= 0 {
		cfg.FileSizeLimit = 5 * 1024 * 1024
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.AllowedMIMEs == nil {
		cfg.AllowedMIMEs = defaultAllowedAttachmentMIMEs()
	}
	return cfg
}

func (cfg StorageConfig) validate() error {
	if cfg.AccessKeyID == "" || cfg.SecretKey == "" || cfg.Bucket == "" {
		return errors.New("storage access key, secret key, and bucket are required")
	}
	return nil
}

func (cfg StorageConfig) presignPost(r *http.Request, objectName, contentType string, fileSize int64) (presignedPost, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return presignedPost{}, err
	}
	now := cfg.Clock().UTC()
	date := now.Format("20060102")
	amzDate := now.Format("20060102T150405Z")
	credential := cfg.AccessKeyID + "/" + cfg.credentialScope(date)

	conditions := []any{
		map[string]string{"bucket": cfg.Bucket},
		[]any{"content-length-range", 1, fileSize},
		map[string]string{"Content-Type": contentType},
		map[string]string{"key": objectName},
		map[string]string{"x-amz-algorithm": "AWS4-HMAC-SHA256"},
		map[string]string{"x-amz-credential": credential},
		map[string]string{"x-amz-date": amzDate},
	}
	policy, err := json.Marshal(map[string]any{
		"expiration": now.Add(cfg.SignedURLTTL).Format("2006-01-02T15:04:05Z"),
		"conditions": conditions,
	})
	if err != nil {
		return presignedPost{}, err
	}
	encodedPolicy := base64.StdEncoding.EncodeToString(policy)
	signature := hex.EncodeToString(hmacSHA256(cfg.signingKey(date), encodedPolicy))

	return presignedPost{
		URL: cfg.storageBaseURL(r),
		Fields: map[string]string{
			"key":              objectName,
			"Content-Type":     contentType,
			"x-amz-algorithm":  "AWS4-HMAC-SHA256",
			"x-amz-credential": credential,
			"x-amz-date":       amzDate,
			"policy":           encodedPolicy,
			"x-amz-signature":  signature,
		},
	}, nil
}

func (cfg StorageConfig) presignGet(r *http.Request, objectName, disposition, filename string) (string, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return "", err
	}
	now := cfg.Clock().UTC()
	date := now.Format("20060102")
	amzDate := now.Format("20060102T150405Z")
	base, canonicalURI, err := cfg.objectURLParts(r, objectName)
	if err != nil {
		return "", err
	}
	parsedBase, err := url.Parse(base)
	if err != nil {
		return "", err
	}

	query := map[string]string{
		"X-Amz-Algorithm":              "AWS4-HMAC-SHA256",
		"X-Amz-Credential":             cfg.AccessKeyID + "/" + cfg.credentialScope(date),
		"X-Amz-Date":                   amzDate,
		"X-Amz-Expires":                fmt.Sprintf("%d", int(cfg.SignedURLTTL.Seconds())),
		"X-Amz-SignedHeaders":          "host",
		"response-content-disposition": contentDisposition(disposition, filename),
	}
	canonicalQuery := canonicalQueryString(query)
	host := parsedBase.Host
	canonicalRequest := strings.Join([]string{
		http.MethodGet,
		canonicalURI,
		canonicalQuery,
		"host:" + host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	hashedRequest := sha256Hex([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		cfg.credentialScope(date),
		hashedRequest,
	}, "\n")
	signature := hex.EncodeToString(hmacSHA256(cfg.signingKey(date), stringToSign))
	return base + "?" + canonicalQuery + "&X-Amz-Signature=" + signature, nil
}

func (cfg StorageConfig) credentialScope(date string) string {
	return date + "/" + cfg.Region + "/s3/aws4_request"
}

func (cfg StorageConfig) signingKey(date string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+cfg.SecretKey), date)
	kRegion := hmacSHA256(kDate, cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	return hmacSHA256(kService, "aws4_request")
}

func (cfg StorageConfig) storageBaseURL(r *http.Request) string {
	endpoint := strings.TrimRight(cfg.EndpointURL, "/")
	if endpoint == "" && cfg.UseMinio && r != nil {
		scheme := "http"
		if cfg.MinioSSL || r.TLS != nil {
			scheme = "https"
		}
		endpoint = scheme + "://" + r.Host
	}
	if endpoint != "" {
		return endpoint + "/" + cfg.Bucket
	}
	if cfg.Region == "us-east-1" || cfg.Region == "" {
		return "https://" + cfg.Bucket + ".s3.amazonaws.com"
	}
	return "https://" + cfg.Bucket + ".s3." + cfg.Region + ".amazonaws.com"
}

func (cfg StorageConfig) objectURLParts(r *http.Request, objectName string) (base string, canonicalURI string, err error) {
	endpoint := strings.TrimRight(cfg.EndpointURL, "/")
	encodedKey := encodePath(objectName)
	if endpoint == "" && cfg.UseMinio && r != nil {
		scheme := "http"
		if cfg.MinioSSL || r.TLS != nil {
			scheme = "https"
		}
		endpoint = scheme + "://" + r.Host
	}
	if endpoint != "" {
		base = endpoint + "/" + cfg.Bucket + "/" + encodedKey
		canonicalURI = "/" + uriEncode(cfg.Bucket) + "/" + encodedKey
		return base, canonicalURI, nil
	}
	if cfg.Region == "us-east-1" || cfg.Region == "" {
		base = "https://" + cfg.Bucket + ".s3.amazonaws.com/" + encodedKey
	} else {
		base = "https://" + cfg.Bucket + ".s3." + cfg.Region + ".amazonaws.com/" + encodedKey
	}
	return base, "/" + encodedKey, nil
}

func canonicalQueryString(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, uriEncode(key)+"="+uriEncode(values[key]))
	}
	return strings.Join(parts, "&")
}

func contentDisposition(disposition, filename string) string {
	if disposition == "" {
		disposition = "inline"
	}
	if filename == "" {
		return disposition
	}
	return disposition + "; filename*=UTF-8''" + uriEncode(filename)
}

func encodePath(value string) string {
	cleaned := path.Clean("/" + value)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "." {
		return ""
	}
	segments := strings.Split(cleaned, "/")
	for i, segment := range segments {
		segments[i] = uriEncode(segment)
	}
	return strings.Join(segments, "/")
}

func uriEncode(value string) string {
	escaped := url.QueryEscape(value)
	escaped = strings.ReplaceAll(escaped, "+", "%20")
	escaped = strings.ReplaceAll(escaped, "%7E", "~")
	return escaped
}

func sha256Hex(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}
