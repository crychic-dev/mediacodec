//go:build (linux || darwin || windows) && (amd64 || arm64) && !mediacodec_noopenh264

// SPDX-License-Identifier: MIT

package copenh264

import "github.com/crychic-dev/mediacodec/video/internal/soft/goasm/host"

// rt is the host of the engine: the callbacks its C calls go to it.
var rt = host.New(host.Config{ShadowSizeLog2: shadowSizeLog2, PollCounterOffset: pollCounterOffset})

func host_poll(sp uintptr)             { rt.Poll(sp) }
func host_trap(sp uintptr)             { rt.Trap(sp) }
func malloc(sp, n uintptr) uintptr     { return rt.Malloc(sp, n) }
func free(sp, p uintptr)               { rt.Free(sp, p) }
func realloc(sp, p, n uintptr) uintptr { return rt.Realloc(sp, p, n) }
