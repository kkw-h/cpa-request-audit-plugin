package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type AuditEvent struct {
	ID              string          `json:"id"`
	Fingerprint     string          `json:"fingerprint"`
	Status          string          `json:"status"`
	SourceFormat    string          `json:"source_format,omitempty"`
	ToFormat        string          `json:"to_format,omitempty"`
	Provider        string          `json:"provider,omitempty"`
	ExecutorType    string          `json:"executor_type,omitempty"`
	Model           string          `json:"model,omitempty"`
	RequestedModel  string          `json:"requested_model,omitempty"`
	Alias           string          `json:"alias,omitempty"`
	Stream          bool            `json:"stream"`
	APIKey          string          `json:"api_key,omitempty"`
	AuthID          string          `json:"auth_id,omitempty"`
	AuthIndex       string          `json:"auth_index,omitempty"`
	AuthType        string          `json:"auth_type,omitempty"`
	Source          string          `json:"source,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	ServiceTier     string          `json:"service_tier,omitempty"`
	Generate        bool            `json:"generate"`
	RequestedAt     time.Time       `json:"requested_at"`
	CompletedAt     *time.Time      `json:"completed_at,omitempty"`
	LatencyMS       int64           `json:"latency_ms,omitempty"`
	TTFTMS          int64           `json:"ttft_ms,omitempty"`
	Failed          bool            `json:"failed"`
	FailureStatus   int             `json:"failure_status,omitempty"`
	FailureBody     string          `json:"failure_body,omitempty"`
	StatusCode      int             `json:"status_code,omitempty"`
	RequestHeaders  http.Header     `json:"request_headers,omitempty"`
	ResponseHeaders http.Header     `json:"response_headers,omitempty"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
	Usage           UsageSnapshot   `json:"usage"`
	RequestBody     []byte          `json:"request_body,omitempty"`
	UpstreamRequest []byte          `json:"upstream_request,omitempty"`
	ResponseBody    []byte          `json:"response_body,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type UsageSnapshot struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	ReasoningTokens     int64 `json:"reasoning_tokens"`
	CachedTokens        int64 `json:"cached_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
}

func OpenStore(path string) (*Store, error) {
	path = normalizeDBPath(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil && filepath.Dir(path) != "." {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &Store{db: db}
	if err := store.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store is not open")
	}
	schema := `
CREATE TABLE IF NOT EXISTS request_events (
  id TEXT PRIMARY KEY,
  fingerprint TEXT NOT NULL,
  status TEXT NOT NULL,
  source_format TEXT,
  to_format TEXT,
  provider TEXT,
  executor_type TEXT,
  model TEXT,
  requested_model TEXT,
  alias TEXT,
  stream INTEGER NOT NULL DEFAULT 0,
  api_key TEXT,
  auth_id TEXT,
  auth_index TEXT,
  auth_type TEXT,
  source TEXT,
  reasoning_effort TEXT,
  service_tier TEXT,
  generate INTEGER NOT NULL DEFAULT 1,
  requested_at TEXT,
  completed_at TEXT,
  latency_ms INTEGER,
  ttft_ms INTEGER,
  failed INTEGER NOT NULL DEFAULT 0,
  failure_status INTEGER,
  failure_body TEXT,
  status_code INTEGER,
  request_headers TEXT,
  response_headers TEXT,
  metadata TEXT,
  usage_json TEXT,
  request_body BLOB,
  upstream_request BLOB,
  response_body BLOB,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_request_events_created_at ON request_events(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_request_events_fingerprint ON request_events(fingerprint);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL,
  target_name TEXT,
  target_url TEXT NOT NULL,
  attempt INTEGER NOT NULL,
  status_code INTEGER,
  error TEXT,
  delivered_at TEXT NOT NULL,
  response_body TEXT
);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_event_id ON webhook_deliveries(event_id);
`
	_, err := s.db.ExecContext(ctx, schema)
	return err
}

func (s *Store) UpsertEvent(ctx context.Context, ev *AuditEvent) error {
	if s == nil || s.db == nil || ev == nil {
		return errors.New("invalid event store input")
	}
	now := time.Now().UTC()
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = now
	}
	ev.UpdatedAt = now
	if ev.RequestedAt.IsZero() {
		ev.RequestedAt = ev.CreatedAt
	}
	if ev.Status == "" {
		ev.Status = "pending"
	}
	reqHeaders, _ := json.Marshal(ev.RequestHeaders)
	respHeaders, _ := json.Marshal(ev.ResponseHeaders)
	usageJSON, _ := json.Marshal(ev.Usage)
	metadata := string(ev.Metadata)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO request_events (
  id, fingerprint, status, source_format, to_format, provider, executor_type, model,
  requested_model, alias, stream, api_key, auth_id, auth_index, auth_type, source,
  reasoning_effort, service_tier, generate, requested_at, completed_at, latency_ms,
  ttft_ms, failed, failure_status, failure_body, status_code, request_headers,
  response_headers, metadata, usage_json, request_body, upstream_request, response_body,
  created_at, updated_at
) VALUES (
  ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
)
ON CONFLICT(id) DO UPDATE SET
  fingerprint=excluded.fingerprint,
  status=excluded.status,
  source_format=excluded.source_format,
  to_format=excluded.to_format,
  provider=excluded.provider,
  executor_type=excluded.executor_type,
  model=excluded.model,
  requested_model=excluded.requested_model,
  alias=excluded.alias,
  stream=excluded.stream,
  api_key=excluded.api_key,
  auth_id=excluded.auth_id,
  auth_index=excluded.auth_index,
  auth_type=excluded.auth_type,
  source=excluded.source,
  reasoning_effort=excluded.reasoning_effort,
  service_tier=excluded.service_tier,
  generate=excluded.generate,
  requested_at=excluded.requested_at,
  completed_at=excluded.completed_at,
  latency_ms=excluded.latency_ms,
  ttft_ms=excluded.ttft_ms,
  failed=excluded.failed,
  failure_status=excluded.failure_status,
  failure_body=excluded.failure_body,
  status_code=excluded.status_code,
  request_headers=excluded.request_headers,
  response_headers=excluded.response_headers,
  metadata=excluded.metadata,
  usage_json=excluded.usage_json,
  request_body=excluded.request_body,
  upstream_request=excluded.upstream_request,
  response_body=excluded.response_body,
  updated_at=excluded.updated_at
`, ev.ID, ev.Fingerprint, ev.Status, ev.SourceFormat, ev.ToFormat, ev.Provider, ev.ExecutorType, ev.Model,
		ev.RequestedModel, ev.Alias, boolInt(ev.Stream), ev.APIKey, ev.AuthID, ev.AuthIndex, ev.AuthType, ev.Source,
		ev.ReasoningEffort, ev.ServiceTier, boolInt(ev.Generate), formatTime(ev.RequestedAt), formatOptionalTime(ev.CompletedAt),
		ev.LatencyMS, ev.TTFTMS, boolInt(ev.Failed), ev.FailureStatus, ev.FailureBody, ev.StatusCode, string(reqHeaders),
		string(respHeaders), metadata, string(usageJSON), ev.RequestBody, ev.UpstreamRequest, ev.ResponseBody,
		formatTime(ev.CreatedAt), formatTime(ev.UpdatedAt))
	return err
}

func (s *Store) GetEvent(ctx context.Context, id string) (*AuditEvent, error) {
	rows, err := s.queryEvents(ctx, "WHERE id = ?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if rows.Next() {
		return scanEvent(rows)
	}
	return nil, sql.ErrNoRows
}

func (s *Store) ListEvents(ctx context.Context, limit, offset int) ([]AuditEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.queryEvents(ctx, "ORDER BY created_at DESC LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ev)
	}
	return out, rows.Err()
}

func (s *Store) CountEvents(ctx context.Context) (int64, error) {
	var total int64
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM request_events").Scan(&total)
	return total, err
}

func (s *Store) DeleteEvents(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM request_events")
	return err
}

func (s *Store) RecordDelivery(ctx context.Context, eventID string, target WebhookTarget, attempt int, statusCode int, errText string, responseBody []byte) {
	if s == nil || s.db == nil {
		return
	}
	if len(responseBody) > 4096 {
		responseBody = responseBody[:4096]
	}
	_, _ = s.db.ExecContext(ctx, `
INSERT INTO webhook_deliveries(event_id, target_name, target_url, attempt, status_code, error, delivered_at, response_body)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		eventID, target.Name, target.URL, attempt, statusCode, errText, formatTime(time.Now().UTC()), string(responseBody))
}

func (s *Store) queryEvents(ctx context.Context, clause string, args ...any) (*sql.Rows, error) {
	query := `SELECT id, fingerprint, status, source_format, to_format, provider, executor_type, model,
requested_model, alias, stream, api_key, auth_id, auth_index, auth_type, source, reasoning_effort,
service_tier, generate, requested_at, completed_at, latency_ms, ttft_ms, failed, failure_status,
failure_body, status_code, request_headers, response_headers, metadata, usage_json, request_body,
upstream_request, response_body, created_at, updated_at FROM request_events ` + clause
	return s.db.QueryContext(ctx, query, args...)
}

func scanEvent(rows *sql.Rows) (*AuditEvent, error) {
	var ev AuditEvent
	var stream, generate, failed int
	var requestedAt, completedAt, createdAt, updatedAt string
	var reqHeaders, respHeaders, metadata, usageJSON sql.NullString
	err := rows.Scan(&ev.ID, &ev.Fingerprint, &ev.Status, &ev.SourceFormat, &ev.ToFormat, &ev.Provider,
		&ev.ExecutorType, &ev.Model, &ev.RequestedModel, &ev.Alias, &stream, &ev.APIKey, &ev.AuthID,
		&ev.AuthIndex, &ev.AuthType, &ev.Source, &ev.ReasoningEffort, &ev.ServiceTier, &generate,
		&requestedAt, &completedAt, &ev.LatencyMS, &ev.TTFTMS, &failed, &ev.FailureStatus, &ev.FailureBody,
		&ev.StatusCode, &reqHeaders, &respHeaders, &metadata, &usageJSON, &ev.RequestBody,
		&ev.UpstreamRequest, &ev.ResponseBody, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	ev.Stream = stream == 1
	ev.Generate = generate == 1
	ev.Failed = failed == 1
	ev.RequestedAt = parseTime(requestedAt)
	if completedAt != "" {
		t := parseTime(completedAt)
		ev.CompletedAt = &t
	}
	ev.CreatedAt = parseTime(createdAt)
	ev.UpdatedAt = parseTime(updatedAt)
	if reqHeaders.Valid {
		_ = json.Unmarshal([]byte(reqHeaders.String), &ev.RequestHeaders)
	}
	if respHeaders.Valid {
		_ = json.Unmarshal([]byte(respHeaders.String), &ev.ResponseHeaders)
	}
	if metadata.Valid && metadata.String != "" {
		ev.Metadata = json.RawMessage(metadata.String)
	}
	if usageJSON.Valid {
		_ = json.Unmarshal([]byte(usageJSON.String), &ev.Usage)
	}
	return &ev, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func formatOptionalTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return formatTime(*t)
}

func parseTime(v string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, v)
	return t
}
