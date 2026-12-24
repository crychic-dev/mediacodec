/* SPDX-License-Identifier: MIT */
#ifndef GOASM_SEMAPHORE_H
#define GOASM_SEMAPHORE_H
#include <time.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct { long value; } sem_t;
#define SEM_FAILED ((sem_t *)0)
sem_t *sem_open(const char *name, int oflag, ...);
int sem_close(sem_t *s);
int sem_unlink(const char *name);
int sem_init(sem_t *s, int pshared, unsigned value);
int sem_destroy(sem_t *s);
int sem_wait(sem_t *s);
int sem_trywait(sem_t *s);
int sem_timedwait(sem_t *s, const struct timespec *t);
int sem_post(sem_t *s);
int sem_getvalue(sem_t *s, int *v);
#ifdef __cplusplus
}
#endif
#endif
