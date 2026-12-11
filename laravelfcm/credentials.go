package laravelfcm

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bowerbird-si/laravel-go-fcm"
	"log/slog"
	"os"
	"strings"
)

const redacted = "[not shown]"

type credKind uint8

const (
	credMissing credKind = iota
	credFile
	credJSON
)

type credPayload struct {
	kind  credKind
	value string
}

// Credentials holds a service-account key source — either a file path or raw
// JSON — without exposing its value or path to formatting, structured logging,
// or text/JSON encoding.
//
// PHP equivalent: FIREBASE_CREDENTIALS in kreait/laravel-firebase.
//
// Its zero value represents missing credentials. The raw path or JSON is held
// behind an unexported pointer so enclosing structs formatted with %v, %+v, or
// %#v cannot print secret material even when JSON is pasted where a path
// belongs.
type Credentials struct {
	inner *credPayload
}

// CredentialsFile constructs [Credentials] pointing to a service-account JSON
// key file at path. An empty path yields the zero [Credentials].
func CredentialsFile(path string) Credentials {
	if path == "" {
		return Credentials{}
	}
	return Credentials{inner: &credPayload{kind: credFile, value: path}}
}

// CredentialsJSON constructs [Credentials] holding raw service-account JSON.
// An empty string yields the zero [Credentials].
func CredentialsJSON(rawJSON string) Credentials {
	if rawJSON == "" {
		return Credentials{}
	}
	return Credentials{inner: &credPayload{kind: credJSON, value: rawJSON}}
}

// CredentialsFromEnv classifies an environment value as a file path when it
// refers to an existing regular file, or as raw JSON otherwise.
func CredentialsFromEnv(raw string) Credentials {
	if raw == "" {
		return Credentials{}
	}
	if strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return CredentialsJSON(raw)
	}
	if info, err := os.Stat(raw); err == nil && info.Mode().IsRegular() {
		return CredentialsFile(raw)
	}
	return CredentialsJSON(raw)
}

// IsZero reports whether no credentials were provided.
func (c Credentials) IsZero() bool {
	return c.inner == nil || c.inner.kind == credMissing || c.inner.value == ""
}

// Read loads and validates the service account. Errors never repeat the path or
// any secret field value.
func (c Credentials) Read() (*fcm.ServiceAccount, error) {
	if c.IsZero() {
		return nil, errors.New("FCM_CREDENTIALS is not set")
	}
	switch c.inner.kind {
	case credFile:
		return fcm.ReadServiceAccountFile(c.inner.value)
	case credJSON:
		return fcm.ParseServiceAccount([]byte(c.inner.value))
	default:
		return nil, errors.New("FCM_CREDENTIALS is not set")
	}
}

// String implements fmt.Stringer without revealing paths or JSON contents.
func (c Credentials) String() string {
	if c.IsZero() {
		return "laravelfcm.Credentials(missing)"
	}
	switch c.inner.kind {
	case credFile:
		return "laravelfcm.Credentials(file:" + redacted + ")"
	case credJSON:
		return "laravelfcm.Credentials(json:" + redacted + ")"
	default:
		return "laravelfcm.Credentials(missing)"
	}
}

// GoString implements fmt.GoStringer without revealing paths or JSON contents.
func (c Credentials) GoString() string {
	return c.String()
}

// Format implements fmt.Formatter so every format verb (%v, %+v, %#v, %x)
// writes only the redacted summary.
func (c Credentials) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(c.String()))
}

// LogValue implements slog.LogValuer without revealing paths or JSON contents.
func (c Credentials) LogValue() slog.Value {
	return slog.StringValue(c.String())
}

// MarshalText implements encoding.TextMarshaler with credentials redacted.
func (c Credentials) MarshalText() ([]byte, error) {
	return []byte(c.String()), nil
}

// MarshalJSON implements json.Marshaler with credentials redacted.
func (c Credentials) MarshalJSON() ([]byte, error) {
	return json.Marshal(c.String())
}
