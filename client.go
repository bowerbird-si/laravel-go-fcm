package fcm

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	fcmContentType = "application/json; charset=UTF-8"
	fcmAccept      = "application/json, text/plain;q=0.9"
	jwtGrantType   = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	temporaryError = "The server encountered a temporary error and could not complete your request."
)

// Sender is the minimal sending interface implemented by [*Client] and
// [*fcmtest.Fake]. Applications and package adapters program against Sender so
// tests can substitute an in-memory fake.
type Sender interface {
	Send(ctx context.Context, message Message) (map[string]any, error)
	Validate(ctx context.Context, message Message) (map[string]any, error)
	SendMulticast(ctx context.Context, message Message, tokens []string) (MulticastSendReport, error)
	SendAll(ctx context.Context, messages []Message) (MulticastSendReport, error)
	SendToTopic(ctx context.Context, message Message, topic string) (map[string]any, error)
}

// HTTPResponse is a bounded HTTP response passed to [SendErrorFromReply] and
// [RefusesToken] by callers carrying their own HTTP transport.
//
// Its String, GoString, and Format methods print only the status code and body
// length — never headers or body bytes — so formatting never leaks tokens.
type HTTPResponse struct {
	Status  int
	Headers http.Header
	Body    []byte
}

// Header returns the first header value matching name (case-insensitively).
func (r HTTPResponse) Header(name string) string {
	if r.Headers == nil {
		return ""
	}
	return r.Headers.Get(name)
}

// String returns a safe summary without headers or body contents.
func (r HTTPResponse) String() string {
	return fmt.Sprintf("fcm.HTTPResponse{Status:%d, BodyBytes:%d}", r.Status, len(r.Body))
}

// GoString returns a safe summary without headers or body contents.
func (r HTTPResponse) GoString() string {
	return r.String()
}

// Format writes the safe summary for every format verb.
func (r HTTPResponse) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(r.String()))
}

// ClientOption configures a [*Client] built with [NewClient].
type ClientOption func(*clientOptions) error

type clientOptions struct {
	endpoints      Endpoints
	timeout        time.Duration
	connectTimeout time.Duration
	httpClient     *http.Client
	clock          func() time.Time
}

// WithEndpoints sets both the FCM API base URL and the OAuth2 token endpoint.
func WithEndpoints(endpoints Endpoints) ClientOption {
	return func(o *clientOptions) error {
		fcmURL, err := validateEndpoint(endpoints.FCM())
		if err != nil {
			return err
		}
		if !strings.HasSuffix(fcmURL, "/") {
			fcmURL += "/"
		}
		tokenURL, err := validateEndpoint(endpoints.Token())
		if err != nil {
			return err
		}
		o.endpoints = Endpoints{fcm: fcmURL, token: tokenURL}
		return nil
	}
}

// WithFCMEndpoint overrides the FCM HTTP v1 API base URL.
func WithFCMEndpoint(endpoint string) ClientOption {
	return func(o *clientOptions) error {
		ep, err := o.endpoints.WithFCM(endpoint)
		if err != nil {
			return err
		}
		o.endpoints = ep
		return nil
	}
}

// WithTokenEndpoint overrides the OAuth2 token endpoint URL.
func WithTokenEndpoint(endpoint string) ClientOption {
	return func(o *clientOptions) error {
		ep, err := o.endpoints.WithToken(endpoint)
		if err != nil {
			return err
		}
		o.endpoints = ep
		return nil
	}
}

// WithTimeout sets the per-request HTTP timeout (default [DefaultTimeout]).
func WithTimeout(d time.Duration) ClientOption {
	return func(o *clientOptions) error {
		if d <= 0 {
			return errors.New("fcm: timeout must be positive")
		}
		o.timeout = d
		return nil
	}
}

// WithConnectTimeout sets the TCP/TLS connection timeout (default
// [DefaultConnectTimeout]).
func WithConnectTimeout(d time.Duration) ClientOption {
	return func(o *clientOptions) error {
		if d <= 0 {
			return errors.New("fcm: connect timeout must be positive")
		}
		o.connectTimeout = d
		return nil
	}
}

// WithHTTPClient uses a shallow copy of client (with redirects disabled) to
// send HTTP requests. Useful in tests with httptest.Server or custom
// http.RoundTripper doubles.
func WithHTTPClient(client *http.Client) ClientOption {
	return func(o *clientOptions) error {
		if client == nil {
			return errors.New("fcm: http client must not be nil")
		}
		o.httpClient = client
		return nil
	}
}

// WithClock overrides the clock used for JWT assertion timestamps, token cache
// expiry, and Retry-After date calculations.
func WithClock(clock func() time.Time) ClientOption {
	return func(o *clientOptions) error {
		if clock == nil {
			return errors.New("fcm: clock must not be nil")
		}
		o.clock = clock
		return nil
	}
}

// Client sends messages through FCM's HTTP v1 API for one [ServiceAccount],
// caching and refreshing its OAuth2 access token in memory.
//
// PHP equivalent: Kreait\Firebase\Contract\Messaging backed by google/auth.
//
// Client is safe for concurrent use by multiple goroutines. Its String,
// GoString, and Format methods never reveal the service account private key or
// cached access token.
type Client struct {
	credentials *ServiceAccount
	endpoints   Endpoints
	httpClient  *http.Client
	clock       func() time.Time
	tokens      tokenCache
}

// NewClient constructs a [*Client] for account with the given options.
func NewClient(account *ServiceAccount, opts ...ClientOption) (*Client, error) {
	if account == nil || account.key == nil {
		return nil, &CredentialsError{Reason: "no service account was provided"}
	}
	cfg := clientOptions{
		endpoints:      NewEndpoints(),
		timeout:        DefaultTimeout,
		connectTimeout: DefaultConnectTimeout,
		clock:          time.Now,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&cfg); err != nil {
			return nil, err
		}
	}

	loopbackNeeded := IsLoopbackEndpoint(cfg.endpoints.FCM()) || IsLoopbackEndpoint(cfg.endpoints.Token())
	newDefaultTransport := func() *http.Transport {
		var base *http.Transport
		if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
			base = dt.Clone()
		} else {
			base = &http.Transport{
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          100,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
			}
		}
		base.DialContext = (&net.Dialer{
			Timeout:   cfg.connectTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext
		base.Proxy = loopbackBypassProxy(http.ProxyFromEnvironment)
		return base
	}

	var hc *http.Client
	if cfg.httpClient != nil {
		cp := *cfg.httpClient
		cp.CheckRedirect = noRedirects
		switch tr := cp.Transport.(type) {
		case nil:
			cp.Transport = newDefaultTransport()
		case *http.Transport:
			if tr == nil {
				cp.Transport = newDefaultTransport()
			} else if loopbackNeeded {
				cloned := tr.Clone()
				cloned.Proxy = loopbackBypassProxy(tr.Proxy)
				cp.Transport = cloned
			}
			// For non-loopback HTTPS endpoints, preserve tr verbatim so caller
			// RegisterProtocol handlers are not dropped by Clone().
		default:
			if loopbackNeeded {
				return nil, &EndpointError{Reason: "a custom http.RoundTripper cannot guarantee direct proxy-free routing for an http loopback endpoint"}
			}
		}
		hc = &cp
	} else {
		hc = &http.Client{
			Transport:     newDefaultTransport(),
			Timeout:       cfg.timeout,
			CheckRedirect: noRedirects,
		}
	}

	return &Client{
		credentials: account,
		endpoints:   cfg.endpoints,
		httpClient:  hc,
		clock:       cfg.clock,
	}, nil
}

func noRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// loopbackBypassProxy ensures cleartext http loopback requests never transit a
// proxy, while delegating all other requests (including https) to fallback.
func loopbackBypassProxy(fallback func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if req != nil && req.URL != nil && IsLoopbackEndpoint(req.URL.String()) {
			return nil, nil
		}
		if fallback == nil {
			return nil, nil
		}
		return fallback(req)
	}
}

// ProjectID returns the Firebase project ID of the client's service account.
func (c *Client) ProjectID() string {
	return c.credentials.ProjectID()
}

// Endpoints returns the validated FCM and token endpoints used by c.
func (c *Client) Endpoints() Endpoints {
	return c.endpoints
}

// String formats c without exposing credentials or cached access tokens.
func (c *Client) String() string {
	if c == nil {
		return "<nil>"
	}
	return fmt.Sprintf("fcm.Client{ProjectID:%q, FCMEndpoint:%q, TokenEndpoint:%q}",
		c.ProjectID(), c.endpoints.FCM(), c.endpoints.Token())
}

// GoString formats c safely without exposing secrets.
func (c *Client) GoString() string {
	return c.String()
}

// Format writes the redacted client representation for every format verb.
func (c *Client) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(c.String()))
}

func (c *Client) nowUnix() uint64 {
	t := c.clock().Unix()
	if t < 0 {
		return 0
	}
	return uint64(t)
}

// Send sends message to its target (condition, token, or topic) and returns
// FCM's decoded JSON reply. If FCM's reply echoes the access token, the reply
// is withheld and map[string]any{"withheld": "the reply quoted the access token"}
// is returned instead.
//
// PHP equivalent: Kreait\Firebase\Contract\Messaging::send($message).
func (c *Client) Send(ctx context.Context, message Message) (map[string]any, error) {
	return c.sendOrValidate(ctx, message, false)
}

// Validate asks FCM whether it would accept message without delivering it
// (validate_only: true).
//
// PHP equivalent: Kreait\Firebase\Contract\Messaging::validate($message).
func (c *Client) Validate(ctx context.Context, message Message) (map[string]any, error) {
	return c.sendOrValidate(ctx, message, true)
}

// SendToTopic sends message exclusively to topic, removing any token,
// condition, or fid fields from the payload so message options cannot redirect
// delivery to another target.
func (c *Client) SendToTopic(ctx context.Context, message Message, topic string) (map[string]any, error) {
	p, err := Payload(message)
	if err != nil {
		return nil, err
	}
	p = ToTopic(p, topic)
	reports, err := c.deliver(ctx, []preparedRequest{{payload: p, target: TopicTarget(topic)}}, false)
	if err != nil {
		return nil, err
	}
	return singleResult(reports)
}

// SendMulticast sends message to every non-empty token in tokens (in chunks of
// [TokensPerRequest] and batches of [ConcurrentRequests]) and returns one
// [SendReport] per token in order. Returns [ErrNoRegistrationTokens] when no
// non-empty token remains.
//
// PHP equivalent: Kreait\Firebase\Contract\Messaging::sendMulticast($message, $tokens).
func (c *Client) SendMulticast(ctx context.Context, message Message, tokens []string) (MulticastSendReport, error) {
	clean := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok != "" {
			clean = append(clean, tok)
		}
	}
	if len(clean) == 0 {
		return MulticastSendReport{}, ErrNoRegistrationTokens
	}

	baseObj, err := message.ToObject()
	if err != nil {
		return MulticastSendReport{}, err
	}

	reports := make([]SendReport, 0, len(clean))
	for start := 0; start < len(clean); start += TokensPerRequest {
		end := min(start+TokensPerRequest, len(clean))
		round := clean[start:end]
		reqs := make([]preparedRequest, len(round))
		for i, tok := range round {
			p, err := ToToken(baseObj, tok)
			if err != nil {
				return MulticastSendReport{}, err
			}
			reqs[i] = preparedRequest{payload: p, target: TokenTarget(tok)}
		}
		roundReports, err := c.deliver(ctx, reqs, false)
		if err != nil {
			return MulticastSendReport{}, err
		}
		reports = append(reports, roundReports...)
	}
	return NewMulticastSendReport(reports), nil
}

// SendAll sends each message in messages to its own target and returns one
// [SendReport] per message in order.
//
// PHP equivalent: Kreait\Firebase\Contract\Messaging::sendAll($messages).
func (c *Client) SendAll(ctx context.Context, messages []Message) (MulticastSendReport, error) {
	reqs := make([]preparedRequest, len(messages))
	for i, msg := range messages {
		p, err := Payload(msg)
		if err != nil {
			return MulticastSendReport{}, err
		}
		reqs[i] = preparedRequest{payload: p, target: TargetOf(p)}
	}
	reports, err := c.deliver(ctx, reqs, false)
	if err != nil {
		return MulticastSendReport{}, err
	}
	return NewMulticastSendReport(reports), nil
}

// AccessToken returns a cached OAuth2 access token or exchanges a newly signed
// JWT assertion at the token endpoint. Concurrent callers share the exchange
// for the current cache generation. A caller can stop waiting through its
// context. The exchange is canceled when its last waiter leaves.
func (c *Client) AccessToken(ctx context.Context) (string, error) {
	cache := &c.tokens
	for {
		now := c.nowUnix()
		cache.mu.Lock()
		if token, ok := cache.cached(now); ok {
			cache.mu.Unlock()
			return token, nil
		}
		if ctx == nil {
			cache.mu.Unlock()
			return "", &EndpointError{Reason: "it is not a URL"}
		}
		if err := ctx.Err(); err != nil {
			cache.mu.Unlock()
			return "", ConnectionError(unreachableMessage(err))
		}

		flight := cache.flight
		if flight == nil || flight.gen != cache.gen {
			// Keep the initiating caller's values. Waiters manage cancellation
			// together, independent of any one caller's deadline.
			exchangeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
			flight = &tokenExchange{gen: cache.gen, cancel: cancel, done: make(chan struct{})}
			cache.flight = flight
			go c.fetchToken(exchangeCtx, flight, now)
		}
		flight.waiters++
		cache.mu.Unlock()

		select {
		case <-ctx.Done():
		case <-flight.done:
		}

		cache.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			if cache.flight == flight {
				cache.flight = nil
			}
			flight.cancel()
		}
		if err := ctx.Err(); err != nil {
			cache.mu.Unlock()
			return "", ConnectionError(unreachableMessage(err))
		}
		token, err, stale := flight.token, flight.err, flight.gen != cache.gen || flight.superseded
		cache.mu.Unlock()
		if !stale {
			return token, copyTokenExchangeError(err)
		}
		// Invalidation superseded this exchange. Use the new cache entry or
		// join the exchange for its generation.
	}
}

func (c *Client) fetchToken(ctx context.Context, flight *tokenExchange, now uint64) {
	defer flight.cancel()
	token, expiresIn, err := c.exchangeToken(ctx, now)
	var expiresAt uint64
	if err == nil {
		expiresAt = saturatingAddUint64(c.nowUnix(), expiresIn)
	}
	cache := &c.tokens
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err == nil && flight.isRefused(token) {
		flight.superseded = true
	} else {
		flight.token, flight.err = token, err
	}
	flight.clearRefused()
	if cache.flight == flight {
		cache.flight = nil
		if err == nil && cache.gen == flight.gen && !flight.superseded {
			if cache.entry != nil {
				clear(cache.entry.token)
			}
			clear(cache.invalidated)
			cache.invalidated = nil
			cache.entry = &cachedToken{token: []byte(token), expiresAt: expiresAt}
		}
	}
	close(flight.done)
}

func (c *Client) exchangeToken(ctx context.Context, now uint64) (string, uint64, error) {
	assertion, err := signAssertion(c.credentials, c.endpoints.Token(), now)
	if err != nil {
		return "", 0, err
	}
	formBody := "grant_type=" + formEncode(jwtGrantType) + "&assertion=" + formEncode(assertion)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoints.Token(), strings.NewReader(formBody))
	if err != nil {
		return "", 0, &EndpointError{Reason: "it is not a URL"}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cache-Control", "no-store")

	resp, err := c.doBounded(req)
	if err != nil {
		failure := ConnectionError(unreachableMessage(err)).Without(assertion)
		return "", 0, failure
	}
	return readTokenReply(resp.Status, resp.Body, []string{assertion})
}

type preparedRequest struct {
	payload *Object
	target  MessageTarget
}

type rawOutcome struct {
	resp HTTPResponse
	err  error
}

func (c *Client) sendOrValidate(ctx context.Context, message Message, validateOnly bool) (map[string]any, error) {
	p, err := Payload(message)
	if err != nil {
		return nil, err
	}
	target := TargetOf(p)
	if target.Kind() == TargetUnknown {
		return nil, ErrMissingTarget
	}
	reports, err := c.deliver(ctx, []preparedRequest{{payload: p, target: target}}, validateOnly)
	if err != nil {
		return nil, err
	}
	return singleResult(reports)
}

func singleResult(reports []SendReport) (map[string]any, error) {
	if len(reports) == 0 {
		return nil, &ResponseError{Peer: "FCM", Reason: "no report was made"}
	}
	r := reports[0]
	if r.IsFailure() {
		return nil, r.Error()
	}
	if r.nonObject {
		return nil, &ResponseError{Peer: "FCM", Reason: "the reply is not a JSON object"}
	}
	switch res := r.Result().(type) {
	case map[string]any:
		return res, nil
	case []any:
		if len(res) == 0 {
			// PHP encodes an empty associative array as [].
			return map[string]any{}, nil
		}
		return nil, &ResponseError{Peer: "FCM", Reason: "the reply is not a JSON object"}
	default:
		return nil, &ResponseError{Peer: "FCM", Reason: "the reply is not a JSON object"}
	}
}

func isTransientTokenError(err error) bool {
	if errors.Is(err, ErrConnectionFailed) || errors.Is(err, ErrInvalidResponse) {
		return true
	}
	var te *TokenRequestError
	if errors.As(err, &te) {
		return te.Status == http.StatusTooManyRequests || te.Status == http.StatusRequestTimeout || te.Status >= 500
	}
	return false
}

func (c *Client) deliver(ctx context.Context, reqs []preparedRequest, validateOnly bool) ([]SendReport, error) {
	reports := make([]SendReport, 0, len(reqs))
	for start := 0; start < len(reqs); start += ConcurrentRequests {
		end := min(start+ConcurrentRequests, len(reqs))
		batch := reqs[start:end]

		token, err := c.AccessToken(ctx)
		if err != nil {
			failure := NewSendError(KindAuthenticationError, "Unable to fetch an access token: "+err.Error())
			if isTransientTokenError(err) {
				failure.transient = true
			}
			for _, remaining := range reqs[len(reports):] {
				reports = append(reports, NewFailureReport(remaining.target, failure))
			}
			break
		}

		outcomes, err := c.postBatch(ctx, batch, token, validateOnly)
		if err != nil {
			return nil, err
		}
		nextToken, transientRefresh, err := c.retryAfterRefusedToken(ctx, batch, token, validateOnly, outcomes)
		if err != nil {
			return nil, err
		}

		secrets := []string{token}
		if nextToken != "" {
			secrets = append(secrets, nextToken)
		}

		settledAt := c.nowUnix()
		for i, item := range batch {
			rep, err := settleOutcome(item.target, outcomes[i], secrets, settledAt, transientRefresh)
			if err != nil {
				return nil, err
			}
			reports = append(reports, rep)
		}
	}
	return reports, nil
}

// retryAfterRefusedToken drops a token FCM refused with 401 (excluding
// THIRD_PARTY_AUTH_ERROR), requests a fresh token once, and retries only the
// refused requests at most once when the token endpoint returns a different
// token. If the endpoint returns the same token or fails, or if FCM refuses the
// second token too, the refused token is invalidated and the refusal is reported.
func (c *Client) retryAfterRefusedToken(
	ctx context.Context,
	batch []preparedRequest,
	token string,
	validateOnly bool,
	outcomes []rawOutcome,
) (string, bool, error) {
	var refusedIdx []int
	for i, out := range outcomes {
		if out.err == nil && RefusesToken(out.resp) {
			refusedIdx = append(refusedIdx, i)
		}
	}
	if len(refusedIdx) == 0 {
		return "", false, nil
	}

	c.tokens.invalidate(token)
	nextToken, err := c.AccessToken(ctx)
	if err != nil {
		return "", isTransientTokenError(err), nil
	}
	if subtle.ConstantTimeCompare([]byte(nextToken), []byte(token)) == 1 {
		c.tokens.invalidate(nextToken)
		return "", false, nil
	}

	retryBatch := make([]preparedRequest, len(refusedIdx))
	for i, origIdx := range refusedIdx {
		retryBatch[i] = batch[origIdx]
	}
	retryOutcomes, err := c.postBatch(ctx, retryBatch, nextToken, validateOnly)
	if err != nil {
		return "", false, err
	}

	refusedAgain := false
	for i, origIdx := range refusedIdx {
		outcomes[origIdx] = retryOutcomes[i]
		if retryOutcomes[i].err == nil && RefusesToken(retryOutcomes[i].resp) {
			refusedAgain = true
		}
	}
	if refusedAgain {
		c.tokens.invalidate(nextToken)
	}
	return nextToken, false, nil
}

func (c *Client) postBatch(ctx context.Context, batch []preparedRequest, token string, validateOnly bool) ([]rawOutcome, error) {
	httpReqs := make([]*http.Request, len(batch))
	for i, item := range batch {
		req, err := c.buildSendRequest(ctx, token, item.payload, validateOnly)
		if err != nil {
			return nil, err
		}
		httpReqs[i] = req
	}

	outcomes := make([]rawOutcome, len(batch))
	if len(httpReqs) == 1 {
		resp, err := c.doBounded(httpReqs[0])
		outcomes[0] = rawOutcome{resp: resp, err: err}
		return outcomes, nil
	}

	var wg sync.WaitGroup
	wg.Add(len(httpReqs))
	for i, req := range httpReqs {
		go func(idx int, r *http.Request) {
			defer wg.Done()
			resp, err := c.doBounded(r)
			outcomes[idx] = rawOutcome{resp: resp, err: err}
		}(i, req)
	}
	wg.Wait()
	return outcomes, nil
}

func (c *Client) buildSendRequest(ctx context.Context, token string, payload *Object, validateOnly bool) (*http.Request, error) {
	envelope := NewObject(Field{Key: "message", Value: payload})
	if validateOnly {
		envelope.Set("validate_only", true)
	}
	body, err := encodeOrderedJSON(envelope)
	if err != nil {
		return nil, ErrNotWritable
	}
	endpoint := c.endpoints.FCM() + "projects/" + c.ProjectID() + "/messages:send"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, &EndpointError{Reason: "it is not a URL"}
	}
	req.Header.Set("Content-Type", fcmContentType)
	req.Header.Set("Accept", fcmAccept)
	req.Header.Set("Authorization", "Bearer "+token)
	return req, nil
}

func (c *Client) doBounded(req *http.Request) (HTTPResponse, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return HTTPResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	// Read at most MaxResponseBytes + 1 bytes so oversize replies are detected
	// without unbounded memory allocation.
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return HTTPResponse{}, err
	}
	return HTTPResponse{
		Status:  resp.StatusCode,
		Headers: resp.Header.Clone(),
		Body:    body,
	}, nil
}

func settleOutcome(target MessageTarget, out rawOutcome, secrets []string, now uint64, transientRefresh bool) (SendReport, error) {
	if out.err != nil {
		failure := ConnectionError(unreachableMessage(out.err)).Without(secrets...)
		return NewFailureReport(target, failure), nil
	}
	if out.resp.Status >= 200 && out.resp.Status < 300 {
		result, err := readReplyOrdered(out.resp.Status, out.resp.Body)
		if err != nil {
			return SendReport{}, err
		}
		arr, isArr := result.([]any)
		nonObj := isArr && len(arr) > 0
		if quotesTokenValue(result, normalizeSecrets(secrets)) {
			return newWithheldReport(target, nonObj), nil
		}
		return SendReport{target: target, resultVal: result, nonObject: nonObj}, nil
	}

	failure := SendErrorFromReply(out.resp.Status, out.resp, now).Without(secrets...)
	if transientRefresh && RefusesToken(out.resp) {
		failure.transient = true
	}
	return NewFailureReport(target, failure), nil
}

// RefusesToken reports whether resp is an HTTP 401 refusal of the OAuth2 access
// token (as opposed to a THIRD_PARTY_AUTH_ERROR for APNs/Webpush credentials).
// An HTTP 401 whose body exceeds [MaxResponseBytes] is treated as a token
// refusal without parsing.
func RefusesToken(resp HTTPResponse) bool {
	if resp.Status != http.StatusUnauthorized {
		return false
	}
	if len(resp.Body) > MaxResponseBytes {
		return true
	}
	decoded, err := decodeOrderedJSON(resp.Body)
	if err != nil {
		return true
	}
	return !hasReason(decoded, "THIRD_PARTY_AUTH_ERROR")
}

// ReadReply validates a successful (2xx) FCM HTTP v1 reply body: it must be at
// most [MaxResponseBytes] and decode to a JSON object or array.
//
// PHP equivalent: the fulfilled handler of Kreait\Firebase\Messaging::sendAll().
func ReadReply(status int, body []byte) (any, error) {
	val, err := readReplyOrdered(status, body)
	if err != nil {
		return nil, err
	}
	return plainValue(val), nil
}

func readReplyOrdered(status int, body []byte) (any, error) {
	if status < 200 || status >= 300 {
		return nil, &ResponseError{Peer: "FCM", Reason: "the reply does not say FCM took the message"}
	}
	if len(body) > MaxResponseBytes {
		return nil, &ResponseError{Peer: "FCM", Reason: "the reply is longer than 64 KiB"}
	}
	decoded, err := decodeOrderedJSON(body)
	if err != nil {
		return nil, &ResponseError{Peer: "FCM", Reason: "the reply is not a JSON object"}
	}
	switch decoded.(type) {
	case *Object, []any:
		return decoded, nil
	default:
		return nil, &ResponseError{Peer: "FCM", Reason: "the reply is not a JSON object"}
	}
}

// SendErrorFromReply converts a non-2xx HTTP response from FCM into a
// [*SendError] matching PHP's MessagingApiExceptionConverter::convertResponse().
// nowUnix is the current Unix timestamp in seconds used to turn HTTP-date
// Retry-After headers into relative durations.
func SendErrorFromReply(status int, reply HTTPResponse, nowUnix uint64) *SendError {
	oversize := len(reply.Body) > MaxResponseBytes
	var decoded any
	if !oversize {
		if v, err := decodeOrderedJSON(reply.Body); err == nil {
			decoded = v
		}
	}

	whole := func() string {
		if oversize {
			return "the reply is longer than 64 KiB"
		}
		return string(reply.Body)
	}

	message := whole()
	if obj, ok := decoded.(*Object); ok {
		if rawErr, exists := obj.Get("error"); exists {
			switch e := rawErr.(type) {
			case string:
				message = e
			case *Object:
				if rawMsg, hasMsg := e.Get("message"); hasMsg {
					if s, isStr := rawMsg.(string); isStr {
						message = s
					}
				}
			}
		}
	}

	errorsVal := decoded
	if errorsVal == nil {
		errorsVal = []any{}
	}

	retry := func() (time.Duration, bool) {
		return parseRetryAfter(reply.Header("Retry-After"), nowUnix)
	}

	var kind SendErrorKind
	var retryDur time.Duration
	var hasRetry bool

	switch status {
	case http.StatusBadRequest:
		kind = KindInvalidMessage
	case http.StatusUnauthorized:
		kind = KindAuthenticationError
	case http.StatusForbidden:
		if isSenderIDMismatch(errorsVal, message) {
			kind = KindSenderIDMismatch
		} else {
			kind = KindAuthenticationError
		}
	case http.StatusNotFound:
		kind = KindNotFound
	case http.StatusTooManyRequests:
		kind = KindQuotaExceeded
		retryDur, hasRetry = retry()
	case http.StatusInternalServerError:
		kind = KindServerError
	case http.StatusBadGateway:
		kind = KindServerUnavailable
		if !isJSONContentType(reply) {
			message = temporaryError
			retryDur, hasRetry = retry()
			if !hasRetry {
				retryDur = 30 * time.Second
				hasRetry = true
			}
		} else {
			retryDur, hasRetry = retry()
		}
	case http.StatusServiceUnavailable:
		kind = KindServerUnavailable
		retryDur, hasRetry = retry()
	default:
		kind = KindMessagingError
	}

	se := NewSendError(kind, message).WithErrors(errorsVal)
	if hasRetry {
		se = se.WithRetryAfter(retryDur)
	}
	return se
}

func isSenderIDMismatch(errorsVal any, message string) bool {
	return namesReason(errorsVal, "SENDER_ID_MISMATCH") || strings.ToLower(message) == "senderid mismatch"
}

func isJSONContentType(reply HTTPResponse) bool {
	return strings.Contains(strings.ToLower(reply.Header("Content-Type")), "json")
}

// parseRetryAfter parses an RFC 9110 Retry-After value (ASCII delay-seconds or
// HTTP-date) relative to nowUnix. Unparseable or overflowing values return
// (0, false).
func parseRetryAfter(raw string, nowUnix uint64) (time.Duration, bool) {
	trimmed := strings.Trim(raw, " \t")
	if trimmed == "" {
		return 0, false
	}
	if isASCIIDigits(trimmed) {
		secs, err := strconv.ParseUint(trimmed, 10, 64)
		if err != nil || secs > uint64(math.MaxInt64/int64(time.Second)) {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	then, ok := parseHTTPDate(trimmed, nowUnix)
	if !ok {
		return 0, false
	}
	if then <= nowUnix {
		return 0, true
	}
	diff := then - nowUnix
	if diff > uint64(math.MaxInt64/int64(time.Second)) {
		return 0, false
	}
	return time.Duration(diff) * time.Second, true
}

func isASCIIDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseHTTPDate strictly parses RFC 9110 HTTP-date formats (IMF-fixdate,
// obsolete RFC 850, and ANSI C asctime), verifying GMT timezone (where
// applicable), exact weekday match, and year range 1970..9999. Two-digit
// RFC 850 years are resolved relative to nowUnix per RFC 9110 §5.6.7.
func parseHTTPDate(raw string, nowUnix uint64) (uint64, bool) {
	for _, layout := range []string{
		http.TimeFormat,
		time.ANSIC,
		"Mon Jan 02 15:04:05 2006", // asctime also permits a zero-padded day.
	} {
		t, err := time.Parse(layout, raw)
		if err == nil && t.UTC().Format(layout) == raw && t.Year() >= 1970 {
			return uint64(t.Unix()), true
		}
	}
	return parseRFC850Date(raw, nowUnix)
}

func parseRFC850Date(raw string, nowUnix uint64) (uint64, bool) {
	weekday, rest, ok := strings.Cut(raw, ", ")
	if !ok || len(rest) != len("02-Jan-06 15:04:05 GMT") ||
		rest[2] != '-' || rest[6] != '-' || rest[9] != ' ' ||
		rest[18:] != " GMT" || !isASCIIDigits(rest[7:9]) {
		return 0, false
	}
	yy := int(rest[7]-'0')*10 + int(rest[8]-'0')
	now := time.Unix(int64(min(nowUnix, math.MaxInt64)), 0).UTC()
	cutoff := now.AddDate(50, 0, 0)
	// RFC 9110 §5.6.7: pick the largest year with the same last two digits
	// whose timestamp is at most 50 years in the future.
	year := (cutoff.Year()/100)*100 + yy
	if year > cutoff.Year() {
		year -= 100
	}
	parseYear := func(y int) (time.Time, bool) {
		if y < 1970 || y > 9999 {
			return time.Time{}, false
		}
		expanded := fmt.Sprintf("%s, %s%04d%s", weekday, rest[:7], y, rest[9:])
		t, err := time.Parse("Monday, 02-Jan-2006 15:04:05 GMT", expanded)
		if err != nil || t.UTC().Format("Monday, 02-Jan-06 15:04:05 GMT") != raw {
			return time.Time{}, false
		}
		return t, true
	}
	t, ok := parseYear(year)
	if ok && t.After(cutoff) {
		t, ok = parseYear(year - 100)
	}
	if !ok {
		if year == cutoff.Year() {
			t, ok = parseYear(year - 100)
			if ok && !t.AddDate(100, 0, 0).After(cutoff) {
				return 0, false
			}
		}
		if !ok {
			return 0, false
		}
	}
	return uint64(t.Unix()), true
}

// formEncode percent-encodes value per RFC 3986 unreserved characters, matching
// google/auth's application/x-www-form-urlencoded encoding.
func formEncode(value string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(value))
	for i := range len(value) {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		}
	}
	return b.String()
}

func unreachableMessage(err error) string {
	// Strip *url.Error wrapper wording only if needed, keeping the concise failure
	// prefixed as PHP's ApiConnectionFailed does.
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return "Unable to connect to the API: " + ue.Err.Error()
	}
	return "Unable to connect to the API: " + err.Error()
}
