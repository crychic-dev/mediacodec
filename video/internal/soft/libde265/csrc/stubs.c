/* SPDX-License-Identifier: MIT */
/* The libc functions libde265 names that the small libc lacks. Its printing
   is debugging and logging, which write nothing here. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

void abort(void) { __builtin_trap(); }

int abs(int x) { return x < 0 ? -x : x; }
long labs(long x) { return x < 0 ? -x : x; }
long long llabs(long long x) { return x < 0 ? -x : x; }

void *calloc(size_t n, size_t size) {
	if (size && n > (size_t)-1 / size)
		return 0;
	void *p = malloc(n * size);
	if (p)
		memset(p, 0, n * size);
	return p;
}

/* The host's malloc gives 16-byte alignment, which is all libde265 asks for. */
void *memalign(size_t alignment, size_t n) {
	if (alignment > 16)
		__builtin_trap();
	return malloc(n);
}

FILE *stdout, *stderr;
int fprintf(FILE *f, const char *fmt, ...) { return 0; }
int printf(const char *fmt, ...) { return 0; }
int vfprintf(FILE *f, const char *fmt, va_list ap) { return 0; }
int snprintf(char *s, size_t n, const char *fmt, ...) {
	if (n)
		s[0] = 0;
	return 0;
}
int sprintf(char *s, const char *fmt, ...) {
	s[0] = 0;
	return 0;
}
int vsnprintf(char *s, size_t n, const char *fmt, va_list ap) {
	if (n)
		s[0] = 0;
	return 0;
}
FILE *fopen(const char *path, const char *mode) { return 0; }
int fclose(FILE *f) { return 0; }
size_t fwrite(const void *p, size_t size, size_t n, FILE *f) { return 0; }
size_t fread(void *p, size_t size, size_t n, FILE *f) { return 0; }
int fflush(FILE *f) { return 0; }
int fputs(const char *s, FILE *f) { return 0; }
int putchar(int c) { return c; }
