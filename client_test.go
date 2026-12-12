package fcm_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bowerbird-si/laravel-go-fcm"
)

func TestMessageBuilderOrderAndClearing(t *testing.T) {
	t.Parallel()
	msg := fcm.NewMessage().
		Condition("condition").
		Topic("0").
		Token("token").
		Name("").
		DataEntries(fcm.DataEntry{Key: "a", Value: "b"}).
		Android(map[string]any{"priority": "high"})

	raw, err := msg.ToJSON()
	if err != nil {
		t.Fatalf("ToJSON: %v", err)
	}
	want := `{"data":{"a":"b"},"token":"token","condition":"condition","android":{"priority":"high"}}`
	if string(raw) != want {
		t.Fatalf("got %s, want %s", raw, want)
	}

	// Custom replaces an existing field in place.
	replaced := fcm.NewMessage().
		Token("first").
		Notification(fcm.NewNotification().Title("title")).
		Custom(fcm.NewObject(
			fcm.Field{Key: "token", Value: "second"},
			fcm.Field{Key: "apns", Value: fcm.NewObject()},
		))
	raw, err = replaced.ToJSON()
	if err != nil {
		t.Fatalf("ToJSON: %v", err)
	}
	if got, want := string(raw), `{"token":"second","notification":{"title":"title"}}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}

	// Clear empties every field cleanly.
	full := fcm.NewMessage().
		Name("name").
		Token("token").
		Topic("topic").
		Condition("condition").
		Data(map[string]string{"a": "b"}).
		Notification(fcm.NewNotification().Title("title").Body("body").Image("https://example.com/i.png")).
		Android(map[string]any{"priority": "high"}).
		IOS(map[string]any{"a": 1}).
		Webpush(map[string]any{"b": 2})

	cleared := full.
		Clear(fcm.FieldName).
		Clear(fcm.FieldTopic).
		Clear(fcm.FieldCondition).
		Clear(fcm.FieldData).
		Clear(fcm.FieldAndroid).
		Clear(fcm.FieldIOS).
		Clear(fcm.FieldWebpush).
		Clear(fcm.FieldNotification).
		Clear(fcm.FieldToken)

	raw, err = cleared.ToJSON()
	if err != nil {
		t.Fatalf("ToJSON cleared: %v", err)
	}
	if string(raw) != "{}" {
		t.Fatalf("cleared = %s, want {}", raw)
	}
}

func TestMessageQueueJSONRoundTrip(t *testing.T) {
	t.Parallel()
	orig := fcm.NewMessage().
		Name("0").
		Token("dev-token").
		Topic("0").
		Condition("'a' in topics").
		DataEntries(
			fcm.DataEntry{Key: "z", Value: "last"},
			fcm.DataEntry{Key: "a", Value: "first"},
		).
		Notification(fcm.NewNotification().Title("Hi").Body("0").Image("")).
		IOS(map[string]any{"a": 1}).
		Webpush(map[string]any{"headers": map[string]any{"TTL": "60"}}).
		UsingClient("europe")

	encoded, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded fcm.Message
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if name, ok := decoded.ClientName(); !ok || name != "europe" {
		t.Fatalf("ClientName = (%q, %v), want (europe, true)", name, ok)
	}
	if topic, ok := decoded.TopicName(); !ok || topic != "0" {
		t.Fatalf("TopicName = (%q, %v), want (0, true)", topic, ok)
	}
	origJSON, err := orig.ToJSON()
	if err != nil {
		t.Fatalf("orig.ToJSON: %v", err)
	}
	decJSON, err := decoded.ToJSON()
	if err != nil {
		t.Fatalf("decoded.ToJSON: %v", err)
	}
	if string(origJSON) != string(decJSON) {
		t.Fatalf("round-trip mismatch:\norig: %s\ndec:  %s", origJSON, decJSON)
	}
}

func TestNotificationClearingAndAccessors(t *testing.T) {
	t.Parallel()
	n := fcm.NewNotification().Title("T").Body("B").Image("I")
	if v, ok := n.TitleValue(); !ok || v != "T" {
		t.Fatalf("TitleValue = (%q, %v)", v, ok)
	}
	if v, ok := n.BodyValue(); !ok || v != "B" {
		t.Fatalf("BodyValue = (%q, %v)", v, ok)
	}
	if v, ok := n.ImageValue(); !ok || v != "I" {
		t.Fatalf("ImageValue = (%q, %v)", v, ok)
	}
	n = n.Clear(fcm.NotificationFieldTitle).Clear(fcm.NotificationFieldBody).Clear(fcm.NotificationFieldImage)
	if _, ok := n.TitleValue(); ok {
		t.Fatal("expected cleared title")
	}
	raw, err := n.ToJSON()
	if err != nil {
		t.Fatalf("ToJSON: %v", err)
	}
	if string(raw) != "{}" {
		t.Fatalf("got %s, want {}", raw)
	}
}

func TestDataReservedWordsAndPrefixes(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"from", "From", "FROM", "message_type", "Message_Type"} {
		msg := fcm.NewMessage().Token("t").Data(map[string]string{key: "v"})
		err := msg.Validate()
		if !errors.Is(err, fcm.ErrReservedDataKey) {
			t.Errorf("key %q: got %v, want ErrReservedDataKey", key, err)
		}
	}
	for _, key := range []string{"google", "GOOGLE.x", "gcm", "Gcm.notification"} {
		msg := fcm.NewMessage().Token("t").Data(map[string]string{key: "v"})
		err := msg.Validate()
		if !errors.Is(err, fcm.ErrReservedDataPrefix) {
			t.Errorf("key %q: got %v, want ErrReservedDataPrefix", key, err)
		}
	}
	okMsg := fcm.NewMessage().Token("t").Data(map[string]string{
		"xgoogle":      "1",
		"from-here":    "2",
		"notification": "3",
	})
	if err := okMsg.Validate(); err != nil {
		t.Errorf("valid keys rejected: %v", err)
	}
}

func TestClientTokenCachingAndRefreshMargin(t *testing.T) {
	t.Parallel()
	now := atomic.Int64{}
	now.Store(frozenUnix)

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			n := tokenCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":3600}`, n)
		case "/v1/projects/conformance-synthetic-project/messages:send":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"projects/conformance-synthetic-project/messages/1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithFCMEndpoint(srv.URL+"/v1"),
		fcm.WithTokenEndpoint(srv.URL+"/token"),
		fcm.WithClock(func() time.Time { return time.Unix(now.Load(), 0).UTC() }),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	msg := fcm.NewMessage().Token("dev-1").Notification(fcm.NewNotification().Title("Hi"))

	// First send fetches tok-1.
	if _, err := client.Send(context.Background(), msg); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	if got := tokenCalls.Load(); got != 1 {
		t.Fatalf("tokenCalls = %d, want 1", got)
	}

	// 58m59s later (61s left, > 60s margin): still cached.
	now.Store(frozenUnix + 3539)
	if _, err := client.Send(context.Background(), msg); err != nil {
		t.Fatalf("second Send: %v", err)
	}
	if got := tokenCalls.Load(); got != 1 {
		t.Fatalf("tokenCalls at 61s left = %d, want 1", got)
	}

	// 59m00s later (60s left, <= 60s refresh margin): refreshes.
	now.Store(frozenUnix + 3540)
	if _, err := client.Send(context.Background(), msg); err != nil {
		t.Fatalf("third Send: %v", err)
	}
	if got := tokenCalls.Load(); got != 2 {
		t.Fatalf("tokenCalls at 60s left = %d, want 2", got)
	}
}

func TestClientTokenMaxLifetimeCapAndClockEdge(t *testing.T) {
	t.Parallel()
	now := atomic.Int64{}
	now.Store(frozenUnix)

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		// Claim 10-day lifetime; client must cap at 24h.
		_, _ = fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":864000}`, n)
	}))
	defer srv.Close()

	client, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithTokenEndpoint(srv.URL+"/token"),
		fcm.WithClock(func() time.Time { return time.Unix(now.Load(), 0).UTC() }),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	tok1, err := client.AccessToken(context.Background())
	if err != nil || tok1 != "tok-1" {
		t.Fatalf("first AccessToken = (%q, %v)", tok1, err)
	}
	// After 24h - 60s, must refresh despite server claiming 10 days.
	now.Store(frozenUnix + 86400 - 60)
	tok2, err := client.AccessToken(context.Background())
	if err != nil || tok2 != "tok-2" {
		t.Fatalf("second AccessToken = (%q, %v)", tok2, err)
	}

	// Clock at end of int64 unix seconds does not panic or overflow.
	extremeClient, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithTokenEndpoint(srv.URL+"/token"),
		fcm.WithClock(func() time.Time { return time.Unix(math.MaxInt64-10, 0).UTC() }),
	)
	if err != nil {
		t.Fatalf("NewClient extreme clock: %v", err)
	}
	if _, err := extremeClient.AccessToken(context.Background()); err != nil {
		t.Fatalf("extreme clock AccessToken: %v", err)
	}
}

func TestClientRefusedTokenRetryAndInvalidation(t *testing.T) {
	t.Parallel()

	t.Run("refused once then succeeds with new token", func(t *testing.T) {
		t.Parallel()
		var tokSeq atomic.Int32
		var fcmCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				n := tokSeq.Add(1)
				_, _ = fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":3600}`, n)
				return
			}
			fcmCalls.Add(1)
			if r.Header.Get("Authorization") == "Bearer tok-1" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Invalid token","status":"UNAUTHENTICATED"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"name":"projects/conformance-synthetic-project/messages/ok"}`))
		}))
		defer srv.Close()

		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		res, err := c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		if err != nil {
			t.Fatalf("expected retry success, got %v", err)
		}
		if res["name"] != "projects/conformance-synthetic-project/messages/ok" {
			t.Fatalf("unexpected res: %v", res)
		}
		if tokSeq.Load() != 2 || fcmCalls.Load() != 2 {
			t.Fatalf("tokSeq=%d fcmCalls=%d, want 2/2", tokSeq.Load(), fcmCalls.Load())
		}
	})

	t.Run("refused twice stops after two attempts and drops second token", func(t *testing.T) {
		t.Parallel()
		var tokSeq atomic.Int32
		var fcmCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				n := tokSeq.Add(1)
				_, _ = fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":3600}`, n)
				return
			}
			fcmCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Still refused"}}`))
		}))
		defer srv.Close()

		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		if !errors.Is(err, fcm.ErrAuthentication) {
			t.Fatalf("got %v, want ErrAuthentication", err)
		}
		if tokSeq.Load() != 2 || fcmCalls.Load() != 2 {
			t.Fatalf("tokSeq=%d fcmCalls=%d, want 2/2", tokSeq.Load(), fcmCalls.Load())
		}
		// Next send must fetch a new token because the second refused token was invalidated.
		_, _ = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		if tokSeq.Load() < 3 {
			t.Fatalf("expected second refused token to be dropped; tokSeq=%d", tokSeq.Load())
		}
	})

	t.Run("refresh fails after refusal reports original refusal", func(t *testing.T) {
		t.Parallel()
		var tokSeq atomic.Int32
		var fcmCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				if tokSeq.Add(1) == 1 {
					_, _ = w.Write([]byte(`{"access_token":"tok-1","expires_in":3600}`))
				} else {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":"temporarily_unavailable"}`))
				}
				return
			}
			fcmCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Expired access token"}}`))
		}))
		defer srv.Close()

		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		if !errors.Is(err, fcm.ErrAuthentication) {
			t.Fatalf("got %v, want ErrAuthentication", err)
		}
		if fcmCalls.Load() != 1 || tokSeq.Load() != 2 {
			t.Fatalf("fcmCalls=%d tokSeq=%d, want 1/2", fcmCalls.Load(), tokSeq.Load())
		}
	})

	t.Run("401 THIRD_PARTY_AUTH_ERROR does not drop token or retry", func(t *testing.T) {
		t.Parallel()
		var tokSeq atomic.Int32
		var fcmCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				tokSeq.Add(1)
				_, _ = w.Write([]byte(`{"access_token":"tok-1","expires_in":3600}`))
				return
			}
			fcmCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Auth error from APNS or Web Push Service","status":"UNAUTHENTICATED","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"THIRD_PARTY_AUTH_ERROR"}]}}`))
		}))
		defer srv.Close()

		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		if !errors.Is(err, fcm.ErrAuthentication) {
			t.Fatalf("got %v, want ErrAuthentication", err)
		}
		if tokSeq.Load() != 1 || fcmCalls.Load() != 1 {
			t.Fatalf("tokSeq=%d fcmCalls=%d, want 1/1", tokSeq.Load(), fcmCalls.Load())
		}
	})

	t.Run("401 oversize body treated as refused token", func(t *testing.T) {
		t.Parallel()
		resp := fcm.HTTPResponse{
			Status: http.StatusUnauthorized,
			Body:   bytes.Repeat([]byte("a"), fcm.MaxResponseBytes+1),
		}
		if !fcm.RefusesToken(resp) {
			t.Fatal("expected oversize 401 to be treated as refused token")
		}
	})
}

func TestClientMulticastChunksConcurrencyAndOrder(t *testing.T) {
	t.Parallel()
	var inFlight, maxInFlight atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok-batch","expires_in":3600}`))
			return
		}
		cur := inFlight.Add(1)
		for {
			old := maxInFlight.Load()
			if cur <= old || maxInFlight.CompareAndSwap(old, cur) {
				break
			}
		}
		defer inFlight.Add(-1)

		body, _ := io.ReadAll(r.Body)
		tok := requestMessageToken(body)
		// Reverse delay so later tokens return earlier; report must preserve input order.
		if tok == "tok-001" {
			time.Sleep(15 * time.Millisecond)
		}
		_, _ = fmt.Fprintf(w, `{"name":"projects/conformance-synthetic-project/messages/%s"}`, tok)
	}))
	defer srv.Close()

	c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
	if err != nil {
		t.Fatal(err)
	}

	tokens := make([]string, 32)
	for i := range tokens {
		tokens[i] = fmt.Sprintf("tok-%03d", i+1)
	}
	rep, err := c.SendMulticast(context.Background(), fcm.NewMessage().Notification(fcm.NewNotification().Title("Batch")), tokens)
	if err != nil {
		t.Fatalf("SendMulticast: %v", err)
	}
	if rep.Count() != 32 || rep.HasFailures() {
		t.Fatalf("count=%d hasFailures=%v", rep.Count(), rep.HasFailures())
	}
	if peak := maxInFlight.Load(); peak > fcm.ConcurrentRequests {
		t.Fatalf("max in-flight = %d, exceeds %d", peak, fcm.ConcurrentRequests)
	}
	for i, item := range rep.Items() {
		want := fmt.Sprintf("tok-%03d", i+1)
		if item.Target().Value() != want {
			t.Fatalf("item[%d] target = %q, want %q", i, item.Target().Value(), want)
		}
		res, _ := item.Result().(map[string]any)
		if res["name"] != "projects/conformance-synthetic-project/messages/"+want {
			t.Fatalf("item[%d] result = %v", i, res)
		}
	}
}

func TestClient501TokensUsesTwoRounds(t *testing.T) {
	t.Parallel()
	var tokenCalls atomic.Int32
	var fcmCalls atomic.Int32
	now := atomic.Int64{}
	now.Store(frozenUnix)

	script := newScriptTransport(acceptedStep())
	// Track token calls and advance clock after 500th FCM request so round 2 refreshes.
	var roundTransport http.RoundTripper = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasPrefix(req.URL.String(), tokenURL) {
			tokenCalls.Add(1)
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"tok-round","expires_in":3600}`)),
				Request:    req,
			}, nil
		}
		fcmCalls.Add(1)
		return script.RoundTrip(req)
	})

	c, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithTokenEndpoint(tokenURL),
		fcm.WithClock(func() time.Time { return time.Unix(now.Load(), 0).UTC() }),
		fcm.WithHTTPClient(&http.Client{Transport: roundTransport}),
	)
	if err != nil {
		t.Fatal(err)
	}
	tokens := make([]string, fcm.TokensPerRequest+1)
	for i := range tokens {
		tokens[i] = fmt.Sprintf("t-%04d", i+1)
	}
	rep, err := c.SendMulticast(context.Background(), fcm.NewMessage().Notification(fcm.NewNotification().Title("Hi")), tokens)
	if err != nil {
		t.Fatalf("SendMulticast 501: %v", err)
	}
	if rep.Count() != 501 || fcmCalls.Load() != 501 || tokenCalls.Load() != 1 {
		t.Fatalf("count=%d fcm=%d tok=%d", rep.Count(), fcmCalls.Load(), tokenCalls.Load())
	}
}

func TestClientSendAllAndSendToTopic(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok-all","expires_in":3600}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"name":"projects/conformance-synthetic-project/messages/1"}`))
	}))
	defer srv.Close()

	c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
	if err != nil {
		t.Fatal(err)
	}

	msgs := []fcm.Message{
		fcm.NewMessage().Token("tok-1").Notification(fcm.NewNotification().Title("A")),
		fcm.NewMessage().Topic("news").Notification(fcm.NewNotification().Title("B")),
		fcm.NewMessage().Condition("'a' in topics").Notification(fcm.NewNotification().Title("C")),
	}
	rep, err := c.SendAll(context.Background(), msgs)
	if err != nil {
		t.Fatalf("SendAll: %v", err)
	}
	if rep.Count() != 3 || rep.HasFailures() {
		t.Fatalf("count=%d hasFailures=%v", rep.Count(), rep.HasFailures())
	}
	if rep.Items()[0].Target().Kind() != fcm.TargetToken ||
		rep.Items()[1].Target().Kind() != fcm.TargetTopic ||
		rep.Items()[2].Target().Kind() != fcm.TargetCondition {
		t.Fatalf("unexpected targets: %+v", rep.Items())
	}

	// SendToTopic strips token, condition, fid and enforces the route's topic.
	mu.Lock()
	bodies = nil
	mu.Unlock()
	hijacked := fcm.NewMessage().
		Token("wrong-device").
		Condition("'wrong' in topics").
		Custom(map[string]any{"fid": "wrong-fid", "topic": "wrong-topic"}).
		Notification(fcm.NewNotification().Title("News"))
	if _, err := c.SendToTopic(context.Background(), hijacked, "official-news"); err != nil {
		t.Fatalf("SendToTopic: %v", err)
	}
	mu.Lock()
	gotBody := bodies[0]
	mu.Unlock()
	for _, forbidden := range []string{`"token"`, `"condition"`, `"fid"`, `"wrong-topic"`} {
		if strings.Contains(gotBody, forbidden) {
			t.Errorf("SendToTopic leaked %s in body: %s", forbidden, gotBody)
		}
	}
	if !strings.Contains(gotBody, `"topic":"official-news"`) {
		t.Errorf("SendToTopic missing official-news: %s", gotBody)
	}
}

func TestClientTokenFetchFailureFailsAllRemainingTargets(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"bad key"}`))
	}))
	defer srv.Close()

	c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := c.SendMulticast(context.Background(), fcm.NewMessage().Notification(fcm.NewNotification().Title("Hi")), []string{"t1", "t2"})
	if err != nil {
		t.Fatalf("SendMulticast should report token failure per target, got %v", err)
	}
	if rep.Count() != 2 || len(rep.Failures()) != 2 {
		t.Fatalf("count=%d failures=%d", rep.Count(), len(rep.Failures()))
	}
	for _, item := range rep.Items() {
		if item.Error().Kind() != fcm.KindAuthenticationError {
			t.Errorf("got kind %s, want AuthenticationError", item.Error().Kind())
		}
		if !strings.Contains(item.Error().Message(), "Unable to fetch an access token:") {
			t.Errorf("unexpected error message: %q", item.Error().Message())
		}
	}
}

func TestReportSortingAndPredicates(t *testing.T) {
	t.Parallel()
	unregErr := fcm.NewSendError(fcm.KindNotFound, "Requested entity was not found.").WithErrors(map[string]any{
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
	plain404 := fcm.NewSendError(fcm.KindNotFound, "gateway 404")
	mismatch := fcm.NewSendError(fcm.KindSenderIDMismatch, "SenderId mismatch")
	invalidTok := fcm.NewSendError(fcm.KindInvalidMessage, "The registration token is not a valid FCM registration token.")

	rep := fcm.NewMulticastSendReport([]fcm.SendReport{
		fcm.NewSuccessReport(fcm.TokenTarget("good"), map[string]any{"name": "m/1"}),
		fcm.NewFailureReport(fcm.TokenTarget("unreg"), unregErr),
		fcm.NewFailureReport(fcm.TokenTarget("gateway404"), plain404),
		fcm.NewFailureReport(fcm.TokenTarget("mismatch"), mismatch),
		fcm.NewFailureReport(fcm.TokenTarget("badtok"), invalidTok),
		fcm.NewFailureReport(fcm.TopicTarget("news"), unregErr),
	})

	if got := rep.ValidTokens(); len(got) != 1 || got[0] != "good" {
		t.Errorf("ValidTokens = %v", got)
	}
	if got := rep.UnregisteredTokens(); len(got) != 1 || got[0] != "unreg" {
		t.Errorf("UnregisteredTokens = %v (topic and plain 404 must not be included)", got)
	}
	if got := rep.UnknownTokens(); len(got) != 4 {
		t.Errorf("UnknownTokens = %v, want 4", got)
	}
	if got := rep.InvalidTokens(); len(got) != 1 || got[0] != "badtok" {
		t.Errorf("InvalidTokens = %v", got)
	}
	if !unregErr.Permanent() || !invalidTok.Permanent() {
		t.Error("expected NotFound and InvalidMessage to be Permanent")
	}
	if fcm.NewSendError(fcm.KindQuotaExceeded, "quota").Permanent() {
		t.Error("expected QuotaExceeded not to be Permanent")
	}
}

func TestInvalidTokenExpressionEdgeCases(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{
		"The registration token is not a valid FCM registration token.",
		"Invalid token",
		"INVALID TOKEN",
		"not  valid token",
		"prefix\nInvalid-token",
	} {
		if !fcm.NewSendError(fcm.KindInvalidMessage, msg).IsInvalidToken() {
			t.Errorf("expected IsInvalidToken true for %q", msg)
		}
	}
	for _, msg := range []string{
		"Invalid\ntoken",
		"notvalid token",
		"not validtoken",
		"invalidtoken",
		"some other error",
	} {
		if fcm.NewSendError(fcm.KindInvalidMessage, msg).IsInvalidToken() {
			t.Errorf("expected IsInvalidToken false for %q", msg)
		}
	}
}

func TestReadReplyAndRetryAfter(t *testing.T) {
	t.Parallel()
	if _, err := fcm.ReadReply(200, []byte(`{"name":"projects/p/messages/1"}`)); err != nil {
		t.Fatalf("ReadReply 200: %v", err)
	}
	for _, status := range []int{302, 500} {
		if _, err := fcm.ReadReply(status, []byte(`{"name":"projects/p/messages/1"}`)); !errors.Is(err, fcm.ErrInvalidResponse) {
			t.Errorf("ReadReply %d: got %v, want ErrInvalidResponse", status, err)
		}
	}
	if _, err := fcm.ReadReply(200, []byte(`not json`)); !errors.Is(err, fcm.ErrInvalidResponse) {
		t.Errorf("ReadReply bad json: %v", err)
	}
	if _, err := fcm.ReadReply(200, bytes.Repeat([]byte(" "), fcm.MaxResponseBytes+1)); !errors.Is(err, fcm.ErrInvalidResponse) {
		t.Errorf("ReadReply oversize: %v", err)
	}

	// Retry-After seconds, HTTP date, past date, and invalid/overflow inputs.
	checkRetry := func(val string, wantOK bool, wantDur time.Duration) {
		t.Helper()
		resp := fcm.HTTPResponse{
			Status:  429,
			Headers: http.Header{"Retry-After": []string{val}},
			Body:    []byte(`{"error":{"message":"Quota exceeded."}}`),
		}
		se := fcm.SendErrorFromReply(429, resp, frozenUnix)
		got, ok := se.RetryAfter()
		if ok != wantOK || (wantOK && got != wantDur) {
			t.Errorf("Retry-After %q = (%v, %v), want (%v, %v)", val, got, ok, wantDur, wantOK)
		}
	}
	checkRetry("30", true, 30*time.Second)
	checkRetry(" 45 ", true, 45*time.Second)
	checkRetry("Thu, 01 Jan 2026 00:02:00 GMT", true, 120*time.Second)
	checkRetry("Wed, 31 Dec 2025 23:59:00 GMT", true, 0)
	checkRetry("1e300", false, 0)
	checkRetry("99999999999999999999", false, 0)
	checkRetry("Thu, 32 Jan 2026 00:02:00 GMT", false, 0)
	checkRetry("Thu, 01 Jan 2026 00:02:00 CET", false, 0)
	checkRetry("soon", false, 0)
	checkRetry("-5", false, 0)
	checkRetry("nan", false, 0)
	checkRetry("", false, 0)
}

func TestReadServiceAccountValidationAndFileErrors(t *testing.T) {
	t.Parallel()
	// Project ID rules
	for _, good := range []string{"abc123", "synthetic-project-123", "a12345", "a-b-c-d-e-f"} {
		if !fcm.IsValidProjectID(good) {
			t.Errorf("IsValidProjectID(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", "abc12", "0abcde", "Capital", "abc-def-", "abc/def", "abc/../x", "abc def", "a1234567890123456789012345678901"} {
		if fcm.IsValidProjectID(bad) {
			t.Errorf("IsValidProjectID(%q) = true, want false", bad)
		}
	}

	// Missing file never echoes path in error.
	secretPath := filepath.Join(t.TempDir(), "SUPER_SECRET_MARKER_PATH.json")
	_, err := fcm.ReadServiceAccountFile(secretPath)
	if !errors.Is(err, fcm.ErrCredentialsFile) {
		t.Fatalf("got %v, want ErrCredentialsFile", err)
	}
	if strings.Contains(err.Error(), "SUPER_SECRET_MARKER_PATH") {
		t.Fatalf("file error leaked path: %v", err)
	}

	// Weak RSA key (< 2048 bits) is refused.
	smallKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("GenerateKey 1024: %v", err)
	}
	smallPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(smallKey),
	})
	weakJSON, _ := json.Marshal(map[string]any{
		"type":         "service_account",
		"project_id":   "synthetic-project-123",
		"client_email": "fcm@synthetic-project-123.iam.gserviceaccount.com",
		"private_key":  string(smallPEM),
	})
	_, err = fcm.ParseServiceAccount(weakJSON)
	if !errors.Is(err, fcm.ErrInvalidCredentials) || !strings.Contains(err.Error(), "2048") {
		t.Fatalf("weak key err = %v, want 2048-bit ErrInvalidCredentials", err)
	}

	// PKCS#1 2048-bit key works from a file.
	goodKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey 2048: %v", err)
	}
	pkcs1PEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(goodKey),
	})
	goodJSON, _ := json.Marshal(map[string]any{
		"type":         "service_account",
		"project_id":   "synthetic-project-123",
		"client_email": "fcm@synthetic-project-123.iam.gserviceaccount.com",
		"private_key":  string(pkcs1PEM),
	})
	goodPath := filepath.Join(t.TempDir(), "sa.json")
	if err := os.WriteFile(goodPath, goodJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	acct, err := fcm.ReadServiceAccountFile(goodPath)
	if err != nil {
		t.Fatalf("ReadServiceAccountFile PKCS1: %v", err)
	}
	if acct.ProjectID() != "synthetic-project-123" {
		t.Fatalf("ProjectID = %q", acct.ProjectID())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCustomMalformedJSONNumberRejected(t *testing.T) {
	t.Parallel()
	for _, bad := range []json.Number{
		"",
		"not-a-number",
		"01",
		"1.",
		"1e",
		`1,"token":"hijack"`,
		" 42 ",
	} {
		msg := fcm.NewMessage().Token("dev").Custom(map[string]any{"x": bad})
		if err := msg.Validate(); !errors.Is(err, fcm.ErrNotWritable) {
			t.Errorf("bad json.Number %q Validate() = %v, want ErrNotWritable", bad, err)
		}
		if _, err := msg.ToJSON(); !errors.Is(err, fcm.ErrNotWritable) {
			t.Errorf("bad json.Number %q ToJSON() = %v, want ErrNotWritable", bad, err)
		}
	}
	// Valid RFC 8259 numbers still pass.
	msg := fcm.NewMessage().Token("dev").Custom(map[string]any{
		"int": json.Number("42"),
		"neg": json.Number("-0.5"),
		"exp": json.Number("1.25e+3"),
	})
	if raw, err := msg.ToJSON(); err != nil || !json.Valid(raw) {
		t.Fatalf("valid json.Numbers failed: %s, %v", raw, err)
	}
}

func TestNewClientSafeWithCustomDefaultTransport(t *testing.T) {
	// Not parallel: temporarily replaces http.DefaultTransport.
	orig := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unused")
	})
	t.Cleanup(func() { http.DefaultTransport = orig })

	c, err := fcm.NewClient(syntheticServiceAccount(t))
	if err != nil {
		t.Fatalf("NewClient with custom DefaultTransport failed: %v", err)
	}
	if c.ProjectID() != "conformance-synthetic-project" {
		t.Fatalf("ProjectID = %q", c.ProjectID())
	}
}

func TestSingleSendRejectsNonEmptyArrayAndAcceptsEmptyArray(t *testing.T) {
	t.Parallel()
	var replyBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok-arr","expires_in":3600}`))
			return
		}
		_, _ = w.Write([]byte(replyBody.Load().(string)))
	}))
	defer srv.Close()

	c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
	if err != nil {
		t.Fatal(err)
	}
	msg := fcm.NewMessage().Token("dev")

	replyBody.Store(`[1, 2]`)
	if _, err := c.Send(context.Background(), msg); !errors.Is(err, fcm.ErrInvalidResponse) {
		t.Errorf("Send([1,2]) = %v, want ErrInvalidResponse", err)
	}
	if _, err := c.Validate(context.Background(), msg); !errors.Is(err, fcm.ErrInvalidResponse) {
		t.Errorf("Validate([1,2]) = %v, want ErrInvalidResponse", err)
	}
	if _, err := c.SendToTopic(context.Background(), msg, "news"); !errors.Is(err, fcm.ErrInvalidResponse) {
		t.Errorf("SendToTopic([1,2]) = %v, want ErrInvalidResponse", err)
	}

	replyBody.Store(`[]`)
	res, err := c.Send(context.Background(), msg)
	if err != nil || len(res) != 0 {
		t.Errorf("Send([]) = (%v, %v), want empty map", res, err)
	}
}

func TestTransientOAuthFailureIsNotPermanent(t *testing.T) {
	t.Parallel()
	t.Run("503 token endpoint is non-permanent", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"temporarily_unavailable"}`))
		}))
		defer srv.Close()
		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		var se *fcm.SendError
		if !errors.As(err, &se) || se.Kind() != fcm.KindAuthenticationError {
			t.Fatalf("got %v, want KindAuthenticationError", err)
		}
		if se.Permanent() {
			t.Fatal("503 OAuth failure must not be Permanent()")
		}
	})

	t.Run("400 invalid_grant is permanent", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"bad signature"}`))
		}))
		defer srv.Close()
		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		var se *fcm.SendError
		if !errors.As(err, &se) || !se.Permanent() {
			t.Fatalf("400 invalid_grant should be Permanent(), got %v", err)
		}
	})

	t.Run("401 followed by 503 refresh is non-permanent", func(t *testing.T) {
		t.Parallel()
		var tokCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				if tokCalls.Add(1) == 1 {
					_, _ = w.Write([]byte(`{"access_token":"tok-1","expires_in":3600}`))
				} else {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":"unavailable"}`))
				}
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"expired"}}`))
		}))
		defer srv.Close()
		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
		var se *fcm.SendError
		if !errors.As(err, &se) || se.Kind() != fcm.KindAuthenticationError {
			t.Fatalf("got %v, want KindAuthenticationError", err)
		}
		if se.Permanent() {
			t.Fatal("401 followed by transient 503 refresh must not be Permanent()")
		}
	})
}

func TestConcurrentAccessTokenSharesExchange(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var exchanges atomic.Int32
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				exchanges.Add(1)
				select {
				case <-r.Context().Done():
					return nil, r.Context().Err()
				case <-release:
					return tokenReply("tok-shared"), nil
				}
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		leader, cancel := context.WithCancel(t.Context())
		defer cancel()
		leaderErr := make(chan error, 1)
		go func() {
			_, err := client.AccessToken(leader)
			leaderErr <- err
		}()
		synctest.Wait()

		const followers = 8
		for range followers {
			go func() {
				got, err := client.AccessToken(t.Context())
				if err != nil || got != "tok-shared" {
					t.Errorf("shared exchange = (%q, %v), want tok-shared", got, err)
				}
			}()
		}
		waiter, cancelWaiter := context.WithTimeout(t.Context(), time.Second)
		defer cancelWaiter()
		waiterErr := make(chan error, 1)
		go func() {
			_, err := client.AccessToken(waiter)
			waiterErr <- err
		}()
		synctest.Wait()

		cancel()
		if err := <-leaderErr; !errors.Is(err, fcm.ErrConnectionFailed) {
			t.Errorf("canceled caller = %v, want connection failure", err)
		}
		if err := <-waiterErr; !errors.Is(err, fcm.ErrConnectionFailed) {
			t.Errorf("timed-out caller = %v, want connection failure", err)
		}
		close(release)
		synctest.Wait()
		if got := exchanges.Load(); got != 1 {
			t.Errorf("concurrent cold-cache callers made %d exchanges, want 1", got)
		}
	})
}

func TestAccessTokenSharesFailureAndCanRetry(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var exchanges atomic.Int32
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				if exchanges.Add(1) == 1 {
					<-release
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Body:       io.NopCloser(strings.NewReader(`{"error":"unavailable"}`)),
					}, nil
				}
				return tokenReply("tok-retry"), nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		results := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := client.AccessToken(t.Context())
				results <- err
			}()
		}
		synctest.Wait()
		close(release)

		var first, second *fcm.TokenRequestError
		if err := <-results; !errors.As(err, &first) || first.Status != http.StatusServiceUnavailable {
			t.Fatalf("first exchange error = %v, want token endpoint 503", err)
		}
		if err := <-results; !errors.As(err, &second) || second.Status != http.StatusServiceUnavailable {
			t.Fatalf("second exchange error = %v, want token endpoint 503", err)
		}
		if first == second {
			t.Error("callers received the same mutable error")
		}
		if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-retry" {
			t.Errorf("retry = (%q, %v), want tok-retry", got, err)
		}
		if got := exchanges.Load(); got != 2 {
			t.Errorf("made %d exchanges, want one shared failure and one retry", got)
		}
	})
}

func TestAccessTokenCancelsExchangeWhenLastCallerLeaves(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		var exchanges atomic.Int32
		canceled := make(chan struct{})
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if exchanges.Add(1) == 1 {
					<-r.Context().Done()
					close(canceled)
					// Even a transport that returns a reply after cancellation
					// must not populate the cache with an abandoned result.
					return tokenReply("tok-abandoned"), nil
				}
				return tokenReply("tok-next"), nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := client.AccessToken(ctx)
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, fcm.ErrConnectionFailed) {
			t.Errorf("canceled caller = %v, want connection failure", err)
		}
		synctest.Wait()
		select {
		case <-canceled:
		default:
			t.Fatal("abandoned exchange was not canceled")
		}
		if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-next" {
			t.Errorf("next exchange = (%q, %v), want tok-next", got, err)
		}
	})
}

func TestLateTokenExchangeCannotReinstateRefusedToken(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		refuse := make(chan struct{})
		releaseStale := make(chan struct{})
		var calls atomic.Int32
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "oauth2.googleapis.com" {
					switch calls.Add(1) {
					case 1:
						return tokenReply("tok-stale"), nil
					case 2:
						<-releaseStale
						return tokenReply("tok-stale"), nil
					default:
						return tokenReply("tok-fresh"), nil
					}
				}
				if r.Header.Get("Authorization") == "Bearer tok-stale" {
					<-refuse
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"revoked"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"name":"messages/ok"}`)),
				}, nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		sent := make(chan error, 1)
		go func() {
			_, err := client.Send(t.Context(), fcm.NewMessage().Token("dev"))
			sent <- err
		}()
		synctest.Wait()
		time.Sleep(time.Hour)
		refreshed := make(chan struct{})
		go func() {
			defer close(refreshed)
			if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-fresh" {
				t.Errorf("superseded exchange = (%q, %v), want tok-fresh", got, err)
			}
		}()
		synctest.Wait()

		// The refused send advances the generation and refreshes independently
		// of the older exchange. Its result must win even if it finishes first.
		close(refuse)
		if err := <-sent; err != nil {
			t.Errorf("send after refresh: %v", err)
		}
		close(releaseStale)
		<-refreshed
		if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-fresh" {
			t.Errorf("cached token = (%q, %v), want tok-fresh", got, err)
		}
	})
}

func TestConcurrent401sShareOneRefreshExchange(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		release401 := make(chan struct{})
		releaseRefresh := make(chan struct{})
		var tokenCalls atomic.Int32
		var first401s atomic.Int32
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "oauth2.googleapis.com" {
					switch tokenCalls.Add(1) {
					case 1:
						return tokenReply("tok-initial"), nil
					case 2:
						<-releaseRefresh
						return tokenReply("tok-refreshed"), nil
					default:
						return tokenReply("tok-extra"), nil
					}
				}
				if r.Header.Get("Authorization") == "Bearer tok-initial" {
					first401s.Add(1)
					<-release401
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"revoked"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"name":"messages/ok"}`)),
				}, nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		// Warm the cache so both callers start with tok-initial.
		if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-initial" {
			t.Fatalf("warm AccessToken = (%q, %v), want tok-initial", got, err)
		}

		const senders = 4
		errs := make(chan error, senders)
		for range senders {
			go func() {
				_, err := client.Send(t.Context(), fcm.NewMessage().Token("dev"))
				errs <- err
			}()
		}
		synctest.Wait()
		if got := first401s.Load(); got != senders {
			t.Fatalf("in-flight initial sends = %d, want %d", got, senders)
		}

		// Release all 401s together while holding the single refresh exchange.
		close(release401)
		synctest.Wait()
		close(releaseRefresh)
		for range senders {
			if err := <-errs; err != nil {
				t.Errorf("send after shared 401 refresh: %v", err)
			}
		}
		if got := tokenCalls.Load(); got != 2 {
			t.Errorf("concurrent 401s made %d token exchanges, want 2 (initial + 1 shared refresh)", got)
		}
	})
}

func TestSupersededExchangeFailureUsesNewerToken(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		refuse := make(chan struct{})
		releaseStaleErr := make(chan struct{})
		var calls atomic.Int32
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "oauth2.googleapis.com" {
					switch calls.Add(1) {
					case 1:
						return tokenReply("tok-stale"), nil
					case 2:
						<-releaseStaleErr
						return &http.Response{
							StatusCode: http.StatusServiceUnavailable,
							Body:       io.NopCloser(strings.NewReader(`{"error":"unavailable"}`)),
						}, nil
					default:
						return tokenReply("tok-fresh"), nil
					}
				}
				if r.Header.Get("Authorization") == "Bearer tok-stale" {
					<-refuse
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"revoked"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"name":"messages/ok"}`)),
				}, nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		sent := make(chan error, 1)
		go func() {
			_, err := client.Send(t.Context(), fcm.NewMessage().Token("dev"))
			sent <- err
		}()
		synctest.Wait()

		// Advance past expiry so a second caller starts an exchange in the old generation.
		time.Sleep(time.Hour)
		waiterDone := make(chan struct{})
		go func() {
			defer close(waiterDone)
			if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-fresh" {
				t.Errorf("waiter on superseded failing exchange = (%q, %v), want tok-fresh", got, err)
			}
		}()
		synctest.Wait()

		// The 401 advances the generation and caches tok-fresh.
		close(refuse)
		if err := <-sent; err != nil {
			t.Errorf("send after refresh: %v", err)
		}
		// Now the superseded exchange fails with 503; its waiter must pick up tok-fresh.
		close(releaseStaleErr)
		<-waiterDone
	})
}

func TestDelayed401AfterRotationBlocksRefusedTokenReinstatement(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		refuseA := make(chan struct{})
		releaseFlight3 := make(chan struct{})
		var calls atomic.Int32
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "oauth2.googleapis.com" {
					switch calls.Add(1) {
					case 1:
						return tokenReply("tok-A"), nil
					case 2:
						return tokenReply("tok-B"), nil
					case 3:
						<-releaseFlight3
						return tokenReply("tok-A"), nil
					default:
						return tokenReply("tok-C"), nil
					}
				}
				if r.Header.Get("Authorization") == "Bearer tok-A" {
					<-refuseA
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"revoked"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"name":"messages/ok"}`)),
				}, nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		// Send starts with tok-A and blocks at FCM.
		sent := make(chan error, 1)
		go func() {
			_, err := client.Send(t.Context(), fcm.NewMessage().Token("dev"))
			sent <- err
		}()
		synctest.Wait()

		// Cache rotates to tok-B after tok-A expires.
		time.Sleep(time.Hour)
		if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-B" {
			t.Fatalf("rotation AccessToken = (%q, %v), want tok-B", got, err)
		}

		// tok-B expires and a new exchange (call 3) starts before tok-A's 401 arrives.
		time.Sleep(time.Hour)
		waiterGot := make(chan string, 1)
		waiterErr := make(chan error, 1)
		go func() {
			tok, err := client.AccessToken(t.Context())
			waiterGot <- tok
			waiterErr <- err
		}()
		synctest.Wait()

		// Delayed 401 for tok-A arrives while call 3 is still in flight.
		close(refuseA)
		synctest.Wait()

		// Call 3 returns the refused tok-A; it must not reinstate tok-A or hand it to waiters.
		close(releaseFlight3)
		if err := <-sent; err != nil {
			t.Errorf("send after delayed 401: %v", err)
		}
		if err := <-waiterErr; err != nil {
			t.Errorf("waiter err = %v", err)
		}
		if got := <-waiterGot; got != "tok-C" {
			t.Errorf("waiter got %q, want tok-C (must not receive refused tok-A)", got)
		}
		if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-C" {
			t.Errorf("cached token = (%q, %v), want tok-C", got, err)
		}
	})
}

func TestDelayed401DuringDifferentTokenRefreshBlocksReinstatement(t *testing.T) {
	account := syntheticServiceAccount(t)
	synctest.Test(t, func(t *testing.T) {
		refuseA := make(chan struct{})
		refuseB := make(chan struct{})
		releaseBRefresh := make(chan struct{})
		var calls atomic.Int32
		client, err := fcm.NewClient(account, fcm.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "oauth2.googleapis.com" {
					switch calls.Add(1) {
					case 1:
						return tokenReply("tok-A"), nil
					case 2:
						return tokenReply("tok-B"), nil
					case 3:
						<-releaseBRefresh
						return tokenReply("tok-A"), nil
					default:
						return tokenReply("tok-C"), nil
					}
				}
				switch r.Header.Get("Authorization") {
				case "Bearer tok-A":
					<-refuseA
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"revoked"}}`)),
					}, nil
				case "Bearer tok-B":
					<-refuseB
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"revoked"}}`)),
					}, nil
				default:
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"name":"messages/ok"}`)),
					}, nil
				}
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		// Send 1 uses tok-A and blocks at FCM.
		sentA := make(chan error, 1)
		go func() {
			_, err := client.Send(t.Context(), fcm.NewMessage().Token("dev-a"))
			sentA <- err
		}()
		synctest.Wait()

		// Cache rotates to tok-B; Send 2 uses tok-B and blocks at FCM.
		time.Sleep(time.Hour)
		sentB := make(chan error, 1)
		go func() {
			_, err := client.Send(t.Context(), fcm.NewMessage().Token("dev-b"))
			sentB <- err
		}()
		synctest.Wait()

		// Send 2 gets 401 for tok-B, clearing the cache and starting refresh call 3.
		close(refuseB)
		synctest.Wait()

		// Delayed 401 for tok-A arrives while tok-B's refresh (call 3) is still in flight.
		close(refuseA)
		synctest.Wait()

		// Call 3 returns refused tok-A; it must not reinstate tok-A or hand it to callers.
		close(releaseBRefresh)
		if err := <-sentA; err != nil {
			t.Errorf("send A after refresh: %v", err)
		}
		if err := <-sentB; err != nil {
			t.Errorf("send B after refresh: %v", err)
		}
		if got, err := client.AccessToken(t.Context()); err != nil || got != "tok-C" {
			t.Errorf("cached token = (%q, %v), want tok-C", got, err)
		}
	})
}

func tokenReply(token string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"access_token":"` + token + `","expires_in":3600}`)),
	}
}

func TestRetryAfterStrictDatesRFC850AndPostResponseClock(t *testing.T) {
	t.Parallel()
	check := func(val string, wantOK bool, wantDur time.Duration) {
		t.Helper()
		resp := fcm.HTTPResponse{
			Status:  429,
			Headers: http.Header{"Retry-After": []string{val}},
			Body:    []byte(`{"error":{"message":"Quota exceeded."}}`),
		}
		se := fcm.SendErrorFromReply(429, resp, frozenUnix)
		got, ok := se.RetryAfter()
		if ok != wantOK || (wantOK && got != wantDur) {
			t.Errorf("Retry-After %q = (%v, %v), want (%v, %v)", val, got, ok, wantDur, wantOK)
		}
	}
	// Impossible clock fields, invalid dates, wrong weekday/zone, and non-digit delays rejected.
	check("Thu, 01 Jan 2026 99:00:00 GMT", false, 0)
	check("Thu, 01 Jan 2026 00:60:00 GMT", false, 0)
	check("Mon, 30 Feb 2026 00:02:00 GMT", false, 0)
	check("Thu, 01 Jan 2026 00:02:00 GMT extra", false, 0)
	check("Friday, 01-Jan-26 00:02:00 GMT", false, 0)
	check("Thursday, 01-Jan-26 00:02:00 XYZ", false, 0)
	check("Fri, 01 Jan 2026 00:02:00 GMT", false, 0)
	check("Fri Jan  1 00:02:00 2026", false, 0)
	check("1.5", false, 0)
	check("1e2", false, 0)
	check("1_000", false, 0)
	check("0x10", false, 0)
	check("+30", false, 0)
	check("\u00a030", false, 0)
	check("Thu, 01 Jan 2026 00:02:00.1 GMT", false, 0)
	check("Thu Jan 1 00:02:00 2026", false, 0)
	check("  30\t", true, 30*time.Second)
	// Valid IMF-fixdate, RFC 850, and ANSI C HTTP dates supported.
	check("Thursday, 01-Jan-26 00:02:00 GMT", true, 120*time.Second)
	check("Thu Jan  1 00:02:00 2026", true, 120*time.Second)
	check("Thu Jan 01 00:02:00 2026", true, 120*time.Second)
	// RFC 9110 §5.6.7 relative 50-year cutoff for RFC 850 two-digit years.
	// At frozenUnix (2026-01-01 00:00:00Z):
	// - 2076-01-01 (exactly +50y, Wednesday) stays in 2076.
	// - 02-Jan-76 is >50y in the future so it resolves to 1976 (Friday, past -> 0s).
	// - Thursday 02-Jan-76 (2076's weekday) is rejected because 1976-01-02 was Friday.
	dur50y := time.Date(2076, 1, 1, 0, 0, 0, 0, time.UTC).Sub(time.Unix(frozenUnix, 0).UTC())
	check("Wednesday, 01-Jan-76 00:00:00 GMT", true, dur50y)
	check("Friday, 02-Jan-76 00:00:00 GMT", true, 0)
	check("Thursday, 02-Jan-76 00:00:00 GMT", false, 0)
	// At 2076-01-01, two-digit year 26 on 01-Jan is exactly +50y (2126, Tuesday),
	// crossing into the next century.
	now2076 := time.Date(2076, 1, 1, 0, 0, 0, 0, time.UTC)
	target2126 := time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC)
	se2076 := fcm.SendErrorFromReply(429, fcm.HTTPResponse{
		Status:  429,
		Headers: http.Header{"Retry-After": []string{"Tuesday, 01-Jan-26 00:00:00 GMT"}},
		Body:    []byte(`{"error":{"message":"Quota exceeded."}}`),
	}, uint64(now2076.Unix()))
	if got, ok := se2076.RetryAfter(); !ok || got != target2126.Sub(now2076) {
		t.Errorf("RFC 850 exact +50y across century = (%v, %v), want (%v, true)", got, ok, target2126.Sub(now2076))
	}
	// At 2090-01-01, two-digit year 10 resolves to 2110 (+20y), not 2010.
	now2090 := time.Date(2090, 1, 1, 0, 0, 0, 0, time.UTC)
	target2110 := time.Date(2110, 1, 1, 0, 0, 0, 0, time.UTC)
	se2090 := fcm.SendErrorFromReply(429, fcm.HTTPResponse{
		Status:  429,
		Headers: http.Header{"Retry-After": []string{target2110.Format("Monday, 02-Jan-06 15:04:05 GMT")}},
		Body:    []byte(`{"error":{"message":"Quota exceeded."}}`),
	}, uint64(now2090.Unix()))
	if got, ok := se2090.RetryAfter(); !ok || got != target2110.Sub(now2090) {
		t.Errorf("RFC 850 year-10 at 2090 = (%v, %v), want (%v, true)", got, ok, target2110.Sub(now2090))
	}
	// Delivery computes RetryAfter from post-response clock, not pre-auth clock.
	now := atomic.Int64{}
	now.Store(frozenUnix)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok-clk","expires_in":3600}`))
			return
		}
		// Advance clock by 30s while FCM request is in flight.
		now.Add(30)
		w.Header().Set("Retry-After", "Thu, 01 Jan 2026 00:02:00 GMT")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"Quota exceeded."}}`))
	}))
	defer srv.Close()
	c, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithFCMEndpoint(srv.URL+"/v1"),
		fcm.WithTokenEndpoint(srv.URL+"/token"),
		fcm.WithClock(func() time.Time { return time.Unix(now.Load(), 0).UTC() }),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
	var se *fcm.SendError
	if !errors.As(err, &se) {
		t.Fatalf("got %v, want *SendError", err)
	}
	if d, ok := se.RetryAfter(); !ok || d != 90*time.Second {
		t.Fatalf("post-response RetryAfter = (%v, %v), want (90s, true)", d, ok)
	}
}

func TestTargetWasInvalidLinearTimeAdversarial(t *testing.T) {
	t.Parallel()
	// 64 KiB of repeated "not valid " with no "token" would blow up O(n^2) scanners.
	payload := strings.Repeat("not valid ", 6500)
	start := time.Now()
	se := fcm.NewSendError(fcm.KindInvalidMessage, payload)
	elapsed := time.Since(start)
	if se.IsInvalidToken() {
		t.Fatal("expected IsInvalidToken false")
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("targetWasInvalid took too long (%v) on 64 KiB adversarial input", elapsed)
	}
}
