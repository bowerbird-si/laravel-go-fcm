# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow the
[package standards](https://github.com/bowerbird-si/package-kit/blob/main/STANDARDS.md#15-versioning-and-breaking-changes).

## [Unreleased]

## [0.4.0] - 2026-12-28

Requires `go.laravel.com` v0.7.0 (was v0.5.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.7.0 (was v0.5.0).

### Migration from 0.3

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-fcm v0.3.0
    go.laravel.com v0.5.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.7.0 github.com/bowerbird-si/laravel-go-fcm@v0.4.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-fcm v0.4.0
    go.laravel.com v0.7.0
)
```

No package API changes are needed.

## [0.3.0] - 2026-12-22

Requires `go.laravel.com` v0.5.0 (was v0.4.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.5.0 (was v0.4.0).
- Updated `notification.Notification` examples and tests for Laravel for Go v0.5.0's `Messages(ctx context.Context, notifiable)` signature.
- Upgraded package kit scaffolding to `kit-v0.3.31`.

### Migration from 0.2

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-fcm v0.2.0
    go.laravel.com v0.4.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.5.0 github.com/bowerbird-si/laravel-go-fcm@v0.3.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-fcm v0.3.0
    go.laravel.com v0.5.0
)
```

Update your `notification.Notification` implementations to accept `context.Context` as the first parameter:

```go
// Before (go.laravel.com v0.4.0)
func (n MyNotification) Messages(notifiable any) (notification.Messages, error)

// After (go.laravel.com v0.5.0)
func (n MyNotification) Messages(ctx context.Context, notifiable any) (notification.Messages, error)
```

## [0.2.0] - 2026-12-17

Requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Migration from 0.1

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-fcm v0.1.1
    go.laravel.com v0.3.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.4.0 github.com/bowerbird-si/laravel-go-fcm@v0.2.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-fcm v0.2.0
    go.laravel.com v0.4.0
)
```

No package API changes are needed.

## [0.1.1] - 2026-12-12

### Fixed

- Concurrent callers share one OAuth2 token exchange per cache generation. A caller can cancel its
  wait without interrupting other callers.
- Reject non-HTTP whitespace and noncanonical date forms, including fractional seconds, in
  `Retry-After` headers.

### Changed

- Document how to log structs containing device routes with `slog.JSONHandler` while keeping the
  JSON encoding Laravel uses for queued delivery.

## [0.1.0] - 2026-12-11

### Added

- `fcm` (root package, Go standard library only): immutable fluent `Message` and `Notification` builders matching PHP's `FcmMessage::toArray()` key order and falsy filtering, `Clear` for nullable fields, `Validate() error` and lossless JSON round-tripping for queued notifications, `kreait/firebase-php` APNs processors (`SetApnsPushTypeIfNeeded`, `SetApnsContentAvailableIfNeeded`, `ApnsConfig` normalization) and `data` reserved-key validation, `ServiceAccount` parsing with RSA >= 2048-bit validation and redacted formatting, and `Client` for FCM HTTP v1 with OAuth2 JWT bearer token caching (60s refresh margin, 24h cap, RFC 6750 validation, single-retry 401 refresh excluding `THIRD_PARTY_AUTH_ERROR`), 64 KiB response cap, disabled redirects, `http` loopback proxy bypass, 500-token rounds with 16 concurrent requests per batch, PHP exception mapping, `Retry-After` parsing, `IsUnregisteredToken()`, `IsWithheld()`, and secret redaction (`Without`, `QuotesToken`, `ReadReply`, `ReadTokenReply`, `RefusesToken`, `SendErrorFromReply`).
- `laravelfcm`: Laravel for Go v0.3.0 package (`laravelfcm.New()`), `"fcm"` (`Channel`, `DeviceTokens`, `Notifiable`) and `"fcm-topic"` (`TopicChannel`, `TopicMessage`, `TopicRoute`) notification channels, `NotificationFailed` event, `Service` (`From`, `Send`, `Validate`, `SendMulticast`, `SendToTopic`), redacted `Credentials` and `Config` reading `FCM_CREDENTIALS`, `FCM_SENDERS`, `FCM_ENDPOINT`, `FCM_TOKEN_ENDPOINT`, `FCM_TIMEOUT`, and `FCM_CONNECT_TIMEOUT`, production startup validation, and `Fake(client)` restricted to `APP_ENV=testing`.
- `fcmtest`: framework-free in-memory `Fake` implementing `fcm.Sender` with per-target scripted failures (`FailureNotFound`, `FailureInvalidToken`, `FailureSenderIDMismatch`, `FailureQuotaExceeded`, `FailureUnavailable`) and test assertions.
- 194 shared PHP parity fixtures synced from `laravel-rust-fcm` v0.1.0 (`laravel-notification-channels/fcm` 6.2.0 and `kreait/firebase-php` 8.8.0) with full conformance coverage across all 62 ability rows and six Go fuzz targets.
