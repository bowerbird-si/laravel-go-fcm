# Messages and payloads

Build FCM notifications, string data payloads, and Android, Apple APNs, and web push options while preserving PHP's key order and FCM validation rules.

## Fluent immutable builders

`fcm.Message` and `fcm.Notification` are value types with unexported fields. Every setter returns a modified copy without altering the original value, so a base message can be reused safely across goroutines or multiple recipients.

```go
base := fcm.NewMessage().
	Notification(
		fcm.NewNotification().
			Title("Order Shipped").
			Body("Your order is on the way."),
	).
	Data(map[string]string{"order_id": "42"})

forUserA := base.Token("token-a")
forUserB := base.Token("token-b")
```

To unset a field (matching PHP's nullable setters like `name(null)` or `android(null)`), call `Clear`:

```go
msg = msg.Clear(fcm.FieldTopic).Clear(fcm.FieldAndroid)
notif = notif.Clear(fcm.NotificationFieldImage)
```

`Android(nil)`, `IOS(nil)`, and `Webpush(nil)` also clear their respective platform sections.

## Key order and falsy filtering

`Message.ToObject()` and `Message.ToJSON()` reproduce PHP's `FcmMessage::toArray()` and `jsonSerialize()`:

1. Built-in keys appear in the order `name`, `data`, `token`, `topic`, `condition`, `notification`.
2. Custom options from `Custom`, `Android`, `IOS`, and `Webpush` follow in insertion order; a custom option sharing one of the six built-in names replaces that key in place.
3. Values that PHP's `array_filter()` considers falsy (`null`, `false`, `0`, `0.0`, `""`, `"0"`, empty lists, and empty objects) are omitted.
4. `Notification.ToObject()` writes `title`, `body`, and `image` in that order, dropping `""` and `"0"`.

Use `Data(map[string]string{...})` for deterministic alphabetically sorted data keys, or `DataEntries(fcm.DataEntry{...}, ...)` and `SetData(key, value)` to preserve exact insertion order. Use `*fcm.Object` when key order inside `Custom`, `Android`, `IOS`, or `Webpush` matters; plain `map[string]any`, `json.RawMessage`, and JSON-marshalable structs are also accepted.

## Lossless JSON vs wire JSON

`Message.MarshalJSON()` and `Message.UnmarshalJSON()` preserve all builder fields losslessly — including `UsingClient`, empty or `"0"` strings, and key order — so queued Laravel for Go notifications round-trip through `encoding/json/v2` without losing state.

Call `Message.ToJSON()` for PHP's `FcmMessage::toArray()` JSON, or `Message.Payload()` for the final object sent under FCM's top-level `"message"` key.

## Local validation and APNs processors

`Message.Validate()` and `Message.Payload()` run the same checks and transformations that `kreait/firebase-php` applies before sending:

- **Object checks:** `Custom` must be a JSON object (or unset/empty), and `apns.headers`, `apns.payload`, `apns.fcm_options`, and `apns.payload.aps` must be objects or arrays (`fcm.ErrNotAnObject`).
- **Data validation:** `data` cannot be a JSON list (`fcm.ErrNotAnObject`), every value must be a string (`fcm.ErrNotAStringMap`), and keys cannot equal `"from"` or `"message_type"` (`fcm.ErrReservedDataKey`) or start with `"google"` or `"gcm"` (`fcm.ErrReservedDataPrefix`), matched case-insensitively.
- **`SetApnsPushTypeIfNeeded`:** sets `apns.headers.apns-push-type` to `"alert"` when the message displays a notification or APNs alert/badge/sound, or `"background"` for data-only messages, unless an exact lowercase `"apns-push-type"` header is already set.
- **`SetApnsContentAvailableIfNeeded`:** sets `apns.payload.aps.content-available = 1` on data-only messages so iOS delivers them silently.
- **`ApnsConfig` normalization:** when either APNs processor modifies `apns`, unknown keys outside `headers`, `payload`, `fcm_options`, and `live_activity_token` are dropped, along with `null` values and empty sections.

Laravel for Go invokes `Message.Validate()` automatically during `notification.Send` and `notification.Queue`, so malformed messages fail immediately before queueing or hitting the network.

## Targets and reports

`Client.Send` and `Client.Validate` require a target (`condition`, `token`, or `topic`, evaluated in that order by `TargetOf`); missing targets return `fcm.ErrMissingTarget`.

`Client.SendMulticast` ignores empty token strings, returns `fcm.ErrNoRegistrationTokens` if none remain, strips any message-level `token`, `topic`, `condition`, or `fid` via `ToToken`, and sends chunks of `TokensPerRequest` (500) at up to `ConcurrentRequests` (16) concurrent goroutines per batch.

`Client.SendToTopic` strips `token`, `condition`, and `fid` and sets the authoritative `topic` via `ToTopic` so options on a message cannot redirect delivery.

Each delivery produces a `SendReport` (or error from `Send`). Inspect reports and `*fcm.SendError` values with:

- `report.IsSuccess()`, `report.IsFailure()`, `report.Result()`, `report.Error()`
- `report.IsWithheld()` — true when FCM's 2xx reply echoed the access token and `Result()` holds `{"withheld": "the reply quoted the access token"}` instead of the raw reply
- `report.WasSentToUnregisteredToken()` (and `NotificationFailed.IsUnregisteredToken()`) — true only for HTTP 404 with an `FcmError`-typed `UNREGISTERED` detail on a device token target (always false for topics or conditions); use these target-aware predicates when deleting stored device tokens. (`err.IsUnregisteredToken()` checks only the HTTP 404 + `UNREGISTERED` error detail without target context.)
- `report.WasSentToUnknownToken()` / `err.IsUnknownToken()` — PHP's broader rule matching any HTTP 404 or `SenderIdMismatch` (note that `SenderIdMismatch` reports what FCM returned via detail or message text and does not distinguish project misconfiguration from an invalid device)
- `report.TargetWasInvalid()` / `err.IsInvalidToken()` — matches PHP's regex `/((not.+valid)|invalid).+token/i` on the raw message before redaction
- `report.MessageWasInvalid()` / `err.IsInvalidMessage()` — true for HTTP 400
- `err.RetryAfter()` — relative wait duration parsed from `Retry-After` (or 30s default on non-JSON 502)
