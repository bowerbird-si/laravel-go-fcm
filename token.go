package fcm

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"unicode"
)

// maxTokenLength caps accepted OAuth2 access tokens at 4 KiB.
const maxTokenLength = 4 * 1024

// signAssertion builds and RS256-signs the OAuth2 JWT bearer assertion matching
// google/auth: header {"typ":"JWT","alg":"RS256"[,"kid":...]} and claims
// {"iss":...,"exp":...,"iat":...,"aud":...,"scope":FCMScope} in exact order.
func signAssertion(account *ServiceAccount, audience string, now uint64) (string, error) {
	if account == nil || account.key == nil {
		return "", &CredentialsError{Reason: "it has no `private_key`"}
	}

	header := NewObject(
		Field{Key: "typ", Value: "JWT"},
		Field{Key: "alg", Value: "RS256"},
	)
	if account.privateKeyID != "" {
		header.Set("kid", account.privateKeyID)
	}

	lifetimeSecs := uint64(TokenLifetime.Seconds())
	skewSecs := uint64(IssuedAtSkew.Seconds())

	// Matches google/auth v1.56.0 byte-for-byte (testdata/conformance/token.json#token:request):
	// iat is backdated by IssuedAtSkew (60s) and exp is now + TokenLifetime (3600s).
	exp := saturatingAddUint64(now, lifetimeSecs)
	var iat uint64
	if now > skewSecs {
		iat = now - skewSecs
	}
	claims := NewObject(
		Field{Key: "iss", Value: account.clientEmail},
		Field{Key: "exp", Value: json.Number(fmt.Sprintf("%d", exp))},
		Field{Key: "iat", Value: json.Number(fmt.Sprintf("%d", iat))},
		Field{Key: "aud", Value: audience},
		Field{Key: "scope", Value: FCMScope},
	)

	headerJSON, err := encodeOrderedJSON(header)
	if err != nil {
		return "", ErrNotWritable
	}
	claimsJSON, err := encodeOrderedJSON(claims)
	if err != nil {
		return "", ErrNotWritable
	}

	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)

	digest := sha256.Sum256([]byte(signingInput))
	// RSASSA-PKCS1-v1_5 with SHA-256 is deterministic; rand.Reader is only used
	// by Go's RSA blinding (it does not alter the resulting signature bytes).
	sig, err := rsa.SignPKCS1v15(rand.Reader, account.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", &CredentialsError{Reason: "its `private_key` cannot sign"}
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func saturatingAddUint64(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}

type cachedToken struct {
	token     []byte
	expiresAt uint64
}

type tokenCache struct {
	mu          sync.Mutex
	gen         uint64
	entry       *cachedToken
	invalidated []byte
	flight      *tokenExchange
}

// tokenExchange belongs to one cache generation. Its state is guarded by
// tokenCache.mu. Closing done publishes the result to all waiting callers.
type tokenExchange struct {
	gen        uint64
	waiters    int
	cancel     context.CancelFunc
	done       chan struct{}
	token      string
	err        error
	refused    [][]byte
	superseded bool
}

func (e *tokenExchange) isRefused(token string) bool {
	b := []byte(token)
	for _, r := range e.refused {
		if subtle.ConstantTimeCompare(r, b) == 1 {
			return true
		}
	}
	return false
}

func (e *tokenExchange) clearRefused() {
	for _, r := range e.refused {
		clear(r)
	}
	e.refused = nil
}

// cached returns the current token before its refresh window. The caller
// holds mu.
func (c *tokenCache) cached(now uint64) (string, bool) {
	margin := uint64(RefreshMargin.Seconds())
	if c.entry != nil && saturatingAddUint64(now, margin) < c.entry.expiresAt {
		return string(c.entry.token), true
	}
	return "", false
}

// invalidate clears any cached entry matching token using a constant-time
// comparison and advances the cache generation when the refused token was the
// active entry, so concurrent 401s for the same token share one refresh
// exchange. If the cache already rotated to a different entry while an older
// exchange is in flight, the refused token is recorded on that exchange so it
// cannot reinstate the refused token.
func (c *tokenCache) invalidate(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entry != nil && subtle.ConstantTimeCompare(c.entry.token, []byte(token)) == 1 {
		clear(c.entry.token)
		c.entry = nil
		clear(c.invalidated)
		c.invalidated = []byte(token)
		c.gen++
		return
	}
	if c.entry == nil && len(c.invalidated) > 0 && subtle.ConstantTimeCompare(c.invalidated, []byte(token)) == 1 {
		// Duplicate 401 for the token whose invalidation already cleared the cache.
		return
	}
	if c.flight != nil && !c.flight.isRefused(token) {
		c.flight.refused = append(c.flight.refused, []byte(token))
	}
}

// copyTokenExchangeError gives each caller its own copy of an error with
// exported fields, as a request made by that caller alone would.
func copyTokenExchangeError(err error) error {
	switch e := err.(type) {
	case *CredentialsError:
		cp := *e
		return &cp
	case *EndpointError:
		cp := *e
		return &cp
	case *ResponseError:
		cp := *e
		return &cp
	case *TokenRequestError:
		cp := *e
		return &cp
	default:
		return err
	}
}

// ReadTokenReply parses the OAuth2 token endpoint's HTTP reply, returning the
// validated RFC 6750 bearer access token and its lifetime in seconds (capped at
// [MaxTokenLifetime]).
//
// Callers that carry their own HTTP requests use ReadTokenReply to parse token
// responses with the same validation and size caps as [*Client].
func ReadTokenReply(status int, body []byte) (string, uint64, error) {
	return readTokenReply(status, body, nil)
}

func readTokenReply(status int, body []byte, secrets []string) (string, uint64, error) {
	if len(body) > MaxResponseBytes {
		return "", 0, &ResponseError{Peer: "the token endpoint", Reason: "the reply is longer than 64 KiB"}
	}

	var obj *Object
	if decoded, err := decodeOrderedJSON(body); err == nil {
		obj, _ = decoded.(*Object)
	}

	if status != 200 {
		code := fmt.Sprintf("HTTP %d", status)
		desc := ""
		if obj != nil {
			if rawErr, ok := obj.Get("error"); ok {
				if s, isStr := rawErr.(string); isStr {
					code = sanitizePeerText(s, secrets)
				} else {
					code = "an error"
				}
			} else {
				code = "an error"
			}
			if rawDesc, ok := obj.Get("error_description"); ok {
				if s, isStr := rawDesc.(string); isStr {
					desc = sanitizePeerText(s, secrets)
				}
			}
		}
		return "", 0, &TokenRequestError{
			Status:      status,
			Code:        code,
			Description: desc,
		}
	}

	if obj == nil {
		return "", 0, &ResponseError{Peer: "the token endpoint", Reason: "the reply is not a JSON object"}
	}

	rawToken, ok := obj.Get("access_token")
	accessToken, isStr := rawToken.(string)
	if !ok || !isStr || !isBearerToken(accessToken) {
		return "", 0, &ResponseError{Peer: "the token endpoint", Reason: "the reply has no access token a request can carry"}
	}

	rawExpires, ok := obj.Get("expires_in")
	expiresIn, okExp := parseNonNegativeUint64(rawExpires)
	if !ok || !okExp {
		return "", 0, &ResponseError{Peer: "the token endpoint", Reason: "the reply has no expiry"}
	}

	maxSecs := uint64(MaxTokenLifetime.Seconds())
	if expiresIn > maxSecs {
		expiresIn = maxSecs
	}
	return accessToken, expiresIn, nil
}

func parseNonNegativeUint64(v any) (uint64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := num.String()
	if s == "" || s[0] == '-' || strings.ContainsAny(s, ".eE") {
		return 0, false
	}
	var out uint64
	for i := range len(s) {
		ch := s[i]
		if ch < '0' || ch > '9' {
			return 0, false
		}
		d := uint64(ch - '0')
		if out > (math.MaxUint64-d)/10 {
			return 0, false
		}
		out = out*10 + d
	}
	return out, true
}

// isBearerToken reports whether token matches RFC 6750 bearer syntax
// ([A-Za-z0-9\-._~+/]+={0,}) and fits within maxTokenLength.
func isBearerToken(token string) bool {
	if len(token) == 0 || len(token) > maxTokenLength {
		return false
	}
	body := strings.TrimRight(token, "=")
	if len(body) == 0 {
		return false
	}
	for i := range len(body) {
		b := body[i]
		isAlphaNum := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
		isSymbol := b == '-' || b == '.' || b == '_' || b == '~' || b == '+' || b == '/'
		if !isAlphaNum && !isSymbol {
			return false
		}
	}
	return true
}

// sanitizePeerText redacts secrets, replaces control characters and Unicode
// line separators with spaces, and truncates to 300 runes.
func sanitizePeerText(text string, secrets []string) string {
	ordered := normalizeSecrets(secrets)
	for _, secret := range ordered {
		text = hush(text, secret)
	}
	var b strings.Builder
	count := 0
	for _, r := range text {
		if count >= 300 {
			break
		}
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
		count++
	}
	out := b.String()
	for _, secret := range ordered {
		if spells(out, secret) {
			return redactedToken
		}
	}
	return out
}
