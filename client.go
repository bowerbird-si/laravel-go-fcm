package fcm

import (
	"bytes"
	"context"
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

	var hc *http.Client
	if cfg.httpClient != nil {
		cp := *cfg.httpClient
		cp.CheckRedirect = noRedirects
		hc = &cp
	} else {
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.DialContext = (&net.Dialer{
			Timeout:   cfg.connectTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext
		// Loopback http requests are cleartext local test servers; never send
		// them through an environment HTTP_PROXY that would see the bearer token.
		base.Proxy = func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && IsLoopbackEndpoint(req.URL.String()) {
				return nil, nil
			}
			return http.ProxyFromEnvironment(req)
		}
		hc = &http.Client{
			Transport:     base,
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
	reports, err := c.deliver(ctx, []preparedRequest{{payload: p, target: TopicTarget(topic)}}, false, c.nowUnix())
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
		roundReports, err := c.deliver(ctx, reqs, false, c.nowUnix())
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
	reports, err := c.deliver(ctx, reqs, false, c.nowUnix())
	if err != nil {
		return MulticastSendReport{}, err
	}
	return NewMulticastSendReport(reports), nil
}

// AccessToken returns a cached OAuth2 access token or exchanges a newly signed
// JWT assertion at the token endpoint.
func (c *Client) AccessToken(ctx context.Context) (string, error) {
	now := c.nowUnix()
	if tok, ok := c.tokens.get(now); ok {
		return tok, nil
	}

	assertion, err := signAssertion(c.credentials, c.endpoints.Token(), now)
	if err != nil {
		return "", err
	}
	formBody := "grant_type=" + formEncode(jwtGrantType) + "&assertion=" + formEncode(assertion)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoints.Token(), strings.NewReader(formBody))
	if err != nil {
		return "", &EndpointError{Reason: "it is not a URL"}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cache-Control", "no-store")

	resp, err := c.doBounded(req)
	if err != nil {
		failure := ConnectionError(unreachableMessage(err)).Without(assertion)
		return "", failure
	}

	token, expiresIn, err := readTokenReply(resp.Status, resp.Body, []string{assertion})
	if err != nil {
		return "", err
	}
	c.tokens.set(token, saturatingAddUint64(c.nowUnix(), expiresIn))
	return token, nil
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
	reports, err := c.deliver(ctx, []preparedRequest{{payload: p, target: target}}, validateOnly, c.nowUnix())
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
	if m, ok := r.Result().(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

func (c *Client) deliver(ctx context.Context, reqs []preparedRequest, validateOnly bool, now uint64) ([]SendReport, error) {
	reports := make([]SendReport, 0, len(reqs))
	for start := 0; start < len(reqs); start += ConcurrentRequests {
		end := min(start+ConcurrentRequests, len(reqs))
		batch := reqs[start:end]

		token, err := c.AccessToken(ctx)
		if err != nil {
			failure := NewSendError(KindAuthenticationError, "Unable to fetch an access token: "+err.Error())
			for _, remaining := range reqs[len(reports):] {
				reports = append(reports, NewFailureReport(remaining.target, failure))
			}
			break
		}

		outcomes, err := c.postBatch(ctx, batch, token, validateOnly)
		if err != nil {
			return nil, err
		}
		nextToken, err := c.retryAfterRefusedToken(ctx, batch, token, validateOnly, outcomes)
		if err != nil {
			return nil, err
		}

		secrets := []string{token}
		if nextToken != "" {
			secrets = append(secrets, nextToken)
		}

		for i, item := range batch {
			rep, err := settleOutcome(item.target, outcomes[i], secrets, now)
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
) (string, error) {
	var refusedIdx []int
	for i, out := range outcomes {
		if out.err == nil && RefusesToken(out.resp) {
			refusedIdx = append(refusedIdx, i)
		}
	}
	if len(refusedIdx) == 0 {
		return "", nil
	}

	c.tokens.invalidate(token)
	nextToken, err := c.AccessToken(ctx)
	if err != nil {
		return "", nil
	}
	if nextToken == token {
		c.tokens.invalidate(nextToken)
		return "", nil
	}

	retryBatch := make([]preparedRequest, len(refusedIdx))
	for i, origIdx := range refusedIdx {
		retryBatch[i] = batch[origIdx]
	}
	retryOutcomes, err := c.postBatch(ctx, retryBatch, nextToken, validateOnly)
	if err != nil {
		return "", err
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
	return nextToken, nil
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

func settleOutcome(target MessageTarget, out rawOutcome, secrets []string, now uint64) (SendReport, error) {
	if out.err != nil {
		failure := ConnectionError(unreachableMessage(out.err)).Without(secrets...)
		return NewFailureReport(target, failure), nil
	}
	if out.resp.Status >= 200 && out.resp.Status < 300 {
		result, err := readReplyOrdered(out.resp.Status, out.resp.Body)
		if err != nil {
			return SendReport{}, err
		}
		if quotesTokenValue(result, normalizeSecrets(secrets)) {
			return newWithheldReport(target), nil
		}
		return SendReport{target: target, resultVal: result}, nil
	}

	failure := SendErrorFromReply(out.resp.Status, out.resp, now).Without(secrets...)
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

// parseRetryAfter parses an RFC 9110 Retry-After value (delay-seconds or
// IMF-fixdate) relative to nowUnix. Unparseable or overflowing values return
// (0, false).
func parseRetryAfter(raw string, nowUnix uint64) (time.Duration, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if secs, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) && secs >= 0 {
		maxSecs := float64(math.MaxInt64) / float64(time.Second)
		if secs >= maxSecs {
			return 0, false
		}
		return time.Duration(secs * float64(time.Second)), true
	}
	then, ok := parseHTTPDate(trimmed)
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

func parseHTTPDate(raw string) (uint64, bool) {
	parts := strings.Fields(raw)
	if len(parts) < 6 {
		return 0, false
	}
	dayName, dayStr, monthStr, yearStr, timeStr, tz := parts[0], parts[1], parts[2], parts[3], parts[4], parts[5]
	if !strings.HasSuffix(dayName, ",") || !strings.EqualFold(tz, "GMT") {
		return 0, false
	}
	day, err := strconv.ParseInt(dayStr, 10, 64)
	if err != nil || day < 1 || day > 31 {
		return 0, false
	}
	month, ok := parseMonth(monthStr)
	if !ok {
		return 0, false
	}
	year, err := strconv.ParseInt(yearStr, 10, 64)
	if err != nil || year < 1970 || year > 9999 {
		return 0, false
	}
	timeParts := strings.Split(timeStr, ":")
	if len(timeParts) != 3 {
		return 0, false
	}
	hour, err := strconv.ParseUint(timeParts[0], 10, 64)
	if err != nil {
		return 0, false
	}
	minute, err := strconv.ParseUint(timeParts[1], 10, 64)
	if err != nil {
		return 0, false
	}
	second, err := strconv.ParseUint(timeParts[2], 10, 64)
	if err != nil {
		return 0, false
	}

	days := daysFromCivil(year, month, day)
	if days < 0 {
		return 0, false
	}
	dSecs, ok := checkedMulUint64(uint64(days), 86400)
	if !ok {
		return 0, false
	}
	hSecs, ok := checkedMulUint64(hour, 3600)
	if !ok {
		return 0, false
	}
	mSecs, ok := checkedMulUint64(minute, 60)
	if !ok {
		return 0, false
	}
	total, ok := checkedAddUint64(dSecs, hSecs)
	if !ok {
		return 0, false
	}
	total, ok = checkedAddUint64(total, mSecs)
	if !ok {
		return 0, false
	}
	total, ok = checkedAddUint64(total, second)
	if !ok {
		return 0, false
	}
	return total, true
}

func parseMonth(s string) (int64, bool) {
	switch strings.ToLower(s) {
	case "jan":
		return 1, true
	case "feb":
		return 2, true
	case "mar":
		return 3, true
	case "apr":
		return 4, true
	case "may":
		return 5, true
	case "jun":
		return 6, true
	case "jul":
		return 7, true
	case "aug":
		return 8, true
	case "sep":
		return 9, true
	case "oct":
		return 10, true
	case "nov":
		return 11, true
	case "dec":
		return 12, true
	default:
		return 0, false
	}
}

// daysFromCivil implements Howard Hinnant's civil-from-days formula relative to
// 1970-01-01.
func daysFromCivil(year, month, day int64) int64 {
	if month <= 2 {
		year--
	}
	era := year / 400
	if year < 0 && year%400 != 0 {
		era--
	}
	yoe := year - era*400
	var mp int64
	if month > 2 {
		mp = month - 3
	} else {
		mp = month + 9
	}
	doy := (153*mp+2)/5 + day - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func checkedMulUint64(a, b uint64) (uint64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxUint64/b {
		return 0, false
	}
	return a * b, true
}

func checkedAddUint64(a, b uint64) (uint64, bool) {
	if math.MaxUint64-a < b {
		return 0, false
	}
	return a + b, true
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
