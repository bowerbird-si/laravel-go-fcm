# Troubleshooting

Diagnose common configuration, validation, FCM HTTP v1 response, and build issues in `laravel-go-fcm`.

## Startup and configuration errors

### Application fails to boot in production with `FCM_CREDENTIALS is not set`

- **Cause:** When `APP_ENV=production`, `laravelfcm.Package.Register` refuses to start unless `FCM_CREDENTIALS` (or `Config.Credentials` / a non-fake `Config.Sender`) is usable.
- **Fix:** Set `FCM_CREDENTIALS` to the path of a readable Firebase service-account JSON file with `type: "service_account"`, a valid `project_id`, non-empty `client_email`, and an RSA private key of at least 2048 bits.

### Startup error: `FCM_ENDPOINT` or `FCM_TOKEN_ENDPOINT` is not allowed

- **Cause:** The URL uses `http://` for a non-loopback host (including `http://localhost:...`), includes userinfo (`user:pass@`), or has a query string or fragment.
- **Fix:** Use `https://` for remote servers, or a numeric loopback IP (`http://127.0.0.1:<port>/...` or `http://[::1]:<port>/...`) for local test servers, with no userinfo, query, or fragment.

### Startup error: `FCM_SENDERS has an invalid entry`

- **Cause:** An entry in `FCM_SENDERS` is not formatted as `name=path`, uses characters outside `[A-Za-z0-9._-]` in `name`, or contains `{`, `"`, or control characters in `path` (such as a JSON key pasted directly into `FCM_SENDERS`).
- **Fix:** Point each named sender to a file path (`FCM_SENDERS=eu=/etc/secrets/eu.json`), or configure JSON credentials in Go via `Config.Senders`.

### `laravelfcm: a testing fake can only be installed when APP_ENV=testing`

- **Cause:** `laravelfcm.Fake(client)` or `Service.InstallFake()` was called outside `APP_ENV=testing`, or a `*fcmtest.Fake` was passed to `Config.Sender` in `config.Production`.
- **Fix:** Use fakes only in tests where `APP_ENV=testing`.

## Message validation errors (before any request is sent)

| Sentinel error | Cause | Fix |
| --- | --- | --- |
| `fcm.ErrMissingTarget` | `Client.Send` or `Client.Validate` called on a message with no `token`, `topic`, or `condition`. | Set `.Token(...)`, `.Topic(...)`, or `.Condition(...)`, or use `SendMulticast` / `SendToTopic`. |
| `fcm.ErrNoRegistrationTokens` | `SendMulticast` or `"fcm"` channel received only empty `""` strings (such as `OneToken("")`). | Return zero `laravelfcm.DeviceTokens{}` to skip a user without devices, or filter blank tokens before calling `OneToken`. |
| `fcm.ErrReservedDataKey` | A `data` key matches `"from"` or `"message_type"` (any case). | Rename the key (for example, `"sender"` or `"kind"`). |
| `fcm.ErrReservedDataPrefix` | A `data` key starts with `"google"` or `"gcm"` (any case). | Prefix custom application keys with your own namespace instead. |
| `fcm.ErrNotAnObject` | `Custom` was given a non-object, `data` was a JSON list, or an `apns` section (`headers`, `payload`, `fcm_options`, `payload.aps`) was a scalar. | Pass a `*fcm.Object`, `map[string]any`, or struct encoding to a JSON object. |
| `fcm.ErrNotAStringMap` | A custom `data` object contained a non-string value (number, boolean, null, or nested object). | Convert all `data` values to strings before sending. |

## FCM HTTP v1 failure kinds

Match `*fcm.SendError` with `errors.Is` or `errors.As`:

| Sentinel / `Kind()` | HTTP status | Meaning and action |
| --- | --- | --- |
| `fcm.ErrInvalidMessage` / `KindInvalidMessage` | 400 | Malformed message or invalid token (`IsInvalidToken()`). Do not retry (`Permanent() == true`). |
| `fcm.ErrAuthentication` / `KindAuthenticationError` | 401, 403 | Refused OAuth2 token (already retried once unless `THIRD_PARTY_AUTH_ERROR`), revoked service account, or APNs/Webpush credential failure. Check service-account roles and Firebase Console APNs/Webpush keys. |
| `fcm.ErrSenderIDMismatch` / `KindSenderIDMismatch` | 403 | FCM reported `SENDER_ID_MISMATCH` (or `"SenderId mismatch"`). Verify the token was issued for the same Firebase project configured in `FCM_CREDENTIALS` or `UsingClient`. |
| `fcm.ErrNotFound` / `KindNotFound` | 404 | Check `IsUnregisteredToken()`: if true, FCM confirmed `UNREGISTERED` and the device token can be deleted; if false, verify endpoint URL and proxies. |
| `fcm.ErrQuotaExceeded` / `KindQuotaExceeded` | 429 | Rate limited. Inspect `err.RetryAfter()` and back off before retrying. |
| `fcm.ErrServerError` / `KindServerError` | 500 | Transient FCM internal error; safe to retry. |
| `fcm.ErrServerUnavailable` / `KindServerUnavailable` | 502, 503 | Transient unavailability. Inspect `err.RetryAfter()` (non-JSON 502 replies default to 30s when no valid `Retry-After` header is present). |
| `fcm.ErrConnectionFailed` / `KindAPIConnectionFailed` | — | Network/TLS failure or timeout. Check `FCM_CONNECT_TIMEOUT`, `FCM_TIMEOUT`, and outbound network/proxy rules. |

## Withheld success replies (`report.IsWithheld()`)

- **Symptom:** `report.IsSuccess()` is true, but `report.Result()` contains `{"withheld": "the reply quoted the access token"}` and `report.IsWithheld()` is true.
- **Cause:** The HTTP 2xx body returned by the server contained the OAuth2 bearer access token sent in the `Authorization` header. `laravel-go-fcm` withholds the entire body so an echoing proxy or misconfigured endpoint cannot leak the bearer token into logs.
- **Fix:** Verify `FCM_ENDPOINT` points to Google's FCM API and no intervening proxy echoes request headers into response bodies.

## Building on 32-bit `GOARCH=386`

- **Symptom:** `GOARCH=386 go test ./...` fails inside `go.laravel.com/pagination`.
- **Cause:** `go.laravel.com` v0.3.0's `pagination` package contains 64-bit integer constants that overflow 32-bit `int`.
- **Fix:** The root `fcm` package and `fcmtest` have zero framework dependencies and build cleanly on `GOARCH=386`: run `GOARCH=386 go test . ./fcmtest`.
