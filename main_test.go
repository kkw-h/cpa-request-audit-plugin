package main

import (
	"strings"
	"testing"
)

func TestMarkResponseCompletedExtractsOpenAIUsage(t *testing.T) {
	ev := &AuditEvent{}
	body := []byte(`{"usage":{"prompt_tokens":22,"completion_tokens":6,"total_tokens":28}}`)
	metadata := map[string]any{"selected_auth_id": "openai-compatibility:qiniu:d45a88168bbc"}

	markResponseCompleted(ev, 200, body, metadata)

	if ev.Status != "completed" {
		t.Fatalf("status = %q, want completed", ev.Status)
	}
	if ev.CompletedAt == nil {
		t.Fatal("completed_at should be set")
	}
	if ev.Failed {
		t.Fatal("failed should be false for 200 response")
	}
	if ev.Provider != "openai-compatible-qiniu" {
		t.Fatalf("provider = %q, want openai-compatible-qiniu", ev.Provider)
	}
	if ev.Usage.InputTokens != 22 || ev.Usage.OutputTokens != 6 || ev.Usage.TotalTokens != 28 {
		t.Fatalf("usage = %+v, want 22/6/28", ev.Usage)
	}
}

func TestMarkResponseCompletedExtractsAnthropicUsage(t *testing.T) {
	ev := &AuditEvent{}
	body := []byte(`{
  "usage": {
    "input_tokens": 663,
    "cache_creation_input_tokens": 1902,
    "cache_read_input_tokens": 0,
    "output_tokens": 27,
    "output_tokens_details": {"thinking_tokens": 0}
  }
}`)

	markResponseCompleted(ev, 200, body, nil)

	if ev.Usage.InputTokens != 663 {
		t.Fatalf("input_tokens = %d, want 663", ev.Usage.InputTokens)
	}
	if ev.Usage.OutputTokens != 27 {
		t.Fatalf("output_tokens = %d, want 27", ev.Usage.OutputTokens)
	}
	if ev.Usage.CacheCreationTokens != 1902 {
		t.Fatalf("cache_creation_tokens = %d, want 1902", ev.Usage.CacheCreationTokens)
	}
	if ev.Usage.CacheReadTokens != 0 {
		t.Fatalf("cache_read_tokens = %d, want 0", ev.Usage.CacheReadTokens)
	}
	if ev.Usage.TotalTokens != 2592 {
		t.Fatalf("total_tokens = %d, want 2592", ev.Usage.TotalTokens)
	}
}

func TestMergeUsageSnapshotPreservesExistingValuesWhenIncomingIsZero(t *testing.T) {
	existing := UsageSnapshot{
		InputTokens:         663,
		OutputTokens:        27,
		CacheCreationTokens: 1902,
		TotalTokens:         2592,
	}
	incoming := UsageSnapshot{
		OutputTokens: 30,
	}

	merged := mergeUsageSnapshot(existing, incoming)

	if merged.InputTokens != 663 || merged.CacheCreationTokens != 1902 || merged.TotalTokens != 2592 {
		t.Fatalf("zero incoming values overwrote existing usage: %+v", merged)
	}
	if merged.OutputTokens != 30 {
		t.Fatalf("output_tokens = %d, want incoming value 30", merged.OutputTokens)
	}
}

func TestResourceHTMLFormatsFailureBeforeRendering(t *testing.T) {
	html := resourceHTML()
	if !strings.Contains(html, `section("Failure", formatFailure(ev.failure_body), "failure")`) {
		t.Fatal("Failure section should render through formatFailure")
	}
	if !strings.Contains(html, "function decodeHTMLEntities") || !strings.Contains(html, "function formatFailure") {
		t.Fatal("Failure formatter should decode HTML entities and format JSON")
	}
}

func TestFillUsageFromGrokResponsesSSE(t *testing.T) {
	ev := &AuditEvent{}
	body := []byte(`data: {"sequence_number":33,"type":"response.output_item.done","item":{"type":"function_call"}}

event: response.completed
data: {"sequence_number":34,"type":"response.completed","response":{"model":"grok-4.5-build","usage":{"input_tokens":141457,"input_tokens_details":{"cached_tokens":141184},"output_tokens":227,"output_tokens_details":{"reasoning_tokens":224},"total_tokens":141684}}}

`)

	fillUsageFromResponse(ev, body)

	if ev.Usage.InputTokens != 141457 {
		t.Fatalf("input_tokens = %d, want 141457", ev.Usage.InputTokens)
	}
	if ev.Usage.OutputTokens != 227 {
		t.Fatalf("output_tokens = %d, want 227", ev.Usage.OutputTokens)
	}
	if ev.Usage.CachedTokens != 141184 {
		t.Fatalf("cached_tokens = %d, want 141184", ev.Usage.CachedTokens)
	}
	if ev.Usage.ReasoningTokens != 224 {
		t.Fatalf("reasoning_tokens = %d, want 224", ev.Usage.ReasoningTokens)
	}
	if ev.Usage.TotalTokens != 141684 {
		t.Fatalf("total_tokens = %d, want 141684", ev.Usage.TotalTokens)
	}
}
