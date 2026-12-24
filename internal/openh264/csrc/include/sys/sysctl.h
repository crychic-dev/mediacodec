/* SPDX-License-Identifier: MIT */
#ifndef GOASM_SYS_SYSCTL_H
#define GOASM_SYS_SYSCTL_H
#include <stddef.h>
#ifdef __cplusplus
extern "C"
#endif
int sysctlbyname(const char *name, void *old, size_t *oldlen, const void *new_, size_t newlen);
#endif
