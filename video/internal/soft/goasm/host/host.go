// Copyright (c) 2026 The liustack/sqlite Authors.
// SPDX-License-Identifier: MIT

// Package host is the part of the Go host of a generated engine that does not
// depend on the C: shadow-stack regions, polls, traps, malloc and mutexes.
// The generated package declares the callbacks its C calls (host_poll,
// host_trap, malloc, free, realloc and the ones of its own prefix) as Go
// functions of its own, and they call this package:
//
//	var rt = host.New(host.Config{ShadowSizeLog2: shadowSizeLog2, PollCounterOffset: pollCounterOffset})
//
//	func host_poll(sp uintptr)          { rt.Poll(sp) }
//	func host_trap(sp uintptr)          { rt.Trap(sp) }
//	func malloc(sp, n uintptr) uintptr  { return rt.Malloc(sp, n) }
//
// The room for a fault on windows/amd64 is in the generated code itself
// (gen.RoomWrappers and the room check of every function).
//go:build ((linux || darwin) && (amd64 || arm64)) || (windows && (amd64 || arm64))

package host

import (
	"fmt"
	"os"
	"unsafe"
)

// HeaderSize is the start of each shadow-stack region that the host keeps for
// itself: the poll counter and the arena byte are inside it, and the C stack
// starts after it.
const HeaderSize = 4096

// ArenaOffset is the byte of the header with the arena the C of the region
// takes its memory from (Malloc).
const ArenaOffset = 144

// DefaultPollInterval is how many ticks of the code run between two calls
// of host_poll when Config.PollInterval is 0.
const DefaultPollInterval = 10000

// Config says what an engine was generated for. ShadowSizeLog2 and
// PollCounterOffset are the constants of the same names in its
// engine_decl_<arch>.go.
type Config struct {
	ShadowSizeLog2    uint
	PollCounterOffset uintptr
	PollInterval      int64
}

// A Host makes and finds the shadow-stack regions of one generated engine.
// The heap of Malloc is shared by every Host of the process.
type Host struct {
	size, pollOffset uintptr
	interval         int64
}

// pageSize is the page of the operating system. Every mapping and guard page
// is a whole number of them.
var pageSize = uintptr(os.Getpagesize())

// New checks c against the page size and the header and returns its Host.
func New(c Config) *Host {
	h := &Host{size: 1 << c.ShadowSizeLog2, pollOffset: c.PollCounterOffset, interval: c.PollInterval}
	if h.interval == 0 {
		h.interval = DefaultPollInterval
	}
	switch {
	case c.ShadowSizeLog2 < 16 || c.ShadowSizeLog2 > 40:
		panic(fmt.Sprintf("host: shadow size log2 %d outside 16 to 40", c.ShadowSizeLog2))
	case pageSize == 0 || pageSize&(pageSize-1) != 0 || h.size%pageSize != 0:
		panic("host: the page size does not divide the shadow stack")
	case h.pollOffset+8 > HeaderSize || (h.pollOffset < ArenaOffset+1 && h.pollOffset+8 > ArenaOffset):
		panic("host: the poll counter is outside the header or meets the arena byte")
	}
	return h
}

// A Stack is one shadow-stack region, aligned to its size and followed by a
// guard page. One goroutine at a time runs C on it.
type Stack struct {
	h     *Host
	base  uintptr
	arena uint8
}

// NewStack maps a region, arms its poll counter and gives it an arena.
func (h *Host) NewStack() (*Stack, error) {
	base, err := mapStack(h.size)
	if err != nil {
		return nil, fmt.Errorf("host: map a shadow stack: %w", err)
	}
	s := &Stack{h: h, base: base, arena: takeArena()}
	*(*int64)(At(base + h.pollOffset)) = h.interval
	*(*uint8)(At(base + ArenaOffset)) = s.arena
	return s, nil
}

// SP is the shadow pointer a call into the C starts with.
func (s *Stack) SP() uintptr { return s.base + HeaderSize }

// Base is the first byte of the region.
func (s *Stack) Base() uintptr { return s.base }

// Free gives the region back. No C may run on it after.
func (s *Stack) Free() {
	if s.base == 0 {
		return
	}
	dropArena(s.arena)
	unmapStack(s.base, s.h.size)
	s.base = 0
}

// Base is the base of the region a shadow pointer is in.
func (h *Host) Base(sp uintptr) uintptr { return sp &^ (h.size - 1) }

// Poll is host_poll: it arms the counter again. Its caller's stack check is
// where the Go runtime can stop the goroutine, so it is a call and not
// inlined: the post-link check holds host_poll to a stack check.
//
//go:noinline
func (h *Host) Poll(sp uintptr) {
	*(*int64)(At(h.Base(sp) + h.pollOffset)) = h.interval
}

// TrapError is the panic of Trap.
type TrapError struct{ SP uintptr }

func (e TrapError) Error() string { return "host: the C trapped" }

// Trap is host_trap: a trap instruction of the C, a check that failed or the
// shadow stack run out. The C of the region cannot go on.
func (h *Host) Trap(sp uintptr) { panic(TrapError{sp}) }

// At makes a pointer of an address of C memory (mmap memory, not Go's).
func At(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

// Bytes is the n bytes of C memory at a.
func Bytes(a uintptr, n int) []byte { return unsafe.Slice((*byte)(At(a)), n) }

// CString is the NUL-terminated string at a, copied.
func CString(a uintptr) string {
	if a == 0 {
		return ""
	}
	n := 0
	for *(*byte)(At(a + uintptr(n))) != 0 {
		n++
	}
	return string(Bytes(a, n))
}

// stackLayout is where a region of size bytes goes in a mapping of
// 2*size+page bytes at start: base is the aligned region and the guard page
// follows it, so end is the end of what is kept.
func stackLayout(start, size, page uintptr) (base, end uintptr) {
	base = (start + size - 1) &^ (size - 1)
	return base, base + size + page
}

func roundUp(n, page uintptr) uintptr { return (n + page - 1) &^ (page - 1) }
