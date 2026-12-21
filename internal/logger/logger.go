package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Logger writes daily-rotated logs into <dir>/YYYYMMDD.log.
// Entries on the same local date are appended to the same file;
// entries on a different date automatically switch to a new file.
type Logger struct {
	dir string
	now func() time.Time

	mu          sync.Mutex
	currentDate string
	file        *os.File
}

// New creates a Logger that writes into dir (e.g. "logs").
func New(dir string) *Logger {
	return &Logger{dir: dir, now: time.Now}
}

// Info writes an INFO level log line.
func (l *Logger) Info(format string, args ...any) { l.log("INFO", format, args...) }

// Warn writes a WARN level log line.
func (l *Logger) Warn(format string, args ...any) { l.log("WARN", format, args...) }

// Error writes an ERROR level log line.
func (l *Logger) Error(format string, args ...any) { l.log("ERROR", format, args...) }

// Close closes the currently open log file handle, if any.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	l.currentDate = ""
	return err
}

func (l *Logger) log(level, format string, args ...any) {
	if l == nil {
		return
	}
	ts := l.now().Local()
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("%s [%s] %s\n", ts.Format("2006-01-02 15:04:05.000"), level, msg)

	l.mu.Lock()
	defer l.mu.Unlock()

	if err := l.ensureFileLocked(ts); err != nil {
		fmt.Fprintf(os.Stderr, "写入日志文件失败: %v\n", err)
		return
	}
	if _, err := l.file.WriteString(line); err != nil {
		fmt.Fprintf(os.Stderr, "写入日志文件失败: %v\n", err)
	}
}

func (l *Logger) ensureFileLocked(ts time.Time) error {
	dateKey := ts.Format("20060102")
	if l.file != nil && l.currentDate == dateKey {
		return nil
	}
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
		l.currentDate = ""
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return fmt.Errorf("create log directory %q: %w", l.dir, err)
	}
	logPath := filepath.Join(l.dir, dateKey+".log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log file %q: %w", logPath, err)
	}
	l.file = f
	l.currentDate = dateKey
	return nil
}
