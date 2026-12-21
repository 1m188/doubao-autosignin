package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// AccountConfig represents a single Doubao account configuration.
type AccountConfig struct {
	Name   string       `yaml:"name,omitempty"`
	Auth   AuthConfig   `yaml:"auth"`
	Notify NotifyConfig `yaml:"notify,omitempty"`
}

// AuthConfig stores the long-lived Doubao credential and related cookies/device parameters.
type AuthConfig struct {
	SidGuard          string `yaml:"sid_guard"`
	Ttwid             string `yaml:"ttwid,omitempty"`
	OdinTT            string `yaml:"odin_tt,omitempty"`
	PassportCSRFToken string `yaml:"passport_csrf_token,omitempty"`
	DeviceID          string `yaml:"device_id,omitempty"`
	WebID             string `yaml:"web_id,omitempty"`
	TeaUUID           string `yaml:"tea_uuid,omitempty"`
	FP                string `yaml:"fp,omitempty"`
	ExpiresAt         string `yaml:"expires_at,omitempty"`
}

// NotifyConfig groups per-account notification channels.
type NotifyConfig struct {
	DingTalk *DingTalkConfig `yaml:"dingtalk,omitempty"`
}

// DingTalkConfig configures a DingTalk custom robot webhook.
type DingTalkConfig struct {
	Webhook string `yaml:"webhook,omitempty"`
	Secret  string `yaml:"secret,omitempty"`
}

// DisplayName returns the configured account name, falling back to the filename stem.
func (c *AccountConfig) DisplayName(filePath string) string {
	if name := strings.TrimSpace(c.Name); name != "" {
		return name
	}
	base := filepath.Base(filePath)
	ext := filepath.Ext(base)
	return strings.TrimSuffix(base, ext)
}

// Validate checks that the minimal credential needed for signin is present.
func (c *AccountConfig) Validate() error {
	if strings.TrimSpace(c.Auth.SidGuard) == "" {
		return fmt.Errorf("auth.sid_guard 为空，请先执行 login")
	}
	return nil
}

// ExpireTime parses auth.expires_at; returns zero time when absent or invalid.
func (c *AccountConfig) ExpireTime() time.Time {
	raw := strings.TrimSpace(c.Auth.ExpiresAt)
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return time.Time{}
}
