package laravelfcm

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"

	"github.com/bowerbird-si/laravel-go-fcm"
)

// Config holds the Laravel for Go FCM settings. [New] reads environment
// variables first, then applies any configure callbacks passed in code.
//
// PHP equivalent: the FCM settings (where PHP relied on kreait/laravel-firebase's
// FIREBASE_CREDENTIALS and firebase.projects.*).
//
// String, GoString, Format, and LogValue redact credentials, sender entries
// from FCM_SENDERS, and custom endpoint URLs so secrets or URL passwords never
// appear in logs or panic dumps.
type Config struct {
	// Credentials is the default sender's service-account key (FCM_CREDENTIALS:
	// path to a JSON key file or the JSON text itself).
	Credentials Credentials

	// Senders registers additional named senders in code, selected by
	// [fcm.Message.UsingClient]. Entries set here take precedence over names
	// parsed from FCM_SENDERS.
	Senders map[string]Credentials

	// Endpoint overrides Google's FCM HTTP v1 base URL (FCM_ENDPOINT, default
	// [fcm.DefaultFCMEndpoint]). Must be https, or http on a numeric loopback IP.
	Endpoint string

	// TokenEndpoint overrides Google's OAuth2 token endpoint (FCM_TOKEN_ENDPOINT,
	// default [fcm.DefaultTokenEndpoint]). Must be https, or http on a numeric
	// loopback IP.
	TokenEndpoint string

	// Timeout bounds one HTTP request to FCM or the token endpoint (FCM_TIMEOUT,
	// default 30s). Accepts Go durations (e.g. "30s") or positive integer seconds
	// (e.g. "30").
	Timeout time.Duration

	// ConnectTimeout bounds establishing a connection (FCM_CONNECT_TIMEOUT,
	// default 10s). Accepts Go durations or positive integer seconds.
	ConnectTimeout time.Duration

	// HTTPClient overrides the HTTP client used by generated [*fcm.Client]
	// instances (for example, an httptest.NewTLSServer client in tests).
	HTTPClient *http.Client

	// Sender replaces the default FCM sender (for example, a [*fcmtest.Fake] or
	// custom [fcm.Sender]). A test fake is refused in production.
	Sender fcm.Sender

	// NamedSenders replaces individual named senders with custom [fcm.Sender]
	// values. A test fake is refused in production.
	NamedSenders map[string]fcm.Sender

	// sendersEnv holds raw comma-separated entries read from FCM_SENDERS. Kept
	// unexported and omitted from formatting so a key pasted into FCM_SENDERS
	// by mistake is never printed.
	sendersEnv []string
	// envErr captures invalid FCM_* values read during readFrom without echoing
	// sensitive values.
	envErr error
}

func defaultConfig() Config {
	return Config{
		Endpoint:       fcm.DefaultFCMEndpoint,
		TokenEndpoint:  fcm.DefaultTokenEndpoint,
		Timeout:        fcm.DefaultTimeout,
		ConnectTimeout: fcm.DefaultConnectTimeout,
	}
}

func (c *Config) readFrom(env *config.Env) {
	if env == nil {
		return
	}
	// Lookup directly rather than typed parsers that echo invalid values.
	if raw, ok := env.Lookup("FCM_CREDENTIALS"); ok {
		c.Credentials = CredentialsFromEnv(raw)
	}
	if raw, ok := env.Lookup("FCM_SENDERS"); ok {
		parts := strings.Split(raw, ",")
		entries := make([]string, 0, len(parts))
		for _, part := range parts {
			entries = append(entries, strings.TrimSpace(part))
		}
		c.sendersEnv = entries
	}
	if raw, ok := env.Lookup("FCM_ENDPOINT"); ok {
		c.Endpoint = raw
	}
	if raw, ok := env.Lookup("FCM_TOKEN_ENDPOINT"); ok {
		c.TokenEndpoint = raw
	}
	if raw, ok := env.Lookup("FCM_TIMEOUT"); ok {
		d, err := parsePositiveTimeout(raw)
		if err != nil {
			c.envErr = errors.Join(c.envErr, fmt.Errorf("FCM_TIMEOUT: %w", err))
		} else {
			c.Timeout = d
		}
	}
	if raw, ok := env.Lookup("FCM_CONNECT_TIMEOUT"); ok {
		d, err := parsePositiveTimeout(raw)
		if err != nil {
			c.envErr = errors.Join(c.envErr, fmt.Errorf("FCM_CONNECT_TIMEOUT: %w", err))
		} else {
			c.ConnectTimeout = d
		}
	}
}

// parsePositiveTimeout accepts either a positive Go duration ("30s", "500ms")
// or a positive integer number of seconds ("30").
func parsePositiveTimeout(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if secs, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if secs <= 0 {
			return 0, errors.New("must be above zero")
		}
		d := time.Duration(secs) * time.Second
		if d/time.Second != time.Duration(secs) {
			return 0, errors.New("duration overflows")
		}
		return d, nil
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d <= 0 {
		return 0, errors.New("must be a positive duration above zero (such as 30s or 30)")
	}
	return d, nil
}

// parseSenderEntry validates a single FCM_SENDERS "name=path" entry.
// Name: 1..64 ASCII letters, digits, '-', '_', '.'.
// Path: 1..4096 bytes with no '{', '"', or ASCII control characters (so a JSON
// service account pasted into FCM_SENDERS by mistake is rejected cleanly).
func parseSenderEntry(entry string) (string, string, bool) {
	name, path, ok := strings.Cut(entry, "=")
	if !ok {
		return "", "", false
	}
	name = strings.TrimSpace(name)
	path = strings.TrimSpace(path)
	if len(name) == 0 || len(name) > 64 {
		return "", "", false
	}
	for i := range len(name) {
		b := name[i]
		isAlphaNum := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
		if !isAlphaNum && b != '-' && b != '_' && b != '.' {
			return "", "", false
		}
	}
	if len(path) == 0 || len(path) > 4096 {
		return "", "", false
	}
	for i := range len(path) {
		b := path[i]
		if b == '{' || b == '"' || b < 0x20 || b == 0x7f {
			return "", "", false
		}
	}
	return name, path, true
}

func (c Config) endpointSummary(value, def, envName string) string {
	if value == "" || value == def {
		return "Google's address"
	}
	return "custom endpoint (" + envName + ")"
}

func (c Config) codeSenderNames() []string {
	if len(c.Senders) == 0 && len(c.NamedSenders) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Senders)+len(c.NamedSenders))
	for k := range c.Senders {
		names = append(names, k)
	}
	for k := range c.NamedSenders {
		if !slices.Contains(names, k) {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

// String formats c without exposing credentials, FCM_SENDERS values, or custom
// endpoint URLs.
func (c Config) String() string {
	return fmt.Sprintf(
		"laravelfcm.Config{Credentials:%s, SendersEnv:%d entries, Senders:%v, Endpoint:%q, TokenEndpoint:%q, Timeout:%s, ConnectTimeout:%s}",
		c.Credentials.String(),
		len(c.sendersEnv),
		c.codeSenderNames(),
		c.endpointSummary(c.Endpoint, fcm.DefaultFCMEndpoint, "FCM_ENDPOINT"),
		c.endpointSummary(c.TokenEndpoint, fcm.DefaultTokenEndpoint, "FCM_TOKEN_ENDPOINT"),
		c.Timeout,
		c.ConnectTimeout,
	)
}

// GoString formats c safely without revealing secrets.
func (c Config) GoString() string {
	return c.String()
}

// Format writes the redacted config summary for every format verb.
func (c Config) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(c.String()))
}

// LogValue implements slog.LogValuer with all secrets redacted.
func (c Config) LogValue() slog.Value {
	return slog.StringValue(c.String())
}

// MarshalText implements encoding.TextMarshaler with secrets and endpoint URLs redacted.
func (c Config) MarshalText() ([]byte, error) {
	return []byte(c.String()), nil
}

// MarshalJSON implements json.Marshaler with secrets and endpoint URLs redacted.
func (c Config) MarshalJSON() ([]byte, error) {
	return json.Marshal(c.String())
}
