package notify

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the push_config object as stored in quark_config.json.
type Config map[string]any

// KnownConfigKeys returns every channel key understood by this build. Backup
// redaction uses it as its coverage contract so adding a channel cannot evade
// the schema test.
func KnownConfigKeys() []string {
	out := make([]string, 0, len(knownKeys))
	out = append(out, knownKeys...)
	return out
}

func Decode(raw json.RawMessage) Config {
	cfg := Config{}
	if len(raw) > 0 {
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err == nil && decoded != nil {
			cfg = decoded
		}
	}
	cfg.ApplyEnv()
	return cfg
}

// ApplyEnv lets deployment secrets override the config file, mirroring the
// way notify.py reads every known key from the environment.
func (c Config) ApplyEnv() {
	for _, key := range knownKeys {
		if value := os.Getenv(key); value != "" {
			c[key] = value
		}
	}
}

func (c Config) Str(key string) string {
	value, ok := c[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

func (c Config) Truthy(key string) bool {
	value, ok := c[key]
	if !ok || value == nil {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case float64:
		return typed != 0
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "", "false", "0", "no", "off":
			return false
		}
		return true
	default:
		return true
	}
}

func (c Config) Int(key string) int {
	value := c.Str(key)
	if value == "" {
		return 0
	}
	if n, err := strconv.Atoi(value); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(value, 64); err == nil {
		return int(f)
	}
	return 0
}

// RunNotifyEnabled reports whether changed save/watch outcomes join the
// success digest. No-change runs are silent regardless. Defaults to enabled;
// set QUARK_RUN_NOTIFY to false (config or env) to disable that category.
func (c Config) RunNotifyEnabled() bool {
	if strings.EqualFold(os.Getenv("QUARK_RUN_NOTIFY"), "false") {
		return false
	}
	value, ok := c["QUARK_RUN_NOTIFY"]
	if !ok || value == nil {
		return true
	}
	return c.Truthy("QUARK_RUN_NOTIFY")
}

// SignNotifyEnabled reports whether newly completed daily sign results join
// the success digest. Sign failures remain immediate and are not controlled by
// this switch.
func (c Config) SignNotifyEnabled() bool {
	if strings.EqualFold(os.Getenv("QUARK_SIGN_NOTIFY"), "false") {
		return false
	}
	value, ok := c["QUARK_SIGN_NOTIFY"]
	if !ok || value == nil {
		return true
	}
	return c.Truthy("QUARK_SIGN_NOTIFY")
}

// SuccessDigestInterval is the cadence of successful-change digests. The
// default is ten minutes. A configured zero disables successful digests
// without disabling immediate failures. Values are clamped to one day so a
// malformed config cannot leave pending items indefinitely.
func (c Config) SuccessDigestInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv(SuccessDigestMinutesKey))
	if raw == "" {
		value, ok := c[SuccessDigestMinutesKey]
		if !ok || value == nil {
			return time.Duration(DefaultSuccessDigestMinutes) * time.Minute
		}
		raw = c.Str(SuccessDigestMinutesKey)
	}
	minutes, err := strconv.Atoi(raw)
	if err != nil {
		return time.Duration(DefaultSuccessDigestMinutes) * time.Minute
	}
	if minutes <= 0 {
		return 0
	}
	if minutes > 24*60 {
		minutes = 24 * 60
	}
	return time.Duration(minutes) * time.Minute
}
