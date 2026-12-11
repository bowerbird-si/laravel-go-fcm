package fcmtest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-fcm"
	"github.com/bowerbird-si/laravel-go-fcm/fcmtest"
)

func TestFakeFailsTokenWithoutAffectingTopicOfSameName(t *testing.T) {
	t.Parallel()
	fake := fcmtest.New().FailToken("shared-name", fcmtest.FailureNotFound)

	msg := fcm.NewMessage().Notification(fcm.NewNotification().Title("Alert"))

	// Device token fails with NotFound + UNREGISTERED + status NOT_FOUND.
	rep, err := fake.SendMulticast(context.Background(), msg, []string{"shared-name"})
	if err != nil {
		t.Fatalf("SendMulticast: %v", err)
	}
	if !rep.HasFailures() || len(rep.UnregisteredTokens()) != 1 {
		t.Fatalf("expected unregistered token failure, got %+v", rep.Items())
	}
	se := rep.Items()[0].Error()
	errMap, _ := se.Errors().(map[string]any)
	errInner, _ := errMap["error"].(map[string]any)
	if errInner["status"] != "NOT_FOUND" {
		t.Fatalf("expected error.status == NOT_FOUND, got %v", errInner["status"])
	}

	// Topic of the same name succeeds.
	if _, err := fake.SendToTopic(context.Background(), msg, "shared-name"); err != nil {
		t.Fatalf("topic of same name should succeed, got %v", err)
	}

	fake.AssertSentTimes(t, 2)
	fake.AssertSentToToken(t, "shared-name", func(m fcmtest.SentMessage) bool {
		return m.Title() == "Alert"
	})
	fake.AssertSentToTopic(t, "shared-name", func(m fcmtest.SentMessage) bool {
		return m.Title() == "Alert"
	})
}

func TestFakeFailureKindsAndValidation(t *testing.T) {
	t.Parallel()
	fake := fcmtest.New().
		FailToken("bad", fcmtest.FailureInvalidToken).
		FailToken("mismatch", fcmtest.FailureSenderIDMismatch).
		FailToken("quota", fcmtest.FailureQuotaExceeded).
		FailTopic("down", fcmtest.FailureUnavailable)

	msg := fcm.NewMessage().Notification(fcm.NewNotification().Title("Hi"))
	rep, err := fake.SendMulticast(context.Background(), msg, []string{"ok", "bad", "mismatch", "quota"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ValidTokens()) != 1 || rep.ValidTokens()[0] != "ok" {
		t.Errorf("ValidTokens = %v", rep.ValidTokens())
	}
	if len(rep.InvalidTokens()) != 1 || rep.InvalidTokens()[0] != "bad" {
		t.Errorf("InvalidTokens = %v", rep.InvalidTokens())
	}
	if len(rep.UnknownTokens()) != 1 || rep.UnknownTokens()[0] != "mismatch" {
		t.Errorf("UnknownTokens = %v", rep.UnknownTokens())
	}
	if len(rep.UnregisteredTokens()) != 0 {
		t.Errorf("UnregisteredTokens = %v, want empty (mismatch is not unregistered)", rep.UnregisteredTokens())
	}
	if d, ok := rep.Items()[3].Error().RetryAfter(); !ok || d != 30*time.Second {
		t.Errorf("quota RetryAfter = (%v, %v)", d, ok)
	}

	_, err = fake.SendToTopic(context.Background(), msg, "down")
	var se *fcm.SendError
	if !errors.As(err, &se) || se.Kind() != fcm.KindServerUnavailable {
		t.Fatalf("topic down err = %v", err)
	}
	if d, ok := se.RetryAfter(); !ok || d != 120*time.Second {
		t.Errorf("unavailable RetryAfter = (%v, %v)", d, ok)
	}

	// Local validation still runs on fake.
	badMsg := fcm.NewMessage().Token("ok").Data(map[string]string{"from": "nope"})
	if _, err := fake.Send(context.Background(), badMsg); !errors.Is(err, fcm.ErrReservedDataKey) {
		t.Fatalf("expected ErrReservedDataKey on fake, got %v", err)
	}

	fake.Reset()
	fake.AssertNothingSent(t)
}
