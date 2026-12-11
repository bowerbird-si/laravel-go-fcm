package fcmtest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-fcm"
)

// Failure selects the scripted FCM error a [*Fake] returns for a target.
type Failure uint8

const (
	// FailureNotFound simulates HTTP 404 with an FcmError UNREGISTERED detail.
	// IsUnregisteredToken and IsUnknownToken both return true.
	FailureNotFound Failure = iota + 1

	// FailureInvalidToken simulates HTTP 400 calling the device token invalid.
	// IsInvalidToken and IsInvalidMessage both return true.
	FailureInvalidToken

	// FailureSenderIDMismatch simulates HTTP 403 SenderIdMismatch.
	// IsUnknownToken returns true; IsUnregisteredToken returns false.
	FailureSenderIDMismatch

	// FailureQuotaExceeded simulates HTTP 429 with a 30-second Retry-After.
	FailureQuotaExceeded

	// FailureUnavailable simulates HTTP 503 with a 120-second Retry-After.
	FailureUnavailable
)

// Error returns the [*fcm.SendError] corresponding to f, matching FCM HTTP v1's
// error payload structure.
func (f Failure) Error() *fcm.SendError {
	switch f {
	case FailureNotFound:
		return fcm.NewSendError(fcm.KindNotFound, "Requested entity was not found.").
			WithErrors(map[string]any{
				"error": map[string]any{
					"code":    404,
					"message": "Requested entity was not found.",
					"status":  "NOT_FOUND",
					"details": []any{
						map[string]any{
							"@type":     "type.googleapis.com/google.firebase.fcm.v1.FcmError",
							"errorCode": "UNREGISTERED",
						},
					},
				},
			})
	case FailureInvalidToken:
		return fcm.NewSendError(fcm.KindInvalidMessage, "The registration token is not a valid FCM registration token.")
	case FailureSenderIDMismatch:
		return fcm.NewSendError(fcm.KindSenderIDMismatch, "SenderId mismatch").
			WithErrors(map[string]any{
				"error": map[string]any{
					"code":    403,
					"message": "SenderId mismatch",
					"status":  "PERMISSION_DENIED",
					"details": []any{
						map[string]any{
							"@type":     "type.googleapis.com/google.firebase.fcm.v1.FcmError",
							"errorCode": "SENDER_ID_MISMATCH",
						},
					},
				},
			})
	case FailureQuotaExceeded:
		return fcm.NewSendError(fcm.KindQuotaExceeded, "Quota exceeded.").WithRetryAfter(30 * time.Second)
	case FailureUnavailable:
		return fcm.NewSendError(fcm.KindServerUnavailable, "The service is currently unavailable.").WithRetryAfter(120 * time.Second)
	default:
		return fcm.NewSendError(fcm.KindMessagingError, "Simulated FCM failure.")
	}
}

// SentMessage records one message delivery attempted through a [*Fake].
type SentMessage struct {
	// Sender is "default" or the sender name chosen with Message.UsingClient.
	Sender string
	// Target is the resolved FCM target (token, topic, or condition).
	Target fcm.MessageTarget
	// Payload is the prepared wire message object (with APNs processors applied).
	Payload *fcm.Object
	// ValidateOnly reports whether the call was Client.Validate.
	ValidateOnly bool
}

// Title returns the notification title in s.Payload, or "" if absent.
func (s SentMessage) Title() string {
	if s.Payload == nil {
		return ""
	}
	rawNotif, ok := s.Payload.Get("notification")
	if !ok {
		return ""
	}
	notif, ok := rawNotif.(*fcm.Object)
	if !ok {
		return ""
	}
	rawTitle, ok := notif.Get("title")
	if !ok {
		return ""
	}
	title, _ := rawTitle.(string)
	return title
}

type scriptedFailure struct {
	target  fcm.MessageTarget
	failure Failure
}

// Fake is an in-memory [fcm.Sender] safe for concurrent use across goroutines
// and t.Parallel() tests.
type Fake struct {
	mu       sync.Mutex
	failures []scriptedFailure
	sent     []SentMessage
	seq      int
}

var _ fcm.Sender = (*Fake)(nil)

// New returns an empty [*Fake] that succeeds every valid send.
func New() *Fake {
	return &Fake{}
}

// IsFCMTestFake marks Fake as a test-only sender so laravelfcm refuses to boot
// it in production environments.
func (*Fake) IsFCMTestFake() bool {
	return true
}

// FailToken configures f to fail sends targeting device token with failure.
// It does not affect topics or conditions that happen to share the same string.
func (f *Fake) FailToken(token string, failure Failure) *Fake {
	return f.FailTarget(fcm.TokenTarget(token), failure)
}

// FailTopic configures f to fail sends targeting topic with failure.
// It does not affect device tokens that happen to share the same string.
func (f *Fake) FailTopic(topic string, failure Failure) *Fake {
	return f.FailTarget(fcm.TopicTarget(topic), failure)
}

// FailCondition configures f to fail sends targeting condition with failure.
func (f *Fake) FailCondition(condition string, failure Failure) *Fake {
	return f.FailTarget(fcm.ConditionTarget(condition), failure)
}

// FailTarget configures f to fail sends matching target (both kind and value).
func (f *Fake) FailTarget(target fcm.MessageTarget, failure Failure) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.failures {
		if f.failures[i].target == target {
			f.failures[i].failure = failure
			return f
		}
	}
	f.failures = append(f.failures, scriptedFailure{target: target, failure: failure})
	return f
}

// Reset clears all recorded messages and scripted failures.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures = nil
	f.sent = nil
	f.seq = 0
}

// Sent returns a defensive copy of all recorded messages in call order.
func (f *Fake) Sent() []SentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]SentMessage, len(f.sent))
	for i, s := range f.sent {
		out[i] = SentMessage{
			Sender:       s.Sender,
			Target:       s.Target,
			Payload:      s.Payload.Clone(),
			ValidateOnly: s.ValidateOnly,
		}
	}
	return out
}

// Send validates and records message and returns a synthetic FCM reply or the
// scripted failure for message's target.
func (f *Fake) Send(_ context.Context, message fcm.Message) (map[string]any, error) {
	return f.sendOne(message, false)
}

// Validate validates and records message with ValidateOnly set to true.
func (f *Fake) Validate(_ context.Context, message fcm.Message) (map[string]any, error) {
	return f.sendOne(message, true)
}

// SendToTopic prepares message exclusively for topic (stripping token,
// condition, and fid), records it, and returns a synthetic reply or scripted
// topic failure.
func (f *Fake) SendToTopic(_ context.Context, message fcm.Message, topic string) (map[string]any, error) {
	p, err := fcm.Payload(message)
	if err != nil {
		return nil, err
	}
	p = fcm.ToTopic(p, topic)
	target := fcm.TopicTarget(topic)
	return f.recordAndReply(senderOf(message), target, p, false)
}

// SendMulticast prepares and records one message per non-empty token in tokens
// and returns a [fcm.MulticastSendReport] in token order.
func (f *Fake) SendMulticast(_ context.Context, message fcm.Message, tokens []string) (fcm.MulticastSendReport, error) {
	clean := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok != "" {
			clean = append(clean, tok)
		}
	}
	if len(clean) == 0 {
		return fcm.MulticastSendReport{}, fcm.ErrNoRegistrationTokens
	}
	baseObj, err := message.ToObject()
	if err != nil {
		return fcm.MulticastSendReport{}, err
	}
	sender := senderOf(message)
	reports := make([]fcm.SendReport, 0, len(clean))
	for _, tok := range clean {
		p, err := fcm.ToToken(baseObj, tok)
		if err != nil {
			return fcm.MulticastSendReport{}, err
		}
		target := fcm.TokenTarget(tok)
		res, sendErr := f.recordAndReply(sender, target, p, false)
		if sendErr != nil {
			reports = append(reports, fcm.NewFailureReport(target, sendErr.(*fcm.SendError)))
		} else {
			reports = append(reports, fcm.NewSuccessReport(target, res))
		}
	}
	return fcm.NewMulticastSendReport(reports), nil
}

// SendAll validates and records each message in messages and returns a
// [fcm.MulticastSendReport] in message order.
func (f *Fake) SendAll(_ context.Context, messages []fcm.Message) (fcm.MulticastSendReport, error) {
	prepared := make([]struct {
		sender  string
		target  fcm.MessageTarget
		payload *fcm.Object
	}, len(messages))
	for i, msg := range messages {
		p, err := fcm.Payload(msg)
		if err != nil {
			return fcm.MulticastSendReport{}, err
		}
		prepared[i].sender = senderOf(msg)
		prepared[i].target = fcm.TargetOf(p)
		prepared[i].payload = p
	}
	reports := make([]fcm.SendReport, 0, len(prepared))
	for _, item := range prepared {
		res, sendErr := f.recordAndReply(item.sender, item.target, item.payload, false)
		if sendErr != nil {
			reports = append(reports, fcm.NewFailureReport(item.target, sendErr.(*fcm.SendError)))
		} else {
			reports = append(reports, fcm.NewSuccessReport(item.target, res))
		}
	}
	return fcm.NewMulticastSendReport(reports), nil
}

func (f *Fake) sendOne(message fcm.Message, validateOnly bool) (map[string]any, error) {
	p, err := fcm.Payload(message)
	if err != nil {
		return nil, err
	}
	target := fcm.TargetOf(p)
	if target.Kind() == fcm.TargetUnknown {
		return nil, fcm.ErrMissingTarget
	}
	return f.recordAndReply(senderOf(message), target, p, validateOnly)
}

func (f *Fake) recordAndReply(sender string, target fcm.MessageTarget, payload *fcm.Object, validateOnly bool) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, SentMessage{
		Sender:       sender,
		Target:       target,
		Payload:      payload.Clone(),
		ValidateOnly: validateOnly,
	})
	for _, sf := range f.failures {
		if sf.target == target {
			return nil, sf.failure.Error()
		}
	}
	f.seq++
	return map[string]any{
		"name": fmt.Sprintf("projects/synthetic/messages/%d", f.seq),
	}, nil
}

func senderOf(msg fcm.Message) string {
	if name, ok := msg.ClientName(); ok && name != "" {
		return name
	}
	return "default"
}

// AssertNothingSent fails t if any message was recorded.
func (f *Fake) AssertNothingSent(t testing.TB) {
	t.Helper()
	if got := len(f.Sent()); got != 0 {
		t.Errorf("fcmtest: expected no FCM messages sent, got %d", got)
	}
}

// AssertSentTimes fails t unless exactly count messages were recorded.
func (f *Fake) AssertSentTimes(t testing.TB, count int) {
	t.Helper()
	if got := len(f.Sent()); got != count {
		t.Errorf("fcmtest: expected %d FCM messages sent, got %d", count, got)
	}
}

// AssertSent fails t unless at least one recorded message satisfies every
// predicate in match.
func (f *Fake) AssertSent(t testing.TB, match ...func(SentMessage) bool) {
	t.Helper()
	for _, s := range f.Sent() {
		if matchesAll(s, match) {
			return
		}
	}
	t.Errorf("fcmtest: no recorded FCM message matched (recorded %d)", len(f.Sent()))
}

// AssertSentToToken fails t unless at least one message targeting device token
// was recorded and satisfies every predicate in match.
func (f *Fake) AssertSentToToken(t testing.TB, token string, match ...func(SentMessage) bool) {
	t.Helper()
	want := fcm.TokenTarget(token)
	for _, s := range f.Sent() {
		if s.Target == want && matchesAll(s, match) {
			return
		}
	}
	t.Errorf("fcmtest: no matching FCM message was sent to token target (recorded %d)", len(f.Sent()))
}

// AssertSentToTopic fails t unless at least one message targeting topic was
// recorded and satisfies every predicate in match.
func (f *Fake) AssertSentToTopic(t testing.TB, topic string, match ...func(SentMessage) bool) {
	t.Helper()
	want := fcm.TopicTarget(topic)
	for _, s := range f.Sent() {
		if s.Target == want && matchesAll(s, match) {
			return
		}
	}
	t.Errorf("fcmtest: no matching FCM message was sent to topic %q (recorded %d)", topic, len(f.Sent()))
}

func matchesAll(s SentMessage, match []func(SentMessage) bool) bool {
	for _, fn := range match {
		if fn != nil && !fn(s) {
			return false
		}
	}
	return true
}
