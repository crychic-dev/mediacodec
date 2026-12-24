// Copyright (c) 2026 The liustack/sqlite Authors.
// SPDX-License-Identifier: MIT

//go:build windows && (amd64 || arm64)

package host

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// mapStack maps size bytes aligned to size and an inaccessible guard page
// after them. Windows frees a reservation only whole, so it reserves twice the
// size to find an aligned address, frees it, and takes the aligned part at
// that address, again if another thread took the address in between. The
// pages are committed: a page the C touched while only reserved would stop
// the process. Commit charges the commit limit, not memory.
func mapStack(size uintptr) (uintptr, error) {
	for range 16 {
		p, err := windows.VirtualAlloc(0, 2*size+pageSize, windows.MEM_RESERVE, windows.PAGE_NOACCESS)
		if err != nil {
			return 0, err
		}
		base, _ := stackLayout(p, size, pageSize)
		if err := windows.VirtualFree(p, 0, windows.MEM_RELEASE); err != nil {
			return 0, err
		}
		got, err := windows.VirtualAlloc(base, size+pageSize, windows.MEM_RESERVE|windows.MEM_COMMIT, windows.PAGE_READWRITE)
		if err == windows.ERROR_INVALID_ADDRESS {
			continue // another thread took the address
		}
		if err != nil {
			return 0, err
		}
		var old uint32
		if err := windows.VirtualProtect(got+size, pageSize, windows.PAGE_NOACCESS, &old); err != nil {
			windows.VirtualFree(got, 0, windows.MEM_RELEASE)
			return 0, err
		}
		return got, nil
	}
	return 0, errors.New("no aligned address could be kept")
}

func unmapStack(base, size uintptr) { munmap(base, size+pageSize) }

func mmap(n uintptr) (unsafe.Pointer, error) {
	p, err := windows.VirtualAlloc(0, n, windows.MEM_RESERVE|windows.MEM_COMMIT, windows.PAGE_READWRITE)
	return At(p), err
}

// munmap gives back all of what one mmap or mapStack gave at p.
func munmap(p, n uintptr) {
	if err := windows.VirtualFree(p, 0, windows.MEM_RELEASE); err != nil {
		panic("host: VirtualFree: " + err.Error())
	}
}
