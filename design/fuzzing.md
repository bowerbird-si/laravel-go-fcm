# Fuzzing

`laravel-go-fcm` ships six Go native fuzz targets covering every untrusted parser, codec, configuration parser, and redaction boundary:

| Target | Package | Surface exercised |
| --- | --- | --- |
| `FuzzServiceAccountJSON` | `fcm` | `ParseServiceAccount`, PEM/RSA validation, non-leak formatting, and non-echoing errors |
| `FuzzFCMReply` | `fcm` | `ReadReply`, `RefusesToken`, `QuotesToken`, `SendErrorFromReply`, `Retry-After` parsing, and `SendError.Without` redaction |
| `FuzzTokenReply` | `fcm` | `ReadTokenReply`, RFC 6750 bearer token validation, expiry bounds, and error text sanitization |
| `FuzzMessagePayload` | `fcm` | `Message.Custom` (raw JSON and typed `json.Number`), `Message.ToJSON`, `Payload`, `ToToken`, and `ToTopic` target isolation |
| `FuzzEndpointsAndMessageUnmarshal` | `fcm` | `Endpoints.WithFCM`/`WithToken` validation (non-leak errors), `IsLoopbackEndpoint`, and queued `Message.UnmarshalJSON` |
| `FuzzQueueCodecsAndConfig` | `laravelfcm` | `DeviceTokens.UnmarshalJSON`, `TopicRoute.UnmarshalJSON`, and `FCM_SENDERS`/`FCM_TIMEOUT` environment parsing |

## Running locally

```shellscript
go test -fuzz='^FuzzServiceAccountJSON$' -fuzztime=30s .
go test -fuzz='^FuzzFCMReply$' -fuzztime=30s .
go test -fuzz='^FuzzTokenReply$' -fuzztime=30s .
go test -fuzz='^FuzzMessagePayload$' -fuzztime=30s .
go test -fuzz='^FuzzEndpointsAndMessageUnmarshal$' -fuzztime=30s .
go test -fuzz='^FuzzQueueCodecsAndConfig$' -fuzztime=30s ./laravelfcm
```

## Recorded run (2026-12-11)

- `FuzzServiceAccountJSON`: 9,153 executions (355 corpus inputs), 0 crashes.
- `FuzzFCMReply`: 18,715 executions (360 corpus inputs), 0 crashes.
- `FuzzTokenReply`: 53,597 executions (341 corpus inputs), 0 crashes.
- `FuzzMessagePayload`: 118,834 executions (96 corpus inputs), 0 crashes.
- `FuzzEndpointsAndMessageUnmarshal`: 102,472 executions (92 corpus inputs), 0 crashes.
- `FuzzQueueCodecsAndConfig`: 7,044 executions (8 corpus inputs), 0 crashes.
