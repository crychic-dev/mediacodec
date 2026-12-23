// Copyright (c) 2026 The liustack/sqlite Authors.
// SPDX-License-Identifier: MIT

//go:build (linux || darwin) && (amd64 || arm64)

package host

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// mapStack maps size bytes aligned to size and an inaccessible guard page
// after them. It maps twice the size, keeps the aligned region and the guard
// page, and gives the rest back. The pages are not reserved: the kernel gives
// them as the C touches them.
func mapStack(size uintptr) (uintptr, error) {
	n := 2*size + pageSize
	p, err := unix.MmapPtr(-1, 0, nil, n, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE|unix.MAP_NORESERVE)
	if err != nil {
		return 0, err
	}
	start := uintptr(p)
	base, end := stackLayout(start, size, pageSize)
	if base > start {
		munmap(start, base-start)
	}
	if start+n > end {
		munmap(end, start+n-end)
	}
	if err := unix.Mprotect(Bytes(base+size, int(pageSize)), unix.PROT_NONE); err != nil {
		munmap(base, size+pageSize)
		return 0, err
	}
	return base, nil
}

func unmapStack(base, size uintptr) { munmap(base, size+pageSize) }

// mmap maps n bytes of zeroed memory.
func mmap(n uintptr) (unsafe.Pointer, error) {
	return unix.MmapPtr(-1, 0, nil, n, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
}

// munmap fails only for an address the host never mapped, a bug of the host.
func munmap(p, n uintptr) {
	if err := unix.MunmapPtr(At(p), n); err != nil {
		panic("host: munmap: " + err.Error())
	}
}
