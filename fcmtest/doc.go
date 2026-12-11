// Package fcmtest provides an in-memory fake FCM sender for tests.
//
// It implements [fcm.Sender] with no network calls or service-account
// credentials, validates messages locally just like [*fcm.Client], records every
// prepared wire payload, and supports scripting per-token and per-topic FCM
// failures.
//
// Community package, not affiliated with Laravel.
package fcmtest
