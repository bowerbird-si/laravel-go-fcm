package laravelfcm_test

import (
	"context"
	"fmt"
	"log/slog"

	laravel "go.laravel.com"
	"go.laravel.com/notification"

	"github.com/bowerbird-si/laravel-go-fcm"
	"github.com/bowerbird-si/laravel-go-fcm/laravelfcm"
)

type exampleUser struct {
	ID       int64
	FCMToken string
}

func (u *exampleUser) FCMTokens() laravelfcm.DeviceTokens {
	if u.FCMToken == "" {
		return laravelfcm.DeviceTokens{}
	}
	return laravelfcm.OneToken(u.FCMToken)
}

type accountActivated struct{}

func (accountActivated) Messages(_ context.Context, user *exampleUser) (notification.Messages, error) {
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

// Example demonstrates registering laravelfcm in a Laravel for Go application
// with a listener that drops unregistered device tokens.
func Example() {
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

	user := &exampleUser{ID: 42, FCMToken: "a-device-token"}
	msgs, _ := (accountActivated{}).Messages(context.Background(), user)
	fmt.Println(len(opts.Packages), len(msgs.Channels))
	// Output: 1 1
}
