package laravelfcm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/notification"
	"go.laravel.com/notificationtest"

	"github.com/bowerbird-si/laravel-go-fcm"
	"github.com/bowerbird-si/laravel-go-fcm/fcmtest"
	"github.com/bowerbird-si/laravel-go-fcm/laravelfcm"
)

const badKeyWithMarker = `{"type":"authorized_user","private_key":"SYNTHETIC-KEY-MATERIAL-MARKER"}`

func TestWithoutCredentialsAppBootsOutsideProductionAndFailsOnSend(t *testing.T) {
	t.Parallel()
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
	})
	svc := laravelfcm.From(app.Context())
	if svc.ConfigError() == nil || !strings.Contains(svc.ConfigError().Error(), "FCM_CREDENTIALS is not set") {
		t.Fatalf("ConfigError = %v", svc.ConfigError())
	}
	_, err := laravelfcm.Send(app.Context(), fcm.NewMessage().Token("dev"))
	if err == nil || !strings.Contains(err.Error(), "FCM_CREDENTIALS is not set") {
		t.Fatalf("Send err = %v", err)
	}
}

func TestProductionBootRequiresUsableCredentialsAndRefusesFakes(t *testing.T) {
	t.Parallel()

	prodCfg := func() *config.Config {
		c := laraveltest.Config()
		c.App.Env = config.Production
		return c
	}

	// Missing credentials stops boot.
	_, err := laravel.New(laravel.Options{
		Config:   prodCfg(),
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{laravelfcm.New()},
	})
	if err == nil || !strings.Contains(err.Error(), "FCM_CREDENTIALS is not set") {
		t.Fatalf("missing key in prod: got %v", err)
	}

	// Unusable credentials stops boot and does NOT echo secret marker.
	_, err = laravel.New(laravel.Options{
		Config:   prodCfg(),
		Env:      config.NewEnv(map[string]string{"FCM_CREDENTIALS": badKeyWithMarker}),
		Packages: []laravel.Package{laravelfcm.New()},
	})
	if err == nil || !strings.Contains(err.Error(), "its `type` is not `service_account`") {
		t.Fatalf("bad key in prod: got %v", err)
	}
	if strings.Contains(err.Error(), "SYNTHETIC-KEY-MATERIAL-MARKER") {
		t.Fatalf("production boot error leaked secret: %v", err)
	}

	// Testing fake is refused in production.
	_, err = laravel.New(laravel.Options{
		Config: prodCfg(),
		Env:    config.NewEnv(nil),
		Packages: []laravel.Package{
			laravelfcm.New(func(cfg *laravelfcm.Config) {
				cfg.Sender = fcmtest.New()
			}),
		},
	})
	if err == nil || !strings.Contains(err.Error(), "testing fake") {
		t.Fatalf("fake in prod: got %v", err)
	}

	// Valid key file boots cleanly in production.
	keyPath := credentialsFileForProject(t, "synthetic-project-123")
	_, err = laravel.New(laravel.Options{
		Config:   prodCfg(),
		Env:      config.NewEnv(map[string]string{"FCM_CREDENTIALS": keyPath}),
		Packages: []laravel.Package{laravelfcm.New()},
	})
	if err != nil {
		t.Fatalf("valid key in prod failed to boot: %v", err)
	}
}

func TestInvalidSettingsStopBootInEveryEnvironment(t *testing.T) {
	t.Parallel()
	cases := []struct {
		key, val, want string
	}{
		{"FCM_ENDPOINT", "http://fcm.googleapis.com/v1/", "FCM_ENDPOINT"},
		{"FCM_TOKEN_ENDPOINT", "http://localhost:8080/token", "FCM_TOKEN_ENDPOINT"},
		{"FCM_TIMEOUT", "0", "FCM_TIMEOUT"},
		{"FCM_TIMEOUT", "-5s", "FCM_TIMEOUT"},
		{"FCM_CONNECT_TIMEOUT", "0", "FCM_CONNECT_TIMEOUT"},
		{"FCM_CONNECT_TIMEOUT", "notaduration", "FCM_CONNECT_TIMEOUT"},
		{"FCM_SENDERS", "europe", "FCM_SENDERS"},
		{"FCM_SENDERS", `a=` + badKeyWithMarker, "FCM_SENDERS"},
	}
	for _, tc := range cases {
		_, err := laravel.New(laravel.Options{
			Config:   laraveltest.Config(),
			Env:      config.NewEnv(map[string]string{tc.key: tc.val}),
			Packages: []laravel.Package{laravelfcm.New()},
		})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s=%q: got %v, want %q", tc.key, tc.val, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "SYNTHETIC-KEY-MATERIAL-MARKER") {
			t.Errorf("%s=%q leaked secret: %v", tc.key, tc.val, err)
		}
	}

	// Valid FCM_TIMEOUT and FCM_CONNECT_TIMEOUT in both integer seconds and duration forms boot.
	for _, envVars := range []map[string]string{
		{"FCM_TIMEOUT": "15", "FCM_CONNECT_TIMEOUT": "5"},
		{"FCM_TIMEOUT": "15s", "FCM_CONNECT_TIMEOUT": "2500ms"},
	} {
		_, err := laravel.New(laravel.Options{
			Config:   laraveltest.Config(),
			Env:      config.NewEnv(envVars),
			Packages: []laravel.Package{laravelfcm.New()},
		})
		if err != nil {
			t.Errorf("valid timeouts %v failed: %v", envVars, err)
		}
	}
}

func TestCredentialsConfigAndServiceNeverLeakSecrets(t *testing.T) {
	t.Parallel()
	const secret = "SECRET-KEY-DO-NOT-SHOW"
	credsFile := laravelfcm.CredentialsFile("/secret/path/" + secret + ".json")
	credsJSON := laravelfcm.CredentialsJSON(`{"private_key":"` + secret + `"}`)

	var cfg laravelfcm.Config
	cfg.Credentials = credsJSON
	cfg.Endpoint = "https://user:" + secret + "@example.com/v1"
	cfg.Senders = map[string]laravelfcm.Credentials{"eu": credsFile}

	var slogBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&slogBuf, nil))
	logger.Info("fcm", "credsFile", credsFile, "credsJSON", credsJSON, "cfg", cfg)

	jsonFile, _ := json.Marshal(credsFile)
	jsonRaw, _ := json.Marshal(credsJSON)
	txtFile, _ := credsFile.MarshalText()

	outputs := []string{
		credsFile.String(),
		fmt.Sprintf("%v %+v %#v", credsFile, credsFile, credsFile),
		credsJSON.String(),
		fmt.Sprintf("%v %+v %#v", credsJSON, credsJSON, credsJSON),
		cfg.String(),
		fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg),
		slogBuf.String(),
		string(jsonFile),
		string(jsonRaw),
		string(txtFile),
	}
	for i, out := range outputs {
		if strings.Contains(out, secret) {
			t.Errorf("output[%d] leaked secret: %s", i, out)
		}
	}

	// Unreadable named sender file never repeats path in error or Service formatting.
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
	}, laraveltest.Env(map[string]string{
		"FCM_SENDERS": "europe=SYNTHETIC-NOT-A-PATH-" + secret,
	}))
	svc := laravelfcm.From(app.Context())
	_, err := svc.Sender("europe")
	if !errors.Is(err, fcm.ErrCredentialsFile) {
		t.Fatalf("got %v, want ErrCredentialsFile", err)
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(fmt.Sprintf("%+v", svc), secret) {
		t.Fatalf("named sender leaked path: err=%v svc=%+v", err, svc)
	}

	// Unknown sender names the missing sender.
	_, err = svc.Sender("unknown-region")
	if err == nil || !strings.Contains(err.Error(), `"unknown-region"`) {
		t.Fatalf("unknown sender err = %v", err)
	}
}

func TestFakeInstallAndTestingEnvironmentGuard(t *testing.T) {
	t.Parallel()
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
	})
	fake := laravelfcm.Fake(app)
	fake.FailToken("expired-tok", fcmtest.FailureNotFound)
	events := eventtest.New(app)

	msg := fcm.NewMessage().Notification(fcm.NewNotification().Title("Welcome"))
	err := notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(tokenNotifiable{
		tokens: laravelfcm.Tokens("good-tok", "expired-tok"),
	}))
	if err != nil {
		t.Fatalf("Send with fake: %v", err)
	}
	fake.AssertSentTimes(t, 2)
	fake.AssertSentToToken(t, "good-tok", func(m fcmtest.SentMessage) bool { return m.Title() == "Welcome" })
	events.AssertDispatchedTimes[laravelfcm.NotificationFailed](1)
	ev := events.Dispatched[laravelfcm.NotificationFailed]()[0]
	if !ev.IsUnregisteredToken() {
		t.Fatal("expected IsUnregisteredToken true on FailureNotFound")
	}

	// Non-testing environments refuse InstallFake.
	keyPath := credentialsFileForProject(t, "synthetic-project-123")
	for _, envName := range []config.Environment{config.Production, config.Local} {
		cfg := laraveltest.Config()
		cfg.App.Env = envName
		a, err := laravel.New(laravel.Options{
			Config:   cfg,
			Env:      config.NewEnv(map[string]string{"FCM_CREDENTIALS": keyPath}),
			Packages: []laravel.Package{laravelfcm.New()},
		})
		if err != nil {
			t.Fatalf("laravel.New(%s): %v", envName, err)
		}
		_, fakeErr := laravelfcm.From(a.Context(context.Background())).InstallFake()
		_ = a.Close()
		if fakeErr == nil || !strings.Contains(fakeErr.Error(), "APP_ENV=testing") {
			t.Errorf("InstallFake in %s: got %v, want APP_ENV=testing error", envName, fakeErr)
		}
	}
}

func TestQueuedNotificationsRoundTripBothChannels(t *testing.T) {
	t.Parallel()
	srv := startMockFCMServer(t, mockStep{
		status: 200,
		body:   `{"name":"projects/conformance-synthetic-project/messages/queued"}`,
	})
	app := newConformanceApp(t, srv)

	// Queue with sync queue connection (laraveltest default) exercises full
	// encoding/json/v2 serialization + APP_KEY encryption + job delivery!
	tokMsg := fcm.NewMessage().
		Notification(fcm.NewNotification().Title("Queued Push")).
		Data(map[string]string{"order": "42"}).
		UsingClient("custom")

	if err := notification.Queue(app.Context(), singleMessageNotification{msg: tokMsg}, any(tokenNotifiable{
		tokens: laravelfcm.Tokens("tok-1", "tok-2"),
	})); err != nil {
		t.Fatalf("Queue token notification: %v", err)
	}

	topMsg := laravelfcm.ToTopic(
		fcm.NewMessage().
			Topic("news").
			Notification(fcm.NewNotification().Title("Queued Topic")),
	)
	if err := notification.Queue(app.Context(), singleMessageNotification{msg: topMsg}, any(modelWithIgnoredTopicRoute{})); err != nil {
		t.Fatalf("Queue topic notification: %v", err)
	}

	reqs := srv.fcmRequests()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 delivered queued requests (2 tokens + 1 topic), got %d", len(reqs))
	}
	// Verify custom sender survived JSON serialization + queue round-trip.
	customCount := 0
	for _, r := range reqs {
		if r.project() == "custom-synthetic-project" {
			customCount++
		}
	}
	if customCount != 2 {
		t.Fatalf("expected 2 requests on custom-synthetic-project, got %d", customCount)
	}

	// Verify notificationtest.New records queued messages cleanly and validates them.
	sent := notificationtest.New(app)
	badMsg := fcm.NewMessage().Data(map[string]string{"from": "reserved"})
	if err := notification.Queue(app.Context(), singleMessageNotification{msg: badMsg}, any(tokenNotifiable{
		tokens: laravelfcm.OneToken("tok-1"),
	})); !errors.Is(err, fcm.ErrReservedDataKey) {
		t.Fatalf("expected Validate() to fail before queueing, got %v", err)
	}
	sent.AssertNothingSent()
}

func TestSafetyTopicRouteWinsAndRefusedTokenRecovers(t *testing.T) {
	t.Parallel()

	// Topic route wins over message token, condition, fid, and custom topic.
	srv := startMockFCMServer(t, mockStep{
		status: 200,
		body:   `{"name":"projects/conformance-synthetic-project/messages/1"}`,
	})
	app := newConformanceApp(t, srv)
	hijacked := fcm.NewMessage().
		Token("hijack-token").
		Condition("'hijack' in topics").
		Custom(map[string]any{"fid": "hijack-fid", "topic": "hijack-topic"}).
		Notification(fcm.NewNotification().Title("Safe"))

	routes := notification.Routes{laravelfcm.TopicChannelName: laravelfcm.Topic("routed-topic")}
	if err := notification.Send(app.Context(), singleMessageNotification{msg: laravelfcm.ToTopic(hijacked)}, any(routes)); err != nil {
		t.Fatalf("Send topic: %v", err)
	}
	body := string(srv.fcmRequests()[0].body)
	for _, bad := range []string{"hijack-token", "hijack-fid", "hijack-topic", `"condition"`} {
		if strings.Contains(body, bad) {
			t.Errorf("wire payload leaked %s: %s", bad, body)
		}
	}
	if !strings.Contains(body, `"topic":"routed-topic"`) {
		t.Errorf("wire payload missing routed-topic: %s", body)
	}

	// Refused access token recovers on retry and does not break the sender.
	var tokSeq atomic.Int32
	var fcmHits atomic.Int32
	retrySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			n := tokSeq.Add(1)
			_, _ = fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":3600}`, n)
			return
		}
		fcmHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer tok-1" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"expired"}}`))
			return
		}
		_, _ = io.WriteString(w, `{"name":"projects/conformance-synthetic-project/messages/ok"}`)
	}))
	defer retrySrv.Close()

	keyPath := credentialsFileForProject(t, "conformance-synthetic-project")
	retryApp := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
	}, laraveltest.Env(map[string]string{
		"FCM_CREDENTIALS":    keyPath,
		"FCM_ENDPOINT":       retrySrv.URL + "/v1/",
		"FCM_TOKEN_ENDPOINT": retrySrv.URL + "/token",
	}))
	if _, err := laravelfcm.Send(retryApp.Context(), fcm.NewMessage().Token("dev")); err != nil {
		t.Fatalf("expected recovery after refused token, got %v", err)
	}
	if tokSeq.Load() != 2 || fcmHits.Load() != 2 {
		t.Fatalf("tokSeq=%d fcmHits=%d, want 2/2", tokSeq.Load(), fcmHits.Load())
	}
}

func TestCookbookForgetExpiredTokensListener(t *testing.T) {
	t.Parallel()
	srv := startMockFCMServer(t, mockStep{
		status: 200,
		body:   `{"name":"projects/conformance-synthetic-project/messages/1"}`,
	})
	srv.answerFor("stale-device-token", mockStep{
		status: 404,
		body:   `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`,
	})

	var forgotten []string
	keyPath := credentialsFileForProject(t, "conformance-synthetic-project")
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
		Listeners: []laravel.Listener{
			laravel.Listen(func(_ context.Context, e laravelfcm.NotificationFailed) error {
				if tok, ok := e.Token(); ok && e.IsUnregisteredToken() {
					forgotten = append(forgotten, tok)
				}
				return nil
			}),
		},
	}, laraveltest.Env(map[string]string{
		"FCM_CREDENTIALS":    keyPath,
		"FCM_ENDPOINT":       srv.srv.URL + "/v1/",
		"FCM_TOKEN_ENDPOINT": srv.srv.URL + "/token",
	}))

	msg := fcm.NewMessage().
		Notification(fcm.NewNotification().
			Title("Account Activated").
			Body("Your account has been activated.")).
		Data(map[string]string{"user_id": "42"})

	err := notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(tokenNotifiable{
		tokens: laravelfcm.Tokens("healthy-device-token", "stale-device-token"),
	}))
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(forgotten) != 1 || forgotten[0] != "stale-device-token" {
		t.Fatalf("forgotten = %v, want [stale-device-token]", forgotten)
	}
}

func TestPackageReusableAcrossParallelApplications(t *testing.T) {
	t.Parallel()
	pkg := laravelfcm.New(func(cfg *laravelfcm.Config) {
		cfg.Timeout = 5 * time.Second
	})
	app1 := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{pkg}})
	app2 := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{pkg}})
	f1 := laravelfcm.Fake(app1)
	f2 := laravelfcm.Fake(app2)

	_, err := laravelfcm.Send(app1.Context(), fcm.NewMessage().Token("only-in-app1"))
	if err != nil {
		t.Fatal(err)
	}
	f1.AssertSentTimes(t, 1)
	f2.AssertNothingSent(t)
}

func TestDeviceChannelSkipsModelWithoutFCMTokens(t *testing.T) {
	t.Parallel()
	srv := startMockFCMServer(t, mockStep{status: 200, body: `{"name":"projects/conformance-synthetic-project/messages/1"}`})
	app := newConformanceApp(t, srv)

	type plainModel struct{ ID int }
	msg := fcm.NewMessage().Notification(fcm.NewNotification().Title("Hi"))
	if err := notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(plainModel{ID: 1})); err != nil {
		t.Fatalf("plain model without FCMTokens() should skip without error, got %v", err)
	}
	if len(srv.fcmRequests()) != 0 {
		t.Fatalf("expected 0 HTTP requests, got %d", len(srv.fcmRequests()))
	}
}

func TestDeviceChannelChunksBeforeFilteringEmptyTokens(t *testing.T) {
	t.Parallel()
	srv := startMockFCMServer(t, mockStep{status: 200, body: `{"name":"projects/conformance-synthetic-project/messages/1"}`})
	app := newConformanceApp(t, srv)

	// 500 empty tokens in chunk 1 followed by 1 valid token in chunk 2: PHP rejects
	// chunk 1 with InvalidArgument before sending anything.
	tokens := make([]string, fcm.TokensPerRequest+1)
	tokens[fcm.TokensPerRequest] = "valid-tok-in-chunk-2"

	msg := fcm.NewMessage().Notification(fcm.NewNotification().Title("Hi"))
	err := notification.Send(app.Context(), singleMessageNotification{msg: msg}, any(tokenNotifiable{
		tokens: laravelfcm.Tokens(tokens...),
	}))
	if !errors.Is(err, fcm.ErrNoRegistrationTokens) {
		t.Fatalf("got %v, want ErrNoRegistrationTokens", err)
	}
	if len(srv.fcmRequests()) != 0 {
		t.Fatalf("expected 0 HTTP requests before chunk 1 failure, got %d", len(srv.fcmRequests()))
	}
}

func TestServiceSendAllMixedSendersPreservesOrderAndProjectIsolation(t *testing.T) {
	t.Parallel()
	srv := startMockFCMServer(t, mockStep{status: 200, body: `{"name":"projects/ok/messages/1"}`})
	app := newConformanceApp(t, srv)

	msgs := []fcm.Message{
		fcm.NewMessage().Topic("shared-topic"),
		fcm.NewMessage().Topic("shared-topic").UsingClient("custom"),
		fcm.NewMessage().Token("dev-default"),
	}
	rep, err := laravelfcm.From(app.Context()).SendAll(app.Context(), msgs)
	if err != nil {
		t.Fatalf("SendAll mixed: %v", err)
	}
	if rep.Count() != 3 || rep.HasFailures() {
		t.Fatalf("count=%d hasFailures=%v", rep.Count(), rep.HasFailures())
	}
	// Order matches input indices [0, 1, 2].
	if rep.Items()[0].Target() != fcm.TopicTarget("shared-topic") ||
		rep.Items()[1].Target() != fcm.TopicTarget("shared-topic") ||
		rep.Items()[2].Target() != fcm.TokenTarget("dev-default") {
		t.Fatalf("unexpected target order: %+v", rep.Items())
	}
	var defaultHits, customHits int
	for _, r := range srv.fcmRequests() {
		switch r.project() {
		case "conformance-synthetic-project":
			defaultHits++
		case "custom-synthetic-project":
			customHits++
		}
	}
	if defaultHits != 2 || customHits != 1 {
		t.Fatalf("defaultHits=%d customHits=%d, want 2/1", defaultHits, customHits)
	}

	// Unknown sender on a later message fails the batch before sending anything.
	before := len(srv.fcmRequests())
	_, err = laravelfcm.From(app.Context()).SendAll(app.Context(), []fcm.Message{
		fcm.NewMessage().Token("ok"),
		fcm.NewMessage().Token("bad").UsingClient("missing-project"),
	})
	if err == nil || !strings.Contains(err.Error(), "missing-project") {
		t.Fatalf("expected unknown sender error, got %v", err)
	}
	if len(srv.fcmRequests()) != before {
		t.Fatal("mixed batch with unknown sender sent requests before failing")
	}

	// Validation failure on a later message in a mixed batch fails before sending anything.
	_, err = laravelfcm.From(app.Context()).SendAll(app.Context(), []fcm.Message{
		fcm.NewMessage().Token("ok"),
		fcm.NewMessage().Token("bad").UsingClient("custom").Data(map[string]string{"from": "reserved"}),
	})
	if !errors.Is(err, fcm.ErrReservedDataKey) {
		t.Fatalf("expected ErrReservedDataKey, got %v", err)
	}
	if len(srv.fcmRequests()) != before {
		t.Fatal("mixed batch with invalid later message sent requests before failing")
	}
}

type deliveryLog struct {
	Project string
	Route   laravelfcm.DeviceTokens
}

func (d deliveryLog) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("project", d.Project),
		slog.Any("route", d.Route),
	)
}

func TestConfigJSONAndDeviceTokensDebugRedaction(t *testing.T) {
	t.Parallel()
	const secret = "URL_CREDENTIAL_SECRET_999"
	cfg := laravelfcm.Config{
		Credentials:   laravelfcm.CredentialsJSON(`{"private_key":"` + secret + `"}`),
		Endpoint:      "https://user:" + secret + "@example.com/v1",
		TokenEndpoint: "https://user:" + secret + "@oauth.example.com/token",
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal Config: %v", err)
	}
	cfgText, err := cfg.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText Config: %v", err)
	}
	for _, out := range []string{string(cfgJSON), string(cfgText)} {
		if strings.Contains(out, secret) {
			t.Errorf("Config serialization leaked secret: %s", out)
		}
	}

	// DeviceTokens hides raw tokens in %v, %+v, %#v, and slog JSON/text,
	// while MarshalJSON/UnmarshalJSON preserves tokens for encrypted queues.
	const rawTok = "SENSITIVE_DEVICE_TOKEN_ABC"
	dt := laravelfcm.Tokens(rawTok, "OTHER_TOKEN_XYZ")
	var slogBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&slogBuf, nil)).Info("route", "tokens", dt)
	for _, out := range []string{
		dt.String(),
		dt.GoString(),
		fmt.Sprintf("%v", dt),
		fmt.Sprintf("%+v", dt),
		fmt.Sprintf("%#v", dt),
		slogBuf.String(),
	} {
		if strings.Contains(out, rawTok) {
			t.Errorf("DeviceTokens formatting/logging leaked token: %s", out)
		}
	}
	slogBuf.Reset()
	slog.New(slog.NewJSONHandler(&slogBuf, nil)).
		Info("FCM delivery", "delivery", deliveryLog{Project: "test-project", Route: dt})
	if !strings.Contains(slogBuf.String(), `"route":"fcm(2 tokens)"`) || strings.Contains(slogBuf.String(), rawTok) {
		t.Error("the delivery log did not summarize the nested route")
	}

	queueJSON, err := json.Marshal(dt)
	if err != nil {
		t.Fatalf("Marshal DeviceTokens: %v", err)
	}
	var restored laravelfcm.DeviceTokens
	if err := json.Unmarshal(queueJSON, &restored); err != nil {
		t.Fatalf("Unmarshal DeviceTokens: %v", err)
	}
	if restored != dt {
		t.Fatalf("DeviceTokens queue round-trip mismatch: %v != %v", restored.Slice(), dt.Slice())
	}
}
