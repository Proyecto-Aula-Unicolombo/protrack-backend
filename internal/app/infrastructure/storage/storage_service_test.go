package storage_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/app/infrastructure/storage"
	"strings"
	"testing"
)

func TestStorageServiceLocalAndSHA256(t *testing.T) {
	tmpDir := t.TempDir()
	svc := storage.NewStorageService(config.StorageConfig{
		Provider:  "local",
		PublicURL: "/uploads",
		LocalDir:  tmpDir,
	})

	sample := []byte("fake-jpeg-pod-image-bytes")
	dataURI := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(sample)

	obj, err := svc.SaveMedia(dataURI, "pod")
	if err != nil {
		t.Fatalf("SaveMedia failed: %v", err)
	}
	if !strings.HasPrefix(obj.URL, "/uploads/pod/") {
		t.Fatalf("unexpected URL: %s", obj.URL)
	}
	if len(obj.SHA256Hash) != 64 {
		t.Fatalf("expected 64-char SHA256 hash for Ley 527 seal, got %q", obj.SHA256Hash)
	}
	diskPath := filepath.Join(tmpDir, filepath.FromSlash(obj.Key))
	if _, err := os.Stat(diskPath); err != nil {
		t.Fatalf("expected file on disk at %s: %v", diskPath, err)
	}
}
