package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoggerAppendsSameDayAndSplitsAcrossDays(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	cur := time.Date(2026, 12, 8, 9, 0, 0, 0, time.Local)

	l := New(dir)
	l.now = func() time.Time { return cur }
	defer l.Close()

	l.Info("first entry")
	cur = time.Date(2026, 12, 8, 18, 30, 0, 0, time.Local)
	l.Warn("second entry")

	cur = time.Date(2026, 12, 9, 8, 15, 0, 0, time.Local)
	l.Error("next day entry")

	if err := l.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Simulate a second process run on the same day (20261209) appending to the existing file.
	l2 := New(dir)
	l2.now = func() time.Time { return time.Date(2026, 12, 9, 20, 0, 0, 0, time.Local) }
	l2.Info("second run same day")
	if err := l2.Close(); err != nil {
		t.Fatalf("Close l2 failed: %v", err)
	}

	day1Bytes, err := os.ReadFile(filepath.Join(dir, "20261208.log"))
	if err != nil {
		t.Fatalf("read 20261208.log: %v", err)
	}
	day1 := string(day1Bytes)
	if !strings.Contains(day1, "[INFO] first entry") || !strings.Contains(day1, "[WARN] second entry") {
		t.Fatalf("unexpected 20261208.log content:\n%s", day1)
	}
	if strings.Contains(day1, "next day entry") {
		t.Fatalf("20261208.log should not contain next day entry:\n%s", day1)
	}

	day2Bytes, err := os.ReadFile(filepath.Join(dir, "20261209.log"))
	if err != nil {
		t.Fatalf("read 20261209.log: %v", err)
	}
	day2 := string(day2Bytes)
	if !strings.Contains(day2, "[ERROR] next day entry") || !strings.Contains(day2, "[INFO] second run same day") {
		t.Fatalf("unexpected 20261209.log content:\n%s", day2)
	}
}
