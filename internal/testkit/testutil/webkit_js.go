//go:build js && wasm

package testutil

import (
	"strings"
	"syscall/js"
)

// WebKit reports whether the page runs in a WebKit browser (Safari, and every
// browser on iOS), going by the user agent string.
func WebKit() bool {
	nav := js.Global().Get("navigator")
	if nav.Type() != js.TypeObject {
		return false
	}
	ua := nav.Get("userAgent")
	if ua.Type() != js.TypeString {
		return false
	}
	s := ua.String()
	return strings.Contains(s, "AppleWebKit") && !strings.Contains(s, "Chrome/") && !strings.Contains(s, "Chromium/") && !strings.Contains(s, "Edg/")
}
