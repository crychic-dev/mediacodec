/* SPDX-License-Identifier: MIT */
#ifndef GOASM_STRING_H
#define GOASM_STRING_H
#include_next <string.h>
#ifdef __cplusplus
extern "C"
#endif
char *strncpy(char *d, const char *s, size_t n);
#endif
