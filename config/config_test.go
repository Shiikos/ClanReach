package config

import (
	"path/filepath"
	"testing"
)

func TestAttachmentsDir(t *testing.T) {
	t.Setenv("DATABASE_PATH", filepath.Join("data", "data.db"))
	if c, err := Load(); err != nil || c.AttachmentsDir != filepath.Join("data", "attachments") || c.AttachmentMaxMB != 10 || c.AttachmentTotalMaxMB != 20 {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []string{"uploads", "./uploads/x", "web/static"} {
		t.Setenv("ATTACHMENTS_DIR", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("%s 应该不让用", bad)
		}
	}
}
