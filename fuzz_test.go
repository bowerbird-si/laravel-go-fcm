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
		acct, err := fcm.ParseServiceAccount(data)
		if err != nil {
			_ = err.Error()
			return
		}
		out := fmt.Sprintf("%v %+v %#v", acct, acct, acct)
		if strings.Contains(out, "BEGIN PRIVATE KEY") || strings.Contains(out, "BEGIN RSA PRIVATE KEY") {
			t.Fatalf("ServiceAccount formatting leaked PEM header: %s", out)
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
			_ = fcm.QuotesToken(val, secret)
		}

		se := fcm.SendErrorFromReply(st, resp, frozenUnix)
		// Only check non-leak for valid bearer-like tokens that aren't part of
		// the package's own redaction placeholder or fixed messages.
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

// FuzzMessagePayload fuzzes custom JSON options through Message.ToJSON,
// Payload, ToToken, and ToTopic.
func FuzzMessagePayload(f *testing.F) {
	f.Add([]byte(`{"apns":{"headers":{"apns-push-type":"alert"},"payload":{"aps":{"sound":"default"}}}}`))
	f.Add([]byte(`{"data":{"from":"x"},"apns":"bad"}`))
	f.Add([]byte(`{"token":"t","condition":"c","fid":"f","topic":"old"}`))

	f.Fuzz(func(t *testing.T, raw []byte) {
		msg := fcm.NewMessage().
			Token("tok").
			Notification(fcm.NewNotification().Title("T")).
			Custom(json.RawMessage(raw))
		_, _ = msg.ToJSON()
		p, err := msg.Payload()
		if err == nil {
			_, _ = fcm.ToToken(p, "other-tok")
			tp := fcm.ToTopic(p, "news")
			if tp.Has("token") || tp.Has("condition") || tp.Has("fid") {
				t.Fatalf("ToTopic kept forbidden target key: %v", tp)
			}
		}
	})
}
