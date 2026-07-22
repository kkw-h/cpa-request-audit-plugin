package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
)

type WebhookDispatcher struct {
	store *Store
	cfg   Config
}
func NewWebhookDispatcher(store *Store, cfg Config) *WebhookDispatcher {
	return &WebhookDispatcher{store: store, cfg: cfg}
}

func (d *WebhookDispatcher) Dispatch(ev AuditEvent) {
	if d == nil || len(d.cfg.Webhooks) == 0 {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"event":      "request.completed",
		"event_id":   ev.ID,
		"created_at": time.Now().UTC(),
		"data":       ev,
	})
	if err != nil {
		return
	}
	for _, target := range d.cfg.Webhooks {
		target := target
		if !target.Enabled || target.URL == "" {
			continue
		}
		go d.deliver(ev.ID, target, payload)
	}
}

func (d *WebhookDispatcher) deliver(eventID string, target WebhookTarget, payload []byte) {
	retries := d.cfg.WebhookMaxRetries
	if retries < 0 {
		retries = 0
	}
	for attempt := 1; attempt <= retries+1; attempt++ {
		statusCode, responseBody, errText := d.doOnce(target, payload)
		if d.store != nil {
			d.store.RecordDelivery(context.Background(), eventID, target, attempt, statusCode, errText, responseBody)
		}
		if errText == "" && statusCode >= 200 && statusCode < 300 {
			return
		}
		if attempt <= retries {
			time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
		}
	}
}

func (d *WebhookDispatcher) doOnce(target WebhookTarget, payload []byte) (int, []byte, string) {
	ctx, cancel := context.WithTimeout(context.Background(), d.cfg.webhookTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "cpa-request-audit-plugin/0.1.0")
	req.Header.Set("X-CPA-Audit-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	if target.Secret != "" {
		req.Header.Set("X-CPA-Audit-Signature", signPayload(target.Secret, payload))
	}
	for k, v := range target.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, body, resp.Status
	}
	return resp.StatusCode, body, ""
}

func signPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}
