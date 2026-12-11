package fcm_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bowerbird-si/laravel-go-fcm"
)

// FuzzServiceAccountJSON fuzzes service-account JSON parsing and verifies
// neither errors nor formatted outputs panic or echo private_key values.
func FuzzServiceAccountJSON(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"type":"service_account","project_id":"abc123","client_email":"a@b.c","private_key":"-----BEGIN PRIVATE KEY-----\nINVALID\n-----END PRIVATE KEY-----"}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"type":123,"project_id":null}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		const marker = "FUZZ_SECRET_KEY_MARKER"
		// Check raw fuzz bytes directly.
		acct, err := fcm.ParseServiceAccount(data)
		if err == nil {
			out := fmt.Sprintf("%v %+v %#v", acct, acct, acct)
			if strings.Contains(out, "BEGIN PRIVATE KEY") || strings.Contains(out, "BEGIN RSA PRIVATE KEY") {
				t.Fatalf("ServiceAccount formatting leaked PEM header: %s", out)
			}
		} else {
			_ = err.Error()
		}

		// Also verify injected marker inside private_key never echoes in error text.
		withMarker, _ := json.Marshal(map[string]any{
			"type":         "service_account",
			"project_id":   "abc123",
			"client_email": "a@b.c",
			"private_key":  marker + string(data),
		})
		if _, err := fcm.ParseServiceAccount(withMarker); err != nil && strings.Contains(err.Error(), marker) {
			t.Fatalf("ParseServiceAccount error leaked private_key marker: %v", err)
		}
	})
}

// FuzzFCMReply fuzzes FCM reply reading, error conversion, Retry-After parsing,
// RefusesToken, QuotesToken, and secret redaction.
func FuzzFCMReply(f *testing.F) {
	f.Add(uint16(200), "application/json", "", "secret-token-1", []byte(`{"name":"projects/p/messages/1"}`))
	f.Add(uint16(401), "application/json", "", "secret-token-1", []byte(`{"error":{"code":401,"message":"secret-token-1","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"THIRD_PARTY_AUTH_ERROR"}]}}`))
	f.Add(uint16(404), "application/json", "", "true", []byte(`{"error":{"code":404,"message":"not valid token","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`))
	f.Add(uint16(429), "application/json", "Thu, 01 Jan 2026 00:02:00 GMT", "null", []byte(`{"error":"quota"}`))
	f.Add(uint16(502), "text/html", "30", "abc", []byte(`<html>502</html>`))

	f.Fuzz(func(t *testing.T, status uint16, contentType, retryAfter, secret string, body []byte) {
		st := int(status)
		resp := fcm.HTTPResponse{
			Status: st,
			Headers: http.Header{
				"Content-Type": []string{contentType},
				"Retry-After":  []string{retryAfter},
			},
			Body: body,
		}
		_ = fcm.RefusesToken(resp)

		if val, err := fcm.ReadReply(st, body); err == nil {
			quoted := fcm.QuotesToken(val, secret)
			if len(secret) >= 12 {
				rawVal, _ := json.Marshal(val)
				if strings.Contains(string(rawVal), secret) && !quoted {
					t.Fatalf("QuotesToken missed secret %q in %s", secret, rawVal)
				}
			}
		}

		se := fcm.SendErrorFromReply(st, resp, frozenUnix)
		redacted := se.Without(secret)
		_ = redacted.IsInvalidToken()
		_ = redacted.IsUnregisteredToken()
		_ = redacted.IsUnknownToken()
		_, _ = redacted.RetryAfter()
		_ = redacted.Errors()
		_ = redacted.ErrorsJSON()

		if len(secret) >= 12 &&
			!strings.Contains("[not shown]", secret) &&
			!strings.Contains("the reply is longer than 64 KiB", secret) &&
			!strings.Contains("The server encountered a temporary error and could not complete your request.", secret) {
			if strings.Contains(redacted.Message(), secret) {
				t.Fatalf("redacted message still contains secret %q: %q", secret, redacted.Message())
			}
			if strings.Contains(string(redacted.ErrorsJSON()), secret) {
				t.Fatalf("redacted errors still contains secret %q: %s", secret, redacted.ErrorsJSON())
			}
		}
	})
}

// FuzzTokenReply fuzzes OAuth2 token endpoint reply parsing.
func FuzzTokenReply(f *testing.F) {
	f.Add(uint16(200), []byte(`{"access_token":"abc-123","expires_in":3600}`))
	f.Add(uint16(400), []byte(`{"error":"invalid_grant","error_description":"bad\njwt"}`))
	f.Add(uint16(500), []byte(`plain error`))

	f.Fuzz(func(t *testing.T, status uint16, body []byte) {
		tok, exp, err := fcm.ReadTokenReply(int(status), body)
		if err != nil {
			_ = err.Error()
			return
		}
		if tok == "" || len(tok) > 4096 || exp > uint64(fcm.MaxTokenLifetime.Seconds()) {
			t.Fatalf("invalid accepted token (%q, %d)", tok, exp)
		}
	})
}

// FuzzMessagePayload fuzzes custom JSON options and typed Go values through
// Message.ToJSON, Payload, ToToken, and ToTopic.
func FuzzMessagePayload(f *testing.F) {
	f.Add([]byte(`{"apns":{"headers":{"apns-push-type":"alert"},"payload":{"aps":{"sound":"default"}}}}`), "123")
	f.Add([]byte(`{"data":{"from":"x"},"apns":"bad"}`), "not-a-num")
	f.Add([]byte(`{"token":"t","condition":"c","fid":"f","topic":"old"}`), `1,"token":"evil"`)

	f.Fuzz(func(t *testing.T, raw []byte, numStr string) {
		msg := fcm.NewMessage().
			Token("tok").
			Notification(fcm.NewNotification().Title("T")).
			Custom(json.RawMessage(raw))
		if b, err := msg.ToJSON(); err == nil && !json.Valid(b) {
			t.Fatalf("ToJSON produced invalid JSON: %s", b)
		}
		p, err := msg.Payload()
		if err == nil {
			tt, err := fcm.ToToken(p, "other-tok")
			if err == nil {
				if tt.Has("topic") || tt.Has("condition") || tt.Has("fid") {
					t.Fatalf("ToToken kept forbidden target key: %v", tt)
				}
				if tokVal, _ := tt.Get("token"); tokVal != "other-tok" {
					t.Fatalf("ToToken did not set authoritative token: %v", tokVal)
				}
			}
			tp := fcm.ToTopic(p, "news")
			if tp.Has("token") || tp.Has("condition") || tp.Has("fid") {
				t.Fatalf("ToTopic kept forbidden target key: %v", tp)
			}
		}

		// Also exercise typed json.Number inside a map[string]any.
		typed := fcm.NewMessage().Token("tok").Custom(map[string]any{"n": json.Number(numStr)})
		if b, err := typed.ToJSON(); err == nil && !json.Valid(b) {
			t.Fatalf("typed Custom ToJSON produced invalid JSON for %q: %s", numStr, b)
		}
	})
}

// FuzzEndpointsAndMessageUnmarshal fuzzes endpoint validation (ensuring no URL
// leakage in errors) and queued Message JSON decoding.
func FuzzEndpointsAndMessageUnmarshal(f *testing.F) {
	f.Add("https://fcm.googleapis.com/v1/", []byte(`{"token":"tok","client":"eu"}`))
	f.Add("https://user:SECRET_PW@example.com/v1?k=SECRET_PW", []byte(`{}`))
	f.Add("http://127.0.0.1:8080/v1", []byte(`{"custom_set":true,"custom":{"a":1}}`))

	f.Fuzz(func(t *testing.T, rawURL string, rawMsg []byte) {
		if _, err := fcm.NewEndpoints().WithFCM(rawURL); err != nil {
			if len(rawURL) >= 12 && strings.Contains(err.Error(), rawURL) {
				t.Fatalf("WithFCM error leaked URL: %v", err)
			}
		}
		if _, err := fcm.NewEndpoints().WithToken(rawURL); err != nil {
			if len(rawURL) >= 12 && strings.Contains(err.Error(), rawURL) {
				t.Fatalf("WithToken error leaked URL: %v", err)
			}
		}
		_ = fcm.IsLoopbackEndpoint(rawURL)

		var msg fcm.Message
		if err := json.Unmarshal(rawMsg, &msg); err == nil {
			if b, err := msg.ToJSON(); err == nil && !json.Valid(b) {
				t.Fatalf("decoded Message.ToJSON invalid: %s", b)
			}
		}
	})
}
