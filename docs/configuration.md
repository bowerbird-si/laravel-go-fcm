# Configuration

Configure Firebase service-account credentials, named multi-project senders, custom endpoints, and HTTP timeouts using environment variables or Go code.

## Environment variables

`laravelfcm.New()` reads these variables from `app.Env()` during `Package.Register`:

| Variable | Description | Default |
| --- | --- | --- |
| `FCM_CREDENTIALS` | Default sender service-account key: a path to a JSON key file (recommended), or the raw JSON string. | none |
| `FCM_SENDERS` | Additional named senders selected by `Message.UsingClient(name)`, as comma-separated `name=path` entries. | none |
| `FCM_ENDPOINT` | FCM HTTP v1 API base URL. Must be `https`, or `http` on a numeric loopback IP (`127.0.0.1`, `::1`). | `https://fcm.googleapis.com/v1/` |
| `FCM_TOKEN_ENDPOINT` | OAuth2 token endpoint where signed JWT assertions are exchanged for access tokens. Same URL rules as `FCM_ENDPOINT`. | `https://oauth2.googleapis.com/token` |
| `FCM_TIMEOUT` | Per-request HTTP timeout. Accepts Go durations (`30s`, `500ms`) or positive integer seconds (`30`). | `30s` |
| `FCM_CONNECT_TIMEOUT` | TCP/TLS connection timeout. Accepts Go durations or positive integer seconds. | `10s` |

## Configuring in Go

Pass one or more configure callbacks to `laravelfcm.New(...)` to override values after `app.Env()` has been read:

```go
laravelfcm.New(func(cfg *laravelfcm.Config) {
	cfg.Timeout = 15 * time.Second
	cfg.ConnectTimeout = 5 * time.Second
	cfg.Senders = map[string]laravelfcm.Credentials{
		"eu": laravelfcm.CredentialsFile("/etc/secrets/firebase-eu.json"),
	}
})
```

Each entry in `FCM_SENDERS` must be `name=path`:

- `name`: 1 to 64 ASCII letters, digits, `-`, `_`, or `.`.
- `path`: 1 to 4096 bytes with no `{`, `"`, or ASCII control bytes (preventing a JSON key pasted by mistake from being parsed as paths or echoed in errors).

To pass a named sender's credentials as JSON instead of a file path, configure `cfg.Senders` in Go with `laravelfcm.CredentialsJSON(...)`.

## Startup checks by environment

- **Every environment:** invalid `FCM_ENDPOINT`, `FCM_TOKEN_ENDPOINT`, `FCM_TIMEOUT`, `FCM_CONNECT_TIMEOUT`, or malformed `FCM_SENDERS` syntax stops application startup immediately.
- **Production (`APP_ENV=production`):** the application refuses to start if `FCM_CREDENTIALS` is missing or invalid (unless `Config.Sender` supplies a non-fake `fcm.Sender`), or if a test fake (`*fcmtest.Fake`) is installed as `Config.Sender` or in `Config.NamedSenders`.
- **Non-production (`local`, `testing`, etc.):** the application boots even without default credentials. `laravelfcm.From(ctx).ConfigError()` reports why the default sender is unavailable, and any send through it returns that error until credentials or `laravelfcm.Fake(client)` are configured.
- **Named senders:** each named sender's credentials are read during `Register`. If a named sender's key file is unreadable or invalid, its error is stored without repeating the path or key and returned when a message selects that sender.

## Standalone client configuration

Without Laravel for Go, construct `*fcm.Client` directly from a `*fcm.ServiceAccount`:

```go
account, err := fcm.ReadServiceAccountFile("/etc/secrets/firebase.json")
if err != nil {
	return err
}
client, err := fcm.NewClient(
	account,
	fcm.WithTimeout(15*time.Second),
	fcm.WithConnectTimeout(5*time.Second),
)
```

Available options: `WithEndpoints`, `WithFCMEndpoint`, `WithTokenEndpoint`, `WithTimeout`, `WithConnectTimeout`, `WithHTTPClient`, and `WithClock`.

## Endpoints and proxies

Only `https://` URLs and cleartext `http://` URLs on numeric loopback IP addresses (`127.0.0.0/8` or `::1` with no IPv6 zone) are allowed. Hostnames such as `http://localhost:8080` are rejected so DNS or `/etc/hosts` misconfiguration cannot send a bearer token off-host in cleartext.

Requests to `http` loopback endpoints bypass `HTTP_PROXY` / `ALL_PROXY` environment variables automatically; `https` requests (including `https` on loopback) honor standard proxy settings. Redirects are disabled on every client.
