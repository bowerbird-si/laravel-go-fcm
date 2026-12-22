package laravelfcm_test

import (
	"context"
	"errors"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/notification"

	"github.com/bowerbird-si/laravel-go-fcm"
	"github.com/bowerbird-si/laravel-go-fcm/fcmtest"
	"github.com/bowerbird-si/laravel-go-fcm/laravelfcm"
)

type multiDeviceUser struct {
	ID      int64
	Devices []string
}

func (u *multiDeviceUser) FCMTokens() laravelfcm.DeviceTokens {
	return laravelfcm.Tokens(u.Devices...)
}

type orderShipped struct {
	OrderID string
	Region  string
}

func (n orderShipped) Messages(_ context.Context, _ *multiDeviceUser) (notification.Messages, error) {
	msg := fcm.NewMessage().
		Notification(fcm.NewNotification().
			Title("Order Shipped").
			Body("Order " + n.OrderID + " is on the way.")).
		Data(map[string]string{"order_id": n.OrderID})
	if n.Region != "" {
		msg = msg.UsingClient(n.Region)
	}
	return notification.Messages{Channels: []any{msg}}, nil
}

type releaseBroadcast struct {
	Title string
	Body  string
}

func (n releaseBroadcast) Messages(_ context.Context, _ notification.Routes) (notification.Messages, error) {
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

func TestCookbookMultiDeviceAndNamedSenderAndTopics(t *testing.T) {
	t.Parallel()
	srv := startMockFCMServer(t, mockStep{
		status: 200,
		body:   `{"name":"projects/conformance-synthetic-project/messages/ok"}`,
	})
	app := newConformanceApp(t, srv)

	// Recipe 1: Multi-device notification using a named regional sender.
	user := &multiDeviceUser{ID: 7, Devices: []string{"ios-tok", "android-tok"}}
	if err := notification.Send(app.Context(), orderShipped{OrderID: "ORD-9", Region: "custom"}, user); err != nil {
		t.Fatalf("orderShipped: %v", err)
	}
	if len(srv.fcmRequests()) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(srv.fcmRequests()))
	}
	for _, r := range srv.fcmRequests() {
		if r.project() != "custom-synthetic-project" {
			t.Errorf("expected custom-synthetic-project, got %s", r.project())
		}
	}

	// Recipe 2: On-demand topic broadcast via notification.Routes.
	routes := notification.Routes{
		laravelfcm.TopicChannelName: laravelfcm.Topic("releases"),
	}
	if err := notification.Send(app.Context(), releaseBroadcast{Title: "v2.0", Body: "Now live."}, routes); err != nil {
		t.Fatalf("releaseBroadcast: %v", err)
	}
	if len(srv.fcmRequests()) != 3 {
		t.Fatalf("expected 3 total requests, got %d", len(srv.fcmRequests()))
	}

	// Recipe 3: Direct Service Send, Validate, and SendMulticast with token reuse.
	res, err := laravelfcm.Validate(app.Context(), fcm.NewMessage().Token("check-tok").Notification(fcm.NewNotification().Title("Dry run")))
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if res["name"] == "" {
		t.Errorf("expected reply name, got %v", res)
	}
	rep, err := laravelfcm.SendMulticast(app.Context(), fcm.NewMessage().Notification(fcm.NewNotification().Title("Direct")), []string{"t1", "t2"})
	if err != nil {
		t.Fatalf("SendMulticast: %v", err)
	}
	if len(rep.ValidTokens()) != 2 {
		t.Errorf("ValidTokens = %v", rep.ValidTokens())
	}
}

func TestCookbookAccountActivatedAndFakeAssertions(t *testing.T) {
	t.Parallel()
	app := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laravelfcm.New()},
	})
	fake := laravelfcm.Fake(app)
	fake.FailTopic("maintenance", fcmtest.FailureUnavailable)
	events := eventtest.New(app)

	user := &exampleUser{ID: 42, FCMToken: "device-42"}
	if err := notification.Send(app.Context(), accountActivated{}, user); err != nil {
		t.Fatalf("accountActivated: %v", err)
	}
	fake.AssertSentToToken(t, "device-42", func(m fcmtest.SentMessage) bool {
		return m.Title() == "Account Activated"
	})

	routes := notification.Routes{laravelfcm.TopicChannelName: laravelfcm.Topic("maintenance")}
	if err := notification.Send(app.Context(), releaseBroadcast{Title: "Window", Body: "Starts soon."}, routes); err != nil {
		t.Fatalf("topic failure should dispatch event, got %v", err)
	}
	events.AssertDispatchedTimes[laravelfcm.NotificationFailed](1)
	ev := events.Dispatched[laravelfcm.NotificationFailed]()[0]
	if topic, ok := ev.Topic(); !ok || topic != "maintenance" {
		t.Fatalf("event topic = (%q, %v)", topic, ok)
	}
	if !errors.Is(ev.Error(), fcm.ErrServerUnavailable) {
		t.Fatalf("event error = %v, want ErrServerUnavailable", ev.Error())
	}

	// Code-configured named sender with CredentialsFile.
	keyPath := credentialsFileForProject(t, "code-synthetic-project")
	srv := startMockFCMServer(t, mockStep{status: 200, body: `{"name":"projects/code-synthetic-project/messages/1"}`})
	app2 := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{
			laravelfcm.New(func(cfg *laravelfcm.Config) {
				cfg.Endpoint = srv.srv.URL + "/v1/"
				cfg.TokenEndpoint = srv.srv.URL + "/token"
				cfg.Senders = map[string]laravelfcm.Credentials{
					"eu": laravelfcm.CredentialsFile(keyPath),
				}
			}),
		},
	})
	if _, err := laravelfcm.Send(app2.Context(), fcm.NewMessage().Token("t").UsingClient("eu")); err != nil {
		t.Fatalf("code-configured sender: %v", err)
	}
	if got := srv.fcmRequests()[0].project(); got != "code-synthetic-project" {
		t.Fatalf("project = %q, want code-synthetic-project", got)
	}
}

var _ context.Context = nil
