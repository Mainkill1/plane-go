package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr                string
	DatabaseURL         string
	DjangoInternalURL   string
	Mode                string
	QueryTimeout        time.Duration
	AuthTimeout         time.Duration
	DispatcherInterval  time.Duration
	DispatcherBatchSize int
	DefaultPageSize     int
	MaxPageSize         int
	Storage             StorageConfig
}

type StorageConfig struct {
	AccessKeyID      string
	SecretAccessKey  string
	Bucket           string
	Region           string
	EndpointURL      string
	UseMinio         bool
	MinioEndpointSSL bool
	SignedURLTTL     time.Duration
	FileSizeLimit    int64
}

func Load() (Config, error) {
	port := env("WORK_ITEM_QUERY_PORT", env("PORT", "8090"))
	addr := env("WORK_ITEM_QUERY_ADDR", ":"+strings.TrimPrefix(port, ":"))

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}

	queryTimeout, err := durationEnv("WORK_ITEM_QUERY_QUERY_TIMEOUT", 5*time.Second)
	if err != nil {
		return Config{}, err
	}

	authTimeout, err := durationEnv("WORK_ITEM_QUERY_AUTH_TIMEOUT", 3*time.Second)
	if err != nil {
		return Config{}, err
	}

	dispatcherInterval, err := durationEnv("WORK_ITEM_DISPATCHER_INTERVAL", 2*time.Second)
	if err != nil {
		return Config{}, err
	}

	dispatcherBatchSize, err := intEnv("WORK_ITEM_DISPATCHER_BATCH_SIZE", 100)
	if err != nil {
		return Config{}, err
	}
	if dispatcherBatchSize < 1 {
		return Config{}, fmt.Errorf("WORK_ITEM_DISPATCHER_BATCH_SIZE must be positive")
	}

	maxPageSize, err := intEnv("WORK_ITEM_QUERY_MAX_PAGE_SIZE", 200)
	if err != nil {
		return Config{}, err
	}
	if maxPageSize < 1 {
		return Config{}, fmt.Errorf("WORK_ITEM_QUERY_MAX_PAGE_SIZE must be positive")
	}

	defaultPageSize, err := intEnv("WORK_ITEM_QUERY_DEFAULT_PAGE_SIZE", 50)
	if err != nil {
		return Config{}, err
	}
	if defaultPageSize < 1 || defaultPageSize > maxPageSize {
		return Config{}, fmt.Errorf("WORK_ITEM_QUERY_DEFAULT_PAGE_SIZE must be between 1 and %d", maxPageSize)
	}

	signedURLTTLSeconds, err := intEnv("SIGNED_URL_EXPIRATION", 3600)
	if err != nil {
		return Config{}, err
	}
	if signedURLTTLSeconds < 1 {
		return Config{}, fmt.Errorf("SIGNED_URL_EXPIRATION must be positive")
	}
	fileSizeLimit, err := intEnv("FILE_SIZE_LIMIT", 5242880)
	if err != nil {
		return Config{}, err
	}
	if fileSizeLimit < 1 {
		return Config{}, fmt.Errorf("FILE_SIZE_LIMIT must be positive")
	}

	return Config{
		Addr:                addr,
		DatabaseURL:         databaseURL,
		DjangoInternalURL:   strings.TrimRight(env("PLANE_API_INTERNAL_URL", "http://api:8000"), "/"),
		Mode:                env("WORK_ITEM_QUERY_MODE", "http"),
		QueryTimeout:        queryTimeout,
		AuthTimeout:         authTimeout,
		DispatcherInterval:  dispatcherInterval,
		DispatcherBatchSize: dispatcherBatchSize,
		DefaultPageSize:     defaultPageSize,
		MaxPageSize:         maxPageSize,
		Storage: StorageConfig{
			AccessKeyID:      env("AWS_ACCESS_KEY_ID", "access-key"),
			SecretAccessKey:  env("AWS_SECRET_ACCESS_KEY", "secret-key"),
			Bucket:           env("AWS_S3_BUCKET_NAME", "uploads"),
			Region:           env("AWS_REGION", ""),
			EndpointURL:      env("AWS_S3_ENDPOINT_URL", env("MINIO_ENDPOINT_URL", "")),
			UseMinio:         env("USE_MINIO", "0") == "1",
			MinioEndpointSSL: env("MINIO_ENDPOINT_SSL", "0") == "1",
			SignedURLTTL:     time.Duration(signedURLTTLSeconds) * time.Second,
			FileSizeLimit:    int64(fileSizeLimit),
		},
	}, nil
}

func env(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration: %w", key, err)
	}
	return value, nil
}

func intEnv(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return value, nil
}
