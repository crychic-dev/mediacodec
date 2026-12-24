//go:build !(js && wasm)

package audio_test

// telephonyOpus reports whether the Opus encoder runs in its mode for
// telephony; no native backend's does.
func telephonyOpus() bool { return false }
