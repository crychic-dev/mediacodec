/* SPDX-License-Identifier: MIT */
/* The stdio libde265 names: its debug dumps and logging, which this build
   leaves out or turns off (csrc/stubs.c writes nothing). */
#ifndef GOASM_STDIO_H
#define GOASM_STDIO_H
#include <stddef.h>
#include <stdarg.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct FILE FILE;
#define EOF (-1)
int remove(const char *path);
extern FILE *stdout, *stderr;
int fprintf(FILE *f, const char *fmt, ...);
int printf(const char *fmt, ...);
int vfprintf(FILE *f, const char *fmt, va_list ap);
int snprintf(char *s, size_t n, const char *fmt, ...);
int sprintf(char *s, const char *fmt, ...);
int vsnprintf(char *s, size_t n, const char *fmt, va_list ap);
FILE *fopen(const char *path, const char *mode);
int fclose(FILE *f);
size_t fwrite(const void *p, size_t size, size_t n, FILE *f);
size_t fread(void *p, size_t size, size_t n, FILE *f);
int fflush(FILE *f);
int fputs(const char *s, FILE *f);
int putchar(int c);
#ifdef __cplusplus
}
#endif
#endif
