package uipackage

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/highcard-dev/daemon/internal/core/ports"
)

type Config struct {
	S3Config
	PublicBaseURL string
}

// Storage owns UI artifact configuration and signing independently of the runtime.
type Storage struct {
	config Config
}

func NewStorage(config Config) *Storage {
	return &Storage{config: config}
}

func (s *Storage) CreateUIPackageUpload(ctx context.Context, action ports.RuntimeUIPackageUploadAction) (ports.RuntimeUIPackageUpload, error) {
	config := s.config
	if config.Bucket == "" || config.PublicBaseURL == "" || config.Region == "" || config.AccessKey == "" || config.SecretKey == "" {
		return ports.RuntimeUIPackageUpload{}, fmt.Errorf("UI publishing requires S3 bucket, public URL, region, access key, and secret key configuration")
	}
	key := path.Join(action.Namespace, action.RuntimeID, string(action.Scope), action.RequestID, "app.wasm")
	uploadURL, err := PresignPut(ctx, key, config.S3Config)
	if err != nil {
		return ports.RuntimeUIPackageUpload{}, err
	}
	return ports.RuntimeUIPackageUpload{
		UploadURL: uploadURL,
		URL:       strings.TrimRight(config.PublicBaseURL, "/") + "/" + path.Join(strings.Trim(config.KeyPrefix, "/"), key),
	}, nil
}
