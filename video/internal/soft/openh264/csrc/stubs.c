/* SPDX-License-Identifier: MIT */
/* The libc and pthread functions openh264 names that the small libc lacks.
   One thread: mutexes are no-ops, a condition or semaphore wait that no other
   thread could end traps, and creating a thread fails. Logging is off
   (go_h264_open sets WELS_LOG_QUIET), so formatting and files write nothing:
   only openh264's file dumps, which this build has off, would open a file. */
#include <errno.h>
#include <pthread.h>
#include <semaphore.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/sysctl.h>
#include <sys/time.h>
#include <time.h>
#include <unistd.h>

int errno;

void abort(void) { __builtin_trap(); }

int pthread_mutex_init(pthread_mutex_t *m, const pthread_mutexattr_t *attr) { return 0; }
int pthread_mutex_destroy(pthread_mutex_t *m) { return 0; }
int pthread_mutex_lock(pthread_mutex_t *m) { return 0; }
int pthread_mutex_unlock(pthread_mutex_t *m) { return 0; }
int pthread_cond_init(pthread_cond_t *c, const pthread_condattr_t *attr) { return 0; }
int pthread_cond_destroy(pthread_cond_t *c) { return 0; }
int pthread_cond_signal(pthread_cond_t *c) { return 0; }
int pthread_cond_broadcast(pthread_cond_t *c) { return 0; }
int pthread_cond_wait(pthread_cond_t *c, pthread_mutex_t *m) { __builtin_trap(); }
int pthread_cond_timedwait(pthread_cond_t *c, pthread_mutex_t *m, const struct timespec *t) { return ETIMEDOUT; }
int pthread_attr_init(pthread_attr_t *a) { a->stack = 0; return 0; }
int pthread_attr_destroy(pthread_attr_t *a) { return 0; }
int pthread_attr_setstacksize(pthread_attr_t *a, size_t n) { a->stack = n; return 0; }
int pthread_attr_setscope(pthread_attr_t *a, int scope) { return 0; }
int pthread_attr_setschedpolicy(pthread_attr_t *a, int policy) { return 0; }
int pthread_create(pthread_t *t, const pthread_attr_t *a, void *(*f)(void *), void *arg) { return EAGAIN; }
int pthread_join(pthread_t t, void **ret) { return EINVAL; }
pthread_t pthread_self(void) { return 1; }

sem_t *sem_open(const char *name, int oflag, ...) {
	sem_t *s = malloc(sizeof *s);
	if (s) s->value = 0;
	return s ? s : SEM_FAILED;
}
int sem_close(sem_t *s) { free(s); return 0; }
int sem_unlink(const char *name) { return 0; }
int sem_init(sem_t *s, int pshared, unsigned value) { s->value = value; return 0; }
int sem_destroy(sem_t *s) { return 0; }
int sem_wait(sem_t *s) {
	if (s->value <= 0) __builtin_trap();
	s->value--;
	return 0;
}
int sem_trywait(sem_t *s) {
	if (s->value <= 0) { errno = EAGAIN; return -1; }
	s->value--;
	return 0;
}
int sem_timedwait(sem_t *s, const struct timespec *t) {
	if (s->value <= 0) { errno = ETIMEDOUT; return -1; }
	s->value--;
	return 0;
}
int sem_post(sem_t *s) { s->value++; return 0; }
int sem_getvalue(sem_t *s, int *v) { *v = s->value; return 0; }

int sysctlbyname(const char *name, void *old, size_t *oldlen, const void *new_, size_t newlen) { return -1; }
long sysconf(int name) { return 1; }
int usleep(unsigned us) { return 0; }

/* The decoder reads the time only for its statistics. */
int gettimeofday(struct timeval *tv, void *tz) { tv->tv_sec = 0; tv->tv_usec = 0; return 0; }
time_t time(time_t *t) { if (t) *t = 0; return 0; }
struct tm *localtime(const time_t *t) { return 0; }
size_t strftime(char *s, size_t n, const char *fmt, const struct tm *tm) { return 0; }

char *strncpy(char *d, const char *s, size_t n) {
	size_t i = 0;
	for (; i < n && s[i]; i++) d[i] = s[i];
	for (; i < n; i++) d[i] = 0;
	return d;
}

FILE *stderr;
int fprintf(FILE *f, const char *fmt, ...) { return 0; }
int vsnprintf(char *s, size_t n, const char *fmt, va_list ap) {
	if (n) s[0] = 0;
	return 0;
}
int snprintf(char *s, size_t n, const char *fmt, ...) {
	if (n) s[0] = 0;
	return 0;
}
FILE *fopen(const char *path, const char *mode) { return 0; }
int fclose(FILE *f) { return 0; }
size_t fwrite(const void *p, size_t size, size_t n, FILE *f) { return 0; }
int fflush(FILE *f) { return 0; }
int fseek(FILE *f, long off, int whence) { return -1; }
