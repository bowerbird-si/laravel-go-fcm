package fcm

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"strings"
)

const serviceAccountRedacted = "[not shown]"

// ServiceAccount holds the validated Google service-account credentials used to
// sign OAuth2 JWT bearer assertions for FCM HTTP v1.
//
// PHP equivalent: the JSON key kreait/laravel-firebase reads from
// FIREBASE_CREDENTIALS and passes to google/auth's ServiceAccountCredentials.
//
// The private key is a secret. Formatting (%v, %+v, %#v), structured logging
// (slog), and text/JSON encoding never reveal the private key, and validation
// errors never repeat credential field values or file paths.
type ServiceAccount struct {
	projectID    string
	clientEmail  string
	privateKeyID string
	key          *rsa.PrivateKey
}

// ParseServiceAccount validates service-account JSON bytes and parses the RSA
// private key.
//
// Required fields: type == "service_account", project_id (matching Google's
// project ID rule), non-empty client_email, and a PEM-encoded PKCS#8 or PKCS#1
// RSA private_key of at least 2048 bits. Optional private_key_id becomes the
// JWT "kid" header. Other fields, including token_uri, are ignored so a key
// file cannot redirect signed assertions.
func ParseServiceAccount(data []byte) (*ServiceAccount, error) {
	val, err := decodeOrderedJSON(data)
	if err != nil {
		return nil, &CredentialsError{Reason: "it is not a JSON object"}
	}
	fields, ok := val.(*Object)
	if !ok {
		return nil, &CredentialsError{Reason: "it is not a JSON object"}
	}

	typ, ok, err := credentialText(fields, "type")
	if err != nil {
		return nil, err
	}
	if !ok || typ != "service_account" {
		return nil, &CredentialsError{Reason: "its `type` is not `service_account`"}
	}

	projectID, ok, err := credentialText(fields, "project_id")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &CredentialsError{Reason: "it has no `project_id`"}
	}
	if !IsValidProjectID(projectID) {
		return nil, &CredentialsError{Reason: "its `project_id` is not a project id"}
	}

	clientEmail, ok, err := credentialText(fields, "client_email")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &CredentialsError{Reason: "it has no `client_email`"}
	}
	if clientEmail == "" {
		return nil, &CredentialsError{Reason: "its `client_email` is empty"}
	}

	privateKeyPEM, ok, err := credentialText(fields, "private_key")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &CredentialsError{Reason: "it has no `private_key`"}
	}

	privateKeyID, _, err := credentialText(fields, "private_key_id")
	if err != nil {
		return nil, err
	}

	key, err := parseRSAPrivateKey(privateKeyPEM)
	if err != nil {
		return nil, err
	}

	return &ServiceAccount{
		projectID:    projectID,
		clientEmail:  clientEmail,
		privateKeyID: privateKeyID,
		key:          key,
	}, nil
}

// ReadServiceAccountFile reads a service-account JSON file from path and parses
// it with [ParseServiceAccount]. The temporary file buffer is cleared before
// returning. Neither file errors nor parse errors repeat path.
func ReadServiceAccountFile(path string) (*ServiceAccount, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		// Never include path in the error: a caller may have passed JSON where a path belongs.
		return nil, ErrCredentialsFile
	}
	defer clear(data)
	return ParseServiceAccount(data)
}

// ProjectID returns the validated Firebase project ID inserted into FCM send URLs.
func (a *ServiceAccount) ProjectID() string {
	if a == nil {
		return ""
	}
	return a.projectID
}

// ClientEmail returns the service account's client_email (JWT iss claim).
func (a *ServiceAccount) ClientEmail() string {
	if a == nil {
		return ""
	}
	return a.clientEmail
}

// PrivateKeyID returns the optional private_key_id (JWT kid header).
func (a *ServiceAccount) PrivateKeyID() string {
	if a == nil {
		return ""
	}
	return a.privateKeyID
}

// String implements fmt.Stringer without revealing the private key.
func (a *ServiceAccount) String() string {
	if a == nil {
		return "<nil>"
	}
	return fmt.Sprintf("fcm.ServiceAccount{ProjectID:%q, ClientEmail:%q, PrivateKey:%s}",
		a.projectID, a.clientEmail, serviceAccountRedacted)
}

// GoString implements fmt.GoStringer without revealing the private key.
func (a *ServiceAccount) GoString() string {
	return a.String()
}

// Format implements fmt.Formatter so every format verb (%v, %+v, %#v, %s)
// writes the redacted summary without exposing private key material.
func (a *ServiceAccount) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(a.String()))
}

// LogValue implements slog.LogValuer without revealing the private key.
func (a *ServiceAccount) LogValue() slog.Value {
	if a == nil {
		return slog.StringValue("<nil>")
	}
	return slog.GroupValue(
		slog.String("project_id", a.projectID),
		slog.String("client_email", a.clientEmail),
		slog.String("private_key", serviceAccountRedacted),
	)
}

// MarshalText implements encoding.TextMarshaler with the private key redacted.
func (a *ServiceAccount) MarshalText() ([]byte, error) {
	return []byte(a.String()), nil
}

// MarshalJSON implements json.Marshaler with the private key redacted.
func (a *ServiceAccount) MarshalJSON() ([]byte, error) {
	return json.Marshal(a.String())
}

// IsValidProjectID reports whether projectID conforms to Google's project ID
// rule: 6 to 30 lowercase ASCII letters, digits, or hyphens, starting with a
// letter and not ending with a hyphen.
func IsValidProjectID(projectID string) bool {
	if len(projectID) < 6 || len(projectID) > 30 {
		return false
	}
	if projectID[0] < 'a' || projectID[0] > 'z' {
		return false
	}
	if projectID[len(projectID)-1] == '-' {
		return false
	}
	for i := range len(projectID) {
		b := projectID[i]
		isLower := b >= 'a' && b <= 'z'
		isDigit := b >= '0' && b <= '9'
		if !isLower && !isDigit && b != '-' {
			return false
		}
	}
	return true
}

func credentialText(fields *Object, name string) (string, bool, error) {
	raw, exists := fields.Get(name)
	if !exists || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, &CredentialsError{Reason: "`" + name + "` is not text"}
	}
	return s, true, nil
}

func parseRSAPrivateKey(pemText string) (*rsa.PrivateKey, error) {
	hasPKCS8 := strings.Contains(pemText, "-----BEGIN PRIVATE KEY-----")
	hasPKCS1 := strings.Contains(pemText, "-----BEGIN RSA PRIVATE KEY-----")
	if !hasPKCS8 && !hasPKCS1 {
		return nil, &CredentialsError{Reason: "its `private_key` is not a PEM key"}
	}

	var block *pem.Block
	rest := []byte(pemText)
	for len(rest) > 0 {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type == "PRIVATE KEY" || b.Type == "RSA PRIVATE KEY" {
			block = b
			break
		}
	}
	if block == nil {
		return nil, &CredentialsError{Reason: "its `private_key` is not an RSA key"}
	}
	defer clear(block.Bytes)

	var rsaKey *rsa.PrivateKey
	switch block.Type {
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, &CredentialsError{Reason: "its `private_key` is not an RSA key"}
		}
		var ok bool
		rsaKey, ok = parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, &CredentialsError{Reason: "its `private_key` is not an RSA key"}
		}
	case "RSA PRIVATE KEY":
		parsed, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, &CredentialsError{Reason: "its `private_key` is not an RSA key"}
		}
		rsaKey = parsed
	default:
		return nil, &CredentialsError{Reason: "its `private_key` is not an RSA key"}
	}

	if err := rsaKey.Validate(); err != nil {
		return nil, &CredentialsError{Reason: "its `private_key` is not an RSA key"}
	}
	// Checked in exact bits so a 2041..2047-bit key cannot pass a 256-byte check.
	if rsaKey.N == nil || rsaKey.N.BitLen() < 2048 {
		return nil, &CredentialsError{Reason: "its `private_key` is smaller than 2048 bits"}
	}

	return rsaKey, nil
}
