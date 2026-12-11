package fcm

import (
	"errors"
	"fmt"
)

// Sentinel errors returned directly or wrapped by typed errors in this package.
// Callers match them with [errors.Is].
var (
	// ErrNotAnObject is returned when a JSON field that must be an object is not one.
	ErrNotAnObject = errors.New("fcm: value must be a JSON object")

	// ErrNotAStringMap is returned when a message's data field contains a non-string value.
	ErrNotAStringMap = errors.New("fcm: data values must be strings")

	// ErrReservedDataKey is returned when a data key uses an FCM reserved word ("from" or "message_type").
	ErrReservedDataKey = errors.New("fcm: reserved data key")

	// ErrReservedDataPrefix is returned when a data key starts with an FCM reserved prefix ("google" or "gcm").
	ErrReservedDataPrefix = errors.New("fcm: reserved data prefix")

	// ErrMissingTarget is returned by Client.Send and Client.Validate when a message has no token, topic, or condition.
	ErrMissingTarget = errors.New("fcm: the message is missing a target")

	// ErrNoRegistrationTokens is returned by Client.SendMulticast when no non-empty device token is provided.
	ErrNoRegistrationTokens = errors.New("fcm: no registration tokens provided")

	// ErrInvalidCredentials is returned when service-account JSON fails validation.
	ErrInvalidCredentials = errors.New("fcm: invalid service account credentials")

	// ErrCredentialsFile is returned when a service-account file cannot be read.
	ErrCredentialsFile = errors.New("fcm: the service account file could not be read")

	// ErrInvalidEndpoint is returned when an FCM or token endpoint URL fails validation.
	ErrInvalidEndpoint = errors.New("fcm: invalid endpoint")

	// ErrTokenRequest is returned when the OAuth2 token endpoint rejects an assertion.
	ErrTokenRequest = errors.New("fcm: token endpoint rejected request")

	// ErrInvalidResponse is returned when FCM or the token endpoint sends a reply that cannot be read.
	ErrInvalidResponse = errors.New("fcm: invalid response")

	// ErrNotWritable is returned when a message cannot be encoded as JSON.
	ErrNotWritable = errors.New("fcm: the message could not be written as JSON")

	// ErrInvalidArgument corresponds to PHP's Kreait\Firebase\Exception\Messaging\InvalidArgument.
	ErrInvalidArgument = errors.New("fcm: invalid argument")

	// ErrInvalidMessage corresponds to PHP's Kreait\Firebase\Exception\Messaging\InvalidMessage (HTTP 400).
	ErrInvalidMessage = errors.New("fcm: invalid message")

	// ErrAuthentication corresponds to PHP's Kreait\Firebase\Exception\Messaging\AuthenticationError (HTTP 401/403).
	ErrAuthentication = errors.New("fcm: authentication error")

	// ErrSenderIDMismatch corresponds to PHP's Kreait\Firebase\Exception\Messaging\SenderIdMismatch (HTTP 403).
	ErrSenderIDMismatch = errors.New("fcm: sender ID mismatch")

	// ErrNotFound corresponds to PHP's Kreait\Firebase\Exception\Messaging\NotFound (HTTP 404).
	ErrNotFound = errors.New("fcm: not found")

	// ErrQuotaExceeded corresponds to PHP's Kreait\Firebase\Exception\Messaging\QuotaExceeded (HTTP 429).
	ErrQuotaExceeded = errors.New("fcm: quota exceeded")

	// ErrServerError corresponds to PHP's Kreait\Firebase\Exception\Messaging\ServerError (HTTP 500).
	ErrServerError = errors.New("fcm: server error")

	// ErrServerUnavailable corresponds to PHP's Kreait\Firebase\Exception\Messaging\ServerUnavailable (HTTP 502/503).
	ErrServerUnavailable = errors.New("fcm: server unavailable")

	// ErrMessaging corresponds to PHP's Kreait\Firebase\Exception\Messaging\MessagingError (other HTTP errors).
	ErrMessaging = errors.New("fcm: messaging error")

	// ErrConnectionFailed corresponds to PHP's Kreait\Firebase\Exception\Messaging\ApiConnectionFailed.
	ErrConnectionFailed = errors.New("fcm: API connection failed")
)

// ValidationError reports a local message validation failure before any request
// is sent. It unwraps to one of [ErrNotAnObject], [ErrNotAStringMap],
// [ErrReservedDataKey], or [ErrReservedDataPrefix].
type ValidationError struct {
	Sentinel error
	Field    string
	Key      string
	Prefix   string
}

// Error returns a human-readable description of the validation failure.
func (e *ValidationError) Error() string {
	switch {
	case errors.Is(e.Sentinel, ErrNotAnObject):
		return fmt.Sprintf("fcm: `%s` must be a JSON object", e.Field)
	case errors.Is(e.Sentinel, ErrNotAStringMap):
		return fmt.Sprintf("fcm: `%s` values must be strings", e.Field)
	case errors.Is(e.Sentinel, ErrReservedDataKey):
		return fmt.Sprintf("fcm: `%s` is a reserved word and cannot be used as a key in FCM data payloads", e.Key)
	case errors.Is(e.Sentinel, ErrReservedDataPrefix):
		return fmt.Sprintf("fcm: `%s` is a reserved prefix and cannot be used as a key in FCM data payloads", e.Prefix)
	default:
		if e.Sentinel != nil {
			return e.Sentinel.Error()
		}
		return "fcm: invalid message"
	}
}

// Unwrap returns the underlying sentinel error.
func (e *ValidationError) Unwrap() error {
	return e.Sentinel
}

// Permanent reports true so queued notifications do not retry invalid messages.
func (*ValidationError) Permanent() bool {
	return true
}

// CredentialsError reports why service-account credentials were rejected. Its
// message names only the field or check that failed, never any secret value.
type CredentialsError struct {
	Reason string
}

// Error returns the fixed validation sentence.
func (e *CredentialsError) Error() string {
	return "fcm: the service account is not usable: " + e.Reason
}

// Unwrap returns [ErrInvalidCredentials].
func (*CredentialsError) Unwrap() error {
	return ErrInvalidCredentials
}

// EndpointError reports why an endpoint URL was rejected. It never includes the
// URL itself because a refused URL may contain credentials or query tokens.
type EndpointError struct {
	Reason string
}

// Error returns the fixed reason sentence without the URL.
func (e *EndpointError) Error() string {
	return "fcm: the endpoint is not allowed: " + e.Reason
}

// Unwrap returns [ErrInvalidEndpoint].
func (*EndpointError) Unwrap() error {
	return ErrInvalidEndpoint
}

// TokenRequestError reports a non-200 reply from the OAuth2 token endpoint.
type TokenRequestError struct {
	Status      int
	Code        string
	Description string
}

// Error returns the bounded, sanitized error message from the token endpoint.
func (e *TokenRequestError) Error() string {
	if e.Description != "" {
		return fmt.Sprintf("fcm: the token endpoint answered %d: %s (%s)", e.Status, e.Code, e.Description)
	}
	return fmt.Sprintf("fcm: the token endpoint answered %d: %s", e.Status, e.Code)
}

// Unwrap returns [ErrTokenRequest].
func (*TokenRequestError) Unwrap() error {
	return ErrTokenRequest
}

// ResponseError reports a reply from FCM or the token endpoint that could not
// be parsed or exceeded [MaxResponseBytes].
type ResponseError struct {
	Peer   string
	Reason string
}

// Error returns a concise description of the unreadable reply.
func (e *ResponseError) Error() string {
	return fmt.Sprintf("fcm: %s gave an unusable reply: %s", e.Peer, e.Reason)
}

// Unwrap returns [ErrInvalidResponse].
func (*ResponseError) Unwrap() error {
	return ErrInvalidResponse
}
