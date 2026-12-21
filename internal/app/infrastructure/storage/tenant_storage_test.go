package storage_test

import (
	"encoding/base64"
	"protrack-backend/internal/app/infrastructure/config"
	"protrack-backend/internal/app/infrastructure/storage"
	"strings"
	"testing"
)

func TestTenantPrefixedStorageAndKeyExtraction(t *testing.T) {
	tmpDir := t.TempDir()
	svc := storage.NewStorageService(config.StorageConfig{
		Provider:  "local",
		PublicURL: "/uploads",
		LocalDir:  tmpDir,
	})

	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("png-data"))
	obj, err := svc.SaveMediaForTenant(42, dataURI, "pod")
	if err != nil {
		t.Fatalf("SaveMediaForTenant failed: %v", err)
	}
	if !strings.HasPrefix(obj.Key, "tenants/42/pod/") {
		t.Fatalf("expected tenant-prefixed key, got %q", obj.Key)
	}
	tid, ok := storage.ExtractTenantIDFromKey(obj.Key)
	if !ok || tid != 42 {
		t.Fatalf("expected ExtractTenantIDFromKey=42, got (%d, %v)", tid, ok)
	}
	if _, ok := storage.ExtractTenantIDFromKey("pod/legacy.jpg"); ok {
		t.Fatal("legacy non-tenant key must not return tenant ID")
	}
}
