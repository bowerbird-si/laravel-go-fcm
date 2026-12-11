package fcm_test

import (
	"fmt"

	"github.com/bowerbird-si/laravel-go-fcm"
)

// The quick start: the README shows this example, and CI runs it.
func Example() {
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
	// Output: {"data":{"data1":"value","data2":"value2"},"token":"a-device-token","notification":{"title":"Account Activated","body":"Your account has been activated.","image":"https://example.com/url-to-image-here.png"},"android":{"notification":{"color":"#0A0A0A","sound":"default"},"fcm_options":{"analytics_label":"analytics"}},"apns":{"payload":{"aps":{"sound":"default"}},"fcm_options":{"analytics_label":"analytics"}}}
}
