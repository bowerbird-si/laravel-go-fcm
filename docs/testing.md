# Testing

Test notifications and FCM error listeners without network calls or service-account credentials using `fcmtest`, `laravelfcm.Fake`, `notificationtest`, and `httptest`.

## Testing in Laravel for Go with `laravelfcm.Fake`

`laravelfcm.Fake(client)` installs an in-memory `*fcmtest.Fake` on the test client's application. It requires `APP_ENV=testing` (and refuses to install in `production` or `local`), needs no `FCM_CREDENTIALS`, and still runs local message validation (`Validate()`):

```go
func TestAccountActivatedDropsUnregisteredTokens(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
	})
	fake := laravelfcm.Fake(client)
	fake.FailToken("expired-tok", fcmtest.FailureNotFound)
	events := eventtest.New(client)

	user := &User{ID: 42, Devices: []string{"good-tok", "expired-tok"}}
	if err := notification.Send(client.Context(), AccountActivated{}, user); err != nil {
		t.Fatal(err)
	}

	fake.AssertSentTimes(t, 2)
	fake.AssertSentToToken(t, "good-tok", func(m fcmtest.SentMessage) bool {
		return m.Title() == "Account Activated"
	})

	events.AssertDispatchedTimes[laravelfcm.NotificationFailed](1)
	failed := events.Dispatched[laravelfcm.NotificationFailed]()[0]
	if !failed.IsUnregisteredToken() {
		t.Fatal("expected unregistered token event")
	}
}
```

Scripted failures are keyed by both target kind and value: `FailToken("news", ...)` fails only device token `"news"` and does not affect topic `"news"`.

Available scripted failures in `fcmtest`:

| Failure | Simulated FCM response | Key predicates |
| --- | --- | --- |
| `FailureNotFound` | HTTP 404 with `status: "NOT_FOUND"` and `FcmError` `UNREGISTERED` | `IsUnregisteredToken()`, `IsUnknownToken()` |
| `FailureInvalidToken` | HTTP 400 invalid registration token message | `IsInvalidToken()`, `IsInvalidMessage()` |
| `FailureSenderIDMismatch` | HTTP 403 `SENDER_ID_MISMATCH` | `IsUnknownToken()` (not unregistered) |
| `FailureQuotaExceeded` | HTTP 429 with 30s `Retry-After` | `errors.Is(err, fcm.ErrQuotaExceeded)` |
| `FailureUnavailable` | HTTP 503 with 120s `Retry-After` | `errors.Is(err, fcm.ErrServerUnavailable)` |

## Testing with Laravel's `notificationtest.New`

When you only want to assert that your handler dispatched a notification without running any channel delivery or event listeners, install Laravel's built-in notification fake:

```go
sent := notificationtest.New(client)

// Trigger handler or notification.Send / notification.Queue...

sent.AssertSentTo(&user, func(s notificationtest.Sent[AccountActivated]) bool {
	msg, ok := s.Message[fcm.Message]()
	return ok && msg.Validate() == nil
})
```

Laravel calls `Message.Validate()` and encodes queued notifications before recording them in `notificationtest.Fake`, so invalid messages still fail the test.

## Standalone tests with `fcmtest.New()`

Code accepting the `fcm.Sender` interface can inject `fcmtest.New()` directly without Laravel for Go:

```go
fake := fcmtest.New().FailTopic("maintenance", fcmtest.FailureUnavailable)
_, err := fake.SendToTopic(ctx, fcm.NewMessage().Notification(fcm.NewNotification().Title("Notice")), "maintenance")
// errors.Is(err, fcm.ErrServerUnavailable) == true
```

## Integration tests with `httptest.NewServer`

To test the real HTTP v1 wire format, JWT signing, and token caching without hitting Google, generate a synthetic 2048-bit RSA key in the test and point `WithFCMEndpoint` and `WithTokenEndpoint` at an `httptest.NewServer` (which binds to `127.0.0.1`, permitted over `http` and automatically bypassing `HTTP_PROXY`). Never commit or use a real Firebase service account in tests.
