package fcm

import (
	"net/netip"
	"net/url"
	"strings"
)

// Endpoints holds the FCM HTTP v1 API base URL and the OAuth2 token endpoint
// URL. Both default to Google's production endpoints.
//
// Custom endpoints must use https, or http on a numeric loopback IP address
// (127.0.0.0/8 or ::1) for local tests. Hostnames like "localhost" are rejected
// over http because name resolution could direct bearer tokens off-host in
// cleartext. Userinfo, queries, and fragments are always refused.
type Endpoints struct {
	fcm   string
	token string
}

// NewEndpoints returns [Endpoints] set to [DefaultFCMEndpoint] and
// [DefaultTokenEndpoint].
func NewEndpoints() Endpoints {
	return Endpoints{
		fcm:   DefaultFCMEndpoint,
		token: DefaultTokenEndpoint,
	}
}

// FCM returns the FCM HTTP v1 base URL (always ending with "/").
func (e Endpoints) FCM() string {
	if e.fcm == "" {
		return DefaultFCMEndpoint
	}
	return e.fcm
}

// Token returns the OAuth2 token endpoint URL.
func (e Endpoints) Token() string {
	if e.token == "" {
		return DefaultTokenEndpoint
	}
	return e.token
}

// WithFCM returns a copy of e with the FCM API base URL validated and set,
// appending a trailing "/" if absent.
func (e Endpoints) WithFCM(endpoint string) (Endpoints, error) {
	checked, err := validateEndpoint(endpoint)
	if err != nil {
		return Endpoints{}, err
	}
	if !strings.HasSuffix(checked, "/") {
		checked += "/"
	}
	out := e
	if out.token == "" {
		out.token = DefaultTokenEndpoint
	}
	out.fcm = checked
	return out, nil
}

// WithToken returns a copy of e with the OAuth2 token endpoint URL validated
// and set.
func (e Endpoints) WithToken(endpoint string) (Endpoints, error) {
	checked, err := validateEndpoint(endpoint)
	if err != nil {
		return Endpoints{}, err
	}
	out := e
	if out.fcm == "" {
		out.fcm = DefaultFCMEndpoint
	}
	out.token = checked
	return out, nil
}

// IsLoopbackEndpoint reports whether endpoint is an http URL pointing at a
// numeric loopback IP address (127.0.0.0/8 or ::1, with no IPv6 zone).
// Hostnames such as "localhost" return false.
func IsLoopbackEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || !strings.EqualFold(u.Scheme, "http") || u.Opaque != "" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" {
		return false
	}
	return addr.IsLoopback()
}

func validateEndpoint(raw string) (string, error) {
	// Never repeat raw in errors: a rejected address may contain a password or query token.
	if raw == "" || strings.TrimSpace(raw) != raw {
		return "", &EndpointError{Reason: "it is not a URL"}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Opaque != "" {
		return "", &EndpointError{Reason: "it is not a URL"}
	}
	if u.Hostname() == "" {
		return "", &EndpointError{Reason: "it has no host"}
	}
	if u.User != nil {
		return "", &EndpointError{Reason: "it has a user or a password"}
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.ContainsAny(raw, "?#") {
		return "", &EndpointError{Reason: "it has a query or a fragment"}
	}
	scheme := strings.ToLower(u.Scheme)
	u.Scheme = scheme
	if scheme != "https" && !IsLoopbackEndpoint(u.String()) {
		return "", &EndpointError{Reason: "it is neither `https` nor `http` on a loopback address written as one"}
	}
	return u.String(), nil
}
