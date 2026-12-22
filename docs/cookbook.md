# Cookbook

Complete, tested recipes for common FCM workflows in Laravel for Go and standalone Go applications.

## Forget expired tokens

**Goal:** Automatically delete device tokens from your database when FCM reports they are no longer registered.

**Setup:** Register `laravelfcm.New()` and a listener for `laravelfcm.NotificationFailed` in `bootstrap/app.go`.

```go
laravel.Options{
	Packages: []laravel.Package{laravelfcm.New()},
	Listeners: []laravel.Listener{
		laravel.Listen(func(ctx context.Context, e laravelfcm.NotificationFailed) error {
			if token, ok := e.Token(); ok && e.IsUnregisteredToken() {
				// Delete the stored device row matching token.
				return deleteDeviceByToken(ctx, token)
			}
			return nil
		}),
	},
}
```

**How it works and pitfalls:** Check `e.IsUnregisteredToken()` rather than `e.IsUnknownToken()`. `IsUnknownToken()` follows PHP's rule and matches any HTTP 404 (including a proxy or wrong URL) as well as `SenderIdMismatch` (which indicates a project mismatch rather than an uninstalled app). `IsUnregisteredToken()` is true only when FCM returns HTTP 404 with an `FcmError` detail carrying `errorCode: "UNREGISTERED"` for a device token.

## Send to multiple devices per user

**Goal:** Deliver one notification to every phone and tablet registered by a user.

```go
type User struct {
	ID      int64
	Devices []string
}

func (u *User) FCMTokens() laravelfcm.DeviceTokens {
	return laravelfcm.Tokens(u.Devices...)
}

type OrderShipped struct {
	OrderID string
}

func (n OrderShipped) Messages(_ context.Context, _ *User) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			fcm.NewMessage().
				Notification(fcm.NewNotification().
					Title("Order Shipped").
					Body("Order " + n.OrderID + " is on the way.")).
				Data(map[string]string{"order_id": n.OrderID}),
		},
	}, nil
}
```

**How it works and pitfalls:** `laravelfcm.Tokens()` with zero tokens returns the zero `DeviceTokens{}`, skipping the channel without error. With 1 or more tokens, the channel chunks sends in rounds of `fcm.TokensPerRequest` (500) and dispatches one `NotificationFailed` event per failed token while returning `nil` so healthy devices still receive the push.

## Broadcast to a topic

**Goal:** Send a single notification to every device subscribed to an FCM topic, either on demand via `notification.Routes` or from a model notification.

```go
type ReleaseBroadcast struct {
	Title string
	Body  string
}

func (n ReleaseBroadcast) Messages(_ context.Context, _ notification.Routes) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			laravelfcm.ToTopic(
				fcm.NewMessage().Notification(
					fcm.NewNotification().Title(n.Title).Body(n.Body),
				),
			),
		},
	}, nil
}

// In a handler or command:
routes := notification.Routes{
	laravelfcm.TopicChannelName: laravelfcm.Topic("releases"),
}
err := notification.Send(ctx, ReleaseBroadcast{Title: "v2.0", Body: "Now live."}, routes)
```

**How it works and pitfalls:** Wrap the message with `laravelfcm.ToTopic(...)` so Laravel for Go routes it to `"fcm-topic"` instead of `"fcm"`. When sending to a model rather than `notification.Routes`, set `.Topic("releases")` on the `fcm.Message` itself; model route methods are ignored, matching PHP's `FcmTopicChannel`. `SendToTopic` strips any `token`, `condition`, or `fid` fields from the payload so the resolved topic is always the only target on the wire.

## Route messages to multiple Firebase projects

**Goal:** Send notifications through a regional or secondary Firebase project chosen per message.

**Setup:** Set `FCM_SENDERS=eu=/etc/secrets/firebase-eu.json,us=/etc/secrets/firebase-us.json`, or configure `cfg.Senders` in Go:

```go
laravelfcm.New(func(cfg *laravelfcm.Config) {
	cfg.Senders = map[string]laravelfcm.Credentials{
		"eu": laravelfcm.CredentialsFile("/etc/secrets/firebase-eu.json"),
	}
})
```

Select the sender on any message with `UsingClient`:

```go
msg := fcm.NewMessage().
	Notification(fcm.NewNotification().Title("EU Alert")).
	UsingClient("eu")
```

**How it works and pitfalls:** The sender name is stored inside `fcm.Message` and preserved across `notification.Queue` JSON serialization. Selecting an unconfigured sender name returns an error naming the missing sender.

## Queue push notifications

**Goal:** Offload FCM HTTP requests from HTTP handlers to Laravel for Go's queue worker.

```go
err := notification.OnQueue("push").Queue(r, OrderShipped{OrderID: "ORD-9"}, &user)
```

**How it works and pitfalls:** `fcm.Message`, `laravelfcm.TopicMessage`, `laravelfcm.DeviceTokens`, and `laravelfcm.TopicRoute` all round-trip losslessly through `encoding/json/v2`, and Laravel encrypts the queued payload with `APP_KEY`. `Message.Validate()` runs before the job is pushed, so invalid data keys fail immediately in the handler. Matching PHP's channels, `"fcm"` and `"fcm-topic"` dispatch `NotificationFailed` events for FCM delivery failures and return `nil` so healthy devices are not re-sent; Laravel's queue worker retries only errors returned by the channel (such as missing credentials, an unreadable response, or an error returned by a `NotificationFailed` listener). When calling `Client.Send` or `laravelfcm.Send` directly inside a custom queued job, `*fcm.SendError.Permanent()` stops retries for permanent 4xx errors (`InvalidMessage`, permanent `AuthenticationError`, `SenderIdMismatch`, `NotFound`) while allowing retries for `429`, `5xx`, connection errors, and transient OAuth endpoint outages.

## Send directly without Laravel

**Goal:** Use the framework-free root `fcm` package in a plain Go service or CLI.

```go
account, err := fcm.ReadServiceAccountFile("/etc/secrets/firebase.json")
if err != nil {
	return err
}
client, err := fcm.NewClient(account)
if err != nil {
	return err
}

msg := fcm.NewMessage().
	Notification(fcm.NewNotification().Title("Deploy Complete")).
	Data(map[string]string{"release": "v1.4.0"})

report, err := client.SendMulticast(ctx, msg, []string{"token-1", "token-2"})
if err != nil {
	return err
}
for _, token := range report.UnregisteredTokens() {
	_ = deleteDeviceByToken(ctx, token)
}
```

**How it works and pitfalls:** Keep one `*fcm.Client` per service account across requests so its in-memory OAuth2 access token cache is reused (refreshing 60 seconds before expiry). Check `report.Items()[i].IsWithheld()` if you inspect `Result()`, and call `client.Validate(ctx, msg)` to dry-run a single message with `validate_only: true`.
