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

/* A variable's name as a C string, or NULL if it cannot be one. */
static const char* env_name(const AsterStr* name) {
    size_t len = aster_str_len(name);
    if (len == 0 || memchr(aster_str_ptr(name), '=', len) != NULL) {
        return NULL;
    }
    return aster_cstr(*name);
}

static int32_t result(int rc) {
    return rc == 0 ? 0 : -errno;
}

uint8_t* aster_os_env_fetch(AsterStr name) {
    const char* n = env_name(&name);
    if (!n) {
        return NULL;
    }
    pthread_mutex_lock(&env_mu);
    const char* val = getenv(n);
    uint8_t* out = val ? aster_cstr_dup(val) : NULL;
    pthread_mutex_unlock(&env_mu);
    return out;
}

int32_t aster_os_env_set(AsterStr name, AsterStr value) {
    const char* n = env_name(&name);
    const char* v = aster_cstr(value);
    if (!n || !v) {
        return -EINVAL;
    }
    pthread_mutex_lock(&env_mu);
    int32_t rc = result(setenv(n, v, 1));
    pthread_mutex_unlock(&env_mu);
    return rc;
}

int32_t aster_os_env_unset(AsterStr name) {
    const char* n = env_name(&name);
    if (!n) {
        return -EINVAL;
    }
    pthread_mutex_lock(&env_mu);
    int32_t rc = result(unsetenv(n));
    pthread_mutex_unlock(&env_mu);
    return rc;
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
    const char* p = aster_cstr(path);
    return result(p ? chdir(p) : -1);
}

void aster_os_exit(int32_t code) {
    fflush(NULL);
    exit((int)code);
}
