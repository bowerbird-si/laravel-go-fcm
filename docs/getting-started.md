# Getting started

Install `laravel-go-fcm`, build a push notification message, and wire the FCM notification channels into a Laravel for Go application.

## Prerequisites

- Go 1.27 or newer (`go.mod` requires Go 1.27).
- For Laravel for Go integration: `go.laravel.com` v0.5.0.
- A Firebase service-account JSON key file (kept outside version control) to send real messages.

## Installation

Add the module to your project:

```shellscript
go get github.com/bowerbird-si/laravel-go-fcm
```

If you only need the fluent builder and HTTP v1 client without Laravel for Go, import the root package `github.com/bowerbird-si/laravel-go-fcm` (`package fcm`), which uses only the Go standard library.

## Build your first message

`fcm.Message` and `fcm.Notification` are immutable value types whose fluent setters return modified copies:

```go
package main

import (
	"fmt"

	"github.com/bowerbird-si/laravel-go-fcm"
)

func main() {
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

	raw, err := message.ToJSON()
	if err != nil {
		panic(err)
	}
	fmt.Println(string(raw))
}
```

`message.ToJSON()` writes the same JSON shape as PHP's `FcmMessage::toArray()`. Before sending to FCM, `Client` runs `message.Payload()`, which validates `data` keys and adds APNs delivery headers (`apns-push-type` and `aps.content-available`).

## Set up Laravel for Go

1. Set `FCM_CREDENTIALS` in `.env` or the process environment to the path of your Firebase service-account key file:

```shellscript
FCM_CREDENTIALS=/etc/secrets/firebase-service-account.json
```

2. Register `laravelfcm.New()` in `bootstrap/app.go` and listen for `laravelfcm.NotificationFailed` to drop unregistered device tokens:

```go
package bootstrap

import (
	"context"
	"log/slog"

	laravel "go.laravel.com"

	"github.com/bowerbird-si/laravel-go-fcm/laravelfcm"
)

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{
			laravelfcm.New(),
		},
		Listeners: []laravel.Listener{
			laravel.Listen(func(ctx context.Context, e laravelfcm.NotificationFailed) error {
				if token, ok := e.Token(); ok && e.IsUnregisteredToken() {
					slog.InfoContext(ctx, "FCM unregistered device token", "token_len", len(token))
					// Delete the stored device row matching token.
				}
				return nil
			}),
		},
	}
}
```

3. Implement `laravelfcm.Notifiable` on your user model and include an `fcm.Message` in your notification's `Channels` slice:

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
				Data(map[string]string{"user_id": fmt.Sprintf("%d", user.ID)}),
		},
	}, nil
}
```

Send or queue it with `notification.Send(r, AccountActivated{}, &user)` or `notification.Queue(r, AccountActivated{}, &user)`.

## Next

- Learn about platform options, ordered JSON, and APNs normalization in [Messages and payloads](messages.md).
- Configure multiple Firebase projects and timeouts in [Configuration](configuration.md).
- Write tests without credentials in [Testing](testing.md).
