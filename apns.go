package fcm

import "encoding/json"

// setPushType implements Kreait\Firebase\Messaging\Processor\SetApnsPushTypeIfNeeded:
// sets apns.headers.apns-push-type to "alert" for display messages or "background"
// for data-only messages when no exact "apns-push-type" header is present.
func setPushType(payload *Object) error {
	shows := notificationIsMap(payload)
	dataObj, err := validateData(payload)
	if err != nil {
		return err
	}
	hasMessageData := dataObj.Len() > 0
	apns, err := readApns(payload)
	if err != nil {
		return err
	}
	isAlert := shows || apns.isAlert()
	hasData := hasMessageData || apns.hasData()

	if !isAlert && !hasData {
		return nil
	}
	if apns.headers.Has("apns-push-type") {
		return nil
	}
	if isAlert {
		apns.headers.Set("apns-push-type", "alert")
	} else if hasData {
		apns.headers.Set("apns-push-type", "background")
	} else {
		return nil
	}
	payload.Set("apns", apns.toObject())
	return nil
}

// setContentAvailable implements Kreait\Firebase\Messaging\Processor\SetApnsContentAvailableIfNeeded:
// sets apns.payload.aps.content-available = 1 on data-only messages so iOS delivers
// them silently.
func setContentAvailable(payload *Object) error {
	apns, err := readApns(payload)
	if err != nil {
		return err
	}
	if notificationIsMap(payload) || apns.isAlert() {
		return nil
	}
	dataObj, err := validateData(payload)
	if err != nil {
		return err
	}
	if dataObj.Len() == 0 && !apns.hasData() {
		return nil
	}

	var aps *Object
	if rawAps, ok := apns.payload.Get("aps"); !ok || rawAps == nil {
		aps = &Object{}
	} else {
		switch rawAps.(type) {
		case *Object, []any:
			aps = asOrderedMap(rawAps)
		default:
			return &ValidationError{Sentinel: ErrNotAnObject, Field: "apns.payload.aps"}
		}
	}
	aps.Set("content-available", json.Number("1"))
	apns.payload.Set("aps", aps)
	payload.Set("apns", apns.toObject())
	return nil
}

func notificationIsMap(payload *Object) bool {
	val, ok := payload.Get("notification")
	if !ok {
		return false
	}
	_, isObj := val.(*Object)
	return isObj
}

// apnsConfig mirrors Kreait\Firebase\Messaging\ApnsConfig.
type apnsConfig struct {
	headers           *Object
	payload           *Object
	fcmOptions        *Object
	hasLiveActivity   bool
	liveActivityToken any
}

func readApns(payload *Object) (apnsConfig, error) {
	empty := apnsConfig{
		headers:    &Object{},
		payload:    &Object{},
		fcmOptions: &Object{},
	}
	raw, ok := payload.Get("apns")
	if !ok {
		return empty, nil
	}
	apnsObj, isObj := raw.(*Object)
	if !isObj {
		// Non-object values (including lists) read as empty config in PHP.
		return empty, nil
	}
	headers, err := apnsSection(apnsObj, "headers", "apns.headers")
	if err != nil {
		return apnsConfig{}, err
	}
	apnsPayload, err := apnsSection(apnsObj, "payload", "apns.payload")
	if err != nil {
		return apnsConfig{}, err
	}
	fcmOptions, err := apnsSection(apnsObj, "fcm_options", "apns.fcm_options")
	if err != nil {
		return apnsConfig{}, err
	}
	cfg := apnsConfig{
		headers:    headers,
		payload:    apnsPayload,
		fcmOptions: fcmOptions,
	}
	if tok, exists := apnsObj.Get("live_activity_token"); exists && tok != nil {
		cfg.hasLiveActivity = true
		cfg.liveActivityToken = cloneValue(tok)
	}
	return cfg, nil
}

func (a apnsConfig) isAlert() bool {
	rawAps, ok := a.payload.Get("aps")
	if !ok {
		return false
	}
	apsObj, isObj := rawAps.(*Object)
	if !isObj {
		return false
	}
	for _, name := range []string{"alert", "badge", "sound"} {
		if v, exists := apsObj.Get(name); exists && v != nil {
			return true
		}
	}
	return false
}

func (a apnsConfig) hasData() bool {
	for _, f := range a.payload.Fields() {
		if f.Key != "aps" {
			return true
		}
	}
	return false
}

func (a apnsConfig) toObject() *Object {
	encodeSection := func(o *Object) any {
		kept := &Object{}
		for _, f := range o.Fields() {
			if !isEmptyArray(f.Value) {
				kept.Set(f.Key, cloneValue(f.Value))
			}
		}
		return phpEncode(kept)
	}
	out := NewObject(
		Field{Key: "headers", Value: encodeSection(a.headers)},
		Field{Key: "payload", Value: encodeSection(a.payload)},
		Field{Key: "fcm_options", Value: encodeSection(a.fcmOptions)},
	)
	if a.hasLiveActivity {
		out.Set("live_activity_token", cloneValue(a.liveActivityToken))
	}
	out.Retain(func(_ string, v any) bool {
		return !isEmptyArray(v)
	})
	return out
}

func apnsSection(apns *Object, name, path string) (*Object, error) {
	raw, ok := apns.Get(name)
	if !ok || raw == nil {
		return &Object{}, nil
	}
	switch raw.(type) {
	case *Object, []any:
		return asOrderedMap(raw), nil
	default:
		return nil, &ValidationError{Sentinel: ErrNotAnObject, Field: path}
	}
}
