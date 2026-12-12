package fcm_test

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
	"testing"

	"github.com/bowerbird-si/laravel-go-fcm"
)

func TestServiceAccountAndClientNeverLeakSecrets(t *testing.T) {
	t.Parallel()
	acct := syntheticServiceAccount(t)
	// Grab a distinctive substring from the synthetic PEM key.
	const keySnippet = "MIIEvAIBADANBgkqhkiG9w0BAQEFAASCBKYwggSi"

	var slogBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&slogBuf, nil))
	logger.Info("account", "sa", acct)

	jsonBytes, err := json.Marshal(acct)
	if err != nil {
		t.Fatalf("Marshal ServiceAccount: %v", err)
	}
	textBytes, err := acct.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText ServiceAccount: %v", err)
	}

	client, err := fcm.NewClient(acct)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	outputs := []string{
		acct.String(),
		fmt.Sprintf("%v", acct),
		fmt.Sprintf("%+v", acct),
		fmt.Sprintf("%#v", acct),
		slogBuf.String(),
		string(jsonBytes),
		string(textBytes),
		client.String(),
		fmt.Sprintf("%v", client),
		fmt.Sprintf("%+v", client),
		fmt.Sprintf("%#v", client),
	}
	for i, out := range outputs {
		if strings.Contains(out, keySnippet) || strings.Contains(out, "BEGIN PRIVATE KEY") {
			t.Errorf("output[%d] leaked private key: %s", i, out)
		}
	}

	// Bad credentials error never echoes secret values.
	const marker = "SECRET_MARKER_DO_NOT_ECHO"
	badJSON := fmt.Sprintf(`{"type":%q,"project_id":%q,"private_key":%q}`, marker, marker, marker)
	_, err = fcm.ParseServiceAccount([]byte(badJSON))
	if !errors.Is(err, fcm.ErrInvalidCredentials) {
		t.Fatalf("got %v, want ErrInvalidCredentials", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatalf("credentials error leaked marker: %v", err)
	}
}

func TestEndpointValidationAndNoLeak(t *testing.T) {
	t.Parallel()
	for _, good := range []string{
		"https://fcm.googleapis.com/v1/",
		"https://example.com",
		"http://127.0.0.1:8080/v1",
		"http://[::1]:8080/token",
		"http://127.0.0.2/x",
	} {
		if _, err := fcm.NewEndpoints().WithFCM(good); err != nil {
			t.Errorf("WithFCM(%q) unexpected error: %v", good, err)
		}
	}

	for _, bad := range []string{
		"",
		"http://example.com/v1",
		"http://localhost:8080/v1",
		"http://192.168.1.2/v1",
		"ftp://127.0.0.1/x",
		"fcm.googleapis.com/v1/",
		"https://example.com/v1?secret=LEAKME",
		"https://example.com/v1#LEAKME",
		"https://user:LEAKME@example.com/v1",
		"http://[::1%25eth0]:8080/v1",
	} {
		_, err := fcm.NewEndpoints().WithFCM(bad)
		if !errors.Is(err, fcm.ErrInvalidEndpoint) {
			t.Errorf("WithFCM(%q) = %v, want ErrInvalidEndpoint", bad, err)
			continue
		}
		if strings.Contains(err.Error(), "LEAKME") || strings.Contains(err.Error(), "example.com") {
			t.Errorf("endpoint error leaked URL %q: %v", bad, err)
		}
	}
}

func TestLoopbackHTTPBypassesProxy(t *testing.T) {
	// Not parallel: modifies HTTP_PROXY for this test.
	var proxyHit bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHit = true
		w.WriteHeader(http.StatusTeapot)
	}))
	defer proxySrv.Close()

	fcmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"loopback-token","expires_in":3600}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"projects/conformance-synthetic-project/messages/direct"}`))
	}))
	defer fcmSrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	c, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithFCMEndpoint(fcmSrv.URL+"/v1"),
		fcm.WithTokenEndpoint(fcmSrv.URL+"/token"),
	)
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Send(context.Background(), fcm.NewMessage().Token("dev"))
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res["name"] != "projects/conformance-synthetic-project/messages/direct" {
		t.Fatalf("unexpected res: %v", res)
	}
	if proxyHit {
		t.Fatal("loopback http request went through HTTP_PROXY!")
	}
}

func TestRedirectNotFollowedAndOversizeReplyRejected(t *testing.T) {
	t.Parallel()
	var secondHit bool
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondHit = true
		_, _ = w.Write([]byte(`{"name":"should-not-reach"}`))
	}))
	defer targetSrv.Close()

	fcmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok-redir","expires_in":3600}`))
			return
		}
		if r.URL.Query().Get("oversize") == "" && strings.Contains(r.URL.Path, "messages:send") {
			http.Redirect(w, r, targetSrv.URL, http.StatusFound)
			return
		}
	}))
	defer fcmSrv.Close()

	c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(fcmSrv.URL+"/v1"), fcm.WithTokenEndpoint(fcmSrv.URL+"/token"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Send(context.Background(), fcm.NewMessage().Token("dev"))
	if !errors.Is(err, fcm.ErrMessaging) {
		t.Fatalf("redirect err = %v, want ErrMessaging", err)
	}
	if secondHit {
		t.Fatal("client followed 302 redirect")
	}

	// Oversize 400 body is not quoted.
	oversizeBody := append(bytes.Repeat([]byte("X"), fcm.MaxResponseBytes), []byte("SECRET_TAIL")...)
	se := fcm.SendErrorFromReply(400, fcm.HTTPResponse{Status: 400, Body: oversizeBody}, frozenUnix)
	if se.Message() != "the reply is longer than 64 KiB" || strings.Contains(se.Message(), "SECRET_TAIL") {
		t.Fatalf("oversize SendError message = %q", se.Message())
	}
}

func TestSecretRedactionAcrossAllSpellings(t *testing.T) {
	t.Parallel()

	t.Run("success echoing token is withheld", func(t *testing.T) {
		t.Parallel()
		const tok = "tok-secret-echo-123"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				_, _ = w.Write([]byte(`{"access_token":"` + tok + `","expires_in":3600}`))
				return
			}
			_, _ = w.Write([]byte(`{"name":"projects/p/messages/` + tok + `"}`))
		}))
		defer srv.Close()

		c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
		if err != nil {
			t.Fatal(err)
		}
		rep, err := c.SendMulticast(context.Background(), fcm.NewMessage().Notification(fcm.NewNotification().Title("Hi")), []string{"dev"})
		if err != nil {
			t.Fatalf("SendMulticast: %v", err)
		}
		item := rep.Items()[0]
		if !item.IsSuccess() || !item.IsWithheld() {
			t.Fatalf("expected success+withheld, got success=%v withheld=%v", item.IsSuccess(), item.IsWithheld())
		}
		if strings.Contains(string(item.ResultJSON()), tok) {
			t.Fatalf("withheld reply still contained token: %s", item.ResultJSON())
		}
	})

	t.Run("json whole-reply redacts escaped strings, duplicate keys, numbers, bools, nulls", func(t *testing.T) {
		t.Parallel()
		// Token spelled via \u0074 (letter 't') or escape letter \t + "oken"
		rawBody := `{"a":1,"a":"\u0074ok-abc","b":123456,"c":true,"d":null,"e":"\trest","big":999999999999999999999999999999}`
		se := fcm.SendErrorFromReply(400, fcm.HTTPResponse{Status: 400, Body: []byte(rawBody)}, frozenUnix)
		redacted := se.Without("tok-abc", "123456", "true", "null", "trest")
		for _, secret := range []string{"tok-abc", "123456", "true", "null", "trest"} {
			if strings.Contains(redacted.Message(), secret) {
				t.Errorf("redacted message leaked %q: %s", secret, redacted.Message())
			}
			if strings.Contains(string(redacted.ErrorsJSON()), secret) {
				t.Errorf("redacted errors leaked %q: %s", secret, redacted.ErrorsJSON())
			}
			if strings.Contains(fmt.Sprintf("%+v", redacted), secret) {
				t.Errorf("formatted SendError leaked %q: %+v", secret, redacted)
			}
		}
		// Unrelated duplicate member and huge number remain intact in Message.
		if !strings.Contains(redacted.Message(), `"a":1`) || !strings.Contains(redacted.Message(), `999999999999999999999999999999`) {
			t.Errorf("unrelated JSON parts altered: %s", redacted.Message())
		}
	})

	t.Run("boolean and null matches and misses in QuotesToken", func(t *testing.T) {
		t.Parallel()
		if !fcm.QuotesToken(map[string]any{"x": true}, "true") {
			t.Error("expected true match")
		}
		if fcm.QuotesToken(map[string]any{"x": true}, "false") {
			t.Error("expected false miss on true")
		}
		if !fcm.QuotesToken(map[string]any{"x": false}, "false") {
			t.Error("expected false match")
		}
		if !fcm.QuotesToken(map[string]any{"x": nil}, "null") {
			t.Error("expected null match")
		}
		if fcm.QuotesToken(map[string]any{"x": nil}, "true") {
			t.Error("expected true miss on null")
		}
		// Escape letter '\t' + "oken" spells "token" when JSON-encoded.
		if !fcm.QuotesToken(map[string]any{"x": "\token"}, "token") {
			t.Error("expected escape-induced spelling to be caught")
		}
	})

	t.Run("non-UTF-8 error body still redacts token", func(t *testing.T) {
		t.Parallel()
		const secret = "tok-binary-123"
		raw := append([]byte{0xff, 0xfe}, []byte("prefix "+secret+" suffix")...)
		raw = append(raw, 0xc3, 0x28)
		se := fcm.SendErrorFromReply(500, fcm.HTTPResponse{Status: 500, Body: raw}, frozenUnix).Without(secret)
		if strings.Contains(se.Message(), secret) {
			t.Fatalf("non-UTF-8 body leaked secret: %q", se.Message())
		}
	})

	t.Run("token spelling UNREGISTERED or invalid does not hide predicate", func(t *testing.T) {
		t.Parallel()
		body := `{"error":{"code":404,"message":"The registration token is not a valid FCM registration token.","status":"NOT_FOUND","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`
		se := fcm.SendErrorFromReply(404, fcm.HTTPResponse{Status: 404, Body: []byte(body)}, frozenUnix).Without("UNREGISTERED", "valid")
		if !se.IsUnregisteredToken() {
			t.Error("IsUnregisteredToken lost after redaction")
		}
		if !se.IsInvalidToken() {
			t.Error("IsInvalidToken lost after redaction")
		}
		if strings.Contains(string(se.ErrorsJSON()), "UNREGISTERED") {
			t.Errorf("errors leaked UNREGISTERED token: %s", se.ErrorsJSON())
		}
	})

	t.Run("bearer token syntax validation", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{
			"",
			"has space",
			"line\r\nbreak",
			"===onlypad",
			"bad=mid=pad",
			strings.Repeat("a", 4097),
		} {
			body, _ := json.Marshal(map[string]any{"access_token": bad, "expires_in": 3600})
			if _, _, err := fcm.ReadTokenReply(200, body); !errors.Is(err, fcm.ErrInvalidResponse) {
				t.Errorf("ReadTokenReply(%q) = %v, want ErrInvalidResponse", bad, err)
			}
		}
		goodBody, _ := json.Marshal(map[string]any{"access_token": "abc-._~+/123==", "expires_in": 3600})
		tok, exp, err := fcm.ReadTokenReply(200, goodBody)
		if err != nil || tok != "abc-._~+/123==" || exp != 3600 {
			t.Fatalf("ReadTokenReply valid = (%q, %d, %v)", tok, exp, err)
		}
	})

	t.Run("HTTPResponse never prints headers or body", func(t *testing.T) {
		t.Parallel()
		resp := fcm.HTTPResponse{
			Status:  200,
			Headers: http.Header{"Authorization": []string{"Bearer TOP_SECRET"}},
			Body:    []byte("BODY_SECRET"),
		}
		for _, out := range []string{resp.String(), fmt.Sprintf("%+v", resp), fmt.Sprintf("%#v", resp)} {
			if strings.Contains(out, "TOP_SECRET") || strings.Contains(out, "BODY_SECRET") {
				t.Errorf("HTTPResponse leaked secret: %s", out)
			}
		}
	})
}

func TestWithHTTPClientEnforcesLoopbackDirectRouting(t *testing.T) {
	t.Parallel()
	var proxyHit bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHit = true
		w.WriteHeader(http.StatusTeapot)
	}))
	defer proxySrv.Close()

	fcmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok-direct","expires_in":3600}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"projects/conformance-synthetic-project/messages/direct"}`))
	}))
	defer fcmSrv.Close()

	proxyURL, err := fcmSrv.Client().Transport.(*http.Transport).Proxy, error(nil)
	_ = proxyURL
	parsedProxy, err := http.NewRequest(http.MethodGet, proxySrv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	proxiedClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(parsedProxy.URL),
		},
	}
	c, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithFCMEndpoint(fcmSrv.URL+"/v1"),
		fcm.WithTokenEndpoint(fcmSrv.URL+"/token"),
		fcm.WithHTTPClient(proxiedClient),
	)
	if err != nil {
		t.Fatalf("NewClient with *http.Transport: %v", err)
	}
	if _, err := c.Send(context.Background(), fcm.NewMessage().Token("dev")); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if proxyHit {
		t.Fatal("injected *http.Client routed loopback http request through its configured proxy")
	}

	// Non-*http.Transport RoundTripper is rejected for http loopback endpoints.
	customRTClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("should not be called")
		}),
	}
	if _, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithFCMEndpoint(fcmSrv.URL+"/v1"),
		fcm.WithHTTPClient(customRTClient),
	); !errors.Is(err, fcm.ErrInvalidEndpoint) {
		t.Fatalf("custom RoundTripper on loopback http: got %v, want ErrInvalidEndpoint", err)
	}

	// Typed-nil *http.Transport does not panic and falls back safely.
	var typedNil *http.Transport
	if _, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithFCMEndpoint(fcmSrv.URL+"/v1"),
		fcm.WithTokenEndpoint(fcmSrv.URL+"/token"),
		fcm.WithHTTPClient(&http.Client{Transport: typedNil}),
	); err != nil {
		t.Fatalf("typed-nil *http.Transport failed: %v", err)
	}

	// For HTTPS endpoints, RegisterProtocol on an injected *http.Transport is preserved.
	protoCalled := false
	httpsTransport := &http.Transport{}
	httpsTransport.RegisterProtocol("https", roundTripFunc(func(req *http.Request) (*http.Response, error) {
		protoCalled = true
		if strings.HasPrefix(req.URL.String(), tokenURL) {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"tok-proto","expires_in":3600}`)),
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"name":"projects/conformance-synthetic-project/messages/proto"}`)),
			Request:    req,
		}, nil
	}))
	protoClient, err := fcm.NewClient(
		syntheticServiceAccount(t),
		fcm.WithHTTPClient(&http.Client{Transport: httpsTransport}),
	)
	if err != nil {
		t.Fatalf("NewClient RegisterProtocol: %v", err)
	}
	if _, err := protoClient.Send(context.Background(), fcm.NewMessage().Token("dev")); err != nil {
		t.Fatalf("Send via RegisterProtocol: %v", err)
	}
	if !protoCalled {
		t.Fatal("injected *http.Transport RegisterProtocol handler was dropped")
	}
}

func TestRedactionCatchesLineSeparatorsAndScientificNumbers(t *testing.T) {
	t.Parallel()
	// Go's json encoder escapes U+2028 as \u2028; secret "u2028secret" must be caught.
	if !fcm.QuotesToken(map[string]any{"msg": "\u2028secret"}, "u2028secret") {
		t.Fatal("QuotesToken missed U+2028 escape spelling")
	}
	seLS := fcm.NewSendError(fcm.KindInvalidMessage, "bad").
		WithErrors(map[string]any{"msg": "\u2028secret"}).
		Without("u2028secret")
	if strings.Contains(string(seLS.ErrorsJSON()), "u2028secret") {
		t.Fatalf("ErrorsJSON leaked U+2028 escape spelling: %s", seLS.ErrorsJSON())
	}

	// Standard json.Marshal escapes '<' as \u003c; secret "u003ctok" must be caught.
	if !fcm.QuotesToken(map[string]any{"msg": "<tok"}, "u003ctok") {
		t.Fatal("QuotesToken missed HTML-escaped token spelling")
	}
	seHTML := fcm.NewSendError(fcm.KindInvalidMessage, "bad").
		WithErrors(map[string]any{"msg": "<tok"}).
		Without("u003ctok")
	stdHTML, _ := json.Marshal(seHTML.Errors())
	if strings.Contains(string(stdHTML), "u003ctok") {
		t.Fatalf("standard json.Marshal(Errors()) leaked HTML-escaped secret: %s", stdHTML)
	}
	seMsgHTML := fcm.SendErrorFromReply(400, fcm.HTTPResponse{
		Status: 400,
		Body:   []byte(`{"error":{"message":"<tok"}}`),
	}, frozenUnix).Without("u003ctok")
	stdMsgHTML, _ := json.Marshal(seMsgHTML.Message())
	if strings.Contains(string(stdMsgHTML), "u003ctok") {
		t.Fatalf("standard json.Marshal(Message()) leaked HTML-escaped secret: %s", stdMsgHTML)
	}
	seRawHTML := fcm.SendErrorFromReply(400, fcm.HTTPResponse{
		Status: 400,
		Body:   []byte(`{"raw":"<tok"}`),
	}, frozenUnix).Without("u003ctok")
	stdRawHTML, _ := json.Marshal(seRawHTML.Message())
	if strings.Contains(string(stdRawHTML), "u003ctok") {
		t.Fatalf("standard json.Marshal(raw JSON Message()) leaked HTML-escaped secret: %s", stdRawHTML)
	}
	// Preserved whitespace (\n) followed by a JSON token (true) becomes \ntrue when JSON-marshaled.
	seBoundary := fcm.SendErrorFromReply(400, fcm.HTTPResponse{
		Status: 400,
		Body:   []byte("{\"flag\":\ntrue}"),
	}, frozenUnix).Without("ntrue")
	stdBoundary, _ := json.Marshal(seBoundary.Message())
	if strings.Contains(string(stdBoundary), "ntrue") {
		t.Fatalf("standard json.Marshal(Message()) leaked whitespace-boundary escape secret: %s", stdBoundary)
	}

	// Scientific notation 1e12 renders as fixed-decimal 1000000000000 in encoding/json.
	const bigTok = "1000000000000"
	if !fcm.QuotesToken(json.RawMessage(`{"n":1e12}`), bigTok) {
		t.Fatal("QuotesToken missed 1e12 fixed-decimal JSON rendering")
	}
	seNum := fcm.SendErrorFromReply(400, fcm.HTTPResponse{
		Status: 400,
		Body:   []byte(`{"error":{"message":"bad","code":1e12}}`),
	}, frozenUnix).Without(bigTok)
	stdNum, _ := json.Marshal(seNum.Errors())
	if strings.Contains(string(stdNum), bigTok) {
		t.Fatalf("standard json.Marshal(Errors()) leaked 1e12 numeric secret: %s", stdNum)
	}

	// Non-empty array echoing bearer token must be rejected by Send/Validate/SendToTopic
	// (not converted into a successful withheld map) AND must not leak the token.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok-array-secret","expires_in":3600}`))
			return
		}
		_, _ = w.Write([]byte(`["tok-array-secret"]`))
	}))
	defer srv.Close()
	c, err := fcm.NewClient(syntheticServiceAccount(t), fcm.WithFCMEndpoint(srv.URL+"/v1"), fcm.WithTokenEndpoint(srv.URL+"/token"))
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []func() (map[string]any, error){
		func() (map[string]any, error) { return c.Send(context.Background(), fcm.NewMessage().Token("dev")) },
		func() (map[string]any, error) { return c.Validate(context.Background(), fcm.NewMessage().Token("dev")) },
		func() (map[string]any, error) { return c.SendToTopic(context.Background(), fcm.NewMessage(), "news") },
	} {
		_, err := call()
		if !errors.Is(err, fcm.ErrInvalidResponse) {
			t.Fatalf("token-echoing non-empty array err = %v, want ErrInvalidResponse", err)
		}
		if strings.Contains(err.Error(), "tok-array-secret") {
			t.Fatalf("error leaked echoed token: %v", err)
		}
	}
}
