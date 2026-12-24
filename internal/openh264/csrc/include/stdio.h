/* SPDX-License-Identifier: MIT */
/* What openh264 names of stdio: logging, which the example turns off, and
   debug dumps that are not compiled in. csrc/stubs.c writes nothing. */
#ifndef GOASM_STDIO_H
#define GOASM_STDIO_H
#include <stddef.h>
#include <stdarg.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct FILE FILE;
extern FILE *stderr;
#define SEEK_SET 0
#define SEEK_CUR 1
#define SEEK_END 2
int fprintf(FILE *f, const char *fmt, ...);
int vsnprintf(char *s, size_t n, const char *fmt, va_list ap);
int snprintf(char *s, size_t n, const char *fmt, ...);
FILE *fopen(const char *path, const char *mode);
int fclose(FILE *f);
size_t fwrite(const void *p, size_t size, size_t n, FILE *f);
int fflush(FILE *f);
int fseek(FILE *f, long off, int whence);
#ifdef __cplusplus
}
#endif
#endif
