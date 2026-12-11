# FCM threat model

`laravel-go-fcm` sends push notifications through Firebase Cloud Messaging (FCM) HTTP v1 on behalf of a Firebase project. Its primary secrets are the service-account `private_key` and the short-lived OAuth2 bearer access tokens minted from it. Its untrusted inputs are HTTP responses from the network, environment configuration, and arbitrary JSON options supplied by callers.

## Trust boundaries

- **Service-account credentials** come from the host application via a file path or JSON string (`FCM_CREDENTIALS`, `FCM_SENDERS`, or `laravelfcm.Config`). A file is read once into a temporary byte slice cleared before returning, and validated before use: `type` must be `"service_account"`, `project_id` must match Google's project ID grammar, `client_email` must be non-empty, and `private_key` must be a valid PKCS#8 or PKCS#1 RSA key of at least 2048 bits. `token_uri` inside the key file is ignored so a key file cannot choose where signed JWT assertions are posted.
- **FCM and the OAuth2 token endpoint** are network peers reached over HTTPS (or cleartext `http` on a numeric loopback IP address for local testing). All replies are treated as untrusted bytes, status codes, and headers.
- **Application code** constructs messages and custom JSON options. Local validation and APNs processors run over those values before any request leaves the process.
- **Process environment** supplies `FCM_*` settings and `HTTP_PROXY` / `HTTPS_PROXY` variables.

## Assets

| Asset | Permitted exposure |
| --- | --- |
| Service-account `private_key` | In-process signing only (`*rsa.PrivateKey`). Never logged, never formatted by `%v`/`%+v`/`%#v`, never marshaled to JSON/text, never echoed in errors. (`project_id` and `client_email` appear in `ServiceAccount` summaries and JWT assertions; `private_key_id`, when present, appears as the JWT `kid` header.) |
| Raw `Credentials` path or JSON | Read only when building a `*fcm.ServiceAccount`. Never shown by `String`, `GoString`, `Format`, `LogValue`, `MarshalText`, `MarshalJSON`, or file-read errors (a caller might paste raw JSON where a path belongs). |
| OAuth2 access token | Sent only in the `Authorization: Bearer` header to the configured FCM endpoint (over HTTPS, or cleartext `http` on a numeric loopback IP bypassing proxies), or returned from `Client.AccessToken` to callers carrying their own transport. Never printed by `Client`, `Service`, or `HTTPResponse`, and stripped from error messages, `Errors()`, and withheld success replies. |
| Device tokens | Sent to FCM and passed to `NotificationFailed` listeners so applications can prune expired devices. Treated as personal identifiers; `DeviceTokens.String()` prints only a count. |

## Controls

### Credentials and configuration

- `ServiceAccount` keeps its `*rsa.PrivateKey` unexported and implements `String`, `GoString`, `Format`, `LogValue`, `MarshalText`, and `MarshalJSON` without revealing `private_key`. `ReadServiceAccountFile` clears the raw file buffer via `clear(data)` after parsing and returns `ErrCredentialsFile` without repeating the file path.
- `laravelfcm.Credentials` stores its file path or JSON behind an unexported pointer so formatting an enclosing `Config` with `%#v` cannot expose the string.
- `laravelfcm.Config` formatting shows only the entry count for `FCM_SENDERS`, the names of code-configured senders, whether endpoints use Google's defaults or custom settings, and the timeout durations.
- `FCM_SENDERS` enforces `name=path` syntax (name: 1..64 ASCII `[A-Za-z0-9._-]`; path: 1..4096 bytes with no `{`, `"`, or ASCII control bytes). A service-account JSON pasted into `FCM_SENDERS` is rejected at startup without echoing its contents.
- `IsValidProjectID` restricts `project_id` to 6..30 lowercase ASCII letters, digits, and hyphens, starting with a letter and not ending with a hyphen, preventing URL path injection into `projects/{project_id}/messages:send`.
- Endpoints must be `https`, or `http` on a numeric loopback IP address (`127.0.0.0/8` or `::1` without an IPv6 zone). Hostnames such as `localhost` are rejected for `http`. Userinfo, query strings, and fragments are rejected, and `EndpointError` never echoes the rejected URL.

### Requests and token handling

- `Client` uses its own `*http.Client` with redirects disabled (`http.ErrUseLastResponse`), a connect timeout (`DefaultConnectTimeout` = 10s), and a per-request timeout (`DefaultTimeout` = 30s).
- On the default `http.Transport`, `Proxy` returns `(nil, nil)` for any `http` loopback request (`IsLoopbackEndpoint`) so cleartext test traffic never transits an environment `HTTP_PROXY`; HTTPS requests (including `https` on loopback) use `http.ProxyFromEnvironment`.
- JWT assertions request only `https://www.googleapis.com/auth/firebase.messaging` (`FCMScope`). Timestamp addition saturates at `math.MaxUint64` to prevent wraparound.
- Accepted OAuth2 access tokens must match RFC 6750 bearer syntax and be at most 4 KiB. Cached lifetimes are capped at 24 hours (`MaxTokenLifetime`) and refreshed 60 seconds before expiry (`RefreshMargin`). Cached token byte slices are cleared with `clear()` on overwrite or invalidation.
- When FCM returns HTTP 401 (other than an `FcmError` detail with `errorCode: "THIRD_PARTY_AUTH_ERROR"`), `Client` invalidates the refused token, fetches a new one, and retries only the refused requests at most once when the endpoint issues a different token. If refresh fails, returns the same token, or fails 401 again, the refused token is invalidated and the refusal is reported (at most two wire attempts per call). The exemption for `THIRD_PARTY_AUTH_ERROR` applies per response; a separate non-third-party 401 in the same concurrent batch can still drop the shared cached token.
- Multicast sends run in chunks of `TokensPerRequest` (500) with at most `ConcurrentRequests` (16) concurrent goroutines per batch per call.

### Replies and redaction

- `Client` reads at most `MaxResponseBytes + 1` bytes (65,537 bytes) via `io.LimitReader`. Any reply exceeding 64 KiB fails closed: `ReadReply` and `ReadTokenReply` return `ErrInvalidResponse`, `SendErrorFromReply` replaces the body with `"the reply is longer than 64 KiB"` without quoting it, and `RefusesToken` treats an oversize 401 as a token refusal without parsing.
- Only `2xx` replies with a JSON object or array body succeed (`ReadReply`); single-send methods (`Send`, `Validate`, `SendToTopic`) accept only JSON objects or PHP's empty `[]` and reject non-empty arrays with `ErrInvalidResponse`. Any `3xx` response fails with `KindMessagingError` because redirects are disabled and the status alone cannot confirm delivery.
- Success replies are checked with `QuotesToken`; if the reply echoes any access token in any string (raw or JSON-escaped, including `\u2028`/`\u2029`), object key, number (raw or decoded int/float rendering), boolean, or null, the reply is withheld (`SendReport.IsWithheld() == true`) and replaced with `{"withheld": "the reply quoted the access token"}`.
- Error messages, `Errors()`, and transport errors strip access tokens and assertions longest-first (`SendError.Without`). Whole-reply JSON error messages are redacted in a single JSON-token pass preserving unrelated duplicate keys, spacing, and large numbers; non-JSON messages replace occurrences in place before any UTF-8 normalization. `SendError.Format` writes the message verbatim rather than adding Go escapes that could recombine with adjacent text.
- `IsInvalidToken` (evaluated in linear O(n) time per line) and `IsUnregisteredToken` are computed from the original reply before redaction so a token spelling `"UNREGISTERED"` or `"valid"` cannot mask the predicate.
- Token endpoint error strings (`error`, `error_description`) have assertions removed, control characters and U+2028/U+2029 replaced with spaces, and length truncated to 300 runes.
- `parseRetryAfter` validates HTTP dates strictly via `http.ParseTime` (IMF-fixdate, RFC 850, ANSI C), enforces years 1970..9999 and non-overflowing durations, and evaluates relative to the post-response clock (non-JSON 502 replies still carry PHP's 30-second fallback).

### Target and environment safety

- `ToToken` and `ToTopic` remove `token`, `condition`, `topic`, and `fid` before inserting the authoritative target, ensuring message options cannot redirect multicast or topic deliveries.
- `SendReport.WasSentToUnregisteredToken` and `NotificationFailed.IsUnregisteredToken` hold only for HTTP 404 with an `FcmError`-typed `UNREGISTERED` detail on a device token target (`SendError.IsUnregisteredToken` checks the error detail alone without target context). `IsUnknownToken` preserves PHP's broader rule (any 404 or `SenderIdMismatch`, where `SenderIdMismatch` can come from an untyped detail or message text as in PHP).
- In `config.Production`, `laravelfcm.Package.Register` refuses to boot without usable default credentials (unless a non-fake `Config.Sender` is supplied) or when a test fake (`IsFCMTestFake()`) is installed. `laravelfcm.Fake` and `Service.InstallFake` succeed only when `APP_ENV=testing`.

## Residual risks

- A service-account key supplied as JSON in `FCM_CREDENTIALS` or `Config.Credentials` stays in process memory for the lifetime of the process; prefer a mode-0600 key file path.
- An idle sender keeps its last cached access token in memory until replaced or process exit; a memory dump during that window contains it.
- `SendError.Errors()` redaction replaces numbers, booleans, or nulls that spell a secret with `"[not shown]"`, changing their JSON type; tokens short enough to be substrings of fixed sentences or `"[not shown]"` cannot be distinguished from them.
- A peer that splits an access token across two separate JSON strings will not trigger single-piece redaction.
- `Client.Send` returns `map[string]any{"withheld": ...}` when a success reply echoes the token; callers that inspect `Send`'s map without using `SendMulticast` / `SendReport.IsWithheld()` must check for the `"withheld"` sentinel if they consume reply fields.
- An `http` loopback endpoint trusts localhost's loopback interface; another local process bound to that port first would receive the token in cleartext.
- `ConcurrentRequests` (16) bounds one call; concurrent callers each run up to 16 in-flight requests and may each trigger a token fetch on a cold cache.
