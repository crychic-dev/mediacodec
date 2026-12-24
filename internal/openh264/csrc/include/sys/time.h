/* SPDX-License-Identifier: MIT */
#ifndef GOASM_SYS_TIME_H
#define GOASM_SYS_TIME_H
#include_next <sys/time.h>
#ifdef __cplusplus
extern "C"
#endif
int gettimeofday(struct timeval *tv, void *tz);
#endif
