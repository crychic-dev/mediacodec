/* SPDX-License-Identifier: MIT */
#ifndef GOASM_UNISTD_H
#define GOASM_UNISTD_H
#include <sys/types.h>
#ifdef __cplusplus
extern "C" {
#endif
#define _SC_NPROCESSORS_ONLN 84
long sysconf(int name);
int usleep(unsigned us);
#ifdef __cplusplus
}
#endif
#endif
