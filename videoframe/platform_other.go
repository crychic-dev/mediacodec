//go:build !(linux && !android) && !(windows && (amd64 || arm64))

package videoframe

// platformBackends lists the platform's media stacks: none here.
func platformBackends() []backend { return nil }
