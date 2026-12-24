/* SPDX-License-Identifier: MIT */
#ifndef GOASM_STDDEF_H
#define GOASM_STDDEF_H
#include_next <stddef.h>
typedef struct {
	long long ll __attribute__((__aligned__(__alignof__(long long))));
	long double ld __attribute__((__aligned__(__alignof__(long double))));
} max_align_t;
#endif
