//go:build js && wasm

package containertest_test

import "github.com/crychic-dev/mediacodec/internal/testkit/testutil"

// telephonyOpus reports whether the Opus encoder runs in its mode for
// telephony, which filters the low end (WebKit's does).
func telephonyOpus() bool { return testutil.WebKit() }
