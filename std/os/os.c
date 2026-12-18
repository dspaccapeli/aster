/* std/os: command-line arguments, environment variables, working directory, and process exit. */

#include "runtime.h"

#include <errno.h>

static pthread_mutex_t env_mu = PTHREAD_MUTEX_INITIALIZER;

size_t aster_os_argc(void) {
    return aster_argc > 0 ? (size_t)aster_argc : 0;
}

AsterStr aster_os_arg(size_t i) {
    if (aster_argc <= 0 || i >= (size_t)aster_argc || !aster_argv || !aster_argv[i]) {
        return aster_str_lit("", 0);
    }
    const char* s = aster_argv[i];
    return aster_str_from_bytes((const uint8_t*)s, strlen(s));
}

uint8_t* aster_os_env_fetch(AsterStr name) {
    if (name.len == 0 || memchr(name.ptr, '=', name.len) != NULL) {
        return NULL;
    }
    char stack_buf[256];
    char* heap = NULL;
    const char* cname = aster_cstr_copy(name, stack_buf, sizeof stack_buf, &heap);
    if (!cname) {
        return NULL;
    }
    pthread_mutex_lock(&env_mu);
    const char* val = getenv(cname);
    uint8_t* out = val ? aster_cstr_dup(val) : NULL;
    pthread_mutex_unlock(&env_mu);
    free(heap);
    return out;
}

int32_t aster_os_env_set(AsterStr name, AsterStr value) {
    if (name.len == 0 || memchr(name.ptr, '=', name.len) != NULL) {
        return -EINVAL;
    }
    char nstack[256], vstack[256];
    char *nheap = NULL, *vheap = NULL;
    const char* cname = aster_cstr_copy(name, nstack, sizeof nstack, &nheap);
    if (!cname) {
        return -errno;
    }
    const char* cval = aster_cstr_copy(value, vstack, sizeof vstack, &vheap);
    if (!cval) {
        int err = errno;
        free(nheap);
        return -err;
    }
    pthread_mutex_lock(&env_mu);
    int rc = setenv(cname, cval, 1);
    int err = rc == 0 ? 0 : errno;
    pthread_mutex_unlock(&env_mu);
    free(nheap);
    free(vheap);
    return rc == 0 ? 0 : -err;
}

int32_t aster_os_env_unset(AsterStr name) {
    if (name.len == 0 || memchr(name.ptr, '=', name.len) != NULL) {
        return -EINVAL;
    }
    char nstack[256];
    char* nheap = NULL;
    const char* cname = aster_cstr_copy(name, nstack, sizeof nstack, &nheap);
    if (!cname) {
        return -errno;
    }
    pthread_mutex_lock(&env_mu);
    int rc = unsetenv(cname);
    int err = rc == 0 ? 0 : errno;
    pthread_mutex_unlock(&env_mu);
    free(nheap);
    return rc == 0 ? 0 : -err;
}

uint8_t* aster_os_cwd_fetch(void) {
    size_t cap = 256;
    for (;;) {
        char* buf = (char*)aster_alloc(cap);
        if (getcwd(buf, cap) != NULL) {
            aster_errno_set(0);
            return (uint8_t*)buf;
        }
        int err = errno;
        free(buf);
        if (err == ERANGE && cap < (size_t)1 << 20) {
            cap *= 2;
            continue;
        }
        aster_errno_set(err);
        return NULL;
    }
}

int32_t aster_os_chdir(AsterStr path) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = aster_cstr_copy(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        return -errno;
    }
    int rc = chdir(cpath);
    int err = rc == 0 ? 0 : errno;
    free(pheap);
    return rc == 0 ? 0 : -err;
}

void aster_os_exit(int32_t code) {
    fflush(NULL);
    exit((int)code);
}
