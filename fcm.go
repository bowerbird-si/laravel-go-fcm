package fcm

import "time"

// Version is the version of this module.
const Version = "0.1.0"

const (
	// DefaultFCMEndpoint is Google's Firebase Cloud Messaging HTTP v1 base URL.
	DefaultFCMEndpoint = "https://fcm.googleapis.com/v1/"

	// DefaultTokenEndpoint is Google's OAuth2 token endpoint for service-account
	// JWT bearer exchanges.
	DefaultTokenEndpoint = "https://oauth2.googleapis.com/token"

	// FCMScope is the single OAuth2 scope required to send messages through
	// Firebase Cloud Messaging.
	FCMScope = "https://www.googleapis.com/auth/firebase.messaging"

	// TokensPerRequest is the maximum number of device tokens sent in one
	// multicast round.
	//
	// PHP equivalent: FcmChannel::TOKENS_PER_REQUEST.
	TokensPerRequest = 500

	// ConcurrentRequests is the maximum number of HTTP requests kept in flight
	// at once during a multicast or send-all call.
	ConcurrentRequests = 16

	// MaxResponseBytes is the maximum HTTP response body size read from FCM or
	// the token endpoint (64 KiB). Larger replies fail closed.
	MaxResponseBytes = 64 * 1024

	// TokenLifetime is the requested lifetime of each signed JWT assertion (1 hour).
	TokenLifetime = time.Hour

	// MaxTokenLifetime caps how long a cached OAuth2 access token is reused (24 hours).
	MaxTokenLifetime = 24 * time.Hour

	// RefreshMargin is how early before expiry a cached access token is refreshed.
	RefreshMargin = time.Minute

	// IssuedAtSkew backdates JWT iat claims by one minute to tolerate clock skew,
	// matching google/auth.
	IssuedAtSkew = time.Minute

	// DefaultTimeout bounds a single HTTP request to FCM or the token endpoint.
	DefaultTimeout = 30 * time.Second

	// DefaultConnectTimeout bounds establishing a TCP/TLS connection.
	DefaultConnectTimeout = 10 * time.Second
)
