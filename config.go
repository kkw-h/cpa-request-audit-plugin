package main

import (
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

const pluginID = "request-audit"

type Config struct {
	Enabled           bool            `yaml:"enabled" json:"enabled"`
	DatabasePath      string          `yaml:"database_path" json:"database_path"`
	WebhookTimeoutMS  int             `yaml:"webhook_timeout_ms" json:"webhook_timeout_ms"`
	WebhookMaxRetries int             `yaml:"webhook_max_retries" json:"webhook_max_retries"`
	Webhooks          []WebhookTarget `yaml:"webhooks" json:"webhooks"`
}

type rawConfig struct {
	Enabled           *bool           `yaml:"enabled"`
	DatabasePath      string          `yaml:"database_path"`
	WebhookTimeoutMS  int             `yaml:"webhook_timeout_ms"`
	WebhookMaxRetries *int            `yaml:"webhook_max_retries"`
	Webhooks          []WebhookTarget `yaml:"webhooks"`
}

type WebhookTarget struct {
	Name    string            `yaml:"name" json:"name"`
	URL     string            `yaml:"url" json:"url"`
	Enabled bool              `yaml:"enabled" json:"enabled"`
	Secret  string            `yaml:"secret" json:"secret,omitempty"`
	Headers map[string]string `yaml:"headers" json:"headers,omitempty"`
}

func defaultConfig() Config {
	return Config{
		Enabled:           true,
		DatabasePath:      "./request-audit.db",
		WebhookTimeoutMS:  5000,
		WebhookMaxRetries: 2,
	}
}

func parseConfig(raw []byte) Config {
	cfg := defaultConfig()
	if len(raw) == 0 {
		return cfg
	}
	var direct Config
	if yaml.Unmarshal(raw, &direct) == nil && (direct.DatabasePath != "" || direct.WebhookTimeoutMS != 0 || len(direct.Webhooks) > 0) {
		var rawDirect rawConfig
		_ = yaml.Unmarshal(raw, &rawDirect)
		mergeRawConfig(&cfg, rawDirect)
		return cfg
	}
	var wrapped struct {
		Plugins struct {
			Configs map[string]rawConfig `yaml:"configs"`
		} `yaml:"plugins"`
	}
	if yaml.Unmarshal(raw, &wrapped) == nil {
		if pluginCfg, ok := wrapped.Plugins.Configs[pluginID]; ok {
			mergeRawConfig(&cfg, pluginCfg)
		}
	}
	return cfg
}

func mergeRawConfig(dst *Config, src rawConfig) {
	if src.Enabled != nil {
		dst.Enabled = *src.Enabled
	}
	if src.DatabasePath != "" {
		dst.DatabasePath = src.DatabasePath
	}
	if src.WebhookTimeoutMS > 0 {
		dst.WebhookTimeoutMS = src.WebhookTimeoutMS
	}
	if src.WebhookMaxRetries != nil && *src.WebhookMaxRetries >= 0 {
		dst.WebhookMaxRetries = *src.WebhookMaxRetries
	}
	if src.Webhooks != nil {
		dst.Webhooks = src.Webhooks
	}
}

func (c Config) webhookTimeout() time.Duration {
	if c.WebhookTimeoutMS <= 0 {
		return 5 * time.Second
	}
	return time.Duration(c.WebhookTimeoutMS) * time.Millisecond
}

func normalizeDBPath(path string) string {
	if path == "" {
		path = defaultConfig().DatabasePath
	}
	if len(path) >= 2 && path[:2] == "~/" {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	return path
}
