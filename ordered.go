package fcm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
)

// Field is a single key-value entry in an ordered JSON [Object].
type Field struct {
	Key   string
	Value any
}

// Object is an ordered JSON object that preserves key insertion order during
// encoding, matching PHP's associative array order for FCM payloads.
type Object struct {
	fields []Field
}

// NewObject creates an [Object] from fields in order. A later field with the
// same key replaces the earlier value in place, preserving its position.
func NewObject(fields ...Field) *Object {
	o := &Object{}
	for _, f := range fields {
		o.Set(f.Key, f.Value)
	}
	return o
}

// Clone returns a deep copy of o.
func (o *Object) Clone() *Object {
	if o == nil {
		return &Object{}
	}
	out := &Object{fields: make([]Field, len(o.fields))}
	for i, f := range o.fields {
		out.fields[i] = Field{Key: f.Key, Value: cloneValue(f.Value)}
	}
	return out
}

// Len returns the number of fields in o.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.fields)
}

// Fields returns a shallow copy of the fields in insertion order.
func (o *Object) Fields() []Field {
	if o == nil {
		return nil
	}
	return slices.Clone(o.fields)
}

// Get returns the value stored under key and whether it was present.
func (o *Object) Get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	for _, f := range o.fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// Has reports whether key is present in o.
func (o *Object) Has(key string) bool {
	_, ok := o.Get(key)
	return ok
}

// Set sets key to value, replacing an existing entry in place or appending at
// the end.
func (o *Object) Set(key string, value any) *Object {
	for i := range o.fields {
		if o.fields[i].Key == key {
			o.fields[i].Value = value
			return o
		}
	}
	o.fields = append(o.fields, Field{Key: key, Value: value})
	return o
}

// Delete removes key from o while keeping the relative order of remaining keys.
func (o *Object) Delete(key string) *Object {
	if o == nil {
		return nil
	}
	for i := range o.fields {
		if o.fields[i].Key == key {
			o.fields = append(o.fields[:i], o.fields[i+1:]...)
			return o
		}
	}
	return o
}

// Retain keeps only fields for which keep returns true, preserving order.
func (o *Object) Retain(keep func(key string, value any) bool) {
	if o == nil {
		return
	}
	n := 0
	for _, f := range o.fields {
		if keep(f.Key, f.Value) {
			o.fields[n] = f
			n++
		}
	}
	o.fields = o.fields[:n]
}

// MarshalJSON encodes o as a JSON object with keys in insertion order and
// without HTML escaping (matching PHP's JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE).
func (o *Object) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	if err := writeObject(&buf, o); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UnmarshalJSON decodes a JSON object into o while preserving key order and
// exact numeric representations.
func (o *Object) UnmarshalJSON(data []byte) error {
	val, err := decodeOrderedJSON(data)
	if err != nil {
		return err
	}
	obj, ok := val.(*Object)
	if !ok {
		return errors.New("fcm: expected JSON object")
	}
	o.fields = obj.fields
	return nil
}

// ToMap converts o into a plain Go map[string]any recursively.
func (o *Object) ToMap() map[string]any {
	if o == nil {
		return map[string]any{}
	}
	m := make(map[string]any, len(o.fields))
	for _, f := range o.fields {
		m[f.Key] = plainValue(f.Value)
	}
	return m
}

func plainValue(v any) any {
	switch x := v.(type) {
	case *Object:
		return x.ToMap()
	case Object:
		return x.ToMap()
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = plainValue(item)
		}
		return out
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	default:
		return v
	}
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case *Object:
		return x.Clone()
	case Object:
		return x.Clone()
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return v
	}
}

// normalizeValue converts arbitrary Go values (Object, map, slice, struct,
// json.RawMessage, primitives) into our canonical ordered value tree:
// nil, bool, json.Number, string, []any, or *Object.
func normalizeValue(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case bool, string:
		return x, nil
	case json.Number:
		if !isValidJSONNumber(x.String()) {
			return nil, ErrNotWritable
		}
		return x, nil
	case *Object:
		if x == nil {
			return nil, nil
		}
		out := &Object{fields: make([]Field, len(x.fields))}
		for i, f := range x.fields {
			nv, err := normalizeValue(f.Value)
			if err != nil {
				return nil, err
			}
			out.fields[i] = Field{Key: f.Key, Value: nv}
		}
		return out, nil
	case Object:
		return normalizeValue(&x)
	case []Field:
		obj := NewObject(x...)
		return normalizeValue(obj)
	case json.RawMessage:
		if len(bytes.TrimSpace(x)) == 0 {
			return nil, nil
		}
		return decodeOrderedJSON(x)
	case map[string]any:
		if x == nil {
			return nil, nil
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		obj := &Object{fields: make([]Field, len(keys))}
		for i, k := range keys {
			nv, err := normalizeValue(x[k])
			if err != nil {
				return nil, err
			}
			obj.fields[i] = Field{Key: k, Value: nv}
		}
		return obj, nil
	case map[string]string:
		if x == nil {
			return nil, nil
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		obj := &Object{fields: make([]Field, len(keys))}
		for i, k := range keys {
			obj.fields[i] = Field{Key: k, Value: x[k]}
		}
		return obj, nil
	case []any:
		if x == nil {
			return nil, nil
		}
		out := make([]any, len(x))
		for i, item := range x {
			nv, err := normalizeValue(item)
			if err != nil {
				return nil, err
			}
			out[i] = nv
		}
		return out, nil
	case int:
		return json.Number(strconv.Itoa(x)), nil
	case int8:
		return json.Number(strconv.FormatInt(int64(x), 10)), nil
	case int16:
		return json.Number(strconv.FormatInt(int64(x), 10)), nil
	case int32:
		return json.Number(strconv.FormatInt(int64(x), 10)), nil
	case int64:
		return json.Number(strconv.FormatInt(x, 10)), nil
	case uint:
		return json.Number(strconv.FormatUint(uint64(x), 10)), nil
	case uint8:
		return json.Number(strconv.FormatUint(uint64(x), 10)), nil
	case uint16:
		return json.Number(strconv.FormatUint(uint64(x), 10)), nil
	case uint32:
		return json.Number(strconv.FormatUint(uint64(x), 10)), nil
	case uint64:
		return json.Number(strconv.FormatUint(x, 10)), nil
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, ErrNotWritable
		}
		return json.Number(strconv.FormatFloat(f, 'g', -1, 32)), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, ErrNotWritable
		}
		return json.Number(strconv.FormatFloat(x, 'g', -1, 64)), nil
	default:
		// Guard against nil pointers or nil slices/maps of typed kinds.
		rv := reflect.ValueOf(v)
		if (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Map || rv.Kind() == reflect.Slice) && rv.IsNil() {
			return nil, nil
		}
		raw, err := marshalCompactNoHTML(v)
		if err != nil {
			return nil, ErrNotWritable
		}
		return decodeOrderedJSON(raw)
	}
}

func marshalCompactNoHTML(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// decodeOrderedJSON decodes a single JSON value from data, preserving object
// key order and exact numbers as json.Number.
func decodeOrderedJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	val, err := decodeTokenValue(dec)
	if err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("fcm: trailing tokens after JSON value")
	}
	return val, nil
}

func decodeTokenValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeFromToken(dec, tok)
}

func decodeFromToken(dec *json.Decoder, tok json.Token) (any, error) {
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := &Object{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("fcm: expected string key, got %T", keyTok)
				}
				val, err := decodeTokenValue(dec)
				if err != nil {
					return nil, err
				}
				obj.Set(key, val)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endTok != json.Delim('}') {
				return nil, errors.New("fcm: expected closing brace")
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				val, err := decodeTokenValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endTok != json.Delim(']') {
				return nil, errors.New("fcm: expected closing bracket")
			}
			return arr, nil
		default:
			return nil, fmt.Errorf("fcm: unexpected delimiter %q", t)
		}
	case nil, bool, string, json.Number:
		return t, nil
	default:
		return nil, fmt.Errorf("fcm: unexpected JSON token %T", tok)
	}
}

// encodeOrderedJSON writes a canonical ordered value tree as compact JSON
// without HTML escaping.
func encodeOrderedJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeValue(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case string:
		raw, err := marshalCompactNoHTML(x)
		if err != nil {
			return ErrNotWritable
		}
		buf.Write(raw)
		return nil
	case json.Number:
		s := x.String()
		if !isValidJSONNumber(s) {
			return ErrNotWritable
		}
		buf.WriteString(s)
		return nil
	case *Object:
		return writeObject(buf, x)
	case Object:
		return writeObject(buf, &x)
	case []any:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeValue(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		nv, err := normalizeValue(v)
		if err != nil {
			return err
		}
		return writeValue(buf, nv)
	}
}

func writeObject(buf *bytes.Buffer, o *Object) error {
	buf.WriteByte('{')
	if o != nil {
		for i, f := range o.fields {
			if i > 0 {
				buf.WriteByte(',')
			}
			rawKey, err := marshalCompactNoHTML(f.Key)
			if err != nil {
				return ErrNotWritable
			}
			buf.Write(rawKey)
			buf.WriteByte(':')
			if err := writeValue(buf, f.Value); err != nil {
				return err
			}
		}
	}
	buf.WriteByte('}')
	return nil
}

// isFalsy reports whether PHP's array_filter() drops v:
// null, false, 0, 0.0, -0.0, "", "0", empty list, or empty object.
func isFalsy(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i == 0
		}
		if f, err := x.Float64(); err == nil {
			return f == 0
		}
		return false
	case string:
		return x == "" || x == "0"
	case []any:
		return len(x) == 0
	case *Object:
		return x == nil || len(x.fields) == 0
	case Object:
		return len(x.fields) == 0
	default:
		return false
	}
}

// isEmptyArray reports whether ApnsConfig::toArray() drops v: null, empty
// slice, or empty object.
func isEmptyArray(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case []any:
		return len(x) == 0
	case *Object:
		return x == nil || len(x.fields) == 0
	case Object:
		return len(x.fields) == 0
	default:
		return false
	}
}

// asOrderedMap converts a JSON object or array into an *Object, using "0",
// "1", ... keys for arrays as PHP arrays do.
func asOrderedMap(v any) *Object {
	switch x := v.(type) {
	case *Object:
		return x.Clone()
	case Object:
		return x.Clone()
	case []any:
		out := &Object{fields: make([]Field, len(x))}
		for i, item := range x {
			out.fields[i] = Field{Key: strconv.Itoa(i), Value: cloneValue(item)}
		}
		return out
	default:
		return &Object{}
	}
}

// phpEncode mimics PHP's json_encode for an associative array: when keys are
// exactly "0" .. "n-1" in order (including empty), it encodes as a JSON list;
// otherwise it encodes as a JSON object.
func phpEncode(o *Object) any {
	if o == nil || len(o.fields) == 0 {
		return []any{}
	}
	isSequential := true
	for i, f := range o.fields {
		if f.Key != strconv.Itoa(i) {
			isSequential = false
			break
		}
	}
	if isSequential {
		arr := make([]any, len(o.fields))
		for i, f := range o.fields {
			arr[i] = f.Value
		}
		return arr
	}
	return o
}

// isValidJSONNumber reports whether s is a single RFC 8259 JSON number literal
// with no leading/trailing whitespace or injected JSON syntax.
func isValidJSONNumber(s string) bool {
	if len(s) == 0 {
		return false
	}
	i := 0
	if s[i] == '-' {
		i++
		if i >= len(s) {
			return false
		}
	}
	if s[i] == '0' {
		i++
	} else if s[i] >= '1' && s[i] <= '9' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i >= len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if i >= len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	return i == len(s)
}
