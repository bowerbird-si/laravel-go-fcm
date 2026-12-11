package laravelfcm

import (
	"errors"
	"fmt"
	"slices"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"github.com/bowerbird-si/laravel-go-fcm"
)

type testFakeMarker interface {
	IsFCMTestFake() bool
}

// Package installs Firebase Cloud Messaging in a Laravel for Go application:
// the [*Service], [Channel] ("fcm"), and [TopicChannel] ("fcm-topic").
//
// Its zero value installs the defaults. Package is immutable: [Package.Register]
// constructs fresh state for each application, so one Package value may be
// shared across applications and parallel tests.
//
// PHP equivalent: laravel-notification-channels/fcm channels + kreait/laravel-firebase setup.
type Package struct {
	configure []func(cfg *Config)
}

// New returns the Laravel package. Each configure callback modifies [Config]
// after reading FCM_* variables from the environment:
//
//	laravel.Options{
//		Packages: []laravel.Package{
//			laravelfcm.New(func(cfg *laravelfcm.Config) {
//				cfg.Timeout = 10 * time.Second
//			}),
//		},
//	}
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: slices.Clone(configure)}
}

// Register installs the FCM service and both notification channels on app.
// Returning an error prevents the application from starting.
func (p *Package) Register(app *laravel.Registrar) error {
	if p == nil {
		return errors.New("laravelfcm: the package is nil: create it with New")
	}
	cfg := defaultConfig()
	cfg.readFrom(app.Env())
	for _, change := range p.configure {
		if change != nil {
			change(&cfg)
		}
	}

	svc, err := buildService(cfg, app.Config().App.Env)
	if err != nil {
		return fmt.Errorf("laravelfcm: %w", err)
	}

	app.Services(svc)
	app.NotificationChannels(Channel, TopicChannel)
	return nil
}

func buildService(cfg Config, env config.Environment) (*Service, error) {
	if cfg.envErr != nil {
		return nil, cfg.envErr
	}
	if cfg.Timeout <= 0 {
		return nil, errors.New("FCM_TIMEOUT must be above zero")
	}
	if cfg.ConnectTimeout <= 0 {
		return nil, errors.New("FCM_CONNECT_TIMEOUT must be above zero")
	}

	endpoints, err := fcm.NewEndpoints().WithFCM(cfg.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("FCM_ENDPOINT: %w", err)
	}
	endpoints, err = endpoints.WithToken(cfg.TokenEndpoint)
	if err != nil {
		return nil, fmt.Errorf("FCM_TOKEN_ENDPOINT: %w", err)
	}

	// Validate FCM_SENDERS syntax in every environment; never repeat invalid values.
	envSenders := make(map[string]Credentials, len(cfg.sendersEnv))
	for _, rawEntry := range cfg.sendersEnv {
		if rawEntry == "" {
			return nil, errors.New("FCM_SENDERS contains an empty entry: expected comma-separated name=path entries")
		}
		name, path, ok := parseSenderEntry(rawEntry)
		if !ok {
			return nil, errors.New("FCM_SENDERS has an invalid entry: expected name=path with a valid sender name and file path")
		}
		envSenders[name] = CredentialsFile(path)
	}

	production := env == config.Production
	if production {
		if isTestFake(cfg.Sender) {
			return nil, errors.New("a testing fake cannot be installed in production")
		}
		for name, s := range cfg.NamedSenders {
			if isTestFake(s) {
				return nil, fmt.Errorf("named sender %q cannot use a testing fake in production", name)
			}
		}
	}

	buildClient := func(creds Credentials) (fcm.Sender, error) {
		acct, err := creds.Read()
		if err != nil {
			return nil, err
		}
		opts := []fcm.ClientOption{
			fcm.WithEndpoints(endpoints),
			fcm.WithTimeout(cfg.Timeout),
			fcm.WithConnectTimeout(cfg.ConnectTimeout),
		}
		if cfg.HTTPClient != nil {
			opts = append(opts, fcm.WithHTTPClient(cfg.HTTPClient))
		}
		return fcm.NewClient(acct, opts...)
	}

	svc := &Service{
		env:   env,
		named: make(map[string]senderEntry),
	}

	if cfg.Sender != nil {
		svc.defaultEntry = senderEntry{sender: cfg.Sender}
	} else {
		client, err := buildClient(cfg.Credentials)
		if err != nil {
			if production {
				return nil, err
			}
			svc.defaultEntry = senderEntry{err: err}
		} else {
			svc.defaultEntry = senderEntry{sender: client}
		}
	}

	// Build named senders from FCM_SENDERS, then overlay code-configured Senders
	// and NamedSenders.
	for name, creds := range envSenders {
		client, err := buildClient(creds)
		svc.named[name] = senderEntry{sender: client, err: err}
	}
	for name, creds := range cfg.Senders {
		client, err := buildClient(creds)
		svc.named[name] = senderEntry{sender: client, err: err}
	}
	for name, custom := range cfg.NamedSenders {
		if custom == nil {
			return nil, fmt.Errorf("named sender %q must not be nil", name)
		}
		svc.named[name] = senderEntry{sender: custom}
	}

	return svc, nil
}

func isTestFake(s fcm.Sender) bool {
	if s == nil {
		return false
	}
	m, ok := s.(testFakeMarker)
	return ok && m.IsFCMTestFake()
}
