package fcm_test

import (
	"fmt"

	"github.com/bowerbird-si/laravel-go-fcm"
)

// The quick start: the README shows this example, and CI runs it.
func Example() {
	fmt.Println(fcm.Version != "")
	// Output: true
}
