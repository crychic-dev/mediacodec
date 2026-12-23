//go:build !(linux && !android)

package picture

import "github.com/crychic-dev/mediacodec/picture/internal/core"

// platform is empty: this platform has no image backend of its own, and
// the Go backend serves every call.
var platform []core.Backend
