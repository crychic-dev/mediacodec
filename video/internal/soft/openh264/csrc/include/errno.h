/* SPDX-License-Identifier: MIT */
#ifndef GOASM_ERRNO_H
#define GOASM_ERRNO_H
#ifdef __cplusplus
extern "C" {
#endif
extern int errno;
#ifdef __cplusplus
}
#endif
#define EINTR 4
#define EAGAIN 11
#define ENOMEM 12
#define EINVAL 22
#define ETIMEDOUT 110
#endif
