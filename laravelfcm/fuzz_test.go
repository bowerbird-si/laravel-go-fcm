package laravelfcm_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"

	"github.com/bowerbird-si/laravel-go-fcm/laravelfcm"
)

// FuzzQueueCodecsAndConfig fuzzes DeviceTokens and TopicRoute JSON decoding
// and FCM_* environment parsing.
func FuzzQueueCodecsAndConfig(f *testing.F) {
	f.Add([]byte(`["tok-1","tok-2"]`), []byte(`{"kind":"named","topic":"news"}`), "eu=/tmp/eu.json", "30s")
	f.Add([]byte(`"single-tok"`), []byte(`{"kind":"from_message"}`), `bad={"private_key":"SECRET_MARKER_123"}`, "0")
	f.Add([]byte(`123`), []byte(`{"kind":"unknown"}`), "", "not-a-duration")

	f.Fuzz(func(t *testing.T, rawTokens, rawTopic []byte, sendersVal, timeoutVal string) {
		var dt laravelfcm.DeviceTokens
		if err := json.Unmarshal(rawTokens, &dt); err == nil {
			_ = dt.Slice()
			_ = dt.String()
			_ = fmt.Sprintf("%#v", dt)
		}

		var tr laravelfcm.TopicRoute
		if err := json.Unmarshal(rawTopic, &tr); err == nil {
			_, _ = tr.Name()
			_ = tr.String()
		}

		const marker = "FUZZ_ENV_SECRET_MARKER"
		for _, candidate := range []string{sendersVal, "bad=" + marker + sendersVal} {
			_, err := laravel.New(laravel.Options{
				Config: laraveltest.Config(),
				Env: config.NewEnv(map[string]string{
					"FCM_SENDERS": candidate,
					"FCM_TIMEOUT": timeoutVal,
				}),
				Packages: []laravel.Package{laravelfcm.New()},
			})
			if err != nil && strings.Contains(candidate, marker) && strings.Contains(err.Error(), marker) {
				t.Fatalf("FCM_SENDERS error leaked marker: %v", err)
			}
		}
	})
}
