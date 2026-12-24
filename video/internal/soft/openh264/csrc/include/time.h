/* SPDX-License-Identifier: MIT */
#ifndef GOASM_TIME_H
#define GOASM_TIME_H
#include_next <time.h>
#ifdef __cplusplus
extern "C" {
#endif
struct timespec { time_t tv_sec; long tv_nsec; };
time_t time(time_t *t);
struct tm *localtime(const time_t *t);
size_t strftime(char *s, size_t n, const char *fmt, const struct tm *tm);
#ifdef __cplusplus
}
#endif
#endif
