/* SPDX-License-Identifier: MIT */
#ifndef GOASM_STDLIB_H
#define GOASM_STDLIB_H
#include_next <stdlib.h>
static inline int abs(int x) { return __builtin_abs(x); }
#endif
