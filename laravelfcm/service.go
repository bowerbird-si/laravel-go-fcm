package laravelfcm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"github.com/bowerbird-si/laravel-go-fcm"
	"github.com/bowerbird-si/laravel-go-fcm/fcmtest"
)

type senderEntry struct {
	sender fcm.Sender
	err    error
}

// Service manages the application's configured FCM senders (the default sender
// plus any named senders registered via FCM_SENDERS or Config.Senders) and an
// optional testing fake.
//
// Retrieve it from an application or request context with [From]. Service is
// safe for concurrent use and never reveals credential material in String,
// GoString, or Format output.
type Service struct {
	env          config.Environment
	defaultEntry senderEntry
	named        map[string]senderEntry

	fakeMu sync.RWMutex
	fake   *fcmtest.Fake
}

// From returns the [*Service] installed on ctx's Laravel application. Like
// [laravel.ServicesOf], it panics if ctx carries no application that installed
// [Package].
func From(ctx context.Context) *Service {
	return laravel.ServicesOf[*Service](ctx)
}

// ConfigError returns the default sender's configuration error when the
// application booted outside production without usable credentials, or nil if
// the default sender is ready.
func (s *Service) ConfigError() error {
	return s.defaultEntry.err
}

// Sender resolves the default sender (when name is "") or a named sender
// configured in FCM_SENDERS / Config.Senders. When a testing fake is installed,
// it takes precedence over configured senders.
func (s *Service) Sender(name string) (fcm.Sender, error) {
	if fake := s.activeFake(); fake != nil {
		return fake, nil
	}
	if name == "" {
		if s.defaultEntry.err != nil {
			return nil, s.defaultEntry.err
		}
		if s.defaultEntry.sender == nil {
			return nil, errors.New("laravelfcm: FCM_CREDENTIALS is not set")
		}
		return s.defaultEntry.sender, nil
	}
	entry, ok := s.named[name]
	if !ok {
		return nil, fmt.Errorf("laravelfcm: no FCM sender is named %q", name)
	}
	if entry.err != nil {
		return nil, entry.err
	}
	return entry.sender, nil
}

// Send sends message through the sender selected by [fcm.Message.UsingClient]
// (or the default sender).
func (s *Service) Send(ctx context.Context, message fcm.Message) (map[string]any, error) {
	sender, err := s.senderFor(message)
	if err != nil {
		return nil, err
	}
	return sender.Send(ctx, message)
}

// Validate validates message against FCM (validate_only: true) without
// delivering it.
func (s *Service) Validate(ctx context.Context, message fcm.Message) (map[string]any, error) {
	sender, err := s.senderFor(message)
	if err != nil {
		return nil, err
	}
	return sender.Validate(ctx, message)
}

// SendMulticast sends message to all non-empty device tokens and returns a
// [fcm.MulticastSendReport].
func (s *Service) SendMulticast(ctx context.Context, message fcm.Message, tokens []string) (fcm.MulticastSendReport, error) {
	sender, err := s.senderFor(message)
	if err != nil {
		return fcm.MulticastSendReport{}, err
	}
	return sender.SendMulticast(ctx, message, tokens)
}

// SendAll sends each message to its own target through the sender selected by
// each message's [fcm.Message.UsingClient] (or the default sender), preserving
// input order in the returned report. All messages are validated and all sender
// names are resolved before any request is sent so a failure leaves nothing sent.
func (s *Service) SendAll(ctx context.Context, messages []fcm.Message) (fcm.MulticastSendReport, error) {
	if len(messages) == 0 {
		return fcm.NewMulticastSendReport(nil), nil
	}
	type senderGroup struct {
		sender  fcm.Sender
		indices []int
		msgs    []fcm.Message
	}
	var groups []*senderGroup
	byName := make(map[string]*senderGroup)
	for i, msg := range messages {
		if err := msg.Validate(); err != nil {
			return fcm.MulticastSendReport{}, err
		}
		name, _ := msg.ClientName()
		g, exists := byName[name]
		if !exists {
			sender, err := s.Sender(name)
			if err != nil {
				return fcm.MulticastSendReport{}, err
			}
			g = &senderGroup{sender: sender}
			byName[name] = g
			groups = append(groups, g)
		}
		g.indices = append(g.indices, i)
		g.msgs = append(g.msgs, msg)
	}
	items := make([]fcm.SendReport, len(messages))
	for _, g := range groups {
		rep, err := g.sender.SendAll(ctx, g.msgs)
		if err != nil {
			return fcm.MulticastSendReport{}, err
		}
		repItems := rep.Items()
		if len(repItems) != len(g.indices) {
			return fcm.MulticastSendReport{}, &fcm.ResponseError{Peer: "FCM", Reason: "report count mismatch"}
		}
		for j, origIdx := range g.indices {
			items[origIdx] = repItems[j]
		}
	}
	return fcm.NewMulticastSendReport(items), nil
}

// SendToTopic sends message exclusively to topic (stripping token, condition,
// and fid) through the message's selected sender.
func (s *Service) SendToTopic(ctx context.Context, message fcm.Message, topic string) (map[string]any, error) {
	sender, err := s.senderFor(message)
	if err != nil {
		return nil, err
	}
	return sender.SendToTopic(ctx, message, topic)
}

// InstallFake installs an in-memory [*fcmtest.Fake] on s so sends require no
// credentials and make no network calls. Returns an error outside APP_ENV=testing.
func (s *Service) InstallFake() (*fcmtest.Fake, error) {
	if s.env != config.Testing {
		return nil, errors.New("laravelfcm: a testing fake can only be installed when APP_ENV=testing")
	}
	fake := fcmtest.New()
	s.fakeMu.Lock()
	s.fake = fake
	s.fakeMu.Unlock()
	return fake, nil
}

// Fake installs an in-memory [*fcmtest.Fake] on the test client's Laravel
// application and returns it. Panics if the application is not running in
// APP_ENV=testing or did not install [Package].
func Fake(client interface{ Context() context.Context }) *fcmtest.Fake {
	fake, err := From(client.Context()).InstallFake()
	if err != nil {
		panic(err.Error())
	}
	return fake
}

func (s *Service) activeFake() *fcmtest.Fake {
	s.fakeMu.RLock()
	defer s.fakeMu.RUnlock()
	return s.fake
}

func (s *Service) senderFor(message fcm.Message) (fcm.Sender, error) {
	name, _ := message.ClientName()
	return s.Sender(name)
}

// String formats s safely without exposing credentials or tokens.
func (s *Service) String() string {
	if s == nil {
		return "<nil>"
	}
	names := make([]string, 0, len(s.named))
	for name := range s.named {
		names = append(names, name)
	}
	slices.Sort(names)
	return fmt.Sprintf("laravelfcm.Service{DefaultReady:%t, NamedSenders:%v, FakeActive:%t}",
		s.defaultEntry.sender != nil && s.defaultEntry.err == nil,
		names,
		s.activeFake() != nil,
	)
}

// GoString formats s safely without revealing secrets.
func (s *Service) GoString() string {
	return s.String()
}

// Format writes the redacted service summary for every format verb.
func (s *Service) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(s.String()))
}

// Send is a convenience helper calling [Service.Send] on ctx's application.
func Send(ctx context.Context, message fcm.Message) (map[string]any, error) {
	return From(ctx).Send(ctx, message)
}

// Validate is a convenience helper calling [Service.Validate] on ctx's application.
func Validate(ctx context.Context, message fcm.Message) (map[string]any, error) {
	return From(ctx).Validate(ctx, message)
}

// SendMulticast is a convenience helper calling [Service.SendMulticast] on ctx's application.
func SendMulticast(ctx context.Context, message fcm.Message, tokens []string) (fcm.MulticastSendReport, error) {
	return From(ctx).SendMulticast(ctx, message, tokens)
}

// SendToTopic is a convenience helper calling [Service.SendToTopic] on ctx's application.
func SendToTopic(ctx context.Context, message fcm.Message, topic string) (map[string]any, error) {
	return From(ctx).SendToTopic(ctx, message, topic)
}
