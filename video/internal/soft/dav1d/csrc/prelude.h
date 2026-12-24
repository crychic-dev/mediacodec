/* SPDX-License-Identifier: MIT */
/* Declarations the freestanding libc lacks. Only dead code calls them: the
   printf calls under if (DEBUG_BLOCK_INFO), which is 0, and the unused static
   inline helpers of include/common/dump.h. None is left after -O2, and the
   driver would refuse a reference to one (it has no definition). */
#include <stddef.h>
typedef struct FILE FILE;
extern FILE *stdout, *stderr;
int printf(const char *fmt, ...);
int fprintf(FILE *f, const char *fmt, ...);
FILE *fopen(const char *path, const char *mode);
size_t fwrite(const void *p, size_t size, size_t n, FILE *f);
int fclose(FILE *f);
#define abs(x) __builtin_abs(x)
#define llabs(x) __builtin_llabs(x)
