# Security

Understand the trust boundaries, credential handling, token redaction guarantees, and application responsibilities for `laravel-go-fcm`.

For the full threat model and residual risk analysis, see [design/threat-model.md](../design/threat-model.md). To report a vulnerability privately, follow [SECURITY.md](../SECURITY.md).

## What the package enforces

- **Private key protection:** `ServiceAccount` requires a PKCS#8 or PKCS#1 RSA `private_key` of at least 2048 bits (checked in exact bits), clears the raw file buffer after `ReadServiceAccountFile`, and never prints `private_key` via `String`, `GoString`, `Format` (`%v`, `%+v`, `%#v`), `slog.LogValuer`, `MarshalText`, `MarshalJSON`, or validation errors. (`project_id` and `client_email` are shown in `ServiceAccount` summaries and JWT claims; `private_key_id` is sent as the JWT `kid` header when present.)
- **Redacted configuration:** `laravelfcm.Credentials` keeps file paths and raw JSON behind an unexported pointer so formatting `Config` never prints secret material or file paths. `FCM_SENDERS` rejects entries containing `{`, `"`, or control characters without echoing them.
- **URL and proxy safety:** `project_id` is validated against Google's 6..30-character grammar before being placed into the send URL. `FCM_ENDPOINT` and `FCM_TOKEN_ENDPOINT` accept only `https://`, or `http://` on a numeric loopback IP (`127.0.0.0/8` or `::1`, no IPv6 zone), never `http://localhost`, and reject userinfo, queries, and fragments without echoing the rejected URL. `token_uri` inside a key file is ignored. Requests to `http` loopback endpoints bypass `HTTP_PROXY` automatically; `https` requests retain environment proxies. Redirects are disabled.
- **Least-privilege OAuth2 token handling:** JWT assertions request only `https://www.googleapis.com/auth/firebase.messaging`. Accepted access tokens must satisfy RFC 6750 bearer syntax and be at most 4 KiB. Cached lifetimes are capped at 24 hours, refreshed 60 seconds before expiry, and cleared on overwrite or invalidation. A `401` refusal (other than `THIRD_PARTY_AUTH_ERROR`) drops the cached token and retries refused requests at most once with a newly issued token.
- **Bounded replies and secret redaction:** Every HTTP response is read up to 64 KiB (`MaxResponseBytes`) and fails closed past that cap. Only `2xx` replies succeed. Access tokens and assertions are stripped longest-first from `SendError.Message()`, `SendError.Errors()`, transport errors, and token endpoint error descriptions; success replies that echo an access token are withheld (`SendReport.IsWithheld()`). `IsInvalidToken()` and `IsUnregisteredToken()` are computed before redaction.
- **Target isolation:** `ToToken` and `ToTopic` remove `token`, `condition`, `topic`, and `fid` before inserting the authoritative target so message options cannot redirect multicast or topic deliveries.
- **Production guards:** `laravelfcm` refuses to start in `APP_ENV=production` without usable default credentials or with a test fake installed, and `laravelfcm.Fake` only installs when `APP_ENV=testing`.
- **No telemetry:** The package contacts only the configured FCM endpoint and OAuth2 token endpoint.

## What your application still must do

- **Prefer a file path for `FCM_CREDENTIALS`:** Store the service-account JSON file outside the repository with mode `0600`. Raw JSON in environment variables stays in process memory for the lifetime of the process.
- **Limit service-account IAM roles:** Grant the service account only the Firebase Cloud Messaging send role (for example, `Firebase Cloud Messaging API Admin` or a custom role with `cloudmessaging.messages.create`); OAuth2 scopes cannot restrict wider IAM roles held by the key.
- **Verify token ownership:** Bind each stored device token to the authenticated user who registered it so one user cannot receive another user's notifications.
- **Drop tokens with `IsUnregisteredToken()`:** Use `e.IsUnregisteredToken()` rather than `e.IsUnknownToken()` in `NotificationFailed` listeners so gateway 404s or project mismatches do not delete active devices.
- **Keep sensitive data off lock screens:** Avoid placing private details in notification `Title` or `Body`; treat device tokens as personal identifiers and FCM topics as project-public broadcasts.
- **Handle peer error text carefully:** Error messages and `Errors()` quote bounded responses from FCM and the token endpoint (with access tokens and assertions removed). Validate or avoid rendering raw peer error text to end users.
- **Use a strong `APP_KEY`:** Queued notifications store device tokens encrypted with Laravel's `APP_KEY`.
