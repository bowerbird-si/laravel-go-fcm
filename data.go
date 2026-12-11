package fcm

import "strings"

// reservedDataWords are the data keys FCM reserves.
// PHP equivalent: Kreait\Firebase\Messaging\MessageData::$reservedWords.
var reservedDataWords = []string{"from", "message_type"}

// reservedDataPrefixes are the key prefixes FCM reserves.
// PHP equivalent: Kreait\Firebase\Messaging\MessageData::$reservedPrefixes.
var reservedDataPrefixes = []string{"google", "gcm"}

// validateData checks payload["data"] as PHP's MessageData::fromArray() does:
// every value must be a string, and no key may be a reserved word or start with
// a reserved prefix (case-insensitively). A JSON list is rejected with
// ErrNotAnObject; any other non-object value reads as empty data, matching PHP.
func validateData(payload *Object) (*Object, error) {
	val, ok := payload.Get("data")
	if !ok {
		return &Object{}, nil
	}
	obj, isObj := val.(*Object)
	if !isObj {
		if _, isArr := val.([]any); isArr {
			return nil, &ValidationError{Sentinel: ErrNotAnObject, Field: "data"}
		}
		return &Object{}, nil
	}
	for _, f := range obj.Fields() {
		if _, isStr := f.Value.(string); !isStr {
			return nil, &ValidationError{Sentinel: ErrNotAStringMap, Field: "data"}
		}
		lower := strings.ToLower(f.Key)
		for _, word := range reservedDataWords {
			if lower == word {
				return nil, &ValidationError{Sentinel: ErrReservedDataKey, Field: "data", Key: f.Key}
			}
		}
		for _, prefix := range reservedDataPrefixes {
			if strings.HasPrefix(lower, prefix) {
				return nil, &ValidationError{Sentinel: ErrReservedDataPrefix, Field: "data", Prefix: prefix}
			}
		}
	}
	return obj.Clone(), nil
}
