package main

import "testing"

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
