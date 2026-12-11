package fcm_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-fcm"
)

const (
	frozenUnix = 1767225600 // 2026-01-01T00:00:00Z
	tokenURL   = "https://oauth2.googleapis.com/token"
)

func frozenClock() time.Time {
	return time.Unix(frozenUnix, 0).UTC()
}

func syntheticServiceAccount(t testing.TB) *fcm.ServiceAccount {
	t.Helper()
	rawAcct, err := os.ReadFile(filepath.Join("testdata", "service-account.json"))
	if err != nil {
		t.Fatalf("read service-account.json: %v", err)
	}
	rawKey, err := os.ReadFile(filepath.Join("testdata", "synthetic-rsa-key.pem"))
	if err != nil {
		t.Fatalf("read synthetic-rsa-key.pem: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(rawAcct, &fields); err != nil {
		t.Fatalf("unmarshal service-account.json: %v", err)
	}
	fields["private_key"] = strings.TrimSpace(string(rawKey))
	joined, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal joined service account: %v", err)
	}
	acct, err := fcm.ParseServiceAccount(joined)
	if err != nil {
		t.Fatalf("ParseServiceAccount: %v", err)
	}
	return acct
}

type fixtureCase struct {
	ID  string
	In  any
	Out *fcm.Object
}

func loadFixtureGroup(t testing.TB, filename string) []fixtureCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "conformance", filename))
	if err != nil {
		t.Fatalf("read fixture %s: %v", filename, err)
	}
	doc := decodeOrderedForTest(t, raw)
	docObj, ok := doc.(*fcm.Object)
	if !ok {
		t.Fatalf("%s: root is not JSON object", filename)
	}
	rawCases, ok := docObj.Get("cases")
	if !ok {
		t.Fatalf("%s: missing cases", filename)
	}
	arr, ok := rawCases.([]any)
	if !ok {
		t.Fatalf("%s: cases is not array", filename)
	}
	cases := make([]fixtureCase, 0, len(arr))
	for _, item := range arr {
		obj, ok := item.(*fcm.Object)
		if !ok {
			t.Fatalf("%s: case is not object", filename)
		}
		idVal, _ := obj.Get("id")
		inVal, _ := obj.Get("in")
		outVal, _ := obj.Get("out")
		outObj, _ := outVal.(*fcm.Object)
		cases = append(cases, fixtureCase{
			ID:  idVal.(string),
			In:  inVal,
			Out: outObj,
		})
	}
	return cases
}

func loadDifferences(t testing.TB) *fcm.Object {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "conformance", "differences.json"))
	if err != nil {
		t.Fatalf("read differences.json: %v", err)
	}
	doc := decodeOrderedForTest(t, raw).(*fcm.Object)
	cases, _ := doc.Get("cases")
	return cases.(*fcm.Object)
}

func expectedWithDifferences(c fixtureCase, diffs *fcm.Object) *fcm.Object {
	out := c.Out.Clone()
	if rawDiff, ok := diffs.Get(c.ID); ok {
		if diffObj, ok := rawDiff.(*fcm.Object); ok {
			if rawOverride, ok := diffObj.Get("out"); ok {
				if overrideObj, ok := rawOverride.(*fcm.Object); ok {
					for _, f := range overrideObj.Fields() {
						if f.Value == nil {
							out.Delete(f.Key)
						} else {
							out.Set(f.Key, f.Value)
						}
					}
				}
			}
		}
	}
	return out
}

func decodeOrderedForTest(t testing.TB, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := decodeOrderedToken(dec)
	if err != nil {
		t.Fatalf("decode ordered JSON: %v\nraw: %s", err, string(raw))
	}
	return val
}

func decodeOrderedToken(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			obj := fcm.NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				val, err := decodeOrderedToken(dec)
				if err != nil {
					return nil, err
				}
				obj.Set(kt.(string), val)
			}
			_, err := dec.Token()
			return obj, err
		case '[':
			arr := []any{}
			for dec.More() {
				val, err := decodeOrderedToken(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
			_, err := dec.Token()
			return arr, err
		}
	}
	return tok, nil
}

// equivalentJSON compares two ordered JSON trees for fixture equivalence:
// identical keys in identical order, identical values, treating empty object
// and empty array as equal (PHP encodes both as []).
func equivalentJSON(php, port any) bool {
	isEmpty := func(v any) bool {
		switch x := v.(type) {
		case []any:
			return len(x) == 0
		case *fcm.Object:
			return x == nil || x.Len() == 0
		}
		return false
	}
	if isEmpty(php) && isEmpty(port) {
		return true
	}
	switch p := php.(type) {
	case *fcm.Object:
		q, ok := port.(*fcm.Object)
		if !ok || p.Len() != q.Len() {
			return false
		}
		pf, qf := p.Fields(), q.Fields()
		for i := range len(pf) {
			if pf[i].Key != qf[i].Key || !equivalentJSON(pf[i].Value, qf[i].Value) {
				return false
			}
		}
		return true
	case []any:
		q, ok := port.([]any)
		if !ok || len(p) != len(q) {
			return false
		}
		for i := range len(p) {
			if !equivalentJSON(p[i], q[i]) {
				return false
			}
		}
		return true
	case json.Number:
		q, ok := port.(json.Number)
		if !ok {
			return false
		}
		if p == q {
			return true
		}
		pi, perr := p.Int64()
		qi, qerr := q.Int64()
		if perr == nil && qerr == nil {
			return pi == qi
		}
		pf, perr := p.Float64()
		qf, qerr := q.Float64()
		return perr == nil && qerr == nil && pf == qf
	default:
		return php == port
	}
}

func assertOrderedJSONEqual(t testing.TB, id, what, phpRaw, portRaw string) {
	t.Helper()
	phpVal := decodeOrderedForTest(t, []byte(phpRaw))
	portVal := decodeOrderedForTest(t, []byte(portRaw))
	if !equivalentJSON(phpVal, portVal) {
		t.Errorf("%s: %s differs\nPHP:  %s\nport: %s", id, what, phpRaw, portRaw)
	}
}

// buildFixtureMessage replays a fixture's create + calls against fcm.Message.
// Returns (msg, true) when Go can construct the message, or (zero, false) when
// PHP throws before having a message on input Go's type system rejects.
func buildFixtureMessage(t testing.TB, spec any) (fcm.Message, bool) {
	t.Helper()
	msg := fcm.NewMessage()
	obj, ok := spec.(*fcm.Object)
	if !ok {
		return msg, true
	}
	if rawCreate, ok := obj.Get("create"); ok {
		if createObj, ok := rawCreate.(*fcm.Object); ok {
			for _, f := range createObj.Fields() {
				var okApply bool
				msg, okApply = applyMessageCall(t, msg, f.Key, f.Value)
				if !okApply {
					return fcm.Message{}, false
				}
			}
		}
	}
	if rawCalls, ok := obj.Get("calls"); ok {
		if calls, ok := rawCalls.([]any); ok {
			for _, rawCall := range calls {
				call := rawCall.([]any)
				method := call[0].(string)
				arg := call[1]
				var okApply bool
				msg, okApply = applyMessageCall(t, msg, method, arg)
				if !okApply {
					return fcm.Message{}, false
				}
			}
		}
	}
	return msg, true
}

func applyMessageCall(t testing.TB, msg fcm.Message, method string, val any) (fcm.Message, bool) {
	t.Helper()
	if val == nil {
		switch method {
		case "custom":
			return msg.Custom(nil), true
		case "name":
			return msg.Clear(fcm.FieldName), true
		case "token":
			return msg.Clear(fcm.FieldToken), true
		case "topic":
			return msg.Clear(fcm.FieldTopic), true
		case "condition":
			return msg.Clear(fcm.FieldCondition), true
		case "android":
			return msg.Clear(fcm.FieldAndroid), true
		case "ios":
			return msg.Clear(fcm.FieldIOS), true
		case "data", "notification":
			return fcm.Message{}, false
		default:
			t.Fatalf("unexpected null setter %q", method)
		}
	}
	switch method {
	case "name":
		s, ok := val.(string)
		if !ok {
			return fcm.Message{}, false
		}
		return msg.Name(s), true
	case "token":
		s, ok := val.(string)
		if !ok {
			return fcm.Message{}, false
		}
		return msg.Token(s), true
	case "topic":
		s, ok := val.(string)
		if !ok {
			return fcm.Message{}, false
		}
		return msg.Topic(s), true
	case "condition":
		s, ok := val.(string)
		if !ok {
			return fcm.Message{}, false
		}
		return msg.Condition(s), true
	case "data":
		entries, ok := parseDataPairs(val)
		if !ok {
			return fcm.Message{}, false
		}
		return msg.DataEntries(entries...), true
	case "custom":
		if hasBinaryHex(val) {
			return fcm.Message{}, false
		}
		return msg.Custom(val), true
	case "android":
		if hasBinaryHex(val) {
			return fcm.Message{}, false
		}
		return msg.Android(val), true
	case "ios":
		if hasBinaryHex(val) {
			return fcm.Message{}, false
		}
		return msg.IOS(val), true
	case "notification":
		obj, ok := val.(*fcm.Object)
		if !ok {
			return fcm.Message{}, false
		}
		inner, ok := obj.Get("$notification")
		if !ok {
			return fcm.Message{}, false
		}
		notif, ok := buildFixtureNotification(t, inner)
		if !ok {
			return fcm.Message{}, false
		}
		return msg.Notification(notif), true
	default:
		t.Fatalf("unexpected message method %q", method)
		return fcm.Message{}, false
	}
}

func hasBinaryHex(val any) bool {
	obj, ok := val.(*fcm.Object)
	if !ok {
		return false
	}
	return obj.Has("$binary_hex")
}

func parseDataPairs(val any) ([]fcm.DataEntry, bool) {
	switch v := val.(type) {
	case *fcm.Object:
		entries := make([]fcm.DataEntry, 0, v.Len())
		for _, f := range v.Fields() {
			s, ok := f.Value.(string)
			if !ok {
				return nil, false
			}
			entries = append(entries, fcm.DataEntry{Key: f.Key, Value: s})
		}
		return entries, true
	case []any:
		entries := make([]fcm.DataEntry, 0, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			entries = append(entries, fcm.DataEntry{Key: strconv.Itoa(i), Value: s})
		}
		return entries, true
	default:
		return nil, false
	}
}

func buildFixtureNotification(t testing.TB, args any) (fcm.Notification, bool) {
	t.Helper()
	n := fcm.NewNotification()
	obj, ok := args.(*fcm.Object)
	if !ok {
		return n, true
	}
	for _, f := range obj.Fields() {
		if f.Value == nil {
			continue
		}
		s, ok := f.Value.(string)
		if !ok {
			return fcm.Notification{}, false
		}
		switch f.Key {
		case "title":
			n = n.Title(s)
		case "body":
			n = n.Body(s)
		case "image":
			n = n.Image(s)
		default:
			t.Fatalf("unexpected notification arg %q", f.Key)
		}
	}
	return n, true
}

func applyNotificationField(t testing.TB, n fcm.Notification, name string, val any) fcm.Notification {
	t.Helper()
	if val == nil {
		switch name {
		case "title":
			return n.Clear(fcm.NotificationFieldTitle)
		case "body":
			return n.Clear(fcm.NotificationFieldBody)
		case "image":
			return n.Clear(fcm.NotificationFieldImage)
		default:
			t.Fatalf("unexpected notification field %q", name)
		}
	}
	s := val.(string)
	switch name {
	case "title":
		return n.Title(s)
	case "body":
		return n.Body(s)
	case "image":
		return n.Image(s)
	default:
		t.Fatalf("unexpected notification field %q", name)
		return n
	}
}

func parseTokensSpec(t testing.TB, spec any) []string {
	t.Helper()
	switch v := spec.(type) {
	case []any:
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = item.(string)
		}
		return out
	case *fcm.Object:
		rawCount, ok := v.Get("$tokens")
		if !ok {
			t.Fatalf("unexpected tokens object: %v", v)
		}
		n, err := rawCount.(json.Number).Int64()
		if err != nil {
			t.Fatalf("parse $tokens count: %v", err)
		}
		out := make([]string, n)
		for i := range int(n) {
			out[i] = fmt.Sprintf("token-%04d", i+1)
		}
		return out
	default:
		t.Fatalf("unexpected tokens spec %T", spec)
		return nil
	}
}

type scriptedStep struct {
	status  int
	headers http.Header
	body    string
	netErr  string
}

type recordedRequest struct {
	method  string
	url     string
	headers http.Header
	body    []byte
}

type scriptTransport struct {
	mu         sync.Mutex
	requests   []recordedRequest
	replies    []scriptedStep
	byToken    map[string][]scriptedStep
	tokenReply *scriptedStep
	delay      time.Duration
	inFlight   atomic.Int64
	busiest    atomic.Int64
}

func newScriptTransport(replies ...scriptedStep) *scriptTransport {
	return &scriptTransport{replies: replies}
}

func (s *scriptTransport) bindTokenReplies(tokens []string, steps []scriptedStep) {
	if len(steps) <= 1 {
		return
	}
	s.byToken = make(map[string][]scriptedStep)
	idx := 0
	for _, tok := range tokens {
		if tok == "" {
			continue
		}
		stepIdx := min(idx, len(steps)-1)
		s.byToken[tok] = append(s.byToken[tok], steps[stepIdx])
		idx++
	}
}

func requestMessageToken(body []byte) string {
	var env struct {
		Message struct {
			Token string `json:"token"`
		} `json:"message"`
	}
	_ = json.Unmarshal(body, &env)
	return env.Message.Token
}

func defaultTokenStep() scriptedStep {
	return scriptedStep{
		status: 200,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
		},
		body: `{"access_token":"synthetic-access-token","scope":"` + fcm.FCMScope + `","token_type":"Bearer","expires_in":3600}`,
	}
}

func acceptedStep() scriptedStep {
	return scriptedStep{
		status: 200,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
		},
		body: `{"name":"projects/conformance-synthetic-project/messages/1234567890"}`,
	}
}

func parseScriptedStep(step any) scriptedStep {
	obj := step.(*fcm.Object)
	if rawErr, ok := obj.Get("network_error"); ok && rawErr != nil {
		return scriptedStep{netErr: rawErr.(string)}
	}
	if rawErr, ok := obj.Get("request_error"); ok && rawErr != nil {
		return scriptedStep{netErr: rawErr.(string)}
	}
	statusNum, _ := obj.Get("status")
	status, _ := statusNum.(json.Number).Int64()
	body := ""
	if rawBody, ok := obj.Get("body"); ok && rawBody != nil {
		body = rawBody.(string)
	}
	hdrs := make(http.Header)
	if rawHdrs, ok := obj.Get("headers"); ok {
		if hObj, ok := rawHdrs.(*fcm.Object); ok {
			for _, f := range hObj.Fields() {
				hdrs.Set(f.Key, f.Value.(string))
			}
		}
	}
	return scriptedStep{
		status:  int(status),
		headers: hdrs,
		body:    body,
	}
}

func (s *scriptTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cur := s.inFlight.Add(1)
	for {
		old := s.busiest.Load()
		if cur <= old || s.busiest.CompareAndSwap(old, cur) {
			break
		}
	}
	defer s.inFlight.Add(-1)

	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	s.requests = append(s.requests, recordedRequest{
		method:  req.Method,
		url:     req.URL.String(),
		headers: req.Header.Clone(),
		body:    bodyBytes,
	})
	var step scriptedStep
	if strings.HasPrefix(req.URL.String(), tokenURL) {
		if s.tokenReply != nil {
			step = *s.tokenReply
		} else {
			step = defaultTokenStep()
		}
	} else if len(s.byToken) > 0 {
		tok := requestMessageToken(bodyBytes)
		if q := s.byToken[tok]; len(q) > 0 {
			step = q[0]
			s.byToken[tok] = q[1:]
		} else if len(s.replies) > 0 {
			step = s.replies[len(s.replies)-1]
		} else {
			step = acceptedStep()
		}
	} else {
		if len(s.replies) > 1 {
			step = s.replies[0]
			s.replies = s.replies[1:]
		} else if len(s.replies) == 1 {
			step = s.replies[0]
		} else {
			step = acceptedStep()
		}
	}
	delay := s.delay
	s.mu.Unlock()

	if delay > 0 {
		time.Sleep(delay)
	}
	if step.netErr != "" {
		return nil, errors.New(step.netErr)
	}
	hdrs := step.headers.Clone()
	if hdrs == nil {
		hdrs = make(http.Header)
	}
	return &http.Response{
		StatusCode: step.status,
		Header:     hdrs,
		Body:       io.NopCloser(strings.NewReader(step.body)),
		Request:    req,
	}, nil
}

func (s *scriptTransport) fcmRequests() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []recordedRequest
	for _, r := range s.requests {
		if !strings.HasPrefix(r.url, tokenURL) {
			out = append(out, r)
		}
	}
	return out
}

func (s *scriptTransport) tokenRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.requests {
		if strings.HasPrefix(r.url, tokenURL) {
			n++
		}
	}
	return n
}

func (s *scriptTransport) client(t testing.TB) *fcm.Client {
	t.Helper()
	c, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithTokenEndpoint(tokenURL),
		fcm.WithClock(frozenClock),
		fcm.WithHTTPClient(&http.Client{Transport: s}),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestConformanceMessages(t *testing.T) {
	t.Parallel()
	diffs := loadDifferences(t)
	cases := loadFixtureGroup(t, "message.json")
	if len(cases) != 44 {
		t.Fatalf("want 44 message cases, got %d", len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			exp := expectedWithDifferences(c, diffs)
			msg, ok := buildFixtureMessage(t, c.In)
			throws, hasThrows := exp.Get("throws")
			switch {
			case !ok && hasThrows:
				// PHP threw before a message existed on input Go's types reject.
			case !ok && !hasThrows:
				t.Fatalf("%s: PHP wrote a message the port could not build", c.ID)
			case ok && hasThrows:
				if _, err := msg.ToJSON(); err == nil {
					t.Fatalf("%s: PHP throws %v, port wrote a message", c.ID, throws)
				}
			default:
				written, err := msg.ToJSON()
				if err != nil {
					t.Fatalf("%s: ToJSON failed: %v", c.ID, err)
				}
				expToArray, _ := exp.Get("to_array")
				assertOrderedJSONEqual(t, c.ID, "toArray()", expToArray.(string), string(written))
				// Verify PHP's json_encode matched to_array.
				origToArray, _ := c.Out.Get("to_array")
				origJSONEnc, _ := c.Out.Get("json_encode")
				if origToArray != origJSONEnc {
					t.Fatalf("%s: fixture to_array != json_encode", c.ID)
				}
			}
		})
	}
}

func TestConformanceNotifications(t *testing.T) {
	t.Parallel()
	cases := loadFixtureGroup(t, "notification.json")
	if len(cases) != 13 {
		t.Fatalf("want 13 notification cases, got %d", len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			n := fcm.NewNotification()
			if inObj, ok := c.In.(*fcm.Object); ok {
				if rawCreate, ok := inObj.Get("create"); ok {
					if createObj, ok := rawCreate.(*fcm.Object); ok {
						for _, f := range createObj.Fields() {
							n = applyNotificationField(t, n, f.Key, f.Value)
						}
					}
				}
				if rawCalls, ok := inObj.Get("calls"); ok {
					if calls, ok := rawCalls.([]any); ok {
						for _, rawCall := range calls {
							call := rawCall.([]any)
							n = applyNotificationField(t, n, call[0].(string), call[1])
						}
					}
				}
			}
			written, err := n.ToJSON()
			if err != nil {
				t.Fatalf("%s: ToJSON: %v", c.ID, err)
			}
			expToArray, _ := c.Out.Get("to_array")
			assertOrderedJSONEqual(t, c.ID, "toArray()", expToArray.(string), string(written))
		})
	}
}

func TestConformanceWire(t *testing.T) {
	t.Parallel()
	diffs := loadDifferences(t)
	cases := loadFixtureGroup(t, "wire.json")
	if len(cases) != 50 {
		t.Fatalf("want 50 wire cases, got %d", len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			exp := expectedWithDifferences(c, diffs)
			script := newScriptTransport(acceptedStep())
			client := script.client(t)

			inObj := c.In.(*fcm.Object)
			opVal, _ := inObj.Get("op")
			op := opVal.(string)
			rawMsg, _ := inObj.Get("message")
			msg, okMsg := buildFixtureMessage(t, rawMsg)

			var outcome any
			var err error
			switch op {
			case "send":
				if okMsg {
					outcome, err = client.Send(context.Background(), msg)
				}
			case "validate":
				if !okMsg {
					t.Fatalf("%s: validate case has unbuildable message", c.ID)
				}
				outcome, err = client.Validate(context.Background(), msg)
			case "send_multicast":
				if okMsg {
					rawTokens, _ := inObj.Get("tokens")
					var rep fcm.MulticastSendReport
					rep, err = client.SendMulticast(context.Background(), msg, parseTokensSpec(t, rawTokens))
					if err == nil {
						outcome = summarizeMulticast(t, rep)
					}
				}
			default:
				t.Fatalf("%s: unknown op %q", c.ID, op)
			}

			if rawThrows, hasThrows := exp.Get("throws"); hasThrows {
				if err != nil {
					if !matchesPHPThrow(rawThrows.(*fcm.Object), err) {
						t.Errorf("%s: PHP threw %v, port failed with %v", c.ID, rawThrows, err)
					}
				} else if okMsg {
					t.Errorf("%s: PHP threw %v, port succeeded", c.ID, rawThrows)
				}
			} else {
				if err != nil {
					t.Fatalf("%s: port failed: %v", c.ID, err)
				}
				expResult, _ := exp.Get("result")
				gotRaw, _ := json.Marshal(outcome)
				gotOrdered := decodeOrderedForTest(t, gotRaw)
				if !equivalentJSON(expResult, gotOrdered) {
					expBytes, _ := json.Marshal(expResult)
					t.Errorf("%s: result differs\nPHP:  %s\nport: %s", c.ID, string(expBytes), string(gotRaw))
				}
			}

			assertWireRequests(t, c.ID, exp, script)
		})
	}
}

func TestConformanceErrors(t *testing.T) {
	t.Parallel()
	diffs := loadDifferences(t)
	cases := loadFixtureGroup(t, "errors.json")
	replayed := 0
	for _, c := range cases {
		inObj := c.In.(*fcm.Object)
		opVal, _ := inObj.Get("op")
		op := opVal.(string)
		if op != "send" && op != "send_multicast" {
			continue
		}
		replayed++
		t.Run(c.ID, func(t *testing.T) {
			exp := expectedWithDifferences(c, diffs)
			var steps []scriptedStep
			if rawReplies, ok := inObj.Get("replies"); ok {
				for _, item := range rawReplies.([]any) {
					steps = append(steps, parseScriptedStep(item))
				}
			} else {
				rawReply, _ := inObj.Get("reply")
				steps = []scriptedStep{parseScriptedStep(rawReply)}
			}
			script := newScriptTransport(steps...)
			client := script.client(t)

			rawMsg, _ := inObj.Get("message")
			msg, okMsg := buildFixtureMessage(t, rawMsg)
			if !okMsg {
				t.Fatalf("%s: unbuildable message", c.ID)
			}

			var outcome *fcm.Object
			var err error
			if op == "send" {
				var res map[string]any
				res, err = client.Send(context.Background(), msg)
				if err == nil {
					rawRes, _ := json.Marshal(res)
					outcome = decodeOrderedForTest(t, rawRes).(*fcm.Object)
				}
			} else {
				rawTokens, _ := inObj.Get("tokens")
				toks := parseTokensSpec(t, rawTokens)
				script.bindTokenReplies(toks, steps)
				var rep fcm.MulticastSendReport
				rep, err = client.SendMulticast(context.Background(), msg, toks)
				if err == nil {
					outcome = fcm.NewObject(fcm.Field{Key: "report", Value: summarizeMulticast(t, rep)})
				}
			}

			if rawThrows, hasThrows := exp.Get("throws"); hasThrows {
				if err == nil {
					t.Fatalf("%s: expected error matching PHP throws, got nil", c.ID)
				}
				throwsObj := rawThrows.(*fcm.Object)
				classVal, _ := throwsObj.Get("class")
				classStr, _ := classVal.(string)

				hasRequestErr := false
				if rawReply, ok := inObj.Get("reply"); ok {
					if rObj, ok := rawReply.(*fcm.Object); ok {
						if re, ok := rObj.Get("request_error"); ok && re != nil {
							hasRequestErr = true
						}
					}
				}

				if hasRequestErr {
					var se *fcm.SendError
					msgVal, _ := throwsObj.Get("message")
					wantMsg := "Unable to connect to the API: " + msgVal.(string)
					if !errors.As(err, &se) || se.Kind() != fcm.KindAPIConnectionFailed || se.Message() != wantMsg {
						t.Errorf("%s: got %v, want ApiConnectionFailed(%q)", c.ID, err, wantMsg)
					}
				} else if strings.HasPrefix(classStr, `Kreait\Firebase\Exception\Messaging\`) {
					var se *fcm.SendError
					if !errors.As(err, &se) {
						t.Fatalf("%s: PHP threw %s, port failed with %T: %v", c.ID, classStr, err, err)
					}
					gotSummary := summarizeSendError(t, se)
					if !equivalentJSON(throwsObj, gotSummary) {
						tb, _ := json.Marshal(throwsObj)
						gb, _ := json.Marshal(gotSummary)
						t.Errorf("%s: SendError differs\nPHP:  %s\nport: %s", c.ID, string(tb), string(gb))
					}
				} else {
					var se *fcm.SendError
					if errors.As(err, &se) {
						t.Errorf("%s: expected non-SendError (ResponseError), got SendError: %v", c.ID, se)
					}
				}
			} else {
				if err != nil {
					t.Fatalf("%s: port failed: %v", c.ID, err)
				}
				expOutcome, _ := exp.Get("outcome")
				if !equivalentJSON(expOutcome, outcome) {
					eb, _ := json.Marshal(expOutcome)
					gb, _ := json.Marshal(outcome)
					t.Errorf("%s: outcome differs\nPHP:  %s\nport: %s", c.ID, string(eb), string(gb))
				}
			}

			expReqCount := mustInt(t, exp, "requests")
			if got := len(script.fcmRequests()); got != expReqCount {
				t.Errorf("%s: FCM requests = %d, want %d", c.ID, got, expReqCount)
			}
			expTokCount := mustInt(t, exp, "token_requests")
			if got := script.tokenRequests(); got != expTokCount {
				t.Errorf("%s: token requests = %d, want %d", c.ID, got, expTokCount)
			}
		})
	}
	if replayed != 35 {
		t.Fatalf("want 35 core error cases, got %d", replayed)
	}
}

func TestConformanceToken(t *testing.T) {
	t.Parallel()
	cases := loadFixtureGroup(t, "token.json")
	if len(cases) != 4 {
		t.Fatalf("want 4 token cases, got %d", len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			script := newScriptTransport()
			if inObj, ok := c.In.(*fcm.Object); ok {
				if rawReply, ok := inObj.Get("reply"); ok {
					step := parseScriptedStep(rawReply)
					script.tokenReply = &step
				}
			}
			client := script.client(t)
			tok, err := client.AccessToken(context.Background())

			script.mu.Lock()
			reqs := append([]recordedRequest(nil), script.requests...)
			script.mu.Unlock()
			if len(reqs) == 0 {
				t.Fatalf("%s: no token request recorded", c.ID)
			}
			req := reqs[0]

			switch c.ID {
			case "token:request":
				if err != nil {
					t.Fatalf("AccessToken: %v", err)
				}
				if tok != "synthetic-access-token" {
					t.Fatalf("token = %q, want synthetic-access-token", tok)
				}
				vals, err := url.ParseQuery(string(req.body))
				if err != nil {
					t.Fatalf("ParseQuery: %v", err)
				}
				expReq := mustObj(t, c.Out, "request")
				expGrant, _ := expReq.Get("grant_type")
				expAssert, _ := expReq.Get("assertion")
				if got := vals.Get("grant_type"); got != expGrant.(string) {
					t.Errorf("grant_type = %q, want %q", got, expGrant)
				}
				if got := vals.Get("assertion"); got != expAssert.(string) {
					t.Errorf("assertion mismatch:\ngot:  %s\nwant: %s", got, expAssert)
				}
			case "token:request-with-the-sdk-scopes":
				vals, err := url.ParseQuery(string(req.body))
				if err != nil {
					t.Fatalf("ParseQuery: %v", err)
				}
				if got := vals.Get("grant_type"); got != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
					t.Errorf("grant_type = %q", got)
				}
				expReq := mustObj(t, c.Out, "request")
				expAssert, _ := expReq.Get("assertion")
				sdkClaims := decodeJWTClaims(t, expAssert.(string))
				portClaims := decodeJWTClaims(t, vals.Get("assertion"))
				sdkScope, _ := sdkClaims.Get("scope")
				if !strings.Contains(sdkScope.(string), fcm.FCMScope) {
					t.Errorf("SDK scopes %q missing FCM scope", sdkScope)
				}
				portScope, _ := portClaims.Get("scope")
				if portScope != fcm.FCMScope {
					t.Errorf("port scope = %q, want %q", portScope, fcm.FCMScope)
				}
				sdkClaims.Delete("scope")
				portClaims.Delete("scope")
				if !equivalentJSON(sdkClaims, portClaims) {
					t.Errorf("non-scope claims differ: sdk=%v port=%v", sdkClaims, portClaims)
				}
			case "token:error-reply":
				var te *fcm.TokenRequestError
				if !errors.As(err, &te) {
					t.Fatalf("expected *TokenRequestError, got %T: %v", err, err)
				}
				if te.Status != 400 || te.Code != "invalid_grant" || te.Description != "Invalid JWT Signature." {
					t.Errorf("got %+v", te)
				}
			case "token:empty-reply":
				var re *fcm.ResponseError
				if !errors.As(err, &re) || re.Peer != "the token endpoint" {
					t.Fatalf("expected *ResponseError for token endpoint, got %T: %v", err, err)
				}
			default:
				t.Fatalf("unhandled token case %q", c.ID)
			}

			if req.url != tokenURL {
				t.Errorf("url = %q, want %q", req.url, tokenURL)
			}
			if got := req.headers.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := req.headers.Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q", got)
			}
		})
	}
}

func TestConformanceManifestCounts(t *testing.T) {
	t.Parallel()
	rawManifest, err := os.ReadFile(filepath.Join("testdata", "conformance", "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	manifest := decodeOrderedForTest(t, rawManifest).(*fcm.Object)
	groupsObj := mustObj(t, manifest, "groups")

	allFiles := []string{
		"message.json",
		"notification.json",
		"channel.json",
		"topic-channel.json",
		"wire.json",
		"errors.json",
		"token.json",
	}
	seen := make(map[string]bool)
	total := 0
	for _, name := range allFiles {
		cases := loadFixtureGroup(t, name)
		want := mustInt(t, groupsObj, name)
		if len(cases) != want {
			t.Errorf("%s: got %d cases, manifest says %d", name, len(cases), want)
		}
		for _, c := range cases {
			if seen[c.ID] {
				t.Errorf("duplicate case id %q", c.ID)
			}
			seen[c.ID] = true
		}
		total += len(cases)
	}
	wantTotal := mustInt(t, manifest, "cases")
	if total != wantTotal || total != 194 {
		t.Fatalf("total cases = %d, manifest = %d", total, wantTotal)
	}

	diffs := loadDifferences(t)
	for _, f := range diffs.Fields() {
		if !seen[f.Key] {
			t.Errorf("differences.json references unknown case %q", f.Key)
		}
	}
}

func matchesPHPThrow(throws *fcm.Object, err error) bool {
	classVal, _ := throws.Get("class")
	classStr := classVal.(string)
	if idx := strings.LastIndex(classStr, `\`); idx >= 0 {
		classStr = classStr[idx+1:]
	}
	msgVal, _ := throws.Get("message")
	msgStr, _ := msgVal.(string)
	const reserved = " and can not be used as a key in FCM data payloads"

	switch {
	case errors.Is(err, fcm.ErrMissingTarget):
		return classStr == "InvalidArgument" && msgStr == "The given message is missing a target"
	case errors.Is(err, fcm.ErrNoRegistrationTokens):
		return classStr == "InvalidArgument" && msgStr == "No registration tokens provided"
	case errors.Is(err, fcm.ErrReservedDataKey):
		var ve *fcm.ValidationError
		return errors.As(err, &ve) && classStr == "InvalidArgumentException" &&
			msgStr == fmt.Sprintf("'%s' is a reserved word%s", ve.Key, reserved)
	case errors.Is(err, fcm.ErrReservedDataPrefix):
		var ve *fcm.ValidationError
		return errors.As(err, &ve) && classStr == "InvalidArgumentException" &&
			msgStr == fmt.Sprintf("'%s' is a reserved prefix%s", ve.Prefix, reserved)
	case errors.Is(err, fcm.ErrNotAnObject), errors.Is(err, fcm.ErrNotAStringMap):
		return classStr == "TypeError"
	default:
		return false
	}
}

func assertWireRequests(t testing.TB, id string, exp *fcm.Object, script *scriptTransport) {
	t.Helper()
	made := script.fcmRequests()
	rawExpReqs, _ := exp.Get("requests")
	expReqs := rawExpReqs.([]any)
	if len(made) != len(expReqs) {
		t.Fatalf("%s: requests count = %d, want %d", id, len(made), len(expReqs))
	}
	// Multicast batches run concurrently; align recorded requests by target token
	// while verifying exact multiplicity and every header/body field.
	used := make([]bool, len(made))
	ordered := make([]recordedRequest, len(expReqs))
	for i, rawExp := range expReqs {
		eObj := rawExp.(*fcm.Object)
		wantBody, _ := eObj.Get("body")
		wantTok := requestMessageToken([]byte(wantBody.(string)))
		found := -1
		for j, m := range made {
			if used[j] {
				continue
			}
			if wantTok == "" || requestMessageToken(m.body) == wantTok {
				found = j
				break
			}
		}
		if found < 0 {
			t.Fatalf("%s: no recorded request matched req[%d] token %q", id, i, wantTok)
		}
		used[found] = true
		ordered[i] = made[found]
	}
	for i, m := range ordered {
		eObj := expReqs[i].(*fcm.Object)
		wantURL, _ := eObj.Get("url")
		if m.url != wantURL.(string) {
			t.Errorf("%s: req[%d] url = %q, want %q", id, i, m.url, wantURL)
		}
		rawHdrs, _ := eObj.Get("headers")
		for _, hf := range rawHdrs.(*fcm.Object).Fields() {
			if strings.EqualFold(hf.Key, "content-length") {
				continue
			}
			gotVal := m.headers.Get(hf.Key)
			if gotVal != hf.Value.(string) {
				t.Errorf("%s: req[%d] header %q = %q, want %q", id, i, hf.Key, gotVal, hf.Value)
			}
		}
		wantBody, _ := eObj.Get("body")
		assertOrderedJSONEqual(t, id, fmt.Sprintf("req[%d].body", i), wantBody.(string), string(m.body))
	}
	wantTokReqs := mustInt(t, exp, "token_requests")
	if got := script.tokenRequests(); got != wantTokReqs {
		t.Errorf("%s: token_requests = %d, want %d", id, got, wantTokReqs)
	}
}

func summarizeMulticast(t testing.TB, rep fcm.MulticastSendReport) *fcm.Object {
	t.Helper()
	var firstSuccess any
	failed := []any{}
	for idx, item := range rep.Items() {
		if item.IsFailure() {
			failed = append(failed, summarizeSendReport(t, idx, item))
		} else if firstSuccess == nil {
			firstSuccess = summarizeSendReport(t, idx, item)
		}
	}
	return fcm.NewObject(
		fcm.Field{Key: "count", Value: json.Number(strconv.Itoa(rep.Count()))},
		fcm.Field{Key: "successes", Value: json.Number(strconv.Itoa(len(rep.Successes())))},
		fcm.Field{Key: "failures", Value: json.Number(strconv.Itoa(len(rep.Failures())))},
		fcm.Field{Key: "has_failures", Value: rep.HasFailures()},
		fcm.Field{Key: "first_success", Value: firstSuccess},
		fcm.Field{Key: "failed", Value: failed},
		fcm.Field{Key: "valid_tokens", Value: summarizeTokenList(rep.ValidTokens())},
		fcm.Field{Key: "unknown_tokens", Value: summarizeTokenList(rep.UnknownTokens())},
		fcm.Field{Key: "invalid_tokens", Value: summarizeTokenList(rep.InvalidTokens())},
	)
}

func summarizeSendReport(t testing.TB, idx int, item fcm.SendReport) *fcm.Object {
	t.Helper()
	var resVal any
	if raw := item.ResultJSON(); len(raw) > 0 {
		resVal = decodeOrderedForTest(t, raw)
	}
	var errVal any
	if item.Error() != nil {
		errVal = summarizeSendError(t, item.Error())
	}
	return fcm.NewObject(
		fcm.Field{Key: "index", Value: json.Number(strconv.Itoa(idx))},
		fcm.Field{Key: "target", Value: fcm.NewObject(
			fcm.Field{Key: "type", Value: string(item.Target().Kind())},
			fcm.Field{Key: "value", Value: item.Target().Value()},
		)},
		fcm.Field{Key: "success", Value: item.IsSuccess()},
		fcm.Field{Key: "result", Value: resVal},
		fcm.Field{Key: "error", Value: errVal},
		fcm.Field{Key: "target_was_invalid", Value: item.TargetWasInvalid()},
		fcm.Field{Key: "message_was_invalid", Value: item.MessageWasInvalid()},
		fcm.Field{Key: "sent_to_unknown_token", Value: item.WasSentToUnknownToken()},
	)
}

func summarizeSendError(t testing.TB, se *fcm.SendError) *fcm.Object {
	t.Helper()
	var retryVal any
	if d, ok := se.RetryAfter(); ok {
		retryVal = json.Number(strconv.FormatInt(int64(d/time.Second), 10))
	}
	errsOrdered := decodeOrderedForTest(t, se.ErrorsJSON())
	return fcm.NewObject(
		fcm.Field{Key: "class", Value: `Kreait\Firebase\Exception\Messaging\` + string(se.Kind())},
		fcm.Field{Key: "message", Value: se.Message()},
		fcm.Field{Key: "errors", Value: errsOrdered},
		fcm.Field{Key: "retry_after_seconds", Value: retryVal},
	)
}

func summarizeTokenList(tokens []string) any {
	if len(tokens) <= 10 {
		arr := make([]any, len(tokens))
		for i, tok := range tokens {
			arr[i] = tok
		}
		return arr
	}
	return fcm.NewObject(
		fcm.Field{Key: "count", Value: json.Number(strconv.Itoa(len(tokens)))},
		fcm.Field{Key: "first", Value: tokens[0]},
		fcm.Field{Key: "last", Value: tokens[len(tokens)-1]},
	)
}

func decodeJWTClaims(t testing.TB, jwt string) *fcm.Object {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("invalid JWT: %q", jwt)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("base64url decode JWT claims: %v", err)
	}
	return decodeOrderedForTest(t, raw).(*fcm.Object)
}

func mustObj(t testing.TB, obj *fcm.Object, key string) *fcm.Object {
	t.Helper()
	v, ok := obj.Get(key)
	if !ok {
		t.Fatalf("missing key %q", key)
	}
	return v.(*fcm.Object)
}

func mustInt(t testing.TB, obj *fcm.Object, key string) int {
	t.Helper()
	v, ok := obj.Get(key)
	if !ok {
		t.Fatalf("missing key %q", key)
	}
	n, err := v.(json.Number).Int64()
	if err != nil {
		t.Fatalf("key %q not int: %v", key, err)
	}
	return int(n)
}
