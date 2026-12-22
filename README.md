# laravel-go-fcm

<!-- kit:badges -->
[![CI](https://img.shields.io/github/actions/workflow/status/bowerbird-si/laravel-go-fcm/ci.yml?branch=main&style=flat&logo=githubactions&logoColor=white&label=CI)](https://github.com/bowerbird-si/laravel-go-fcm/actions/workflows/ci.yml) [![status: alpha](https://img.shields.io/badge/status-alpha-orange?style=flat)](#status-and-licence) [![Go reference](https://img.shields.io/badge/pkg.go.dev-reference-blue?style=flat&logo=go)](https://pkg.go.dev/github.com/bowerbird-si/laravel-go-fcm) [![docs](https://img.shields.io/badge/docs-guide-blue?style=flat&logo=readthedocs)](https://oss.bowerbird.si/go-fcm/) [![PHP parity: full](https://img.shields.io/badge/parity-full%20%C2%B7%20194%20fixtures-brightgreen?style=flat&logo=php)](#php-parity) [![Go 1.27](https://img.shields.io/badge/Go-1.27-blue?style=flat&logo=go)](#compatibility) [![Licence: MIT](https://img.shields.io/badge/licence-MIT-blue?style=flat)](LICENSE) [![Discord](https://img.shields.io/badge/community-Discord-5865F2?style=flat&logo=discord)](https://bowerbird.si/community)
<!-- /kit:badges -->

Go port of [`laravel-notification-channels/fcm`](https://github.com/laravel-notification-channels/fcm) 6.2.0: Firebase Cloud Messaging push notifications for Go and Laravel for Go, with a fluent message builder, an HTTP v1 client, two notification channels, and an in-memory test fake.

The module has three packages. The root `fcm` package uses only the Go standard library: it builds messages, applies `kreait/firebase-php`'s APNs processors, signs and caches OAuth2 service-account tokens, and sends through FCM HTTP v1. `laravelfcm` adds the `"fcm"` and `"fcm-topic"` Laravel for Go notification channels, `FCM_*` configuration, the `NotificationFailed` event, and the application service. `fcmtest` provides an in-memory fake for tests.

## Quick start

```shellscript
go get github.com/bowerbird-si/laravel-go-fcm
```

```go
package main

import (
	"fmt"

	"github.com/bowerbird-si/laravel-go-fcm"
)

func main() {
	// The PHP README's message: FcmMessage::create() with a notification,
	// data, and Android and APNs options.
	message := fcm.NewMessage().
		Token("a-device-token").
		Notification(
			fcm.NewNotification().
				Title("Account Activated").
				Body("Your account has been activated.").
				Image("https://example.com/url-to-image-here.png"),
		).
		DataEntries(
			fcm.DataEntry{Key: "data1", Value: "value"},
			fcm.DataEntry{Key: "data2", Value: "value2"},
		).
		Android(fcm.NewObject(
			fcm.Field{Key: "notification", Value: fcm.NewObject(
				fcm.Field{Key: "color", Value: "#0A0A0A"},
				fcm.Field{Key: "sound", Value: "default"},
			)},
			fcm.Field{Key: "fcm_options", Value: fcm.NewObject(
				fcm.Field{Key: "analytics_label", Value: "analytics"},
			)},
		)).
		IOS(fcm.NewObject(
			fcm.Field{Key: "payload", Value: fcm.NewObject(
				fcm.Field{Key: "aps", Value: fcm.NewObject(
					fcm.Field{Key: "sound", Value: "default"},
				)},
			)},
			fcm.Field{Key: "fcm_options", Value: fcm.NewObject(
				fcm.Field{Key: "analytics_label", Value: "analytics"},
			)},
		))

	// PHP's FcmMessage::toArray(). What FCM receives adds APNs headers: message.Payload().
	raw, err := message.ToJSON()
	if err != nil {
		panic(err)
	}
	fmt.Println(string(raw))
}
```

This matches [`example_test.go`](example_test.go); CI compiles and runs it.

In a Laravel for Go application, install `laravelfcm.New()`, implement `laravelfcm.Notifiable` on your user model, include an `fcm.Message` in `Messages`, and listen for `laravelfcm.NotificationFailed`:

```go
type User struct {
	ID       int64
	FCMToken string
}

func (u *User) FCMTokens() laravelfcm.DeviceTokens {
	if u.FCMToken == "" {
		return laravelfcm.DeviceTokens{}
	}
	return laravelfcm.OneToken(u.FCMToken)
}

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
				Data(map[string]string{
					"user_id": fmt.Sprintf("%d", user.ID),
				}),
		},
	}, nil
}

// In bootstrap/app.go:
opts := laravel.Options{
	Packages: []laravel.Package{
		laravelfcm.New(),
	},
	Listeners: []laravel.Listener{
		laravel.Listen(func(ctx context.Context, e laravelfcm.NotificationFailed) error {
			if token, ok := e.Token(); ok && e.IsUnregisteredToken() {
				// Delete the stored device row matching token.
				slog.InfoContext(ctx, "FCM unregistered device token", "token_len", len(token))
			}
			return nil
		}),
	},
}
```

This matches [`laravelfcm/example_test.go`](laravelfcm/example_test.go). To send real messages, set `FCM_CREDENTIALS` to a Firebase service-account key file.

## PHP parity

<!-- kit:parity -->
Follows [laravel-notification-channels/fcm](https://github.com/laravel-notification-channels/fcm) 6.2.0 (commit `8fd8601614b5`).

| Parity level | Abilities | Covered | Diverged | Planned | PHP fixtures | Last verified |
| --- | --- | --- | --- | --- | --- | --- |
| full | 62 | 44 | 18 | 0 | 194 | 2026-12-11 |

Every ability is listed in [`parity.toml`](https://github.com/bowerbird-si/laravel-go-fcm/blob/main/parity.toml), with the tests that cover it or the reason it differs.
<!-- /kit:parity -->

## Differences from PHP

Every deliberate difference is recorded in [`parity.toml`](parity.toml) and explained in [Migrating from PHP](docs/migrating-from-php.md). Eighteen rows diverge on purpose:

- **The failure event carries the target and error, not the notifiable.** Laravel for Go passes only the route and message to a notification channel, so `laravelfcm.NotificationFailed` carries `Channel`, `Target`, `Report`, and `Err`; listeners identify devices via `e.Token()` and check `e.IsUnregisteredToken()`.
- **Channels return only `error`.** PHP's `FcmChannel::send()` returns a collection of multicast reports and `FcmTopicChannel::send()` returns FCM's reply array. Call `laravelfcm.SendMulticast` or `laravelfcm.SendToTopic` directly when you need the report or reply map.
- **Distinct message type for the topic channel.** `go.laravel.com/notification` routes by Go type, so `laravelfcm.TopicChannel` (`"fcm-topic"`) takes `laravelfcm.ToTopic(msg)` (`laravelfcm.TopicMessage`) while `laravelfcm.Channel` (`"fcm"`) takes `fcm.Message`. Both channels are registered by `laravelfcm.Package` rather than constructed by hand.
- **`SendReport` has no `Message()`.** Each report holds `Target()`, `Result()`, `IsWithheld()`, and `Error()` without duplicating the original `Message` per token.
- **`UsingClient()` names a sender.** Instead of holding a live `Messaging` object, `Message.UsingClient("eu")` holds a sender name registered via `FCM_SENDERS` or `Config.Senders`, so queued notifications serialize cleanly.
- **Unexported builder fields and no macros or base class.** `Message` and `Notification` are immutable value types with fluent setters and `Clear(...)`. `Custom`, `Android`, `IOS`, and `Webpush` accept any `*fcm.Object`, `map[string]any`, `json.RawMessage`, or struct in place of PHP's `Macroable` and `FcmResource`.
- **One OAuth2 scope.** JWT assertions request only `https://www.googleapis.com/auth/firebase.messaging` instead of `kreait/firebase-php`'s eight scopes.
- **Own `FCM_*` configuration.** The package reads `FCM_CREDENTIALS`, `FCM_SENDERS`, `FCM_ENDPOINT`, `FCM_TOKEN_ENDPOINT`, `FCM_TIMEOUT`, and `FCM_CONNECT_TIMEOUT` directly.
- **Topic route is the sole wire target.** `SendToTopic` strips `token`, `condition`, and `fid` before setting `topic` so message options cannot redirect a topic send.
- **Only `2xx` responses succeed.** Redirects are disabled and any `3xx` reply fails with `KindMessagingError` (an unfollowed redirect status does not confirm delivery).
- **Refused `401` tokens are dropped and retried once.** A `401` other than `THIRD_PARTY_AUTH_ERROR` drops the cached token, fetches a new one, and retries refused requests at most once when a different token is returned; accepted tokens must match RFC 6750 bearer syntax and live at most 24 hours.
- **60-second refresh margin.** Cached tokens refresh 60 seconds before expiry rather than `google/auth`'s 10 seconds.
- **`SendAll` sends only.** Use `Client.Validate` to dry-run (`validate_only: true`) one message at a time.

Go also shapes three details without a separate row: `data` values are typed `string` at compile time (`map[string]string` / `[]DataEntry`), numeric string keys stay JSON object keys rather than becoming a JSON list, and multicast batches run up to `fcm.ConcurrentRequests` (16) concurrent goroutines per call inside 500-token chunks.

## Installation and configuration

Install the module, register `laravelfcm.New()` in `bootstrap/app.go`, and configure:

| Variable | What | Default |
| --- | --- | --- |
| `FCM_CREDENTIALS` | Default service-account key: path to the JSON key file (recommended), or raw JSON. | none |
| `FCM_SENDERS` | Additional named senders selected by `UsingClient`, as comma-separated `name=path`. | none |
| `FCM_ENDPOINT` | FCM HTTP v1 API base URL (`https`, or `http` on a numeric loopback IP). | `https://fcm.googleapis.com/v1/` |
| `FCM_TOKEN_ENDPOINT` | OAuth2 token endpoint (`https`, or `http` on a numeric loopback IP). | `https://oauth2.googleapis.com/token` |
| `FCM_TIMEOUT` | Per-request timeout (duration such as `30s`, or positive integer seconds `30`). | `30s` |
| `FCM_CONNECT_TIMEOUT` | Connection timeout (duration or positive integer seconds). | `10s` |

`ServiceAccount` never prints `private_key` in logs, formatting, or errors, and `laravelfcm.Credentials` never prints paths or JSON. In `APP_ENV=production`, the application refuses to start without usable default credentials or with a test fake installed. See [Configuration](docs/configuration.md) and [Security](docs/security.md).

## Compatibility

<!-- kit:compatibility -->
| Module | Framework | Lowest supported | Latest tested | Go |
| --- | --- | --- | --- | --- |
| `github.com/bowerbird-si/laravel-go-fcm` | `go.laravel.com` v0.5.0 | v0.5.0 | v0.5.0 | 1.27 |
<!-- /kit:compatibility -->

<!-- kit:counts -->
65 tests · 194 PHP fixtures · 6 fuzz targets (counted by `kit readme`)
<!-- /kit:counts -->

<!-- kit:related -->
## Related packages

- [`laravel-rust-fcm`](https://github.com/bowerbird-si/laravel-rust-fcm): the Rust version of this package.
<!-- /kit:related -->

## Contributing

Issues and pull requests are welcome, of any size: bug reports, failing tests, parity cases, docs fixes, and new features. Contributions written with AI coding agents are welcome too; please say what you checked. Run `scripts/kit ci` before opening a pull request, and see [CONTRIBUTING.md](CONTRIBUTING.md). If you are unsure, open an issue first.

## Credits

Based on [`laravel-notification-channels/fcm`](https://github.com/laravel-notification-channels/fcm) 6.2.0 (MIT). The APNs payload processors and FCM HTTP v1 error classification follow [`kreait/firebase-php`](https://github.com/kreait/firebase-php) 8.8.0 (MIT), which the PHP package sends through. Their licence notices are kept in [NOTICE](NOTICE).

## Status and licence

Maintenance status: active. MIT licensed, see [LICENSE](LICENSE).

Community package, not affiliated with Laravel.
