package signer

import (
	"strings"
	"testing"
)

func TestSignerAppendsBogus(t *testing.T) {
	sg, err := New()
	if err != nil {
		t.Fatalf("New signer failed: %v", err)
	}
	raw := "https://www.doubao.com/alice/ug/campaign/landing/checkin?aid=582478&msToken=abc123"
	signed, err := sg.SignURL(raw, "sid_guard=test; msToken=abc123")
	if err != nil {
		t.Fatalf("SignURL failed: %v", err)
	}
	if !strings.HasPrefix(signed, raw) {
		t.Fatalf("signed URL changed original prefix:\nraw:    %s\nsigned: %s", raw, signed)
	}
	idx := strings.Index(signed, "a_bogus=")
	if idx < 0 || idx <= len(raw) {
		t.Fatalf("a_bogus missing from signed URL: %s", signed)
	}
	if len(signed)-idx < len("a_bogus=")+16 {
		t.Fatalf("a_bogus value too short: %s", signed)
	}
}
