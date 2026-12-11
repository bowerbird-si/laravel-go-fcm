// Package laravelfcm integrates Firebase Cloud Messaging with Laravel for Go:
// the "fcm" and "fcm-topic" notification channels, environment configuration
// (FCM_CREDENTIALS, FCM_SENDERS, FCM_ENDPOINT, FCM_TOKEN_ENDPOINT, FCM_TIMEOUT,
// FCM_CONNECT_TIMEOUT), the application FCM service, the NotificationFailed
// event, and a testing fake.
//
// Install it with laravel.Options.Packages:
//
//	laravel.Options{
//		Packages: []laravel.Package{laravelfcm.New()},
//	}
//
// The framework-free builder and HTTP v1 client live in the root fcm package.
//
// Community package, not affiliated with Laravel.
//
// PHP equivalent: laravel-notification-channels/fcm (FcmChannel and FcmTopicChannel).
package laravelfcm
