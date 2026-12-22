package laravelfcm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/notification"

	"github.com/bowerbird-si/laravel-go-fcm"
	"github.com/bowerbird-si/laravel-go-fcm/laravelfcm"
)

type fixtureCase struct {
	ID  string
	In  *fcm.Object
	Out *fcm.Object
}

func loadConformanceGroup(t testing.TB, filename string) []fixtureCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "conformance", filename))
	if err != nil {
		t.Fatalf("read fixture %s: %v", filename, err)
	}
	doc := decodeOrdered(t, raw).(*fcm.Object)
	rawCases, _ := doc.Get("cases")
	arr := rawCases.([]any)
	out := make([]fixtureCase, 0, len(arr))
	for _, item := range arr {
		obj := item.(*fcm.Object)
		idVal, _ := obj.Get("id")
		inVal, _ := obj.Get("in")
		outVal, _ := obj.Get("out")
		inObj, _ := inVal.(*fcm.Object)
		outObj, _ := outVal.(*fcm.Object)
		out = append(out, fixtureCase{ID: idVal.(string), In: inObj, Out: outObj})
	}
	return out
}

func decodeOrdered(t testing.TB, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := decodeToken(dec)
	if err != nil {
		t.Fatalf("decode JSON: %v\nraw: %s", err, string(raw))
	}
	return val
}

func decodeToken(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); ok {
		switch d {
		case '{':
			obj := fcm.NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := decodeToken(dec)
				if err != nil {
					return nil, err
				}
				obj.Set(kt.(string), v)
			}
			_, err := dec.Token()
			return obj, err
		case '[':
			arr := []any{}
			for dec.More() {
				v, err := decodeToken(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			_, err := dec.Token()
			return arr, err
		}
	}
	return tok, nil
}

func equivalentJSON(a, b any) bool {
	isEmpty := func(v any) bool {
		switch x := v.(type) {
		case []any:
			return len(x) == 0
		case *fcm.Object:
			return x == nil || x.Len() == 0
		}
		return false
	}
	if isEmpty(a) && isEmpty(b) {
		return true
	}
	switch x := a.(type) {
	case *fcm.Object:
		y, ok := b.(*fcm.Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		xf, yf := x.Fields(), y.Fields()
		for i := range len(xf) {
			if xf[i].Key != yf[i].Key || !equivalentJSON(xf[i].Value, yf[i].Value) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range len(x) {
			if !equivalentJSON(x[i], y[i]) {
				return false
			}
		}
		return true
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		if x == y {
			return true
		}
		xi, xe := x.Int64()
		yi, ye := y.Int64()
		if xe == nil && ye == nil {
			return xi == yi
		}
		xf, xe := x.Float64()
		yf, ye := y.Float64()
		return xe == nil && ye == nil && xf == yf
	default:
		return a == b
	}
}

func credentialsFileForProject(t testing.TB, projectID string) string {
	t.Helper()
	rawAcct, err := os.ReadFile(filepath.Join("..", "testdata", "service-account.json"))
	if err != nil {
		t.Fatalf("read service-account.json: %v", err)
	}
	rawKey, err := os.ReadFile(filepath.Join("..", "testdata", "synthetic-rsa-key.pem"))
	if err != nil {
		t.Fatalf("read synthetic-rsa-key.pem: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(rawAcct, &fields); err != nil {
		t.Fatal(err)
	}
	fields["project_id"] = projectID
	fields["private_key"] = strings.TrimSpace(string(rawKey))
	joined, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), projectID+".json")
	if err := os.WriteFile(p, joined, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type mockStep struct {
	status  int
	headers http.Header
	body    string
	drop    bool
}

type recordedHTTP struct {
	path string
	body []byte
}

func (r recordedHTTP) project() string {
	// /v1/projects/<project>/messages:send
	const prefix = "/v1/projects/"
	if !strings.HasPrefix(r.path, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(r.path, prefix)
	proj, _, _ := strings.Cut(rest, "/")
	return proj
}

type mockFCMServer struct {
	srv         *httptest.Server
	mu          sync.Mutex
	fcmReqs     []recordedHTTP
	tokenReqs   int
	defaultStep mockStep
	byTarget    map[string]mockStep
}

func startMockFCMServer(t testing.TB, defaultStep mockStep) *mockFCMServer {
	t.Helper()
	m := &mockFCMServer{
		defaultStep: defaultStep,
		byTarget:    make(map[string]mockStep),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			m.mu.Lock()
			m.tokenReqs++
			m.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"synthetic-access-token","token_type":"Bearer","expires_in":3600}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.fcmReqs = append(m.fcmReqs, recordedHTTP{path: r.URL.Path, body: body})
		step := m.defaultStep
		var env struct {
			Message struct {
				Token string `json:"token"`
				Topic string `json:"topic"`
			} `json:"message"`
		}
		_ = json.Unmarshal(body, &env)
		if s, ok := m.byTarget[env.Message.Token]; ok && env.Message.Token != "" {
			step = s
		} else if s, ok := m.byTarget[env.Message.Topic]; ok && env.Message.Topic != "" {
			step = s
		}
		m.mu.Unlock()

		if step.drop {
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
			panic(http.ErrAbortHandler)
		}
		for k, vals := range step.headers {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(step.status)
		_, _ = w.Write([]byte(step.body))
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockFCMServer) answerFor(target string, step mockStep) {
	m.mu.Lock()
	m.byTarget[target] = step
	m.mu.Unlock()
}

func (m *mockFCMServer) fcmRequests() []recordedHTTP {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.fcmReqs)
}

func (m *mockFCMServer) tokenRequests() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tokenReqs
}

func newConformanceApp(t testing.TB, srv *mockFCMServer) *laraveltest.Client {
	t.Helper()
	defaultKey := credentialsFileForProject(t, "conformance-synthetic-project")
	customKey := credentialsFileForProject(t, "custom-synthetic-project")
	return laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
	}, laraveltest.Env(map[string]string{
		"FCM_CREDENTIALS":    defaultKey,
		"FCM_SENDERS":        "custom=" + customKey,
		"FCM_ENDPOINT":       srv.srv.URL + "/v1/",
		"FCM_TOKEN_ENDPOINT": srv.srv.URL + "/token",
	}))
}

type tokenNotifiable struct {
	tokens laravelfcm.DeviceTokens
}

func (n tokenNotifiable) FCMTokens() laravelfcm.DeviceTokens { return n.tokens }

type singleMessageNotification struct {
	msg any
}

func (n singleMessageNotification) Messages(_ context.Context, _ any) (notification.Messages, error) {
	return notification.Messages{Channels: []any{n.msg}}, nil
}

type modelWithIgnoredTopicRoute struct{}

func (modelWithIgnoredTopicRoute) RouteNotificationForFcmTopic() string {
	return "ignored-model-route"
}

func buildChannelMessage(t testing.TB, in *fcm.Object) fcm.Message {
	t.Helper()
	rawMsg, ok := in.Get("message")
	if !ok || rawMsg == nil {
		return fcm.NewMessage()
	}
	spec, ok := rawMsg.(*fcm.Object)
	if !ok {
		return fcm.NewMessage()
	}
	msg := fcm.NewMessage()
	if rawCreate, ok := spec.Get("create"); ok {
		if obj, ok := rawCreate.(*fcm.Object); ok {
			for _, f := range obj.Fields() {
				msg = applyFixtureCall(t, msg, f.Key, f.Value)
			}
		}
	}
	if rawCalls, ok := spec.Get("calls"); ok {
		if arr, ok := rawCalls.([]any); ok {
			for _, item := range arr {
				call := item.([]any)
				msg = applyFixtureCall(t, msg, call[0].(string), call[1])
			}
		}
	}
	if rawClient, ok := spec.Get("client"); ok && rawClient != nil {
		msg = msg.UsingClient(rawClient.(string))
	}
	return msg
}

func applyFixtureCall(t testing.TB, msg fcm.Message, method string, val any) fcm.Message {
	t.Helper()
	if val == nil {
		switch method {
		case "name":
			return msg.Clear(fcm.FieldName)
		case "token":
			return msg.Clear(fcm.FieldToken)
		case "topic":
			return msg.Clear(fcm.FieldTopic)
		case "condition":
			return msg.Clear(fcm.FieldCondition)
		case "android":
			return msg.Clear(fcm.FieldAndroid)
		case "ios":
			return msg.Clear(fcm.FieldIOS)
		case "custom":
			return msg.Custom(nil)
		}
	}
	switch method {
	case "name":
		return msg.Name(val.(string))
	case "token":
		return msg.Token(val.(string))
	case "topic":
		return msg.Topic(val.(string))
	case "condition":
		return msg.Condition(val.(string))
	case "data":
		obj := val.(*fcm.Object)
		entries := make([]fcm.DataEntry, 0, obj.Len())
		for _, f := range obj.Fields() {
			entries = append(entries, fcm.DataEntry{Key: f.Key, Value: f.Value.(string)})
		}
		return msg.DataEntries(entries...)
	case "custom":
		return msg.Custom(val)
	case "android":
		return msg.Android(val)
	case "ios":
		return msg.IOS(val)
	case "notification":
		inner := val.(*fcm.Object)
		nArg, _ := inner.Get("$notification")
		n := fcm.NewNotification()
		for _, f := range nArg.(*fcm.Object).Fields() {
			if f.Value == nil {
				continue
			}
			switch f.Key {
			case "title":
				n = n.Title(f.Value.(string))
			case "body":
				n = n.Body(f.Value.(string))
			case "image":
				n = n.Image(f.Value.(string))
			}
		}
		return msg.Notification(n)
	default:
		t.Fatalf("unexpected call %q", method)
		return msg
	}
}

func parseRouteTokens(t testing.TB, route any) (laravelfcm.DeviceTokens, bool) {
	t.Helper()
	if route == nil {
		return laravelfcm.DeviceTokens{}, false
	}
	switch v := route.(type) {
	case string:
		return laravelfcm.OneToken(v), true
	case []any:
		toks := make([]string, len(v))
		for i, item := range v {
			toks[i] = item.(string)
		}
		return laravelfcm.Tokens(toks...), true
	case *fcm.Object:
		rawCount, _ := v.Get("$tokens")
		n, _ := rawCount.(json.Number).Int64()
		toks := make([]string, n)
		for i := range int(n) {
			toks[i] = fmt.Sprintf("token-%04d", i+1)
		}
		return laravelfcm.Tokens(toks...), true
	default:
		t.Fatalf("unexpected route type %T", route)
		return laravelfcm.DeviceTokens{}, false
	}
}

func replyForClass(class, message string) mockStep {
	short := shortClass(class)
	var status int
	var statusName, retryAfter string
	switch short {
	case "NotFound":
		status, statusName = 404, "NOT_FOUND"
	case "InvalidMessage":
		status, statusName = 400, "INVALID_ARGUMENT"
	case "AuthenticationError":
		status, statusName = 401, "UNAUTHENTICATED"
	case "SenderIdMismatch":
		status, statusName = 403, "PERMISSION_DENIED"
	case "QuotaExceeded":
		status, statusName, retryAfter = 429, "RESOURCE_EXHAUSTED", "120"
	case "ServerError":
		status, statusName = 500, "INTERNAL"
	case "ServerUnavailable":
		status, statusName, retryAfter = 503, "UNAVAILABLE", "30"
	case "ApiConnectionFailed":
		return mockStep{drop: true}
	default:
		status, statusName = 409, "ABORTED"
	}
	errObj := map[string]any{
		"code":    status,
		"message": message,
		"status":  statusName,
	}
	if statusName == "PERMISSION_DENIED" {
		errObj["details"] = []any{
			map[string]any{
				"@type":     "type.googleapis.com/google.firebase.fcm.v1.FcmError",
				"errorCode": "SENDER_ID_MISMATCH",
			},
		}
	}
	body, _ := json.Marshal(map[string]any{"error": errObj})
	hdrs := http.Header{"Content-Type": []string{"application/json"}}
	if retryAfter != "" {
		hdrs.Set("Retry-After", retryAfter)
	}
	return mockStep{status: status, headers: hdrs, body: string(body)}
}

func shortClass(class string) string {
	if idx := strings.LastIndex(class, `\`); idx >= 0 {
		return class[idx+1:]
	}
	return class
}

func strField(obj *fcm.Object, key string) string {
	if obj == nil {
		return ""
	}
	v, ok := obj.Get(key)
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func TestConformanceChannel(t *testing.T) {
	t.Parallel()
	cases := loadConformanceGroup(t, "channel.json")
	replayed := 0
	for _, c := range cases {
		if c.Out.Has("throws") {
			continue
		}
		replayed++
		t.Run(c.ID, func(t *testing.T) {
			t.Parallel()
			srv := startMockFCMServer(t, mockStep{
				status: 200,
				body:   `{"name":"projects/conformance-synthetic-project/messages/1234567890"}`,
			})

			var failedItems []*fcm.Object
			if rawReports, ok := c.Out.Get("reports"); ok {
				if reportsArr, ok := rawReports.([]any); ok {
					for _, rItem := range reportsArr {
						rObj := rItem.(*fcm.Object)
						if rawFailed, ok := rObj.Get("failed"); ok && rawFailed != nil {
							for _, fItem := range rawFailed.([]any) {
								fObj := fItem.(*fcm.Object)
								failedItems = append(failedItems, fObj)
								tgtObj, _ := fObj.Get("target")
								errObj, _ := fObj.Get("error")
								srv.answerFor(
									strField(tgtObj.(*fcm.Object), "value"),
									replyForClass(strField(errObj.(*fcm.Object), "class"), strField(errObj.(*fcm.Object), "message")),
								)
							}
						}
					}
				}
			}

			app := newConformanceApp(t, srv)
			events := eventtest.New(app)
			msg := buildChannelMessage(t, c.In)
			rawRoute, _ := c.In.Get("route")
			tokens, hasRoute := parseRouteTokens(t, rawRoute)

			var err error
			if c.ID == "channel:send:no-route-method" {
				err = notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(struct{}{}))
			} else if hasRoute {
				err = notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(tokenNotifiable{tokens: tokens}))
			} else {
				err = notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(tokenNotifiable{tokens: laravelfcm.DeviceTokens{}}))
			}

			// Single empty string token fails with ErrNoRegistrationTokens on real pipeline.
			if s, isStr := rawRoute.(string); isStr && s == "" {
				if !errors.Is(err, fcm.ErrNoRegistrationTokens) {
					t.Fatalf("%s: got %v, want ErrNoRegistrationTokens", c.ID, err)
				}
				if len(srv.fcmRequests()) != 0 {
					t.Fatalf("%s: expected 0 requests", c.ID)
				}
				return
			}

			if err != nil {
				t.Fatalf("%s: Send failed: %v", c.ID, err)
			}

			reqs := srv.fcmRequests()
			dispatched := events.Dispatched[laravelfcm.NotificationFailed]()

			rawReturns, _ := c.Out.Get("returns")
			if rawReturns == nil {
				if len(reqs) != 0 || len(dispatched) != 0 || srv.tokenRequests() != 0 {
					t.Fatalf("%s: expected no activity, got reqs=%d events=%d tokens=%d",
						c.ID, len(reqs), len(dispatched), srv.tokenRequests())
				}
				return
			}

			rawCalls, _ := c.Out.Get("calls")
			callsObj := rawCalls.(*fcm.Object)
			for _, pair := range [][2]string{
				{"default", "conformance-synthetic-project"},
				{"custom", "custom-synthetic-project"},
			} {
				clientName, project := pair[0], pair[1]
				var mine []recordedHTTP
				for _, r := range reqs {
					if r.project() == project {
						mine = append(mine, r)
					}
				}
				var sentTokens []string
				for _, r := range mine {
					var env struct {
						Message struct {
							Token string `json:"token"`
						} `json:"message"`
					}
					_ = json.Unmarshal(r.body, &env)
					sentTokens = append(sentTokens, env.Message.Token)
				}
				slices.Sort(sentTokens)

				rawClientCalls, _ := callsObj.Get(clientName)
				expectedCount, expectedOrdered, firstTok, lastTok, firstChunkSize := extractCallTokens(rawClientCalls)
				if firstChunkSize > 0 && firstChunkSize != fcm.TokensPerRequest {
					t.Errorf("%s: chunk size = %d, want %d", c.ID, firstChunkSize, fcm.TokensPerRequest)
				}
				if expectedOrdered != nil {
					var nonEmpty []string
					for _, tok := range expectedOrdered {
						if tok != "" {
							nonEmpty = append(nonEmpty, tok)
						}
					}
					slices.Sort(nonEmpty)
					if !slices.Equal(sentTokens, nonEmpty) {
						t.Errorf("%s: %s tokens = %v, want %v", c.ID, clientName, sentTokens, nonEmpty)
					}
				} else {
					if len(sentTokens) != expectedCount {
						t.Errorf("%s: %s count = %d, want %d", c.ID, clientName, len(sentTokens), expectedCount)
					}
					if len(sentTokens) > 0 && (sentTokens[0] != firstTok || sentTokens[len(sentTokens)-1] != lastTok) {
						t.Errorf("%s: ends = (%q,%q), want (%q,%q)", c.ID, sentTokens[0], sentTokens[len(sentTokens)-1], firstTok, lastTok)
					}
				}
			}

			if len(dispatched) != len(failedItems) {
				t.Fatalf("%s: dispatched %d events, want %d", c.ID, len(dispatched), len(failedItems))
			}
			for i, phpFail := range failedItems {
				ev := dispatched[i]
				if ev.Channel != laravelfcm.ChannelName || ev.Report == nil || ev.Err != nil {
					t.Errorf("%s: event[%d] bad shape: %+v", c.ID, i, ev)
				}
				tgtObj, _ := phpFail.Get("target")
				tok, ok := ev.Token()
				if !ok || tok != strField(tgtObj.(*fcm.Object), "value") {
					t.Errorf("%s: event[%d] token = %q, want %q", c.ID, i, tok, strField(tgtObj.(*fcm.Object), "value"))
				}
				errObj, _ := phpFail.Get("error")
				eMap := errObj.(*fcm.Object)
				if string(ev.Error().Kind()) != shortClass(strField(eMap, "class")) {
					t.Errorf("%s: event[%d] kind = %s, want %s", c.ID, i, ev.Error().Kind(), shortClass(strField(eMap, "class")))
				}
				if ev.Error().Message() != strField(eMap, "message") {
					t.Errorf("%s: event[%d] message = %q, want %q", c.ID, i, ev.Error().Message(), strField(eMap, "message"))
				}
				wantUnknown, _ := phpFail.Get("sent_to_unknown_token")
				if ev.IsUnknownToken() != (wantUnknown == true) {
					t.Errorf("%s: event[%d] IsUnknownToken = %v, want %v", c.ID, i, ev.IsUnknownToken(), wantUnknown)
				}
				wantInvalid, _ := phpFail.Get("target_was_invalid")
				if ev.Report.TargetWasInvalid() != (wantInvalid == true) {
					t.Errorf("%s: event[%d] TargetWasInvalid = %v, want %v", c.ID, i, ev.Report.TargetWasInvalid(), wantInvalid)
				}
			}
		})
	}
	if replayed != 14 {
		t.Fatalf("want 14 channel cases replayed, got %d", replayed)
	}
}

func extractCallTokens(rawClientCalls any) (count int, ordered []string, first, last string, firstChunkSize int) {
	arr, ok := rawClientCalls.([]any)
	if !ok {
		return 0, []string{}, "", "", 0
	}
	ordered = []string{}
	for idx, rawCall := range arr {
		callObj := rawCall.(*fcm.Object)
		rawToks, _ := callObj.Get("tokens")
		switch tv := rawToks.(type) {
		case []any:
			if idx == 0 && len(arr) > 1 {
				firstChunkSize = len(tv)
			}
			count += len(tv)
			for _, item := range tv {
				s := item.(string)
				if ordered != nil {
					ordered = append(ordered, s)
				}
				if first == "" {
					first = s
				}
				last = s
			}
		case *fcm.Object:
			cNum, _ := tv.Get("count")
			n, _ := cNum.(json.Number).Int64()
			if idx == 0 && len(arr) > 1 {
				firstChunkSize = int(n)
			}
			count += int(n)
			ordered = nil
			if first == "" {
				first = strField(tv, "first")
			}
			last = strField(tv, "last")
		}
	}
	return count, ordered, first, last, firstChunkSize
}

func TestConformanceTopicChannel(t *testing.T) {
	t.Parallel()
	cases := loadConformanceGroup(t, "topic-channel.json")
	replayed := 0
	for _, c := range cases {
		clientName := "default"
		if rawMsg, ok := c.In.Get("message"); ok {
			if mObj, ok := rawMsg.(*fcm.Object); ok && strField(mObj, "client") == "custom" {
				clientName = "custom"
			}
		}
		// Skip double-thrown uncaught exceptions and InvalidArgument (covered by wire.json & errors.json).
		if c.Out.Has("throws") {
			continue
		}
		var step mockStep = mockStep{
			status: 200,
			body:   `{"name":"projects/conformance-synthetic-project/messages/1"}`,
		}
		skip := false
		if rawClients, ok := c.In.Get("clients"); ok {
			if cObj, ok := rawClients.(*fcm.Object); ok {
				if rawEntry, ok := cObj.Get(clientName); ok {
					if eObj, ok := rawEntry.(*fcm.Object); ok {
						if rawSends, ok := eObj.Get("send"); ok {
							if sends, ok := rawSends.([]any); ok && len(sends) > 0 {
								s0 := sends[0].(*fcm.Object)
								if rawTh, ok := s0.Get("throws"); ok && rawTh != nil {
									thObj := rawTh.(*fcm.Object)
									if strField(thObj, "class") == "InvalidArgument" {
										skip = true
									} else {
										step = replyForClass(strField(thObj, "class"), strField(thObj, "message"))
									}
								} else if rawRet, ok := s0.Get("returns"); ok && rawRet != nil {
									b, _ := json.Marshal(rawRet)
									step = mockStep{status: 200, body: string(b)}
								}
							}
						}
					}
				}
			}
		}
		if skip {
			continue
		}
		replayed++
		t.Run(c.ID, func(t *testing.T) {
			t.Parallel()
			srv := startMockFCMServer(t, step)
			app := newConformanceApp(t, srv)
			events := eventtest.New(app)

			msg := buildChannelMessage(t, c.In)
			notif := singleMessageNotification{msg: laravelfcm.ToTopic(msg)}

			var err error
			if strField(c.In, "notifiable") == "anonymous" {
				routes := notification.Routes{}
				if rawRoute, ok := c.In.Get("route"); ok && rawRoute != nil {
					routes[laravelfcm.TopicChannelName] = laravelfcm.Topic(rawRoute.(string))
				}
				err = notification.Send(app.Context(), notif, any(routes))
			} else {
				err = notification.Send(app.Context(), notif, any(modelWithIgnoredTopicRoute{}))
			}
			if err != nil {
				t.Fatalf("%s: Send failed: %v", c.ID, err)
			}

			reqs := srv.fcmRequests()
			dispatched := events.Dispatched[laravelfcm.NotificationFailed]()

			rawReturns, _ := c.Out.Get("returns")
			rawEvents, _ := c.Out.Get("events")
			expEvents, _ := rawEvents.([]any)
			if rawReturns == nil && len(expEvents) == 0 {
				if len(reqs) != 0 || len(dispatched) != 0 {
					t.Fatalf("%s: expected no activity, got reqs=%d events=%d", c.ID, len(reqs), len(dispatched))
				}
				return
			}

			if len(reqs) != 1 {
				t.Fatalf("%s: expected 1 request, got %d", c.ID, len(reqs))
			}
			wantProj := "conformance-synthetic-project"
			if clientName == "custom" {
				wantProj = "custom-synthetic-project"
			}
			if reqs[0].project() != wantProj {
				t.Errorf("%s: project = %q, want %q", c.ID, reqs[0].project(), wantProj)
			}
			var wire struct {
				Message struct {
					Topic string `json:"topic"`
				} `json:"message"`
			}
			_ = json.Unmarshal(reqs[0].body, &wire)
			callsObj, _ := c.Out.Get("calls")
			clientCalls, _ := callsObj.(*fcm.Object).Get(clientName)
			call0 := clientCalls.([]any)[0].(*fcm.Object)
			callMsg, _ := call0.Get("message")
			wantTopic := strField(callMsg.(*fcm.Object), "topic")
			if wire.Message.Topic != wantTopic {
				t.Errorf("%s: wire topic = %q, want %q", c.ID, wire.Message.Topic, wantTopic)
			}

			if len(dispatched) != len(expEvents) {
				t.Fatalf("%s: events = %d, want %d", c.ID, len(dispatched), len(expEvents))
			}
			for i, rawEv := range expEvents {
				ev := dispatched[i]
				if ev.Channel != laravelfcm.TopicChannelName || ev.Report != nil || ev.Err == nil {
					t.Errorf("%s: event[%d] bad shape: %+v", c.ID, i, ev)
				}
				phpEv := rawEv.(*fcm.Object)
				phpEx, _ := phpEv.Get("exception")
				exObj := phpEx.(*fcm.Object)
				if string(ev.Err.Kind()) != shortClass(strField(exObj, "class")) {
					t.Errorf("%s: kind = %s, want %s", c.ID, ev.Err.Kind(), shortClass(strField(exObj, "class")))
				}
				if ev.Err.Kind() == fcm.KindAPIConnectionFailed {
					if !strings.HasPrefix(ev.Err.Message(), "Unable to connect to the API: ") {
						t.Errorf("%s: conn msg = %q", c.ID, ev.Err.Message())
					}
				} else if ev.Err.Message() != strField(exObj, "message") {
					t.Errorf("%s: msg = %q, want %q", c.ID, ev.Err.Message(), strField(exObj, "message"))
				}
				wantRetry, _ := exObj.Get("retry_after_seconds")
				gotDur, hasDur := ev.Err.RetryAfter()
				if wantRetry == nil && hasDur {
					t.Errorf("%s: unexpected RetryAfter %v", c.ID, gotDur)
				} else if wantRetry != nil {
					wn, _ := wantRetry.(json.Number).Int64()
					if !hasDur || int64(gotDur/1e9) != wn {
						t.Errorf("%s: RetryAfter = (%v,%v), want %ds", c.ID, gotDur, hasDur, wn)
					}
				}
			}
		})
	}
	if replayed != 21 {
		t.Fatalf("want 21 topic-channel cases replayed, got %d", replayed)
	}
}

func TestConformanceChannelFailures(t *testing.T) {
	t.Parallel()
	cases := loadConformanceGroup(t, "errors.json")
	replayed := 0
	for _, c := range cases {
		op := strField(c.In, "op")
		if op != "channel" && op != "topic_channel" {
			continue
		}
		replayed++
		t.Run(c.ID, func(t *testing.T) {
			t.Parallel()
			var steps []mockStep
			if rawReplies, ok := c.In.Get("replies"); ok && rawReplies != nil {
				for _, item := range rawReplies.([]any) {
					steps = append(steps, parseErrorStep(item.(*fcm.Object)))
				}
			} else if rawReply, ok := c.In.Get("reply"); ok && rawReply != nil {
				steps = []mockStep{parseErrorStep(rawReply.(*fcm.Object))}
			} else {
				steps = []mockStep{{status: 200, body: `{"name":"projects/conformance-synthetic-project/messages/1"}`}}
			}

			srv := startMockFCMServer(t, steps[0])
			rawRoute, _ := c.In.Get("route")
			if op == "channel" && len(steps) > 1 {
				toks, _ := parseRouteTokens(t, rawRoute)
				for i, tok := range toks.Slice() {
					if i < len(steps) {
						srv.answerFor(tok, steps[i])
					}
				}
			}

			app := newConformanceApp(t, srv)
			events := eventtest.New(app)
			msg := buildChannelMessage(t, c.In)

			var err error
			if op == "channel" {
				toks, _ := parseRouteTokens(t, rawRoute)
				err = notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(tokenNotifiable{tokens: toks}))
			} else {
				routes := notification.Routes{laravelfcm.TopicChannelName: laravelfcm.Topic(strField(c.In, "route"))}
				err = notification.Send(app.Context(), singleMessageNotification{msg: laravelfcm.ToTopic(msg)}, any(routes))
			}

			reqs := srv.fcmRequests()
			dispatched := events.Dispatched[laravelfcm.NotificationFailed]()

			if rawThrows, hasThrows := c.Out.Get("throws"); hasThrows && rawThrows != nil {
				if err == nil {
					t.Fatalf("%s: expected error matching PHP throws", c.ID)
				}
				cls := shortClass(strField(rawThrows.(*fcm.Object), "class"))
				if cls == "InvalidArgument" {
					if !errors.Is(err, fcm.ErrNoRegistrationTokens) {
						t.Errorf("%s: got %v, want ErrNoRegistrationTokens", c.ID, err)
					}
				} else {
					if !errors.Is(err, fcm.ErrReservedDataKey) {
						t.Errorf("%s: got %v, want ErrReservedDataKey", c.ID, err)
					}
				}
				if len(reqs) != 0 || len(dispatched) != 0 || srv.tokenRequests() != 0 {
					t.Fatalf("%s: expected 0 activity on local throw", c.ID)
				}
				return
			}

			if err != nil {
				t.Fatalf("%s: Send failed: %v", c.ID, err)
			}
			wantReqs, _ := c.Out.Get("requests")
			wantReqN, _ := wantReqs.(json.Number).Int64()
			if len(reqs) != int(wantReqN) {
				t.Errorf("%s: requests = %d, want %d", c.ID, len(reqs), wantReqN)
			}
			wantToks, _ := c.Out.Get("token_requests")
			wantTokN, _ := wantToks.(json.Number).Int64()
			if srv.tokenRequests() != int(wantTokN) {
				t.Errorf("%s: token_requests = %d, want %d", c.ID, srv.tokenRequests(), wantTokN)
			}

			rawEvents, _ := c.Out.Get("events")
			expEvents := rawEvents.([]any)
			if len(dispatched) != len(expEvents) {
				t.Fatalf("%s: events = %d, want %d", c.ID, len(dispatched), len(expEvents))
			}
			for i, rawEv := range expEvents {
				ev := dispatched[i]
				phpEv := rawEv.(*fcm.Object)
				var errObj *fcm.Object
				if op == "channel" {
					if ev.Channel != laravelfcm.ChannelName {
						t.Errorf("%s: channel = %q", c.ID, ev.Channel)
					}
					repObj, _ := phpEv.Get("report")
					rm := repObj.(*fcm.Object)
					eVal, _ := rm.Get("error")
					errObj = eVal.(*fcm.Object)
					tgtVal, _ := rm.Get("target")
					tok, _ := ev.Token()
					if tok != strField(tgtVal.(*fcm.Object), "value") {
						t.Errorf("%s: token = %q", c.ID, tok)
					}
					wantInvalid, _ := rm.Get("target_was_invalid")
					if ev.Report.TargetWasInvalid() != (wantInvalid == true) {
						t.Errorf("%s: TargetWasInvalid mismatch", c.ID)
					}
					wantUnknown, _ := rm.Get("sent_to_unknown_token")
					if ev.Report.WasSentToUnknownToken() != (wantUnknown == true) {
						t.Errorf("%s: WasSentToUnknownToken mismatch", c.ID)
					}
				} else {
					if ev.Channel != laravelfcm.TopicChannelName {
						t.Errorf("%s: channel = %q", c.ID, ev.Channel)
					}
					eVal, _ := phpEv.Get("exception")
					errObj = eVal.(*fcm.Object)
					top, _ := ev.Topic()
					if top != strField(c.In, "route") {
						t.Errorf("%s: topic = %q", c.ID, top)
					}
				}
				se := ev.Error()
				if string(se.Kind()) != shortClass(strField(errObj, "class")) {
					t.Errorf("%s: kind = %s, want %s", c.ID, se.Kind(), shortClass(strField(errObj, "class")))
				}
				if se.Kind() == fcm.KindAPIConnectionFailed {
					if !strings.HasPrefix(se.Message(), "Unable to connect to the API: ") {
						t.Errorf("%s: conn msg = %q", c.ID, se.Message())
					}
				} else if se.Message() != strField(errObj, "message") {
					t.Errorf("%s: msg = %q, want %q", c.ID, se.Message(), strField(errObj, "message"))
				}
				expErrs, _ := errObj.Get("errors")
				gotErrs := decodeOrdered(t, se.ErrorsJSON())
				if !equivalentJSON(expErrs, gotErrs) {
					t.Errorf("%s: errors payload mismatch", c.ID)
				}
			}
		})
	}
	if replayed != 9 {
		t.Fatalf("want 9 channel error cases replayed, got %d", replayed)
	}
}

func parseErrorStep(obj *fcm.Object) mockStep {
	if obj.Has("network_error") {
		return mockStep{drop: true}
	}
	stNum, _ := obj.Get("status")
	st, _ := stNum.(json.Number).Int64()
	hdrs := make(http.Header)
	if rawH, ok := obj.Get("headers"); ok && rawH != nil {
		for _, f := range rawH.(*fcm.Object).Fields() {
			hdrs.Set(f.Key, f.Value.(string))
		}
	}
	return mockStep{
		status:  int(st),
		headers: hdrs,
		body:    strField(obj, "body"),
	}
}

var _ context.Context = nil // keep context imported if needed
