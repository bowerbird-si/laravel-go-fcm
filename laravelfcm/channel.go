package laravelfcm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go.laravel.com/event"
	"go.laravel.com/notification"
	"log/slog"

	"github.com/bowerbird-si/laravel-go-fcm"
)

const (
	// ChannelName is the registered Laravel notification channel name for device
	// token delivery.
	//
	// PHP equivalent: FcmChannel::class / routeNotificationFor('fcm').
	ChannelName = "fcm"

	// TopicChannelName is the registered Laravel notification channel name for
	// topic delivery.
	//
	// PHP equivalent: FcmTopicChannel::class / routeNotificationFor('fcm-topic').
	TopicChannelName = "fcm-topic"
)

// Notifiable is implemented by recipients (such as *models.User) that receive
// push notifications on the "fcm" device token channel. Returning the zero
// [DeviceTokens] skips the channel for that recipient.
//
// PHP equivalent: routeNotificationForFcm().
type Notifiable interface {
	FCMTokens() DeviceTokens
}

// DeviceTokens is a comparable route holding zero, one, or more FCM device
// registration tokens for [Channel].
//
// Its zero value skips the FCM channel for that recipient. Use [OneToken] or
// [Tokens] to construct a non-empty route. DeviceTokens round-trips through
// JSON for queued notifications. Log it directly as a slog attribute, or give
// the enclosing type a [slog.LogValuer] that includes DeviceTokens as a group
// attribute with slog.Any. Passing the enclosing struct to slog.JSONHandler
// without a LogValuer can expose tokens through JSON marshaling.
type DeviceTokens struct {
	encoded string
}

// OneToken constructs a [DeviceTokens] route containing a single token.
// Passing "" produces a non-zero route containing one empty string (matching
// PHP's Arr::wrap(”)), which fails with [fcm.ErrNoRegistrationTokens] when sent.
func OneToken(token string) DeviceTokens {
	raw, _ := json.Marshal([]string{token})
	return DeviceTokens{encoded: string(raw)}
}

// Tokens constructs a [DeviceTokens] route containing tokens. Passing zero
// arguments returns the zero [DeviceTokens], which skips the channel.
func Tokens(tokens ...string) DeviceTokens {
	if len(tokens) == 0 {
		return DeviceTokens{}
	}
	raw, _ := json.Marshal(tokens)
	return DeviceTokens{encoded: string(raw)}
}

// IsZero reports whether d carries no tokens.
func (d DeviceTokens) IsZero() bool {
	return d.encoded == ""
}

// Slice returns the device tokens in order, or nil if d is zero.
func (d DeviceTokens) Slice() []string {
	if d.encoded == "" {
		return nil
	}
	var out []string
	_ = json.Unmarshal([]byte(d.encoded), &out)
	return out
}

// String returns a concise summary of the route without printing raw token
// values into logs or test failure dumps.
func (d DeviceTokens) String() string {
	toks := d.Slice()
	if len(toks) == 0 {
		return "fcm(no tokens)"
	}
	if len(toks) == 1 {
		return "fcm(1 token)"
	}
	return fmt.Sprintf("fcm(%d tokens)", len(toks))
}

// GoString implements fmt.GoStringer without printing raw device tokens.
func (d DeviceTokens) GoString() string {
	return d.String()
}

// Format implements fmt.Formatter so %v, %+v, %#v, and %s write only the token count.
func (d DeviceTokens) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(d.String()))
}

// LogValue implements slog.LogValuer without printing raw device tokens.
func (d DeviceTokens) LogValue() slog.Value {
	return slog.StringValue(d.String())
}

func (d DeviceTokens) MarshalJSON() ([]byte, error) {
	if d.encoded == "" {
		return []byte("[]"), nil
	}
	return []byte(d.encoded), nil
}

// UnmarshalJSON decodes either a JSON string array or a single JSON string into d.
func (d *DeviceTokens) UnmarshalJSON(data []byte) error {
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*d = Tokens(arr...)
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*d = OneToken(single)
		return nil
	}
	return errors.New("laravelfcm: DeviceTokens must be a JSON string or array of strings")
}

type topicRouteKind uint8

const (
	topicRouteZero topicRouteKind = iota
	topicRouteNamed
	topicRouteFromMessage
)

// TopicRoute is a comparable route for [TopicChannel] ("fcm-topic").
//
// Use [Topic] in [notification.Routes] for on-demand topic sends (matching
// PHP's Notification::route(FcmTopicChannel::class, 'news')). Regular models
// automatically use [TopicFromMessage], reading the topic from the message's
// own [fcm.Message.Topic] field and ignoring model route methods as PHP does.
type TopicRoute struct {
	kind  topicRouteKind
	topic string
}

// Topic creates an explicit topic route that overrides the message's own topic.
// Passing "" or "0" is accepted and skips sending with no error, matching PHP.
func Topic(name string) TopicRoute {
	return TopicRoute{kind: topicRouteNamed, topic: name}
}

// TopicFromMessage directs [TopicChannel] to use the topic set on the
// [fcm.Message] itself.
func TopicFromMessage() TopicRoute {
	return TopicRoute{kind: topicRouteFromMessage}
}

// IsZero reports whether r is the unset zero value.
func (r TopicRoute) IsZero() bool {
	return r.kind == topicRouteZero
}

// Name returns the explicit topic name and true if r was created with [Topic].
func (r TopicRoute) Name() (string, bool) {
	if r.kind == topicRouteNamed {
		return r.topic, true
	}
	return "", false
}

// String returns a human-readable description of r.
func (r TopicRoute) String() string {
	switch r.kind {
	case topicRouteNamed:
		return fmt.Sprintf("fcm-topic(%q)", r.topic)
	case topicRouteFromMessage:
		return "fcm-topic(from-message)"
	default:
		return "fcm-topic(none)"
	}
}

type storedTopicRoute struct {
	Kind  string `json:"kind"`
	Topic string `json:"topic,omitempty"`
}

// MarshalJSON encodes r for queued Laravel notifications.
func (r TopicRoute) MarshalJSON() ([]byte, error) {
	switch r.kind {
	case topicRouteNamed:
		return json.Marshal(storedTopicRoute{Kind: "named", Topic: r.topic})
	case topicRouteFromMessage:
		return json.Marshal(storedTopicRoute{Kind: "from_message"})
	default:
		return json.Marshal(storedTopicRoute{Kind: "none"})
	}
}

// UnmarshalJSON restores r from queued Laravel notification JSON.
func (r *TopicRoute) UnmarshalJSON(data []byte) error {
	var s storedTopicRoute
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	switch s.Kind {
	case "named":
		*r = Topic(s.Topic)
	case "from_message":
		*r = TopicFromMessage()
	case "", "none":
		*r = TopicRoute{}
	default:
		return fmt.Errorf("laravelfcm: unknown TopicRoute kind %q", s.Kind)
	}
	return nil
}

// TopicMessage wraps an [fcm.Message] so Laravel for Go's type-based
// notification router dispatches it to [TopicChannel] ("fcm-topic") rather than
// [Channel] ("fcm").
//
// Construct one with [ToTopic]:
//
//	return notification.Messages{
//		Channels: []any{laravelfcm.ToTopic(fcm.NewMessage().Topic("news").Notification(...))},
//	}, nil
type TopicMessage struct {
	Message fcm.Message `json:"message"`
}

// ToTopic wraps message for delivery through [TopicChannel].
func ToTopic(message fcm.Message) TopicMessage {
	return TopicMessage{Message: message}
}

// Validate checks the underlying [fcm.Message] before sending or queueing.
func (m TopicMessage) Validate() error {
	return m.Message.Validate()
}

// NotificationFailed is dispatched on the application's event dispatcher
// whenever FCM refuses a device token (one event per failed token) or fails a
// topic send.
//
// PHP equivalent: Illuminate\Notifications\Events\NotificationFailed.
//
// Laravel for Go hands a channel only the route and the message (not the
// notifiable model or notification struct), so listeners identify the device
// using [NotificationFailed.Token] and drop expired devices when
// [NotificationFailed.IsUnregisteredToken] returns true.
type NotificationFailed struct {
	// Channel is [ChannelName] ("fcm") or [TopicChannelName] ("fcm-topic").
	Channel string
	// Target is the failed device token, topic, or condition.
	Target fcm.MessageTarget
	// Report is non-nil for failures from [Channel] ("fcm").
	Report *fcm.SendReport
	// Err is non-nil for failures from [TopicChannel] ("fcm-topic").
	Err *fcm.SendError
}

// Error returns the underlying [*fcm.SendError] from either Report or Err.
func (e NotificationFailed) Error() *fcm.SendError {
	if e.Report != nil && e.Report.Error() != nil {
		return e.Report.Error()
	}
	return e.Err
}

// Token returns the device token and true when the failure was for a token.
func (e NotificationFailed) Token() (string, bool) {
	if e.Target.Kind() == fcm.TargetToken {
		return e.Target.Value(), true
	}
	return "", false
}

// Topic returns the topic name and true when the failure was for a topic.
func (e NotificationFailed) Topic() (string, bool) {
	if e.Target.Kind() == fcm.TargetTopic {
		return e.Target.Value(), true
	}
	return "", false
}

// IsInvalidToken reports whether FCM called the token invalid.
func (e NotificationFailed) IsInvalidToken() bool {
	err := e.Error()
	return err != nil && err.IsInvalidToken()
}

// IsUnknownToken reports PHP's unknown-token rule (HTTP 404 or
// SenderIdMismatch). Listeners deleting stored tokens should prefer
// [NotificationFailed.IsUnregisteredToken].
func (e NotificationFailed) IsUnknownToken() bool {
	err := e.Error()
	return err != nil && err.IsUnknownToken()
}

// IsUnregisteredToken reports whether FCM explicitly reported the device token
// as UNREGISTERED (HTTP 404 with FcmError detail UNREGISTERED). Always false
// for topic notifications.
func (e NotificationFailed) IsUnregisteredToken() bool {
	if e.Target.Kind() != fcm.TargetToken {
		return false
	}
	err := e.Error()
	return err != nil && err.IsUnregisteredToken()
}

// Channel is the Laravel for Go notification channel that delivers
// [fcm.Message] values to each [Notifiable]'s device tokens.
//
// PHP equivalent: NotificationChannels\Fcm\FcmChannel.
var Channel = notification.NewChannel[any, DeviceTokens, fcm.Message](ChannelName, routeForTokens, sendToTokens)

func routeForTokens(notifiable any) DeviceTokens {
	if n, ok := notifiable.(Notifiable); ok {
		return n.FCMTokens()
	}
	return DeviceTokens{}
}

// TopicChannel is the Laravel for Go notification channel that delivers
// [TopicMessage] values to an FCM topic.
//
// PHP equivalent: NotificationChannels\Fcm\FcmTopicChannel.
var TopicChannel = notification.NewChannel[any, TopicRoute, TopicMessage](TopicChannelName, routeForTopic, sendToTopic)

func routeForTopic(_ any) TopicRoute {
	// Regular (non-Routes) notifiables always resolve the topic from the
	// message itself, ignoring any route method on the model as PHP does.
	return TopicFromMessage()
}

func sendToTokens(ctx context.Context, route DeviceTokens, message fcm.Message) error {
	tokens := route.Slice()
	if len(tokens) == 0 {
		return nil
	}
	svc := From(ctx)
	// Chunk the raw route before filtering empty tokens, matching PHP's FcmChannel::send().
	for start := 0; start < len(tokens); start += fcm.TokensPerRequest {
		end := min(start+fcm.TokensPerRequest, len(tokens))
		report, err := svc.SendMulticast(ctx, message, tokens[start:end])
		if err != nil {
			return err
		}
		for _, failure := range report.Failures() {
			fCopy := failure
			ev := NotificationFailed{
				Channel: ChannelName,
				Target:  fCopy.Target(),
				Report:  &fCopy,
			}
			if err := event.Dispatch(ctx, ev); err != nil {
				return err
			}
		}
	}
	return nil
}

func sendToTopic(ctx context.Context, route TopicRoute, message TopicMessage) error {
	var topic string
	switch route.kind {
	case topicRouteNamed:
		topic = route.topic
	case topicRouteFromMessage:
		topic, _ = message.Message.TopicName()
	default:
		return nil
	}
	// PHP's empty($topic) is true for "" and "0", and toArray() drops "0".
	if topic == "" || topic == "0" {
		return nil
	}

	_, err := From(ctx).SendToTopic(ctx, message.Message, topic)
	if err == nil {
		return nil
	}
	var sendErr *fcm.SendError
	if errors.As(err, &sendErr) {
		ev := NotificationFailed{
			Channel: TopicChannelName,
			Target:  fcm.TopicTarget(topic),
			Err:     sendErr,
		}
		return event.Dispatch(ctx, ev)
	}
	// Non-FCM errors (missing credentials, unknown sender, invalid response) escape as in PHP.
	return err
}
