package fcm

import (
	"encoding/json"
	"slices"
)

// MessageField identifies a field of [Message] for [Message.Clear].
type MessageField uint8

const (
	// FieldName selects the message name.
	FieldName MessageField = iota + 1
	// FieldToken selects the device registration token.
	FieldToken
	// FieldTopic selects the topic name.
	FieldTopic
	// FieldCondition selects the target condition expression.
	FieldCondition
	// FieldData selects the message data map.
	FieldData
	// FieldNotification selects the display notification.
	FieldNotification
	// FieldAndroid selects the Android custom options ("android").
	FieldAndroid
	// FieldIOS selects the Apple APNs custom options ("apns").
	FieldIOS
	// FieldWebpush selects the web push custom options ("webpush").
	FieldWebpush
)

// DataEntry is one key-value pair in a message's data map, preserving insertion
// order for [Message.DataEntries].
type DataEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Message is a fluent Firebase Cloud Messaging message targeting a device
// token, topic, or condition, with optional notification, string data map, and
// platform options.
//
// PHP equivalent: NotificationChannels\Fcm\FcmMessage.
//
// Every fluent method returns a modified copy and leaves the receiver
// unchanged, so a Message can be reused safely across goroutines and targets.
type Message struct {
	name         *string
	token        *string
	topic        *string
	condition    *string
	data         []DataEntry
	customSet    bool
	custom       any
	customErr    error
	notification *Notification
	client       *string
}

// NewMessage returns an empty [Message].
//
// PHP equivalent: new FcmMessage() / FcmMessage::create().
func NewMessage() Message {
	return Message{}
}

// Name sets the message name. FCM documents name as an output-only field and
// ignores one sent in a request; use fcm_options.analytics_label for analytics.
//
// PHP equivalent: FcmMessage::name(?string $name).
func (m Message) Name(name string) Message {
	m.name = &name
	return m
}

// Token sets the target device registration token.
//
// PHP equivalent: FcmMessage::token(?string $token).
func (m Message) Token(token string) Message {
	m.token = &token
	return m
}

// Topic sets the target topic name.
//
// PHP equivalent: FcmMessage::topic(?string $topic).
func (m Message) Topic(topic string) Message {
	m.topic = &topic
	return m
}

// Condition sets the target condition expression, such as
// "'news' in topics && 'sports' in topics".
//
// PHP equivalent: FcmMessage::condition(?string $condition).
func (m Message) Condition(condition string) Message {
	m.condition = &condition
	return m
}

// Data replaces the message's data key-value map. Keys are sorted
// deterministically because Go maps have unspecified iteration order. Use
// [Message.DataEntries] or [Message.SetData] to preserve a specific key order.
//
// PHP equivalent: FcmMessage::data(?array $data), which throws on non-string
// values; in Go, the map's value type enforces strings at compile time.
func (m Message) Data(data map[string]string) Message {
	if len(data) == 0 {
		m.data = nil
		return m
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	entries := make([]DataEntry, len(keys))
	for i, k := range keys {
		entries[i] = DataEntry{Key: k, Value: data[k]}
	}
	m.data = entries
	return m
}

// DataEntries replaces the message's data with entries in the exact order
// given. A later entry with the same key replaces the earlier one in place.
//
// PHP equivalent: FcmMessage::data(?array $data).
func (m Message) DataEntries(entries ...DataEntry) Message {
	if len(entries) == 0 {
		m.data = nil
		return m
	}
	out := make([]DataEntry, 0, len(entries))
	for _, e := range entries {
		replaced := false
		for i := range out {
			if out[i].Key == e.Key {
				out[i].Value = e.Value
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, e)
		}
	}
	m.data = out
	return m
}

// SetData sets one key-value pair in the message's data, replacing an existing
// key in place or appending at the end.
func (m Message) SetData(key, value string) Message {
	entries := slices.Clone(m.data)
	for i := range entries {
		if entries[i].Key == key {
			entries[i].Value = value
			m.data = entries
			return m
		}
	}
	m.data = append(entries, DataEntry{Key: key, Value: value})
	return m
}

// Custom replaces all custom top-level options with custom, which may be an
// [*Object], map[string]any, json.RawMessage, or a JSON-marshalable struct.
// Passing a value that is not a JSON object (or an empty slice) causes
// [Message.ToObject] and [Message.Validate] to fail with [ErrNotAnObject].
//
// PHP equivalent: FcmMessage::custom(?array $custom = []).
func (m Message) Custom(custom any) Message {
	val, err := normalizeValue(custom)
	m.customSet = true
	m.custom = val
	m.customErr = err
	return m
}

// Android replaces the Android platform options under "android". Passing nil
// clears "android", matching PHP's android(null).
//
// PHP equivalent: FcmMessage::android(?array $options = []).
func (m Message) Android(options any) Message {
	return m.setOption("android", options)
}

// IOS replaces the Apple APNs options under "apns". Passing nil clears "apns",
// matching PHP's ios(null).
//
// PHP equivalent: FcmMessage::ios(?array $options = []).
func (m Message) IOS(options any) Message {
	return m.setOption("apns", options)
}

// Webpush replaces the web push options under "webpush". Passing nil clears
// "webpush". PHP has no dedicated method and passes "webpush" via custom().
func (m Message) Webpush(options any) Message {
	return m.setOption("webpush", options)
}

// Notification sets the display notification shown on the device.
//
// PHP equivalent: FcmMessage::notification(Notification $notification).
func (m Message) Notification(notification Notification) Message {
	n := notification
	m.notification = &n
	return m
}

// UsingClient selects a named FCM sender registered in the application's
// configuration instead of the default sender.
//
// PHP equivalent: FcmMessage::usingClient(Messaging $client), adapted so a
// message can be serialized into a queued job.
func (m Message) UsingClient(name string) Message {
	m.client = &name
	return m
}

// Clear empties field, matching passing null to the nullable setters in PHP
// (and providing a typed way to clear data, notification, or webpush).
func (m Message) Clear(field MessageField) Message {
	switch field {
	case FieldName:
		m.name = nil
	case FieldToken:
		m.token = nil
	case FieldTopic:
		m.topic = nil
	case FieldCondition:
		m.condition = nil
	case FieldData:
		m.data = nil
	case FieldNotification:
		m.notification = nil
	case FieldAndroid:
		return m.setOption("android", nil)
	case FieldIOS:
		return m.setOption("apns", nil)
	case FieldWebpush:
		return m.setOption("webpush", nil)
	}
	return m
}

// TopicName returns the topic set with [Message.Topic] and whether it was set.
func (m Message) TopicName() (string, bool) {
	if m.topic == nil {
		return "", false
	}
	return *m.topic, true
}

// ClientName returns the sender name set with [Message.UsingClient] and whether
// it was set.
func (m Message) ClientName() (string, bool) {
	if m.client == nil {
		return "", false
	}
	return *m.client, true
}

func (m Message) setOption(name string, options any) Message {
	optVal, optErr := normalizeValue(options)
	if optErr != nil {
		m.customErr = optErr
		return m
	}
	if !m.customSet {
		m.customSet = true
		m.custom = NewObject(Field{Key: name, Value: optVal})
		return m
	}
	if m.customErr != nil {
		return m
	}
	switch c := m.custom.(type) {
	case *Object:
		next := c.Clone()
		next.Set(name, optVal)
		m.custom = next
	case []any:
		if len(c) == 0 {
			m.custom = NewObject(Field{Key: name, Value: optVal})
		}
		// Non-empty array stays invalid; ToObject reports ErrNotAnObject("custom").
	default:
		// Non-object custom value stays invalid; ToObject reports ErrNotAnObject("custom").
	}
	return m
}

// ToObject builds the ordered JSON object matching PHP's FcmMessage::toArray():
// keys appear in the order name, data, token, topic, condition, notification,
// followed by custom options (with any custom key matching one of the six
// replacing it in place), and falsy values dropped as PHP's array_filter does.
//
// PHP equivalent: FcmMessage::toArray().
func (m Message) ToObject() (*Object, error) {
	if m.customErr != nil {
		return nil, m.customErr
	}
	var customObj *Object
	if !m.customSet {
		customObj = &Object{}
	} else {
		switch c := m.custom.(type) {
		case *Object:
			customObj = c
		case []any:
			if len(c) == 0 {
				customObj = &Object{}
			} else {
				return nil, &ValidationError{Sentinel: ErrNotAnObject, Field: "custom"}
			}
		default:
			return nil, &ValidationError{Sentinel: ErrNotAnObject, Field: "custom"}
		}
	}

	dataObj := &Object{fields: make([]Field, len(m.data))}
	for i, e := range m.data {
		dataObj.fields[i] = Field{Key: e.Key, Value: e.Value}
	}

	var notifVal any
	if m.notification != nil {
		notifVal = m.notification.ToObject()
	}

	obj := NewObject(
		Field{Key: "name", Value: optionalString(m.name)},
		Field{Key: "data", Value: dataObj},
		Field{Key: "token", Value: optionalString(m.token)},
		Field{Key: "topic", Value: optionalString(m.topic)},
		Field{Key: "condition", Value: optionalString(m.condition)},
		Field{Key: "notification", Value: notifVal},
	)
	for _, f := range customObj.Fields() {
		obj.Set(f.Key, cloneValue(f.Value))
	}
	obj.Retain(func(_ string, v any) bool {
		return !isFalsy(v)
	})
	return obj, nil
}

// ToJSON encodes [Message.ToObject] as compact JSON without HTML escaping.
//
// PHP equivalent: FcmMessage::jsonSerialize() / json_encode($message).
func (m Message) ToJSON() ([]byte, error) {
	obj, err := m.ToObject()
	if err != nil {
		return nil, err
	}
	return encodeOrderedJSON(obj)
}

// Payload builds the wire message object as FCM receives it: [Message.ToObject]
// followed by data validation and the two APNs processors from kreait/firebase-php.
//
// PHP equivalent: Kreait\Firebase\Messaging::makeMessage().
func (m Message) Payload() (*Object, error) {
	return Payload(m)
}

// Validate checks m locally before anything is queued or sent: custom must be a
// JSON object, APNs sections must be objects, and data must be a string map
// without FCM reserved keys or prefixes.
//
// Laravel for Go calls Validate automatically when building notifications for
// sending or queueing.
func (m Message) Validate() error {
	return Validate(m)
}

type storedMessage struct {
	Name         *string         `json:"name,omitempty"`
	Token        *string         `json:"token,omitempty"`
	Topic        *string         `json:"topic,omitempty"`
	Condition    *string         `json:"condition,omitempty"`
	Data         []DataEntry     `json:"data,omitempty"`
	CustomSet    bool            `json:"custom_set,omitempty"`
	Custom       json.RawMessage `json:"custom,omitempty"`
	Notification *Notification   `json:"notification,omitempty"`
	Client       *string         `json:"client,omitempty"`
}

// MarshalJSON losslessly encodes m's builder state (including UsingClient, data
// order, and custom options) so queued Laravel notifications round-trip intact.
// Use [Message.ToJSON] for the PHP FcmMessage::toArray() / jsonSerialize() JSON
// representation.
func (m Message) MarshalJSON() ([]byte, error) {
	if m.customErr != nil {
		return nil, m.customErr
	}
	s := storedMessage{
		Name:         m.name,
		Token:        m.token,
		Topic:        m.topic,
		Condition:    m.condition,
		Data:         m.data,
		CustomSet:    m.customSet,
		Notification: m.notification,
		Client:       m.client,
	}
	if m.customSet {
		raw, err := encodeOrderedJSON(m.custom)
		if err != nil {
			return nil, err
		}
		s.Custom = raw
	}
	return marshalCompactNoHTML(s)
}

// UnmarshalJSON restores a [Message] encoded by [Message.MarshalJSON].
func (m *Message) UnmarshalJSON(data []byte) error {
	var s storedMessage
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	var custom any
	if s.CustomSet {
		if len(s.Custom) == 0 {
			custom = nil
		} else {
			v, err := decodeOrderedJSON(s.Custom)
			if err != nil {
				return err
			}
			custom = v
		}
	}
	*m = Message{
		name:         s.Name,
		token:        s.Token,
		topic:        s.Topic,
		condition:    s.Condition,
		data:         s.Data,
		customSet:    s.CustomSet,
		custom:       custom,
		notification: s.Notification,
		client:       s.Client,
	}
	return nil
}
