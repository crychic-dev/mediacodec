//go:build !linux || android

package videoframe

// platformBackends lists the platform's media stacks: none here.
func platformBackends() []backend { return nil }
