package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveAuthPreservesCommentsAndOtherFields(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "alice.yaml")

	original := `# account comment
name: "Alice"

# credential comment
auth:
  # sid_guard comment
  sid_guard: "old_sg"
  ttwid: "old_ttwid"
  expires_at: "2026-01-01T00:00:00Z"

# notify comment
notify:
  dingtalk:
    webhook: "https://oapi.dingtalk.com/robot/send?access_token=demo"
    secret: "SECdemo"
`
	if err := os.WriteFile(cfgPath, []byte(original), 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	err := SaveAuth(cfgPath, AuthConfig{
		SidGuard:          "new_sg_123",
		Ttwid:             "new_ttwid",
		OdinTT:            "new_odin",
		PassportCSRFToken: "new_csrf",
		DeviceID:          "1234567890123456",
		WebID:             "1234567890123456789",
		TeaUUID:           "1234567890123456",
		FP:                "verify_1234567890123456",
		ExpiresAt:         "2027-01-02T03:04:05+08:00",
	})
	if err != nil {
		t.Fatalf("SaveAuth failed: %v", err)
	}

	updatedBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read updated: %v", err)
	}
	updatedText := string(updatedBytes)

	for _, comment := range []string{"# account comment", "# credential comment", "# sid_guard comment", "# notify comment"} {
		if !strings.Contains(updatedText, comment) {
			t.Errorf("expected comment %q to be preserved, got:\n%s", comment, updatedText)
		}
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load updated failed: %v", err)
	}
	if loaded.Name != "Alice" {
		t.Fatalf("unexpected name: %q", loaded.Name)
	}
	if loaded.Auth.SidGuard != "new_sg_123" || loaded.Auth.Ttwid != "new_ttwid" || loaded.Auth.OdinTT != "new_odin" ||
		loaded.Auth.PassportCSRFToken != "new_csrf" || loaded.Auth.DeviceID != "1234567890123456" ||
		loaded.Auth.WebID != "1234567890123456789" || loaded.Auth.TeaUUID != "1234567890123456" ||
		loaded.Auth.FP != "verify_1234567890123456" || loaded.Auth.ExpiresAt != "2027-01-02T03:04:05+08:00" {
		t.Fatalf("unexpected auth: %+v", loaded.Auth)
	}
	if loaded.Notify.DingTalk == nil || loaded.Notify.DingTalk.Secret != "SECdemo" {
		t.Fatalf("notify section was altered: %+v", loaded.Notify.DingTalk)
	}
}

func TestSaveAuthCreatesNewFile(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "nested", "new.yaml")
	auth := AuthConfig{SidGuard: "sg_value", DeviceID: "1234567890123456"}
	if err := SaveAuth(cfgPath, auth); err != nil {
		t.Fatalf("SaveAuth failed: %v", err)
	}
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Auth.SidGuard != "sg_value" || loaded.Auth.DeviceID != "1234567890123456" {
		t.Fatalf("unexpected auth: %+v", loaded.Auth)
	}
	if loaded.DisplayName(cfgPath) != "new" {
		t.Fatalf("unexpected display name: %q", loaded.DisplayName(cfgPath))
	}
}

func TestDiscoverSkipsExamplesHiddenAndTmp(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"account.example.yaml",
		"demo.example.yml",
		".hidden.yaml",
		"temp.yaml.tmp",
		"b.yml",
		"a.yaml",
		"notes.txt",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("name: test\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	files, err := Discover(dir)
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d: %v", len(files), files)
	}
	if filepath.Base(files[0]) != "a.yaml" || filepath.Base(files[1]) != "b.yml" {
		t.Fatalf("unexpected order/files: %v", files)
	}
}
