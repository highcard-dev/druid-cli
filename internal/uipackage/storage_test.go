package uipackage

import (
	"context"
	"net/url"
	"testing"

	"github.com/highcard-dev/daemon/internal/core/domain"
	"github.com/highcard-dev/daemon/internal/core/ports"
)

func testStorageConfig() Config {
	return Config{
		S3Config: S3Config{
			Bucket: "druid-ui", Region: "us-east-1", Endpoint: "https://s3.example.test",
			KeyPrefix: "/ui/artifacts/", AccessKey: "access", SecretKey: "secret", SessionToken: "session",
		},
		PublicBaseURL: "https://cdn.example.test/",
	}
}

func TestStorageCreatesMatchingUploadAndPublicURLs(t *testing.T) {
	storage := NewStorage(testStorageConfig())
	for _, namespace := range []string{"docker", "tenant-a", "tenant-b"} {
		for _, scope := range []domain.RuntimeUIPackageScope{domain.RuntimeUIPackageScopePrivate, domain.RuntimeUIPackageScopePublic} {
			upload, err := storage.CreateUIPackageUpload(context.Background(), ports.RuntimeUIPackageUploadAction{
				Namespace: namespace, RuntimeID: "runtime", Scope: scope, RequestID: "request",
			})
			if err != nil {
				t.Fatal(err)
			}
			key := "ui/artifacts/" + namespace + "/runtime/" + string(scope) + "/request/app.wasm"
			if upload.URL != "https://cdn.example.test/"+key {
				t.Fatalf("public URL = %q", upload.URL)
			}
			parsed, err := url.Parse(upload.UploadURL)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Path != "/druid-ui/"+key || parsed.Query().Get("X-Amz-Signature") == "" || parsed.Query().Get("X-Amz-Security-Token") != "session" {
				t.Fatal("upload URL did not sign the expected object with configured credentials")
			}
		}
	}
}

func TestStorageRejectsIncompleteConfiguration(t *testing.T) {
	for _, field := range []string{"bucket", "public URL", "region", "access key", "secret key"} {
		t.Run(field, func(t *testing.T) {
			config := testStorageConfig()
			switch field {
			case "bucket":
				config.Bucket = ""
			case "public URL":
				config.PublicBaseURL = ""
			case "region":
				config.Region = ""
			case "access key":
				config.AccessKey = ""
			case "secret key":
				config.SecretKey = ""
			}
			upload, err := NewStorage(config).CreateUIPackageUpload(context.Background(), ports.RuntimeUIPackageUploadAction{
				Namespace: "docker", RuntimeID: "runtime", Scope: domain.RuntimeUIPackageScopePrivate, RequestID: "request",
			})
			if err == nil || upload.UploadURL != "" || upload.URL != "" {
				t.Fatal("incomplete configuration produced an upload")
			}
		})
	}
}
