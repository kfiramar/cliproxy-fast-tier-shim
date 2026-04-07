package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMaybeInjectFastTierInjectsWhenEnabled(t *testing.T) {
	handler := proxyHandler{
		cfg: config{
			fastTierToggleFile:    filepath.Join(t.TempDir(), "fast-tier-mode"),
			fastTierDefaultOn:     true,
			fastTierPaths:         csvSet("/v1/responses"),
			fastTierModelPrefixes: csvListLower("gpt-,o1,o3,o4"),
		},
	}

	payload := decodePayload(t, handler.maybeInjectFastTier("/v1/responses", "application/json", []byte(`{"model":"gpt-5.4","input":"ok"}`)))
	if got := payload["service_tier"]; got != "priority" {
		t.Fatalf("expected service_tier=priority, got %#v", got)
	}
}

func TestMaybeInjectFastTierSkipsWhenDisabled(t *testing.T) {
	toggleFile := filepath.Join(t.TempDir(), "fast-tier-mode")
	if err := os.WriteFile(toggleFile, []byte("off\n"), 0o600); err != nil {
		t.Fatalf("write toggle file: %v", err)
	}

	handler := proxyHandler{
		cfg: config{
			fastTierToggleFile:    toggleFile,
			fastTierDefaultOn:     true,
			fastTierPaths:         csvSet("/v1/responses"),
			fastTierModelPrefixes: csvListLower("gpt-,o1,o3,o4"),
		},
	}

	payload := decodePayload(t, handler.maybeInjectFastTier("/v1/responses", "application/json", []byte(`{"model":"gpt-5.4","input":"ok"}`)))
	if _, exists := payload["service_tier"]; exists {
		t.Fatalf("expected service_tier to be absent when toggle is off, got %#v", payload["service_tier"])
	}
}

func TestMaybeInjectFastTierPreservesExplicitServiceTier(t *testing.T) {
	handler := proxyHandler{
		cfg: config{
			fastTierToggleFile:    filepath.Join(t.TempDir(), "fast-tier-mode"),
			fastTierDefaultOn:     true,
			fastTierPaths:         csvSet("/v1/responses"),
			fastTierModelPrefixes: csvListLower("gpt-,o1,o3,o4"),
		},
	}

	payload := decodePayload(t, handler.maybeInjectFastTier("/v1/responses", "application/json", []byte(`{"model":"gpt-5.4","service_tier":"default","input":"ok"}`)))
	if got := payload["service_tier"]; got != "default" {
		t.Fatalf("expected explicit service_tier to be preserved, got %#v", got)
	}
}

func decodePayload(t *testing.T, body []byte) map[string]any {
	t.Helper()

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	return payload
}
