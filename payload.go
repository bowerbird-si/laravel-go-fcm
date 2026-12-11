package fcm

// Validate checks message locally before anything is queued or sent: custom
// must be a JSON object, APNs sections must be objects, and data must be a
// string map with no reserved FCM keys or prefixes.
func Validate(message Message) error {
	_, err := Payload(message)
	return err
}

// Payload prepares message as FCM receives it under the top-level "message"
// key: [Message.ToObject] followed by data validation and the two APNs
// processors (SetApnsPushTypeIfNeeded and SetApnsContentAvailableIfNeeded).
//
// PHP equivalent: Kreait\Firebase\Messaging::makeMessage().
func Payload(message Message) (*Object, error) {
	obj, err := message.ToObject()
	if err != nil {
		return nil, err
	}
	if err := runProcessors(obj); err != nil {
		return nil, err
	}
	return obj, nil
}

// ToToken returns a copy of message with any existing targets (condition,
// token, topic, fid) removed, token appended as the sole target, and the APNs
// processors applied. It is what multicast sends for each device token.
//
// PHP equivalent: Messaging::withChangedTarget() followed by makeMessage().
func ToToken(message *Object, token string) (*Object, error) {
	out := withTokenTarget(message, token)
	if err := runProcessors(out); err != nil {
		return nil, err
	}
	return out, nil
}

// ToTopic returns a copy of message with topic as its only target: token,
// condition, and fid are removed and any existing topic is replaced in place
// (or appended if absent). This guarantees a topic channel send cannot be
// redirected to another target named in message options.
func ToTopic(message *Object, topic string) *Object {
	out := message.Clone()
	out.Delete("token")
	out.Delete("condition")
	out.Delete("fid")
	out.Set("topic", topic)
	return out
}

// TargetOf extracts the target of a prepared message payload in PHP's
// precedence order: condition, then token, then topic, else [TargetUnknown].
//
// PHP equivalent: Kreait\Firebase\Messaging::getTarget().
func TargetOf(payload *Object) MessageTarget {
	if payload == nil {
		return NewMessageTarget(TargetUnknown, "unknown")
	}
	check := func(name string, kind TargetKind) (MessageTarget, bool) {
		val, ok := payload.Get(name)
		if !ok {
			return MessageTarget{}, false
		}
		text, isStr := val.(string)
		if !isStr || text == "" {
			return MessageTarget{}, false
		}
		return NewMessageTarget(kind, text), true
	}
	if t, ok := check("condition", TargetCondition); ok {
		return t
	}
	if t, ok := check("token", TargetToken); ok {
		return t
	}
	if t, ok := check("topic", TargetTopic); ok {
		return t
	}
	return NewMessageTarget(TargetUnknown, "unknown")
}

func runProcessors(payload *Object) error {
	if err := setPushType(payload); err != nil {
		return err
	}
	return setContentAvailable(payload)
}

func withTokenTarget(message *Object, token string) *Object {
	out := &Object{}
	if message != nil {
		for _, f := range message.Fields() {
			switch f.Key {
			case "condition", "token", "topic", "fid":
				continue
			default:
				out.Set(f.Key, cloneValue(f.Value))
			}
		}
	}
	out.Set("token", token)
	return out
}
