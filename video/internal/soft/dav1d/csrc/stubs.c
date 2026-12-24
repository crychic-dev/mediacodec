/* SPDX-License-Identifier: MIT */
#include <errno.h>
#include <pthread.h>

int errno;

void abort(void) { __builtin_trap(); }

int pthread_mutex_init(pthread_mutex_t *m, const void *attr) { return 0; }
int pthread_mutex_destroy(pthread_mutex_t *m) { return 0; }
int pthread_mutex_lock(pthread_mutex_t *m) { return 0; }
int pthread_mutex_unlock(pthread_mutex_t *m) { return 0; }
int pthread_cond_init(pthread_cond_t *c, const void *attr) { return 0; }
int pthread_cond_destroy(pthread_cond_t *c) { return 0; }
int pthread_cond_signal(pthread_cond_t *c) { return 0; }
int pthread_cond_broadcast(pthread_cond_t *c) { return 0; }
/* No other thread can signal: a wait would never end. */
int pthread_cond_wait(pthread_cond_t *c, pthread_mutex_t *m) { __builtin_trap(); }
int pthread_once(pthread_once_t *o, void (*f)(void)) {
	if (!*o) {
		*o = 1;
		f();
	}
	return 0;
}
int pthread_attr_init(pthread_attr_t *a) { a->stack = 0; return 0; }
int pthread_attr_destroy(pthread_attr_t *a) { return 0; }
int pthread_attr_setstacksize(pthread_attr_t *a, size_t n) { a->stack = n; return 0; }
int pthread_create(pthread_t *t, const pthread_attr_t *a, void *(*f)(void *), void *arg) { return EAGAIN; }
int pthread_join(pthread_t t, void **ret) { return EINVAL; }
pthread_t pthread_self(void) { return 1; }
