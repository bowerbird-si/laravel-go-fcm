package fcm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// TargetKind identifies the kind of target a message was sent to.
//
// PHP equivalent: Kreait\Firebase\Messaging\MessageTarget::TOKEN / TOPIC / CONDITION / UNKNOWN.
type TargetKind string

const (
	// TargetToken is a device registration token.
	TargetToken TargetKind = "token"
	// TargetTopic is an FCM topic name.
	TargetTopic TargetKind = "topic"
	// TargetCondition is an FCM condition expression.
	TargetCondition TargetKind = "condition"
	// TargetUnknown indicates a message with no valid target.
	TargetUnknown TargetKind = "unknown"
)

// MessageTarget identifies where a message was sent.
//
// PHP equivalent: Kreait\Firebase\Messaging\MessageTarget.
type MessageTarget struct {
	kind  TargetKind
	value string
}

// TokenTarget returns a [MessageTarget] for a device registration token.
func TokenTarget(token string) MessageTarget {
	return MessageTarget{kind: TargetToken, value: token}
}

// TopicTarget returns a [MessageTarget] for an FCM topic.
func TopicTarget(topic string) MessageTarget {
	return MessageTarget{kind: TargetTopic, value: topic}
}

// ConditionTarget returns a [MessageTarget] for an FCM condition expression.
func ConditionTarget(condition string) MessageTarget {
	return MessageTarget{kind: TargetCondition, value: condition}
}

// NewMessageTarget returns a [MessageTarget] with the given kind and value.
func NewMessageTarget(kind TargetKind, value string) MessageTarget {
	return MessageTarget{kind: kind, value: value}
}

// Kind returns whether the target is a token, topic, condition, or unknown.
func (t MessageTarget) Kind() TargetKind {
	return t.kind
}

// Value returns the target string (token, topic, or condition).
func (t MessageTarget) Value() string {
	return t.value
}

// SendErrorKind classifies a failure returned by FCM or the transport.
// Each value maps to a Kreait\Firebase\Exception\Messaging class in PHP.
type SendErrorKind string

const (
	// KindInvalidArgument corresponds to PHP's InvalidArgument.
	KindInvalidArgument SendErrorKind = "InvalidArgument"
	// KindInvalidMessage corresponds to PHP's InvalidMessage (HTTP 400).
	KindInvalidMessage SendErrorKind = "InvalidMessage"
	// KindAuthenticationError corresponds to PHP's AuthenticationError (HTTP 401 or non-mismatch 403).
	KindAuthenticationError SendErrorKind = "AuthenticationError"
	// KindSenderIDMismatch corresponds to PHP's SenderIdMismatch (HTTP 403).
	KindSenderIDMismatch SendErrorKind = "SenderIdMismatch"
	// KindNotFound corresponds to PHP's NotFound (HTTP 404).
	KindNotFound SendErrorKind = "NotFound"
	// KindQuotaExceeded corresponds to PHP's QuotaExceeded (HTTP 429).
	KindQuotaExceeded SendErrorKind = "QuotaExceeded"
	// KindServerError corresponds to PHP's ServerError (HTTP 500).
	KindServerError SendErrorKind = "ServerError"
	// KindServerUnavailable corresponds to PHP's ServerUnavailable (HTTP 502 or 503).
	KindServerUnavailable SendErrorKind = "ServerUnavailable"
	// KindMessagingError corresponds to PHP's MessagingError (other HTTP statuses).
	KindMessagingError SendErrorKind = "MessagingError"
	// KindAPIConnectionFailed corresponds to PHP's ApiConnectionFailed.
	KindAPIConnectionFailed SendErrorKind = "ApiConnectionFailed"
)

const (
	fcmErrorType    = "type.googleapis.com/google.firebase.fcm.v1.FcmError"
	redactedToken   = "[not shown]"
	withheldMessage = "the reply quoted the access token"
)

// SendError describes why FCM did not accept a message for one target.
//
// PHP equivalent: Kreait\Firebase\Exception\MessagingException and its subclasses.
type SendError struct {
	kind         SendErrorKind
	message      string
	errorsVal    any // canonical ordered value (*Object or []any)
	hasRetry     bool
	retryAfter   time.Duration
	unregistered bool
	invalidToken bool
	transient    bool
}

// NewSendError creates a [SendError] with kind and message and an empty JSON
// error payload.
func NewSendError(kind SendErrorKind, message string) *SendError {
	return &SendError{
		kind:         kind,
		message:      message,
		errorsVal:    []any{},
		invalidToken: targetWasInvalid(message),
	}
}

// ConnectionError creates a [SendError] for a transport or network failure.
//
// PHP equivalent: Kreait\Firebase\Exception\Messaging\ApiConnectionFailed.
func ConnectionError(message string) *SendError {
	return NewSendError(KindAPIConnectionFailed, message)
}

// WithErrors returns a copy of e with FCM's parsed JSON reply attached.
// IsUnregisteredToken is computed from the reply as it arrived, before any
// secret redaction.
func (e *SendError) WithErrors(errs any) *SendError {
	if e == nil {
		return nil
	}
	cp := e.clone()
	nv, err := normalizeValue(errs)
	if err != nil || nv == nil {
		nv = []any{}
	}
	cp.errorsVal = nv
	cp.unregistered = cp.kind == KindNotFound && hasReason(nv, "UNREGISTERED")
	return cp
}

// WithRetryAfter returns a copy of e with the Retry-After wait duration set.
func (e *SendError) WithRetryAfter(d time.Duration) *SendError {
	if e == nil {
		return nil
	}
	cp := e.clone()
	cp.hasRetry = true
	cp.retryAfter = d
	return cp
}

func (e *SendError) clone() *SendError {
	if e == nil {
		return nil
	}
	return &SendError{
		kind:         e.kind,
		message:      e.message,
		errorsVal:    cloneValue(e.errorsVal),
		hasRetry:     e.hasRetry,
		retryAfter:   e.retryAfter,
		unregistered: e.unregistered,
		invalidToken: e.invalidToken,
		transient:    e.transient,
	}
}

// Error implements the error interface and returns FCM's error message.
func (e *SendError) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

// Unwrap returns the sentinel error corresponding to e.Kind() so callers can
// use [errors.Is] (for example, errors.Is(err, fcm.ErrNotFound)).
func (e *SendError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.kind {
	case KindInvalidArgument:
		return ErrInvalidArgument
	case KindInvalidMessage:
		return ErrInvalidMessage
	case KindAuthenticationError:
		return ErrAuthentication
	case KindSenderIDMismatch:
		return ErrSenderIDMismatch
	case KindNotFound:
		return ErrNotFound
	case KindQuotaExceeded:
		return ErrQuotaExceeded
	case KindServerError:
		return ErrServerError
	case KindServerUnavailable:
		return ErrServerUnavailable
	case KindAPIConnectionFailed:
		return ErrConnectionFailed
	default:
		return ErrMessaging
	}
}

// Permanent reports whether retrying this error cannot succeed. Laravel for Go
// stops retrying queued jobs when Permanent returns true.
func (e *SendError) Permanent() bool {
	if e == nil || e.transient {
		return false
	}
	switch e.kind {
	case KindInvalidArgument, KindInvalidMessage, KindAuthenticationError, KindSenderIDMismatch, KindNotFound:
		return true
	default:
		return false
	}
}

// Kind returns the failure classification.
func (e *SendError) Kind() SendErrorKind {
	if e == nil {
		return ""
	}
	return e.kind
}

// Message returns FCM's error message (or the whole reply when FCM returned no
// structured message).
//
// PHP equivalent: Throwable::getMessage().
func (e *SendError) Message() string {
	if e == nil {
		return ""
	}
	return e.message
}

// Errors returns a defensive copy of FCM's reply decoded into standard Go
// values (map[string]any, []any, etc.), or an empty []any when the reply was
// not JSON. Access tokens echoed by FCM have been replaced with "[not shown]".
//
// PHP equivalent: MessagingException::errors().
func (e *SendError) Errors() any {
	if e == nil || e.errorsVal == nil {
		return []any{}
	}
	return plainValue(e.errorsVal)
}

// ErrorsJSON returns FCM's redacted error payload as compact JSON bytes.
func (e *SendError) ErrorsJSON() json.RawMessage {
	if e == nil || e.errorsVal == nil {
		return json.RawMessage("[]")
	}
	raw, err := encodeOrderedJSON(e.errorsVal)
	if err != nil {
		return json.RawMessage("[]")
	}
	return raw
}

// RetryAfter returns the wait duration parsed from FCM's Retry-After header
// (or the 30s default for a non-JSON 502) and whether one was present.
//
// PHP equivalent: QuotaExceeded::retryAfter() and ServerUnavailable::retryAfter().
func (e *SendError) RetryAfter() (time.Duration, bool) {
	if e == nil || !e.hasRetry {
		return 0, false
	}
	return e.retryAfter, true
}

// IsInvalidToken reports whether FCM's error message called the device token
// invalid, matching PHP's regex /((not.+valid)|invalid).+token/i evaluated on
// the message as it arrived (before secret redaction).
//
// PHP equivalent: SendReport::messageTargetWasInvalid().
func (e *SendError) IsInvalidToken() bool {
	return e != nil && e.invalidToken
}

// IsInvalidMessage reports whether FCM rejected the message with HTTP 400.
//
// PHP equivalent: SendReport::messageWasInvalid().
func (e *SendError) IsInvalidMessage() bool {
	return e != nil && e.kind == KindInvalidMessage
}

// IsUnknownToken reports whether the failure matches PHP's unknown-token rule:
// HTTP 404 or HTTP 403 SenderIdMismatch. Note that any 404 (including a proxy
// or wrong endpoint) matches; listeners dropping device tokens should prefer
// [SendError.IsUnregisteredToken].
//
// PHP equivalent: SendReport::messageWasSentToUnknownToken().
func (e *SendError) IsUnknownToken() bool {
	if e == nil {
		return false
	}
	return e.kind == KindNotFound || e.kind == KindSenderIDMismatch
}

// IsUnregisteredToken reports whether FCM answered HTTP 404 with an FcmError
// detail carrying errorCode "UNREGISTERED", evaluated as the reply arrived.
// Use this predicate before deleting stored device tokens.
func (e *SendError) IsUnregisteredToken() bool {
	return e != nil && e.unregistered
}

// Format implements fmt.Formatter so formatting a SendError writes the
// message verbatim without adding Go string escapes that could recombine with
// adjacent bytes into a redacted secret.
func (e *SendError) Format(f fmt.State, verb rune) {
	if e == nil {
		_, _ = f.Write([]byte("<nil>"))
		return
	}
	switch verb {
	case 's':
		_, _ = f.Write([]byte(e.message))
	default:
		_, _ = fmt.Fprintf(f, "fcm.SendError{Kind:%s, Message:%s}", e.kind, e.message)
	}
}

// Without returns a copy of e with every occurrence of secrets removed from
// both Message and Errors (replacing them with "[not shown]"). When the message
// is a raw JSON reply, it is redacted in one JSON-token pass so unrelated
// whitespace, duplicate keys, and numbers stay intact; otherwise each secret is
// replaced in place. Longest secrets are redacted first.
func (e *SendError) Without(secrets ...string) *SendError {
	if e == nil {
		return nil
	}
	cp := e.clone()
	cp.redactInPlace(secrets)
	return cp
}

func (e *SendError) redactInPlace(secrets []string) {
	ordered := normalizeSecrets(secrets)
	if len(ordered) == 0 {
		return
	}
	if quiet, ok := quietJSONText(e.message, ordered); ok {
		e.message = quiet
	} else {
		msg := e.message
		for _, secret := range ordered {
			msg = hush(msg, secret)
		}
		for _, secret := range ordered {
			if spells(msg, secret) {
				msg = redactedToken
				break
			}
		}
		e.message = msg
	}
	for _, secret := range ordered {
		e.errorsVal = redactValue(e.errorsVal, secret)
	}
}

func normalizeSecrets(secrets []string) []string {
	out := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if s != "" {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a) // longest first
		}
		return strings.Compare(a, b)
	})
	return slices.Compact(out)
}

func anyDetail(errorsVal any, matches func(*Object) bool) bool {
	root, ok := errorsVal.(*Object)
	if !ok {
		return false
	}
	errVal, ok := root.Get("error")
	if !ok {
		return false
	}
	errObj, ok := errVal.(*Object)
	if !ok {
		return false
	}
	details, ok := errObj.Get("details")
	if !ok {
		return false
	}
	switch d := details.(type) {
	case []any:
		for _, item := range d {
			if obj, ok := item.(*Object); ok && matches(obj) {
				return true
			}
		}
	case *Object:
		for _, f := range d.Fields() {
			if obj, ok := f.Value.(*Object); ok && matches(obj) {
				return true
			}
		}
	}
	return false
}

// namesReason checks whether any detail in /error/details has errorCode == reason
// regardless of @type (matching PHP's MessagingApiExceptionConverter::isSenderIdMismatch).
func namesReason(errorsVal any, reason string) bool {
	return anyDetail(errorsVal, func(detail *Object) bool {
		code, ok := detail.Get("errorCode")
		s, isStr := code.(string)
		return ok && isStr && s == reason
	})
}

// hasReason checks whether a detail in /error/details is typed as FcmError and
// carries errorCode == reason.
func hasReason(errorsVal any, reason string) bool {
	return anyDetail(errorsVal, func(detail *Object) bool {
		typ, ok := detail.Get("@type")
		typStr, isStr := typ.(string)
		if !ok || !isStr || typStr != fcmErrorType {
			return false
		}
		code, ok := detail.Get("errorCode")
		codeStr, isStr := code.(string)
		return ok && isStr && codeStr == reason
	})
}

func hush(text, secret string) string {
	quiet := text
	if strings.Contains(quiet, secret) {
		quiet = strings.ReplaceAll(quiet, secret, redactedToken)
	}
	if spells(quiet, secret) {
		return redactedToken
	}
	return quiet
}

// spells reports whether text contains secret verbatim or when JSON-encoded
// (covering escapes such as "\t", "\"", "\\", HTML escapes "\u003c"/"\u003e"/"\u0026",
// and Go's "\u2028"/"\u2029").
func spells(text, secret string) bool {
	if strings.Contains(text, secret) {
		return true
	}
	needsQuoteCheck := false
	for i := range len(text) {
		b := text[i]
		if b == '"' || b == '\\' || b == '<' || b == '>' || b == '&' || b < 0x20 || b >= 0x7f {
			needsQuoteCheck = true
			break
		}
	}
	if !needsQuoteCheck {
		return false
	}
	if raw, err := marshalCompactNoHTML(text); err == nil && bytes.Contains(raw, []byte(secret)) {
		return true
	}
	if std, err := json.Marshal(text); err == nil && bytes.Contains(std, []byte(secret)) {
		return true
	}
	return false
}

func numberRenderings(n json.Number) []string {
	raw := n.String()
	out := []string{raw}
	add := func(s string) {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if i, err := n.Int64(); err == nil {
		add(strconv.FormatInt(i, 10))
		return out
	}
	if f, err := n.Float64(); err == nil {
		add(strconv.FormatFloat(f, 'g', -1, 64))
		add(strconv.FormatFloat(f, 'f', -1, 64))
		add(fmt.Sprint(f))
		if jb, err := json.Marshal(f); err == nil {
			add(string(jb))
		}
	}
	return out
}

func numberContainsSecret(n json.Number, secret string) bool {
	for _, r := range numberRenderings(n) {
		if strings.Contains(r, secret) {
			return true
		}
	}
	return false
}

func redactValue(v any, secret string) any {
	switch x := v.(type) {
	case string:
		return hush(x, secret)
	case json.Number:
		if numberContainsSecret(x, secret) {
			return redactedToken
		}
		return x
	case bool:
		word := "false"
		if x {
			word = "true"
		}
		if strings.Contains(word, secret) {
			return redactedToken
		}
		return x
	case nil:
		if strings.Contains("null", secret) {
			return redactedToken
		}
		return nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = redactValue(item, secret)
		}
		return out
	case *Object:
		if x == nil {
			return nil
		}
		out := &Object{fields: make([]Field, len(x.fields))}
		for i, f := range x.fields {
			out.fields[i] = Field{
				Key:   hush(f.Key, secret),
				Value: redactValue(f.Value, secret),
			}
		}
		return out
	default:
		return v
	}
}

// QuotesToken reports whether value spells any secret in secrets: in any string
// (raw or JSON-encoded), object member name, number, boolean, or null.
//
// Callers carrying their own HTTP requests use QuotesToken on replies read by
// [ReadReply] to withhold responses that echo an access token.
func QuotesToken(value any, secrets ...string) bool {
	ordered := normalizeSecrets(secrets)
	if len(ordered) == 0 {
		return false
	}
	nv, err := normalizeValue(value)
	if err != nil {
		return true // fail closed if value cannot be inspected
	}
	return quotesTokenValue(nv, ordered)
}

func quotesTokenValue(v any, secrets []string) bool {
	held := func(text string) bool {
		for _, s := range secrets {
			if spells(text, s) {
				return true
			}
		}
		return false
	}
	switch x := v.(type) {
	case string:
		return held(x)
	case json.Number:
		for _, r := range numberRenderings(x) {
			if held(r) {
				return true
			}
		}
		return false
	case bool:
		if x {
			return held("true")
		}
		return held("false")
	case nil:
		return held("null")
	case []any:
		for _, item := range x {
			if quotesTokenValue(item, secrets) {
				return true
			}
		}
		return false
	case *Object:
		if x == nil {
			return false
		}
		for _, f := range x.fields {
			if held(f.Key) || quotesTokenValue(f.Value, secrets) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// quietJSONText redacts secrets in a JSON text in a single token pass,
// preserving whitespace, duplicate keys, and unredacted number spellings.
func quietJSONText(text string, secrets []string) (string, bool) {
	var b strings.Builder
	b.Grow(len(text))

	mute := func(written string) string {
		for _, s := range secrets {
			if strings.Contains(written, s) {
				return `"` + redactedToken + `"`
			}
		}
		return written
	}

	at := 0
	for at < len(text) {
		switch ch := text[at]; ch {
		case '"':
			end, ok := jsonStringEnd(text, at)
			if !ok {
				return "", false
			}
			quiet, ok := quietJSONString(text[at:end+1], secrets)
			if !ok {
				return "", false
			}
			b.WriteString(quiet)
			at = end + 1
		case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			end := jsonNumberEnd(text, at)
			b.WriteString(mute(text[at:end]))
			at = end
		case 't', 'f', 'n':
			var word string
			switch {
			case strings.HasPrefix(text[at:], "true"):
				word = "true"
			case strings.HasPrefix(text[at:], "false"):
				word = "false"
			case strings.HasPrefix(text[at:], "null"):
				word = "null"
			default:
				return "", false
			}
			b.WriteString(mute(word))
			at += len(word)
		case '{', '}', '[', ']', ',', ':', ' ', '\t', '\n', '\r':
			b.WriteByte(ch)
			at++
		default:
			return "", false
		}
	}

	out := b.String()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			return "", false
		}
	}
	return out, true
}

func jsonStringEnd(text string, at int) (int, bool) {
	i := at + 1
	for i < len(text) {
		switch text[i] {
		case '"':
			return i, true
		case '\\':
			i += 2
		default:
			i++
		}
	}
	return 0, false
}

func jsonNumberEnd(text string, at int) int {
	end := at
	for end < len(text) {
		switch text[end] {
		case '-', '+', '.', 'e', 'E', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			end++
		default:
			return end
		}
	}
	return end
}

func quietJSONString(written string, secrets []string) (string, bool) {
	inner := written[1 : len(written)-1]
	for _, s := range secrets {
		if strings.Contains(inner, s) {
			return `"` + redactedToken + `"`, true
		}
	}
	var decoded string
	if err := json.Unmarshal([]byte(written), &decoded); err != nil {
		return "", false
	}
	matched := false
	for _, s := range secrets {
		if spells(decoded, s) {
			matched = true
			break
		}
	}
	if !matched {
		return written, true
	}
	quiet := decoded
	for _, s := range secrets {
		quiet = hush(quiet, s)
	}
	raw, err := marshalCompactNoHTML(quiet)
	if err != nil {
		return `"` + redactedToken + `"`, true
	}
	return string(raw), true
}

// targetWasInvalid matches PHP's preg_match('/((not.+valid)|invalid).+token/i', $message)
// in linear O(n) time per line: ASCII case-insensitive, byte-level, with "." matching
// any single byte except '\n'.
func targetWasInvalid(message string) bool {
	var (
		kwInvalid = []byte("invalid")
		kwNot     = []byte("not")
		kwValid   = []byte("valid")
		kwToken   = []byte("token")
	)
	hasAfter := func(bs []byte, from int, word []byte) bool {
		if from+1+len(word) > len(bs) {
			return false
		}
		return bytes.Contains(bs[from+1:], word)
	}
	for line := range strings.SplitSeq(message, "\n") {
		bs := toASCIILowerBytes(line)
		// Earliest "invalid" gives the largest remaining suffix for ".+token".
		if idx := bytes.Index(bs, kwInvalid); idx >= 0 && hasAfter(bs, idx+len(kwInvalid), kwToken) {
			return true
		}
		// Earliest "not" gives the largest suffix for ".+valid", and earliest "valid"
		// after it gives the largest suffix for ".+token".
		if nIdx := bytes.Index(bs, kwNot); nIdx >= 0 {
			validStart := nIdx + len(kwNot) + 1
			if validStart+len(kwValid) <= len(bs) {
				if vRel := bytes.Index(bs[validStart:], kwValid); vRel >= 0 {
					validEnd := validStart + vRel + len(kwValid)
					if hasAfter(bs, validEnd, kwToken) {
						return true
					}
				}
			}
		}
	}
	return false
}

func toASCIILowerBytes(s string) []byte {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return b
}

// SendReport records FCM's outcome for a single target.
//
// PHP equivalent: Kreait\Firebase\Messaging\SendReport.
type SendReport struct {
	target    MessageTarget
	resultVal any // *Object or []any when successful, nil on failure
	err       *SendError
	withheld  bool
	nonObject bool
}

// NewSuccessReport constructs a successful [SendReport].
//
// PHP equivalent: SendReport::success().
func NewSuccessReport(target MessageTarget, result any) SendReport {
	nv, err := normalizeValue(result)
	if err != nil || nv == nil {
		nv = &Object{}
	}
	return SendReport{
		target:    target,
		resultVal: nv,
	}
}

// newWithheldReport constructs a successful [SendReport] whose original reply
// echoed an access token and was withheld.
func newWithheldReport(target MessageTarget, nonObject bool) SendReport {
	return SendReport{
		target:    target,
		resultVal: NewObject(Field{Key: "withheld", Value: withheldMessage}),
		withheld:  true,
		nonObject: nonObject,
	}
}

// NewFailureReport constructs a failed [SendReport].
//
// PHP equivalent: SendReport::failure().
func NewFailureReport(target MessageTarget, err *SendError) SendReport {
	return SendReport{
		target: target,
		err:    err.clone(),
	}
}

// Target returns where the message was sent.
//
// PHP equivalent: SendReport::target().
func (r SendReport) Target() MessageTarget {
	return r.target
}

// IsSuccess reports whether FCM accepted the message.
//
// PHP equivalent: SendReport::isSuccess().
func (r SendReport) IsSuccess() bool {
	return r.err == nil
}

// IsFailure reports whether FCM refused the message or the transport failed.
//
// PHP equivalent: SendReport::isFailure().
func (r SendReport) IsFailure() bool {
	return r.err != nil
}

// Result returns a defensive copy of FCM's decoded JSON reply on success, or
// nil on failure. When [SendReport.IsWithheld] is true, Result returns
// map[string]any{"withheld": "the reply quoted the access token"}.
//
// PHP equivalent: SendReport::result().
func (r SendReport) Result() any {
	if r.resultVal == nil {
		return nil
	}
	return plainValue(r.resultVal)
}

// ResultJSON returns the success reply as compact JSON bytes, or nil on failure.
func (r SendReport) ResultJSON() json.RawMessage {
	if r.resultVal == nil {
		return nil
	}
	raw, err := encodeOrderedJSON(r.resultVal)
	if err != nil {
		return nil
	}
	return raw
}

// IsWithheld reports whether FCM's success reply echoed the access token and
// was replaced with the package's withheld sentinel object.
func (r SendReport) IsWithheld() bool {
	return r.withheld
}

// Error returns the [*SendError] for a failed delivery, or nil on success.
//
// PHP equivalent: SendReport::error().
func (r SendReport) Error() *SendError {
	return r.err
}

// TargetWasInvalid reports whether FCM called the target token invalid.
//
// PHP equivalent: SendReport::messageTargetWasInvalid().
func (r SendReport) TargetWasInvalid() bool {
	return r.err != nil && r.err.IsInvalidToken()
}

// MessageWasInvalid reports whether FCM rejected the message itself (HTTP 400).
//
// PHP equivalent: SendReport::messageWasInvalid().
func (r SendReport) MessageWasInvalid() bool {
	return r.err != nil && r.err.IsInvalidMessage()
}

// WasSentToUnknownToken reports whether the target failed with PHP's
// unknown-token rule (HTTP 404 or SenderIdMismatch). Listeners deleting stored
// tokens should use [SendReport.WasSentToUnregisteredToken].
//
// PHP equivalent: SendReport::messageWasSentToUnknownToken().
func (r SendReport) WasSentToUnknownToken() bool {
	return r.err != nil && r.err.IsUnknownToken()
}

// WasSentToUnregisteredToken reports whether a device token target failed with
// HTTP 404 and an FcmError UNREGISTERED detail. Topics and conditions always
// return false.
func (r SendReport) WasSentToUnregisteredToken() bool {
	return r.target.kind == TargetToken && r.err != nil && r.err.IsUnregisteredToken()
}

// MulticastSendReport holds one [SendReport] per target in the exact order
// given.
//
// PHP equivalent: Kreait\Firebase\Messaging\MulticastSendReport.
type MulticastSendReport struct {
	items []SendReport
}

// NewMulticastSendReport creates a [MulticastSendReport] from items.
//
// PHP equivalent: MulticastSendReport::withItems().
func NewMulticastSendReport(items []SendReport) MulticastSendReport {
	return MulticastSendReport{items: slices.Clone(items)}
}

// Count returns the total number of target reports.
//
// PHP equivalent: MulticastSendReport::count().
func (m MulticastSendReport) Count() int {
	return len(m.items)
}

// Items returns a copy of all reports in target order.
//
// PHP equivalent: MulticastSendReport::getItems().
func (m MulticastSendReport) Items() []SendReport {
	return slices.Clone(m.items)
}

// Successes returns all successful reports in order.
//
// PHP equivalent: MulticastSendReport::successes().
func (m MulticastSendReport) Successes() []SendReport {
	var out []SendReport
	for _, item := range m.items {
		if item.IsSuccess() {
			out = append(out, item)
		}
	}
	return out
}

// Failures returns all failed reports in order.
//
// PHP equivalent: MulticastSendReport::failures().
func (m MulticastSendReport) Failures() []SendReport {
	var out []SendReport
	for _, item := range m.items {
		if item.IsFailure() {
			out = append(out, item)
		}
	}
	return out
}

// HasFailures reports whether at least one target failed.
//
// PHP equivalent: MulticastSendReport::hasFailures().
func (m MulticastSendReport) HasFailures() bool {
	for _, item := range m.items {
		if item.IsFailure() {
			return true
		}
	}
	return false
}

// ValidTokens returns all device tokens for which delivery succeeded.
//
// PHP equivalent: MulticastSendReport::validTokens().
func (m MulticastSendReport) ValidTokens() []string {
	var out []string
	for _, item := range m.items {
		if item.IsSuccess() && item.target.kind == TargetToken {
			out = append(out, item.target.value)
		}
	}
	return out
}

// UnknownTokens returns all target values that failed PHP's unknown-token rule
// (HTTP 404 or SenderIdMismatch). For pruning stored device tokens, prefer
// [MulticastSendReport.UnregisteredTokens].
//
// PHP equivalent: MulticastSendReport::unknownTokens().
func (m MulticastSendReport) UnknownTokens() []string {
	return m.tokensMatching(SendReport.WasSentToUnknownToken)
}

// UnregisteredTokens returns all device tokens that FCM explicitly reported as
// UNREGISTERED (HTTP 404 with FcmError detail UNREGISTERED).
func (m MulticastSendReport) UnregisteredTokens() []string {
	return m.tokensMatching(SendReport.WasSentToUnregisteredToken)
}

// InvalidTokens returns all target values that FCM called invalid.
//
// PHP equivalent: MulticastSendReport::invalidTokens().
func (m MulticastSendReport) InvalidTokens() []string {
	return m.tokensMatching(SendReport.TargetWasInvalid)
}

func (m MulticastSendReport) tokensMatching(pred func(SendReport) bool) []string {
	var out []string
	for _, item := range m.items {
		if pred(item) {
			out = append(out, item.target.value)
		}
	}
	return out
}
