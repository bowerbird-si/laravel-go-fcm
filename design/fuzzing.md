# Fuzzing

`laravel-go-fcm` ships four Go native fuzz targets in `fuzz_test.go` covering every untrusted parser and redaction boundary:

| Target | Surface exercised |
| --- | --- |
| `FuzzServiceAccountJSON` | `ParseServiceAccount`, PEM/RSA validation, and non-leak formatting (`%v`, `%+v`, `%#v`) |
| `FuzzFCMReply` | `ReadReply`, `RefusesToken`, `QuotesToken`, `SendErrorFromReply`, `Retry-After` parsing, and `SendError.Without` redaction |
| `FuzzTokenReply` | `ReadTokenReply`, RFC 6750 bearer token validation, expiry bounds, and error text sanitization |
| `FuzzMessagePayload` | `Message.Custom`, `Message.ToJSON`, `Message.Payload`, `ToToken`, and `ToTopic` target isolation |

## Running locally

```shellscript
go test -fuzz='^FuzzServiceAccountJSON$' -fuzztime=30s .
go test -fuzz='^FuzzFCMReply$' -fuzztime=30s .
go test -fuzz='^FuzzTokenReply$' -fuzztime=30s .
go test -fuzz='^FuzzMessagePayload$' -fuzztime=30s .
```

## Recorded run (2026-12-11)

- `FuzzServiceAccountJSON`: 175,442 executions, 204 new interesting inputs, 0 crashes.
- `FuzzFCMReply`: 98,249 executions, 66 new interesting inputs, 0 crashes.
- `FuzzTokenReply`: 131,192 executions, 237 new interesting inputs, 0 crashes.
- `FuzzMessagePayload`: 173,474 executions, 183 new interesting inputs, 0 crashes.
