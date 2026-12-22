# Migrating from PHP

Map every call from `laravel-notification-channels/fcm` 6.2.0 and `kreait/firebase-php` 8.8.0 to `laravel-go-fcm`, and review each deliberate difference.

## Side-by-side example

In PHP:

```php
class AccountActivated extends Notification
{
    public function via($notifiable)
    {
        return [FcmChannel::class];
    }

    public function toFcm($notifiable): FcmMessage
    {
        return (new FcmMessage(notification: new FcmNotification(
            title: 'Account Activated',
            body: 'Your account has been activated.',
        )))->data(['user_id' => (string) $notifiable->id]);
    }
}
```

In Laravel for Go:

```go
type AccountActivated struct{}

func (AccountActivated) Messages(_ context.Context, user *User) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			fcm.NewMessage().
				Notification(
					fcm.NewNotification().
						Title("Account Activated").
						Body("Your account has been activated."),
				).
				Data(map[string]string{"user_id": fmt.Sprintf("%d", user.ID)}),
		},
	}, nil
}
```

## API mapping

| PHP (`laravel-notification-channels/fcm` / `kreait/firebase-php`) | Go (`fcm` / `laravelfcm`) |
| --- | --- |
| `FcmMessage::create()` / `new FcmMessage(...)` | `fcm.NewMessage()` |
| `$message->name(...)`, `token(...)`, `topic(...)`, `condition(...)` | `msg.Name(...)`, `Token(...)`, `Topic(...)`, `Condition(...)` |
| `$message->data([...])` | `msg.Data(map[string]string{...})`, `DataEntries(...)`, `SetData(k, v)` |
| `$message->custom([...])` | `msg.Custom(...)` (`*fcm.Object`, `map[string]any`, `json.RawMessage`, struct) |
| `$message->android([...])`, `ios([...])` | `msg.Android(...)`, `msg.IOS(...)` (plus Go addition `msg.Webpush(...)`) |
| `$message->notification(Notification::create(...))` | `msg.Notification(fcm.NewNotification().Title(...).Body(...).Image(...))` |
| `$message->name(null)` / `$notification->title(null)` | `msg.Clear(fcm.FieldName)` / `notif.Clear(fcm.NotificationFieldTitle)` |
| `$message->usingClient($messaging)` | `msg.UsingClient("name")` (registered in `FCM_SENDERS` or `Config.Senders`) |
| `$message->toArray()` / `json_encode($message)` | `msg.ToObject()` / `msg.ToJSON()` |
| `FcmChannel::class` / `routeNotificationForFcm()` | `laravelfcm.Channel` (`"fcm"`) / `Notifiable.FCMTokens() laravelfcm.DeviceTokens` |
| `FcmTopicChannel::class` / `Notification::route(FcmTopicChannel::class, 'news')` | `laravelfcm.TopicChannel` (`"fcm-topic"`) / `laravelfcm.ToTopic(msg)` with `notification.Routes{"fcm-topic": laravelfcm.Topic("news")}` |
| `FcmChannel::TOKENS_PER_REQUEST` | `fcm.TokensPerRequest` (`500`) |
| `NotificationFailed` (`$event->data['report']` / `['exception']`) | `laravelfcm.NotificationFailed` (`e.Report`, `e.Err`, `e.Token()`, `e.Topic()`, `e.IsUnregisteredToken()`) |
| `Messaging::send($message)` / `validate($message)` | `client.Send(ctx, msg)` / `client.Validate(ctx, msg)` (or `laravelfcm.Send` / `Validate`) |
| `Messaging::sendMulticast($message, $tokens)` | `client.SendMulticast(ctx, msg, tokens)` (or `laravelfcm.SendMulticast`) |
| `Messaging::sendAll($messages)` | `client.SendAll(ctx, msgs)` |
| `SendReport::isSuccess()`, `isFailure()`, `result()`, `error()`, `target()` | `report.IsSuccess()`, `IsFailure()`, `Result()`, `Error()`, `Target()` (plus `IsWithheld()`) |
| `SendReport::messageTargetWasInvalid()`, `messageWasInvalid()` | `report.TargetWasInvalid()`, `MessageWasInvalid()` |
| `SendReport::messageWasSentToUnknownToken()` | `report.WasSentToUnknownToken()` (prefer `report.WasSentToUnregisteredToken()` for pruning) |
| `MulticastSendReport::validTokens()`, `unknownTokens()`, `invalidTokens()` | `rep.ValidTokens()`, `UnknownTokens()`, `InvalidTokens()` (plus `UnregisteredTokens()`) |
| `FIREBASE_CREDENTIALS` (`kreait/laravel-firebase`) | `FCM_CREDENTIALS`, `FCM_SENDERS`, `FCM_ENDPOINT`, `FCM_TOKEN_ENDPOINT`, `FCM_TIMEOUT`, `FCM_CONNECT_TIMEOUT` |

## Deliberate differences from PHP

Every `diverged` row in [`parity.toml`](../parity.toml) is listed here:

- **Unexported builder fields (`message.properties`, `notification.properties`):** Fields on `fcm.Message` and `fcm.Notification` are unexported so values stay immutable and fluent setters enforce types. Use `ToObject()` / `ToJSON()` and `TitleValue()` / `BodyValue()` / `ImageValue()`.
- **No runtime macros or abstract base class (`message.macroable`, `resource.create`):** Go has no `Macroable` trait or inheritance. Pass any `*fcm.Object`, `map[string]any`, `json.RawMessage`, or struct to `Custom`, `Android`, `IOS`, and `Webpush`.
- **Channels registered by `laravelfcm.Package` (`channel.construct`, `topic-channel.construct`):** Laravel for Go routes package channels by distinct Go message types (`fcm.Message` for `"fcm"` and `laravelfcm.TopicMessage` for `"fcm-topic"`) and resolves `*laravelfcm.Service` and events from `ctx`.
- **Channels return only `error` (`channel.send.return`, `topic-channel.send.return`):** Call `laravelfcm.SendMulticast` or `laravelfcm.SendToTopic` directly when you need the `MulticastSendReport` or FCM's reply map.
- **`NotificationFailed` carries target and error, not notifiable or notification (`channel.dispatch-failed-notification`, `topic-channel.dispatch-failed-notification`):** Laravel for Go passes only the route and message to channels; listeners look up devices using `e.Token()`.
- **`usingClient()` takes a sender name:** Instead of holding a live HTTP client object, `Message.UsingClient("eu")` stores a string name so queued notifications round-trip through JSON.
- **Topic route is the sole wire target (`topic-channel.send.route-wins`):** `SendToTopic` strips `token`, `condition`, and `fid` before setting `topic`, preventing message options from redirecting a topic delivery. `ToToken` (multicast) also removes `fid` alongside `token`, `topic`, and `condition`.
- **`SendReport` has no `Message()` (`report.send-report.message`):** Each report carries `Target()`, `Result()`, `IsWithheld()`, and `Error()` without cloning the original message per token.
- **`SendAll` and `SendMulticast` send only (`client.send-all`):** Neither takes PHP's `$validateOnly` flag; use `Client.Validate` to dry-run (`validate_only: true`) one message at a time.
- **Only `2xx` succeeds (`client.replies.redirect`):** Redirects are disabled and any `3xx` status fails with `KindMessagingError` (the status alone cannot confirm delivery).
- **Single OAuth2 scope (`client.auth.scopes`):** Assertions request only `https://www.googleapis.com/auth/firebase.messaging` rather than eight Firebase scopes.
- **60-second refresh margin (`client.auth.refresh-margin`):** Cached access tokens refresh 60 seconds before expiry instead of 10 seconds.
- **Refused `401` token dropped and retried once (`client.auth.refused-token`):** A `401` other than `THIRD_PARTY_AUTH_ERROR` drops the cached token, requests a new one, and retries refused requests at most once when a different token is returned. Accepted tokens must match RFC 6750 bearer syntax and live at most 24 hours.
- **Own `FCM_*` configuration (`config.credentials`):** The package reads `FCM_CREDENTIALS`, `FCM_SENDERS`, `FCM_ENDPOINT`, `FCM_TOKEN_ENDPOINT`, `FCM_TIMEOUT`, and `FCM_CONNECT_TIMEOUT`.

## Migration traps

- **String-only `data` values, integer keys, and empty objects:** Go's `map[string]string` rejects non-string data values at compile time. Unlike PHP arrays (where empty maps and sequential integer-keyed maps encode as JSON lists `[]`), Go writes empty objects as `{}` and keeps numeric string keys (`"0"`, `"1"`) as JSON object keys.
- **Pruning device tokens:** Replace `$report->messageWasSentToUnknownToken()` with `e.IsUnregisteredToken()` or `report.WasSentToUnregisteredToken()` / `report.UnregisteredTokens()` so a gateway 404 or project mismatch does not wipe active devices.
- **Concurrency:** PHP's Guzzle pool defaults to 25 concurrent requests; `laravel-go-fcm` runs up to `fcm.ConcurrentRequests` (16) concurrent goroutines per batch per call inside 500-token chunks.
- **Shared fixtures replayed:** All 194 shared PHP fixtures are synced from `laravel-rust-fcm` v0.1.0; 190 are replayed directly and the 4 omitted mock-double exception cases (3 uncaught double-thrown cases plus 1 topic double `InvalidArgument` case in `channel.json` and `topic-channel.json`) are covered by the real-pipeline cases in `wire.json` and `errors.json`.
