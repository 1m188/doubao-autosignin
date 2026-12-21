package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Discover resolves a single YAML config file or scans a directory for
// top-level *.yaml / *.yml files, skipping hidden, temporary, and example files.
func Discover(target string) ([]string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("stat config path %q: %w", target, err)
	}
	if !info.IsDir() {
		return []string{target}, nil
	}

	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, fmt.Errorf("read config directory %q: %w", target, err)
	}

	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isAccountYAML(name) {
			continue
		}
		files = append(files, filepath.Join(target, name))
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no account *.yaml/*.yml files found in %q", target)
	}
	return files, nil
}

func isAccountYAML(name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".tmp") {
		return false
	}
	if strings.HasSuffix(lower, ".example.yaml") || strings.HasSuffix(lower, ".example.yml") {
		return false
	}
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

// Load reads and validates a single YAML account configuration file.
func Load(path string) (*AccountConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}

	var cfg AccountConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse YAML config %q: %w", path, err)
	}
	return &cfg, nil
}

// SaveAuth atomically updates only the auth section of a YAML config file,
// preserving existing comments, formatting, and all other fields.
// If the file does not exist yet, a new config file is created.
func SaveAuth(path string, auth AuthConfig) error {
	var doc yaml.Node
	existing, err := os.ReadFile(path)
	switch {
	case err == nil && len(bytes.TrimSpace(existing)) > 0:
		if err := yaml.Unmarshal(existing, &doc); err != nil {
			return fmt.Errorf("parse existing YAML %q before update: %w", path, err)
		}
	case err == nil || errors.Is(err, os.ErrNotExist):
		initial := AccountConfig{Auth: auth}
		raw, mErr := marshalYAML(&initial)
		if mErr != nil {
			return mErr
		}
		return atomicWriteFile(path, raw)
	default:
		return fmt.Errorf("read config %q before update: %w", path, err)
	}

	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("config %q: root YAML node must be a mapping", path)
	}

	root := doc.Content[0]
	authNode := ensureMappingValue(root, "auth")
	setStringField(authNode, "sid_guard", auth.SidGuard)
	setStringField(authNode, "ttwid", auth.Ttwid)
	setStringField(authNode, "odin_tt", auth.OdinTT)
	setStringField(authNode, "passport_csrf_token", auth.PassportCSRFToken)
	setStringField(authNode, "device_id", auth.DeviceID)
	setStringField(authNode, "web_id", auth.WebID)
	setStringField(authNode, "tea_uuid", auth.TeaUUID)
	setStringField(authNode, "fp", auth.FP)
	setStringField(authNode, "expires_at", auth.ExpiresAt)

	out, err := marshalYAML(&doc)
	if err != nil {
		return err
	}
	return atomicWriteFile(path, out)
}

func ensureMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			val := mapping.Content[i+1]
			if val.Kind != yaml.MappingNode {
				val.Kind = yaml.MappingNode
				val.Tag = "!!map"
				val.Value = ""
				val.Content = nil
			}
			return val
		}
	}
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	valNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	mapping.Content = append(mapping.Content, keyNode, valNode)
	return valNode
}

func setStringField(mapping *yaml.Node, key, value string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			val := mapping.Content[i+1]
			val.Kind = yaml.ScalarNode
			val.Tag = "!!str"
			val.Value = value
			val.Style = yaml.DoubleQuotedStyle
			return
		}
	}
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	valNode := &yaml.Node{
		Kind:  yaml.ScalarNode,
		Tag:   "!!str",
		Value: value,
		Style: yaml.DoubleQuotedStyle,
	}
	mapping.Content = append(mapping.Content, keyNode, valNode)
}

func marshalYAML(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("encode YAML: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("close YAML encoder: %w", err)
	}
	return buf.Bytes(), nil
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".doubao-autosignin-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %q: %w", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file %q: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config %q: %w", path, err)
	}
	cleanup = false
	return nil
}
