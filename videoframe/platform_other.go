//go:build !(linux && !android) && !(windows && (amd64 || arm64)) && !darwin && !android

package videoframe

// platformBackends lists the platform's media stacks: none here.
func platformBackends() []backend { return nil }
