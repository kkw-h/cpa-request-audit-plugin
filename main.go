package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
	void* ptr;
	size_t len;
} cliproxy_buffer;

typedef int (*cliproxy_host_call_fn)(void*, const char*, const uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_host_free_fn)(void*, size_t);

typedef struct {
	uint32_t abi_version;
	void* host_ctx;
	cliproxy_host_call_fn call;
	cliproxy_host_free_fn free_buffer;
} cliproxy_host_api;

typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);

typedef struct {
	uint32_t abi_version;
	cliproxy_plugin_call_fn call;
	cliproxy_plugin_free_fn free_buffer;
	cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);
*/
import "C"

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *envelopeError  `json:"error,omitempty"`
}

type envelopeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type lifecycleRequest struct {
	ConfigYAML []byte `json:"config_yaml"`
}

type registration struct {
	SchemaVersion uint32                 `json:"schema_version"`
	Metadata      pluginapi.Metadata     `json:"metadata"`
	Capabilities  registrationCapability `json:"capabilities"`
}

type registrationCapability struct {
	RequestInterceptor     bool `json:"request_interceptor"`
	ResponseInterceptor    bool `json:"response_interceptor"`
	StreamChunkInterceptor bool `json:"response_stream_interceptor"`
	UsagePlugin            bool `json:"usage_plugin"`
	ManagementAPI          bool `json:"management_api"`
}

type managementRegistrationResponse struct {
	Routes    []pluginapi.ManagementRoute `json:"routes,omitempty"`
	Resources []pluginapi.ResourceRoute   `json:"resources,omitempty"`
}

type appState struct {
	mu            sync.Mutex
	cfg           Config
	store         *Store
	dispatcher    *WebhookDispatcher
	pending       map[string]*AuditEvent
	byFingerprint map[string]string
}

var app = &appState{
	cfg:           defaultConfig(),
	pending:       make(map[string]*AuditEvent),
	byFingerprint: make(map[string]string),
}

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	plugin.abi_version = C.uint32_t(pluginabi.ABIVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	_ = host
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) C.int {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	if method == nil {
		writeResponse(response, errorEnvelope("invalid_method", "method is required"))
		return 1
	}
	var requestBytes []byte
	if request != nil && requestLen > 0 {
		requestBytes = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	raw, err := handleMethod(C.GoString(method), requestBytes)
	if err != nil {
		writeResponse(response, errorEnvelope("plugin_error", err.Error()))
		return 1
	}
	writeResponse(response, raw)
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, len C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
	_ = len
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.store != nil {
		_ = app.store.Close()
		app.store = nil
	}
}

func handleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		return handleRegister(request)
	case pluginabi.MethodRequestInterceptBefore:
		return handleRequestInterceptBefore(request)
	case pluginabi.MethodRequestInterceptAfter:
		return handleRequestInterceptAfter(request)
	case pluginabi.MethodResponseInterceptAfter:
		return handleResponseIntercept(request)
	case pluginabi.MethodResponseInterceptStreamChunk:
		return handleStreamChunkIntercept(request)
	case pluginabi.MethodUsageHandle:
		return handleUsage(request)
	case pluginabi.MethodManagementRegister:
		return handleManagementRegister()
	case pluginabi.MethodManagementHandle:
		return handleManagement(request)
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

func handleRegister(request []byte) ([]byte, error) {
	var req lifecycleRequest
	_ = json.Unmarshal(request, &req)
	cfg := parseConfig(req.ConfigYAML)
	store, err := OpenStore(cfg.DatabasePath)
	if err != nil {
		return nil, err
	}
	app.mu.Lock()
	old := app.store
	app.cfg = cfg
	app.store = store
	app.dispatcher = NewWebhookDispatcher(store, cfg)
	app.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return okEnvelope(registration{
		SchemaVersion: pluginabi.SchemaVersion,
		Metadata: pluginapi.Metadata{
			Name:             "CPA Request Audit",
			Version:          "0.1.3",
			Author:           "YiSuoCPA",
			GitHubRepository: "https://github.com/kkw-h/cpa-request-audit-plugin",
			ConfigFields: []pluginapi.ConfigField{
				{Name: "database_path", Type: pluginapi.ConfigFieldTypeString, Description: "SQLite database path for plaintext request and response audit logs."},
				{Name: "webhook_timeout_ms", Type: pluginapi.ConfigFieldTypeInteger, Description: "Webhook delivery timeout in milliseconds."},
				{Name: "webhook_max_retries", Type: pluginapi.ConfigFieldTypeInteger, Description: "Webhook retry count after the first delivery attempt."},
				{Name: "webhooks", Type: pluginapi.ConfigFieldTypeArray, Description: "Webhook targets: name, url, enabled, secret, headers."},
			},
		},
		Capabilities: registrationCapability{
			RequestInterceptor:     true,
			ResponseInterceptor:    true,
			StreamChunkInterceptor: true,
			UsagePlugin:            true,
			ManagementAPI:          true,
		},
	})
}

func handleRequestInterceptBefore(request []byte) ([]byte, error) {
	var req pluginapi.RequestInterceptRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	id, fp := eventIDAndFingerprint(req.Metadata, req.SourceFormat, req.RequestedModel, req.Model, req.Stream, req.Body)
	ev := &AuditEvent{
		ID:             id,
		Fingerprint:    fp,
		Status:         "pending",
		SourceFormat:   req.SourceFormat,
		ToFormat:       req.ToFormat,
		Model:          req.Model,
		RequestedModel: req.RequestedModel,
		Stream:         req.Stream,
		RequestHeaders: cloneHeader(req.Headers),
		RequestBody:    cloneBytes(req.Body),
		Metadata:       marshalRaw(req.Metadata),
		Generate:       true,
		RequestedAt:    time.Now().UTC(),
	}
	rememberEvent(ev)
	return okEnvelope(pluginapi.RequestInterceptResponse{})
}

func handleRequestInterceptAfter(request []byte) ([]byte, error) {
	var req pluginapi.RequestInterceptRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	ev := findOrCreateEvent(req.Metadata, req.SourceFormat, req.RequestedModel, req.Model, req.Stream, req.Body)
	ev.ToFormat = firstNonEmpty(req.ToFormat, ev.ToFormat)
	ev.Model = firstNonEmpty(req.Model, ev.Model)
	ev.RequestedModel = firstNonEmpty(req.RequestedModel, ev.RequestedModel)
	ev.UpstreamRequest = cloneBytes(req.Body)
	rememberEvent(ev)
	return okEnvelope(pluginapi.RequestInterceptResponse{})
}

func handleResponseIntercept(request []byte) ([]byte, error) {
	var req pluginapi.ResponseInterceptRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	ev := findOrCreateEvent(req.Metadata, req.SourceFormat, req.RequestedModel, req.Model, req.Stream, req.OriginalRequest)
	ev.SourceFormat = firstNonEmpty(req.SourceFormat, ev.SourceFormat)
	ev.Model = firstNonEmpty(req.Model, ev.Model)
	ev.RequestedModel = firstNonEmpty(req.RequestedModel, ev.RequestedModel)
	ev.Stream = req.Stream
	ev.RequestHeaders = cloneHeader(req.RequestHeaders)
	ev.ResponseHeaders = cloneHeader(req.ResponseHeaders)
	ev.RequestBody = cloneBytes(req.OriginalRequest)
	ev.UpstreamRequest = cloneBytes(req.RequestBody)
	ev.ResponseBody = cloneBytes(req.Body)
	ev.StatusCode = req.StatusCode
	ev.Metadata = marshalRaw(req.Metadata)
	markResponseCompleted(ev, req.StatusCode, req.Body, req.Metadata)
	rememberEvent(ev)
	return okEnvelope(pluginapi.ResponseInterceptResponse{})
}

func handleStreamChunkIntercept(request []byte) ([]byte, error) {
	var req pluginapi.StreamChunkInterceptRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	ev := findOrCreateEvent(req.Metadata, req.SourceFormat, req.RequestedModel, req.Model, true, req.OriginalRequest)
	ev.SourceFormat = firstNonEmpty(req.SourceFormat, ev.SourceFormat)
	ev.Model = firstNonEmpty(req.Model, ev.Model)
	ev.RequestedModel = firstNonEmpty(req.RequestedModel, ev.RequestedModel)
	ev.Stream = true
	ev.RequestHeaders = cloneHeader(req.RequestHeaders)
	ev.ResponseHeaders = cloneHeader(req.ResponseHeaders)
	ev.RequestBody = cloneBytes(req.OriginalRequest)
	ev.UpstreamRequest = cloneBytes(req.RequestBody)
	ev.Metadata = marshalRaw(req.Metadata)
	if req.ChunkIndex >= 0 && len(req.Body) > 0 {
		ev.ResponseBody = append(ev.ResponseBody, req.Body...)
	}
	rememberEvent(ev)
	return okEnvelope(pluginapi.StreamChunkInterceptResponse{})
}

func handleUsage(request []byte) ([]byte, error) {
	var usage pluginapi.UsageRecord
	if err := json.Unmarshal(request, &usage); err != nil {
		return nil, err
	}
	ev := findPendingForUsage(usage)
	if ev == nil {
		ev = newUsageOnlyEvent(usage)
	}
	now := time.Now().UTC()
	ev.Status = "completed"
	ev.CompletedAt = &now
	ev.Provider = usage.Provider
	ev.ExecutorType = usage.ExecutorType
	ev.Model = firstNonEmpty(usage.Model, ev.Model)
	ev.Alias = usage.Alias
	ev.APIKey = usage.APIKey
	ev.AuthID = usage.AuthID
	ev.AuthIndex = usage.AuthIndex
	ev.AuthType = usage.AuthType
	ev.Source = usage.Source
	ev.ReasoningEffort = usage.ReasoningEffort
	ev.ServiceTier = usage.ServiceTier
	ev.Generate = usage.Generate
	ev.RequestedAt = usage.RequestedAt
	ev.LatencyMS = usage.Latency.Milliseconds()
	ev.TTFTMS = usage.TTFT.Milliseconds()
	ev.Failed = usage.Failed
	ev.FailureStatus = usage.Failure.StatusCode
	ev.FailureBody = usage.Failure.Body
	if len(usage.ResponseHeaders) > 0 {
		ev.ResponseHeaders = cloneHeader(usage.ResponseHeaders)
	}
	fillUsageFromResponse(ev, ev.ResponseBody)
	ev.Usage = mergeUsageSnapshot(ev.Usage, UsageSnapshot{
		InputTokens:         usage.Detail.InputTokens,
		OutputTokens:        usage.Detail.OutputTokens,
		ReasoningTokens:     usage.Detail.ReasoningTokens,
		CachedTokens:        usage.Detail.CachedTokens,
		CacheReadTokens:     usage.Detail.CacheReadTokens,
		CacheCreationTokens: usage.Detail.CacheCreationTokens,
		TotalTokens:         usage.Detail.TotalTokens,
	})
	store, dispatcher := rememberCompletedEvent(ev)
	if store != nil {
		_ = store.UpsertEvent(context.Background(), ev)
	}
	if dispatcher != nil {
		dispatcher.Dispatch(*ev)
	}
	return okEnvelope(map[string]any{})
}

func handleManagementRegister() ([]byte, error) {
	return okEnvelope(managementRegistrationResponse{
		Routes: []pluginapi.ManagementRoute{
			{Method: http.MethodGet, Path: "/plugins/request-audit/records"},
			{Method: http.MethodDelete, Path: "/plugins/request-audit/records"},
			{Method: http.MethodGet, Path: "/plugins/request-audit/record"},
			{Method: http.MethodGet, Path: "/plugins/request-audit/webhooks"},
			{Method: http.MethodPut, Path: "/plugins/request-audit/webhooks"},
			{Method: http.MethodPost, Path: "/plugins/request-audit/webhooks/test"},
		},
		Resources: []pluginapi.ResourceRoute{{
			Path:        "/request-audit",
			Menu:        "Request Audit",
			Description: "Browse plaintext request and response audit records.",
		}},
	})
}

func handleManagement(request []byte) ([]byte, error) {
	var req pluginapi.ManagementRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	app.mu.Lock()
	store := app.store
	cfg := app.cfg
	app.mu.Unlock()
	if strings.Contains(req.Path, "/v0/resource/plugins/") {
		return okEnvelope(pluginapi.ManagementResponse{
			StatusCode: http.StatusOK,
			Headers:    http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:       []byte(resourceHTML()),
		})
	}
	switch {
	case req.Method == http.MethodGet && strings.HasSuffix(req.Path, "/plugins/request-audit/records"):
		if store == nil {
			return jsonResponse(http.StatusServiceUnavailable, map[string]any{"error": "store unavailable"})
		}
		limit, _ := strconv.Atoi(req.Query.Get("limit"))
		offset, _ := strconv.Atoi(req.Query.Get("offset"))
		events, err := store.ListEvents(context.Background(), limit, offset)
		if err != nil {
			return jsonResponse(http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		if req.Query.Get("summary") == "1" || strings.EqualFold(req.Query.Get("summary"), "true") {
			for i := range events {
				stripPayloads(&events[i])
			}
		}
		total, _ := store.CountEvents(context.Background())
		return jsonResponse(http.StatusOK, map[string]any{"items": events, "total": total, "limit": limit, "offset": offset})
	case req.Method == http.MethodGet && strings.HasSuffix(req.Path, "/plugins/request-audit/record"):
		if store == nil {
			return jsonResponse(http.StatusServiceUnavailable, map[string]any{"error": "store unavailable"})
		}
		ev, err := store.GetEvent(context.Background(), req.Query.Get("id"))
		if errors.Is(err, sql.ErrNoRows) {
			return jsonResponse(http.StatusNotFound, map[string]any{"error": "record not found"})
		}
		if err != nil {
			return jsonResponse(http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return jsonResponse(http.StatusOK, ev)
	case req.Method == http.MethodDelete && strings.HasSuffix(req.Path, "/plugins/request-audit/records"):
		if store == nil {
			return jsonResponse(http.StatusServiceUnavailable, map[string]any{"error": "store unavailable"})
		}
		if err := store.DeleteEvents(context.Background()); err != nil {
			return jsonResponse(http.StatusInternalServerError, map[string]any{"error": err.Error()})
		}
		return jsonResponse(http.StatusOK, map[string]any{"status": "ok"})
	case req.Method == http.MethodGet && strings.HasSuffix(req.Path, "/plugins/request-audit/webhooks"):
		return jsonResponse(http.StatusOK, map[string]any{"webhooks": cfg.Webhooks})
	case req.Method == http.MethodPut && strings.HasSuffix(req.Path, "/plugins/request-audit/webhooks"):
		var body struct {
			Webhooks []WebhookTarget `json:"webhooks"`
		}
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return jsonResponse(http.StatusBadRequest, map[string]any{"error": "invalid json body"})
		}
		app.mu.Lock()
		app.cfg.Webhooks = body.Webhooks
		app.dispatcher = NewWebhookDispatcher(app.store, app.cfg)
		app.mu.Unlock()
		return jsonResponse(http.StatusOK, map[string]any{"status": "ok", "webhooks": body.Webhooks})
	case req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/plugins/request-audit/webhooks/test"):
		var target WebhookTarget
		if err := json.Unmarshal(req.Body, &target); err != nil {
			return jsonResponse(http.StatusBadRequest, map[string]any{"error": "invalid json body"})
		}
		dispatcher := NewWebhookDispatcher(store, cfg)
		payload, _ := json.Marshal(map[string]any{"event": "request_audit.test", "created_at": time.Now().UTC()})
		statusCode, responseBody, errText := dispatcher.doOnce(target, payload)
		return jsonResponse(http.StatusOK, map[string]any{"status_code": statusCode, "error": errText, "response_body": string(responseBody)})
	default:
		return jsonResponse(http.StatusNotFound, map[string]any{"error": "route not found"})
	}
}

func rememberEvent(ev *AuditEvent) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if existing := app.pending[ev.ID]; existing != nil && existing != ev {
		mergeEvent(existing, ev)
		ev = existing
	}
	app.pending[ev.ID] = ev
	app.byFingerprint[ev.Fingerprint] = ev.ID
	if app.store != nil {
		_ = app.store.UpsertEvent(context.Background(), ev)
	}
}

func rememberCompletedEvent(ev *AuditEvent) (*Store, *WebhookDispatcher) {
	app.mu.Lock()
	defer app.mu.Unlock()
	delete(app.pending, ev.ID)
	delete(app.byFingerprint, ev.Fingerprint)
	return app.store, app.dispatcher
}

func findOrCreateEvent(metadata map[string]any, sourceFormat, requestedModel, model string, stream bool, body []byte) *AuditEvent {
	id, fp := eventIDAndFingerprint(metadata, sourceFormat, requestedModel, model, stream, body)
	app.mu.Lock()
	defer app.mu.Unlock()
	if existingID := app.byFingerprint[fp]; existingID != "" {
		if ev := app.pending[existingID]; ev != nil {
			return ev
		}
	}
	if ev := app.pending[id]; ev != nil {
		return ev
	}
	ev := &AuditEvent{
		ID:             id,
		Fingerprint:    fp,
		Status:         "pending",
		SourceFormat:   sourceFormat,
		Model:          model,
		RequestedModel: requestedModel,
		Stream:         stream,
		Generate:       true,
		RequestedAt:    time.Now().UTC(),
		CreatedAt:      time.Now().UTC(),
	}
	app.pending[id] = ev
	app.byFingerprint[fp] = id
	return ev
}

func findPendingForUsage(usage pluginapi.UsageRecord) *AuditEvent {
	app.mu.Lock()
	defer app.mu.Unlock()
	var best *AuditEvent
	for _, ev := range app.pending {
		if usage.Model != "" && ev.Model != "" && ev.Model != usage.Model && ev.RequestedModel != usage.Model {
			continue
		}
		if best == nil || ev.CreatedAt.After(best.CreatedAt) {
			best = ev
		}
	}
	return best
}

func newUsageOnlyEvent(usage pluginapi.UsageRecord) *AuditEvent {
	now := time.Now().UTC()
	id := "audit_" + randomHex(12)
	return &AuditEvent{
		ID:          id,
		Fingerprint: id,
		Status:      "pending",
		Provider:    usage.Provider,
		Model:       usage.Model,
		Alias:       usage.Alias,
		APIKey:      usage.APIKey,
		AuthID:      usage.AuthID,
		AuthIndex:   usage.AuthIndex,
		AuthType:    usage.AuthType,
		Source:      usage.Source,
		Generate:    usage.Generate,
		RequestedAt: usage.RequestedAt,
		CreatedAt:   now,
	}
}

func mergeEvent(dst, src *AuditEvent) {
	dst.SourceFormat = firstNonEmpty(src.SourceFormat, dst.SourceFormat)
	dst.ToFormat = firstNonEmpty(src.ToFormat, dst.ToFormat)
	dst.Model = firstNonEmpty(src.Model, dst.Model)
	dst.RequestedModel = firstNonEmpty(src.RequestedModel, dst.RequestedModel)
	dst.Stream = dst.Stream || src.Stream
	if len(src.RequestHeaders) > 0 {
		dst.RequestHeaders = src.RequestHeaders
	}
	if len(src.ResponseHeaders) > 0 {
		dst.ResponseHeaders = src.ResponseHeaders
	}
	if len(src.RequestBody) > 0 {
		dst.RequestBody = src.RequestBody
	}
	if len(src.UpstreamRequest) > 0 {
		dst.UpstreamRequest = src.UpstreamRequest
	}
	if len(src.ResponseBody) > 0 {
		dst.ResponseBody = src.ResponseBody
	}
	if src.StatusCode != 0 {
		dst.StatusCode = src.StatusCode
	}
	if len(src.Metadata) > 0 {
		dst.Metadata = src.Metadata
	}
}

func markResponseCompleted(ev *AuditEvent, statusCode int, body []byte, metadata map[string]any) {
	if ev == nil || statusCode == 0 {
		return
	}
	now := time.Now().UTC()
	ev.Status = "completed"
	ev.CompletedAt = &now
	ev.Failed = statusCode >= 400
	ev.Provider = firstNonEmpty(ev.Provider, inferProviderFromMetadata(metadata))
	fillUsageFromResponse(ev, body)
}

func fillUsageFromResponse(ev *AuditEvent, body []byte) {
	if ev == nil || len(body) == 0 {
		return
	}
	if json.Valid(bytes.TrimSpace(body)) && applyUsageJSON(ev, body) {
		return
	}
	found := false
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if bytes.HasPrefix(line, []byte("data:")) {
			line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		}
		if applyUsageJSON(ev, line) {
			found = true
		}
	}
	if found {
		return
	}
	text := string(body)
	for end := len(text); end > 0; {
		idx := strings.LastIndex(text[:end], "data:")
		if idx < 0 {
			return
		}
		if applyUsageJSON(ev, []byte(strings.TrimSpace(text[idx+len("data:"):]))) {
			return
		}
		end = idx
	}
}

type responseUsage struct {
	PromptTokens             int64 `json:"prompt_tokens"`
	CompletionTokens         int64 `json:"completion_tokens"`
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	TotalTokens              int64 `json:"total_tokens"`
	InputTokensCamel         int64 `json:"inputTokens"`
	OutputTokensCamel        int64 `json:"outputTokens"`
	TotalTokensCamel         int64 `json:"totalTokens"`
	InputTokensDetails       struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	PromptTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	OutputTokensDetails struct {
		ThinkingTokens  int64 `json:"thinking_tokens"`
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

type geminiUsage struct {
	PromptTokenCount        int64 `json:"promptTokenCount"`
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	TotalTokenCount         int64 `json:"totalTokenCount"`
}

func applyUsageJSON(ev *AuditEvent, raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return false
		}
		applied := false
		for _, item := range items {
			if applyUsageJSON(ev, item) {
				applied = true
			}
		}
		return applied
	}
	var parsed struct {
		Usage         responseUsage `json:"usage"`
		UsageMetadata geminiUsage   `json:"usageMetadata"`
		Response      struct {
			Usage responseUsage `json:"usage"`
		} `json:"response"`
		Message struct {
			Usage responseUsage `json:"usage"`
		} `json:"message"`
		Meta struct {
			BilledUnits responseUsage `json:"billed_units"`
		} `json:"meta"`
		PromptEvalCount int64 `json:"prompt_eval_count"`
		EvalCount       int64 `json:"eval_count"`
	}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&parsed); err != nil {
		return false
	}
	usage := parsed.Usage
	if usageIsZero(usage) {
		usage = parsed.Response.Usage
	}
	if usageIsZero(usage) {
		usage = parsed.Message.Usage
	}
	if usageIsZero(usage) {
		usage = parsed.Meta.BilledUnits
	}
	if !geminiUsageIsZero(parsed.UsageMetadata) {
		applyGeminiUsage(ev, parsed.UsageMetadata)
		return true
	}
	if parsed.PromptEvalCount != 0 || parsed.EvalCount != 0 {
		setNonZero(&ev.Usage.InputTokens, parsed.PromptEvalCount)
		setNonZero(&ev.Usage.OutputTokens, parsed.EvalCount)
		ev.Usage.TotalTokens = parsed.PromptEvalCount + parsed.EvalCount
		return true
	}
	if usageIsZero(usage) {
		return false
	}
	inputTokens := usage.PromptTokens
	if usage.InputTokens != 0 {
		inputTokens = usage.InputTokens
	}
	if usage.InputTokensCamel != 0 {
		inputTokens = usage.InputTokensCamel
	}
	outputTokens := usage.CompletionTokens
	if usage.OutputTokens != 0 {
		outputTokens = usage.OutputTokens
	}
	if usage.OutputTokensCamel != 0 {
		outputTokens = usage.OutputTokensCamel
	}
	reasoningTokens := usage.OutputTokensDetails.ThinkingTokens
	if usage.OutputTokensDetails.ReasoningTokens != 0 {
		reasoningTokens = usage.OutputTokensDetails.ReasoningTokens
	}
	if usage.CompletionTokensDetails.ReasoningTokens != 0 {
		reasoningTokens = usage.CompletionTokensDetails.ReasoningTokens
	}
	cachedTokens := usage.InputTokensDetails.CachedTokens
	if usage.PromptTokensDetails.CachedTokens != 0 {
		cachedTokens = usage.PromptTokensDetails.CachedTokens
	}
	setNonZero(&ev.Usage.InputTokens, inputTokens)
	setNonZero(&ev.Usage.OutputTokens, outputTokens)
	setNonZero(&ev.Usage.CachedTokens, cachedTokens)
	setNonZero(&ev.Usage.CacheCreationTokens, usage.CacheCreationInputTokens)
	setNonZero(&ev.Usage.CacheReadTokens, usage.CacheReadInputTokens)
	setNonZero(&ev.Usage.ReasoningTokens, reasoningTokens)
	totalTokens := usage.TotalTokens
	if usage.TotalTokensCamel != 0 {
		totalTokens = usage.TotalTokensCamel
	}
	if totalTokens != 0 {
		ev.Usage.TotalTokens = totalTokens
	} else {
		ev.Usage.TotalTokens = inputTokens + outputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
	}
	return true
}

func usageIsZero(usage responseUsage) bool {
	return usage.PromptTokens == 0 && usage.CompletionTokens == 0 && usage.InputTokens == 0 && usage.OutputTokens == 0 &&
		usage.CacheCreationInputTokens == 0 && usage.CacheReadInputTokens == 0 && usage.TotalTokens == 0 &&
		usage.InputTokensCamel == 0 && usage.OutputTokensCamel == 0 && usage.TotalTokensCamel == 0 &&
		usage.InputTokensDetails.CachedTokens == 0 && usage.PromptTokensDetails.CachedTokens == 0 &&
		usage.OutputTokensDetails.ThinkingTokens == 0 && usage.OutputTokensDetails.ReasoningTokens == 0 &&
		usage.CompletionTokensDetails.ReasoningTokens == 0
}

func geminiUsageIsZero(usage geminiUsage) bool {
	return usage.PromptTokenCount == 0 && usage.CandidatesTokenCount == 0 && usage.CachedContentTokenCount == 0 &&
		usage.ThoughtsTokenCount == 0 && usage.TotalTokenCount == 0
}

func applyGeminiUsage(ev *AuditEvent, usage geminiUsage) {
	setNonZero(&ev.Usage.InputTokens, usage.PromptTokenCount)
	setNonZero(&ev.Usage.OutputTokens, usage.CandidatesTokenCount)
	setNonZero(&ev.Usage.CachedTokens, usage.CachedContentTokenCount)
	setNonZero(&ev.Usage.ReasoningTokens, usage.ThoughtsTokenCount)
	if usage.TotalTokenCount != 0 {
		ev.Usage.TotalTokens = usage.TotalTokenCount
	} else {
		ev.Usage.TotalTokens = usage.PromptTokenCount + usage.CandidatesTokenCount + usage.ThoughtsTokenCount
	}
}

func setNonZero(dst *int64, value int64) {
	if value != 0 {
		*dst = value
	}
}

func mergeUsageSnapshot(existing, incoming UsageSnapshot) UsageSnapshot {
	setNonZero(&existing.InputTokens, incoming.InputTokens)
	setNonZero(&existing.OutputTokens, incoming.OutputTokens)
	setNonZero(&existing.ReasoningTokens, incoming.ReasoningTokens)
	setNonZero(&existing.CachedTokens, incoming.CachedTokens)
	setNonZero(&existing.CacheReadTokens, incoming.CacheReadTokens)
	setNonZero(&existing.CacheCreationTokens, incoming.CacheCreationTokens)
	setNonZero(&existing.TotalTokens, incoming.TotalTokens)
	return existing
}

func inferProviderFromMetadata(metadata map[string]any) string {
	authID := metadataString(metadata, "selected_auth_id")
	if authID == "" {
		return ""
	}
	parts := strings.Split(authID, ":")
	if len(parts) >= 2 && parts[0] == "openai-compatibility" && parts[1] != "" {
		return "openai-compatible-" + parts[1]
	}
	return ""
}

func eventIDAndFingerprint(metadata map[string]any, sourceFormat, requestedModel, model string, stream bool, body []byte) (string, string) {
	fp := fingerprint(sourceFormat, firstNonEmpty(requestedModel, model), stream, body)
	if key := metadataString(metadata, "idempotency_key"); key != "" {
		return "audit_idem_" + safeID(key), fp
	}
	if session := metadataString(metadata, "execution_session_id"); session != "" {
		return "audit_session_" + safeID(session), fp
	}
	return "audit_" + fp[:24], fp
}

func fingerprint(sourceFormat, model string, stream bool, body []byte) string {
	h := sha256.New()
	h.Write([]byte(sourceFormat))
	h.Write([]byte{0})
	h.Write([]byte(model))
	h.Write([]byte{0})
	if stream {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func metadataString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	if v, ok := meta[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func safeID(v string) string {
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return randomHex(8)
	}
	return b.String()
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

func cloneBytes(in []byte) []byte {
	if len(in) == 0 {
		return nil
	}
	out := make([]byte, len(in))
	copy(out, in)
	return out
}

func cloneHeader(h http.Header) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for k, values := range h {
		out[k] = append([]string(nil), values...)
	}
	return out
}

func marshalRaw(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func okEnvelope(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{OK: true, Result: raw})
}

func jsonResponse(status int, v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return okEnvelope(pluginapi.ManagementResponse{
		StatusCode: status,
		Headers:    http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
		Body:       raw,
	})
}

func stripPayloads(ev *AuditEvent) {
	if ev == nil {
		return
	}
	ev.RequestBody = nil
	ev.UpstreamRequest = nil
	ev.ResponseBody = nil
}

func errorEnvelope(code, message string) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: &envelopeError{Code: code, Message: message}})
	return raw
}

func writeResponse(response *C.cliproxy_buffer, raw []byte) {
	if response == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
}

func resourceHTML() string {
	return `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>CPA Request Audit</title>
<style>
:root {
  color-scheme: light;
  --bg: #f7f8fa;
  --panel: #ffffff;
  --line: #d8dde6;
  --text: #172033;
  --muted: #617089;
  --accent: #1f7a6d;
  --accent-2: #8a4f18;
  --danger: #b42318;
  --ok: #16784c;
  --code: #101828;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  background: var(--bg);
  color: var(--text);
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  font-size: 14px;
}
button, input, select {
  font: inherit;
}
button {
  height: 34px;
  border: 1px solid var(--line);
  background: #fff;
  color: var(--text);
  border-radius: 6px;
  padding: 0 10px;
  cursor: pointer;
}
button.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}
button:disabled {
  opacity: .55;
  cursor: not-allowed;
}
input, select {
  height: 34px;
  border: 1px solid var(--line);
  background: #fff;
  color: var(--text);
  border-radius: 6px;
  padding: 0 10px;
  min-width: 0;
}
.shell {
  min-height: 100vh;
  display: grid;
  grid-template-rows: auto auto 1fr;
}
.topbar {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 14px 18px;
  border-bottom: 1px solid var(--line);
  background: #fff;
}
.brand {
  font-size: 18px;
  font-weight: 700;
  white-space: nowrap;
}
.keybar {
  display: grid;
  grid-template-columns: minmax(220px, 420px) auto auto 1fr;
  gap: 8px;
  align-items: center;
  width: 100%;
}
.status {
  color: var(--muted);
  justify-self: end;
}
.filters {
  display: grid;
  grid-template-columns: minmax(180px, 1fr) 150px 120px auto auto auto;
  gap: 8px;
  padding: 12px 18px;
  border-bottom: 1px solid var(--line);
  background: #fbfcfd;
}
.stats {
  display: flex;
  gap: 12px;
  align-items: center;
  color: var(--muted);
}
.content {
  display: grid;
  grid-template-columns: minmax(420px, 46%) minmax(420px, 1fr);
  min-height: 0;
}
.list {
  border-right: 1px solid var(--line);
  overflow: auto;
  background: #fff;
}
table {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
}
th, td {
  padding: 9px 10px;
  border-bottom: 1px solid #edf0f4;
  vertical-align: middle;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
th {
  position: sticky;
  top: 0;
  z-index: 1;
  background: #f7f8fa;
  color: var(--muted);
  text-align: left;
  font-size: 12px;
  font-weight: 650;
}
tr.record {
  cursor: pointer;
}
tr.record:hover {
  background: #f3f8f7;
}
tr.record.active {
  background: #e9f4f2;
}
.pill {
  display: inline-flex;
  align-items: center;
  height: 22px;
  border-radius: 999px;
  padding: 0 8px;
  font-size: 12px;
  border: 1px solid var(--line);
  max-width: 100%;
}
.pill.ok {
  color: var(--ok);
  border-color: #a9dbc4;
  background: #edf9f3;
}
.pill.fail {
  color: var(--danger);
  border-color: #f2b8b5;
  background: #fff1f0;
}
.detail {
  min-width: 0;
  overflow: auto;
  padding: 16px;
}
.empty {
  display: grid;
  place-items: center;
  min-height: 280px;
  color: var(--muted);
}
.detail-head {
  display: grid;
  grid-template-columns: 1fr auto;
  gap: 12px;
  align-items: start;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--line);
}
.detail-title {
  font-size: 16px;
  font-weight: 700;
  overflow-wrap: anywhere;
}
.meta {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 8px;
  color: var(--muted);
}
.section {
  margin-top: 14px;
  border: 1px solid var(--line);
  background: var(--panel);
  border-radius: 8px;
  overflow: hidden;
}
.section h2 {
  margin: 0;
  padding: 10px 12px;
  font-size: 13px;
  background: #f7f8fa;
  border-bottom: 1px solid var(--line);
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.section pre {
  margin: 0;
  padding: 12px;
  max-height: 360px;
  overflow: auto;
  background: #111827;
  color: #f9fafb;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.55;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
  padding: 12px;
}
.kv {
  min-width: 0;
}
.kv span {
  display: block;
  color: var(--muted);
  font-size: 12px;
}
.kv strong {
  display: block;
  margin-top: 3px;
  overflow-wrap: anywhere;
}
.warn {
  color: var(--accent-2);
}
@media (max-width: 980px) {
  .content { grid-template-columns: 1fr; }
  .list { border-right: 0; border-bottom: 1px solid var(--line); max-height: 48vh; }
  .filters { grid-template-columns: 1fr 1fr; }
  .keybar { grid-template-columns: 1fr auto; }
  .status { grid-column: 1 / -1; justify-self: start; }
}
</style>
</head>
<body>
<div class="shell">
  <header class="topbar">
    <div class="brand">Request Audit</div>
    <div class="keybar">
      <input id="key" type="password" autocomplete="off" placeholder="Management Key">
      <button id="saveKey">保存</button>
      <button id="clearKey">清除</button>
      <div id="status" class="status">等待加载</div>
    </div>
  </header>
  <div class="filters">
    <input id="search" placeholder="搜索 ID、模型、Provider、API Key">
    <input id="model" placeholder="模型">
    <select id="failed">
      <option value="">全部状态</option>
      <option value="false">成功</option>
      <option value="true">失败</option>
    </select>
    <button id="refresh" class="primary">刷新</button>
    <button id="prev">上一页</button>
    <button id="next">下一页</button>
    <div class="stats" id="stats">0 条</div>
  </div>
  <main class="content">
    <section class="list">
      <table>
        <thead>
          <tr>
            <th style="width: 148px;">时间</th>
            <th style="width: 120px;">模型</th>
            <th style="width: 96px;">Provider</th>
            <th>API Key</th>
            <th style="width: 86px;">Token</th>
            <th style="width: 74px;">状态</th>
          </tr>
        </thead>
        <tbody id="rows"></tbody>
      </table>
    </section>
    <section id="detail" class="detail">
      <div class="empty">选择一条记录查看完整请求和响应</div>
    </section>
  </main>
</div>
<script>
(function () {
  var state = {
    key: sessionStorage.getItem("cpa_request_audit_key") || "",
    items: [],
    activeID: "",
    limit: 50,
    offset: 0,
    total: 0
  };
  var els = {
    key: document.getElementById("key"),
    saveKey: document.getElementById("saveKey"),
    clearKey: document.getElementById("clearKey"),
    status: document.getElementById("status"),
    search: document.getElementById("search"),
    model: document.getElementById("model"),
    failed: document.getElementById("failed"),
    refresh: document.getElementById("refresh"),
    prev: document.getElementById("prev"),
    next: document.getElementById("next"),
    stats: document.getElementById("stats"),
    rows: document.getElementById("rows"),
    detail: document.getElementById("detail")
  };
  els.key.value = state.key;

  function setStatus(text, warn) {
    els.status.textContent = text;
    els.status.className = warn ? "status warn" : "status";
  }

  function authHeaders() {
    var key = els.key.value.trim();
    var headers = { "Accept": "application/json" };
    if (key) headers.Authorization = "Bearer " + key;
    return headers;
  }

  function api(path, options) {
    options = options || {};
    options.headers = Object.assign(authHeaders(), options.headers || {});
    return fetch(path, options).then(function (res) {
      return res.text().then(function (text) {
        var data = text ? JSON.parse(text) : {};
        if (!res.ok) {
          throw new Error(data.error || res.statusText);
        }
        return data;
      });
    });
  }

  function saveKey() {
    state.key = els.key.value.trim();
    if (state.key) {
      sessionStorage.setItem("cpa_request_audit_key", state.key);
      setStatus("Management Key 已保存到当前浏览器会话");
    } else {
      sessionStorage.removeItem("cpa_request_audit_key");
      setStatus("Management Key 为空", true);
    }
  }

  function clearKey() {
    state.key = "";
    els.key.value = "";
    sessionStorage.removeItem("cpa_request_audit_key");
    setStatus("已清除 Management Key", true);
  }

  function load() {
    setStatus("加载中...");
    var path = "/v0/management/plugins/request-audit/records?summary=1&limit=" + state.limit + "&offset=" + state.offset;
    return api(path).then(function (data) {
      state.items = data.items || [];
      state.total = data.total || state.items.length;
      renderRows();
      setStatus("已加载 " + state.items.length + " 条");
    }).catch(function (err) {
      setStatus(err.message || "加载失败", true);
    });
  }

  function matches(ev) {
    var q = els.search.value.trim().toLowerCase();
    var model = els.model.value.trim().toLowerCase();
    var failed = els.failed.value;
    if (model && String(ev.model || "").toLowerCase().indexOf(model) === -1 && String(ev.requested_model || "").toLowerCase().indexOf(model) === -1) return false;
    if (failed !== "" && String(!!ev.failed) !== failed) return false;
    if (!q) return true;
    return [ev.id, ev.model, ev.requested_model, ev.provider, ev.api_key, ev.auth_id, ev.source].some(function (v) {
      return String(v || "").toLowerCase().indexOf(q) !== -1;
    });
  }

  function renderRows() {
    var visible = state.items.filter(matches);
    els.rows.innerHTML = "";
    visible.forEach(function (ev) {
      var tr = document.createElement("tr");
      tr.className = "record" + (ev.id === state.activeID ? " active" : "");
      tr.innerHTML =
        "<td title=\"" + esc(ev.created_at || ev.requested_at || "") + "\">" + esc(shortTime(ev.created_at || ev.requested_at)) + "</td>" +
        "<td title=\"" + esc(ev.model || ev.requested_model || "") + "\">" + esc(ev.model || ev.requested_model || "-") + "</td>" +
        "<td>" + esc(ev.provider || "-") + "</td>" +
        "<td title=\"" + esc(ev.api_key || "") + "\">" + esc(ev.api_key || "-") + "</td>" +
        "<td>" + esc((ev.usage && ev.usage.total_tokens) || 0) + "</td>" +
        "<td>" + statusPill(ev) + "</td>";
      tr.addEventListener("click", function () { loadDetail(ev.id); });
      els.rows.appendChild(tr);
    });
    els.stats.textContent = "第 " + (state.offset + 1) + "-" + (state.offset + state.items.length) + " 条 / 共 " + state.total + " 条，筛选后 " + visible.length + " 条";
    els.prev.disabled = state.offset <= 0;
    els.next.disabled = state.offset + state.limit >= state.total;
  }

  function loadDetail(id) {
    state.activeID = id;
    renderRows();
    els.detail.innerHTML = "<div class=\"empty\">加载详情中...</div>";
    api("/v0/management/plugins/request-audit/record?id=" + encodeURIComponent(id)).then(function (ev) {
      renderDetail(ev);
    }).catch(function (err) {
      els.detail.innerHTML = "<div class=\"empty\">" + esc(err.message || "详情加载失败") + "</div>";
    });
  }

  function renderDetail(ev) {
    var usage = ev.usage || {};
    els.detail.innerHTML =
      "<div class=\"detail-head\">" +
        "<div><div class=\"detail-title\">" + esc(ev.id) + "</div><div class=\"meta\">" +
          "<span>" + esc(ev.provider || "-") + "</span><span>" + esc(ev.model || ev.requested_model || "-") + "</span><span>" + esc(ev.stream ? "stream" : "non-stream") + "</span>" +
          "<span>" + esc(shortTime(ev.created_at || ev.requested_at)) + "</span>" +
        "</div></div>" +
        "<button id=\"copyAll\">复制全部 JSON</button>" +
      "</div>" +
      "<div class=\"section\"><h2>概要</h2><div class=\"grid\">" +
        kv("状态", ev.failed ? "失败" : "成功") + kv("HTTP 状态", ev.status_code || ev.failure_status || "-") +
        kv("API Key", ev.api_key || "-") + kv("账号", ev.auth_id || ev.auth_index || "-") +
        kv("延迟", (ev.latency_ms || 0) + " ms") + kv("TTFT", (ev.ttft_ms || 0) + " ms") +
        kv("输入 Token", usage.input_tokens || 0) + kv("输出 Token", usage.output_tokens || 0) +
        kv("推理 Token", usage.reasoning_tokens || 0) + kv("缓存 Token", usage.cached_tokens || 0) +
        kv("缓存读取 Token", usage.cache_read_tokens || 0) + kv("缓存创建 Token", usage.cache_creation_tokens || 0) +
        kv("总 Token", usage.total_tokens || 0) +
      "</div></div>" +
      section("用户原始请求", decodeBody(ev.request_body), "request_body") +
      section("上游请求", decodeBody(ev.upstream_request), "upstream_request") +
      section("大模型响应", decodeBody(ev.response_body), "response_body") +
      section("请求 Headers", pretty(ev.request_headers), "request_headers") +
      section("响应 Headers", pretty(ev.response_headers), "response_headers") +
      section("Metadata", pretty(ev.metadata), "metadata") +
      section("Failure", formatFailure(ev.failure_body), "failure");
    document.getElementById("copyAll").addEventListener("click", function () {
      copyText(JSON.stringify(ev, null, 2));
    });
    Array.prototype.forEach.call(els.detail.querySelectorAll("[data-copy]"), function (btn) {
      btn.addEventListener("click", function () {
        var id = btn.getAttribute("data-copy");
        var pre = document.getElementById(id);
        copyText(pre ? pre.textContent : "");
      });
    });
  }

  function section(title, value, id) {
    if (value === undefined || value === null || value === "") value = "";
    return "<div class=\"section\"><h2><span>" + esc(title) + "</span><button data-copy=\"" + esc(id) + "\">复制</button></h2><pre id=\"" + esc(id) + "\">" + esc(value) + "</pre></div>";
  }

  function kv(k, v) {
    return "<div class=\"kv\"><span>" + esc(k) + "</span><strong>" + esc(v) + "</strong></div>";
  }

  function statusPill(ev) {
    return ev.failed ? "<span class=\"pill fail\">失败</span>" : "<span class=\"pill ok\">成功</span>";
  }

  function decodeBody(value) {
    if (!value) return "";
    try {
      var binary = atob(value);
      var bytes = new Uint8Array(binary.length);
      for (var i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
      var text = new TextDecoder("utf-8", { fatal: false }).decode(bytes);
      return tryPrettyJSON(text);
    } catch (e) {
      return String(value);
    }
  }

  function pretty(value) {
    if (!value) return "";
    if (typeof value === "string") {
      try { return JSON.stringify(JSON.parse(value), null, 2); } catch (e) { return value; }
    }
    return JSON.stringify(value, null, 2);
  }

  function decodeHTMLEntities(value) {
    if (!value) return "";
    var textarea = document.createElement("textarea");
    textarea.innerHTML = String(value);
    return textarea.value;
  }

  function formatFailure(value) {
    return tryPrettyJSON(decodeHTMLEntities(value));
  }

  function tryPrettyJSON(text) {
    try { return JSON.stringify(JSON.parse(text), null, 2); } catch (e) { return text; }
  }

  function shortTime(value) {
    if (!value) return "-";
    var d = new Date(value);
    if (isNaN(d.getTime())) return value;
    return d.toLocaleString();
  }

  function esc(value) {
    return String(value == null ? "" : value)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text || "");
      setStatus("已复制");
      return;
    }
    setStatus("当前浏览器不支持复制", true);
  }

  els.saveKey.addEventListener("click", function () { saveKey(); load(); });
  els.clearKey.addEventListener("click", clearKey);
  els.refresh.addEventListener("click", load);
  els.prev.addEventListener("click", function () {
    state.offset = Math.max(0, state.offset - state.limit);
    load();
  });
  els.next.addEventListener("click", function () {
    state.offset += state.limit;
    load();
  });
  [els.search, els.model, els.failed].forEach(function (el) {
    el.addEventListener("input", renderRows);
    el.addEventListener("change", renderRows);
  });
  if (state.key) load();
})();
</script>
</body>
</html>`
}
