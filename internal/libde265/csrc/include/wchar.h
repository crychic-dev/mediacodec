/* SPDX-License-Identifier: MIT */
/* Only the mbstate_t libc++ names; this build has no wide characters. */
#ifndef GOASM_WCHAR_H
#define GOASM_WCHAR_H
typedef struct { unsigned count, value; } mbstate_t;
#endif
