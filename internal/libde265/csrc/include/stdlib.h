/* SPDX-License-Identifier: MIT */
#ifndef GOASM_STDLIB_H
#define GOASM_STDLIB_H
#include_next <stdlib.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct { int quot, rem; } div_t;
typedef struct { long quot, rem; } ldiv_t;
typedef struct { long long quot, rem; } lldiv_t;
div_t div(int a, int b);
ldiv_t ldiv(long a, long b);
lldiv_t lldiv(long long a, long long b);
int abs(int x);
long labs(long x);
long long llabs(long long x);
void *calloc(size_t n, size_t size);
void *memalign(size_t alignment, size_t n);
#ifdef __cplusplus
}
#endif
#endif
