/* OS environment, command-line arguments, and POSIX filesystem operations (std/os, std/fs).
   Compiled once per program, like task.c and net.c. */

#include "runtime.h"

#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <sys/stat.h>

static pthread_mutex_t env_mu = PTHREAD_MUTEX_INITIALIZER;
static _Thread_local int32_t tls_os_errno;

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

/* Copies an AsterStr into a NUL-terminated C string (stack buffer if small, heap otherwise).
   Returns NULL and sets errno = EINVAL if the string contains an embedded NUL byte. */
static const char* to_cstr(AsterStr s, char* stack_buf, size_t stack_cap, char** heap_out) {
    *heap_out = NULL;
    if (s.len > 0 && memchr(s.ptr, '\0', s.len) != NULL) {
        errno = EINVAL;
        return NULL;
    }
    char* dst = stack_buf;
    if (s.len >= stack_cap) {
        *heap_out = (char*)aster_alloc(s.len + 1);
        dst = *heap_out;
    }
    if (s.len > 0) {
        memcpy(dst, s.ptr, s.len);
    }
    dst[s.len] = '\0';
    return dst;
}

static uint8_t* dup_cstr(const char* s) {
    size_t n = strlen(s);
    uint8_t* p = (uint8_t*)aster_alloc(n + 1);
    memcpy(p, s, n + 1);
    return p;
}

AsterStr aster_os_take_cstr(uint8_t* p) {
    if (!p) {
        return aster_str_lit("", 0);
    }
    AsterStr s = aster_str_from_bytes(p, strlen((const char*)p));
    free(p);
    return s;
}

int32_t aster_os_last_error(void) {
    return tls_os_errno;
}

AsterStr aster_os_error_text(int32_t code) {
    char buf[256];
    buf[0] = '\0';
#if defined(__GLIBC__) && defined(_GNU_SOURCE)
    const char* m = strerror_r(code, buf, sizeof buf);
    return aster_str_from_bytes((const uint8_t*)m, strlen(m));
#else
    if (strerror_r(code, buf, sizeof buf) != 0) {
        snprintf(buf, sizeof buf, "error %d", (int)code);
    }
    return aster_str_from_bytes((const uint8_t*)buf, strlen(buf));
#endif
}

/* --- std/os --- */

uint8_t* aster_os_env_fetch(AsterStr name) {
    if (name.len == 0 || memchr(name.ptr, '=', name.len) != NULL) {
        return NULL;
    }
    char stack_buf[256];
    char* heap = NULL;
    const char* cname = to_cstr(name, stack_buf, sizeof stack_buf, &heap);
    if (!cname) {
        return NULL;
    }
    pthread_mutex_lock(&env_mu);
    const char* val = getenv(cname);
    uint8_t* out = val ? dup_cstr(val) : NULL;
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
    const char* cname = to_cstr(name, nstack, sizeof nstack, &nheap);
    if (!cname) {
        return -errno;
    }
    const char* cval = to_cstr(value, vstack, sizeof vstack, &vheap);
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
    const char* cname = to_cstr(name, nstack, sizeof nstack, &nheap);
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
            tls_os_errno = 0;
            return (uint8_t*)buf;
        }
        int err = errno;
        free(buf);
        if (err == ERANGE && cap < (size_t)1 << 20) {
            cap *= 2;
            continue;
        }
        tls_os_errno = err;
        return NULL;
    }
}

int32_t aster_os_chdir(AsterStr path) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = to_cstr(path, pstack, sizeof pstack, &pheap);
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

/* --- std/fs --- */

/* mode: 0 = read, 1 = create/truncate write, 2 = append, 3 = read/write create */
int32_t aster_fs_open(AsterStr path, int32_t mode) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = to_cstr(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        return -errno;
    }
    int flags = O_CLOEXEC;
    switch (mode) {
    case 0:
        flags |= O_RDONLY;
        break;
    case 1:
        flags |= O_WRONLY | O_CREAT | O_TRUNC;
        break;
    case 2:
        flags |= O_WRONLY | O_CREAT | O_APPEND;
        break;
    case 3:
        flags |= O_RDWR | O_CREAT;
        break;
    default:
        free(pheap);
        return -EINVAL;
    }
    int fd;
    do {
        fd = open(cpath, flags, 0666);
    } while (fd < 0 && errno == EINTR);
    int err = fd < 0 ? errno : 0;
    free(pheap);
    return fd < 0 ? -err : (int32_t)fd;
}

int64_t aster_fs_read(int32_t fd, void* buf, size_t n) {
    for (;;) {
        ssize_t r = read(fd, buf, n);
        if (r >= 0) {
            return (int64_t)r;
        }
        if (errno != EINTR) {
            return -errno;
        }
    }
}

int64_t aster_fs_write(int32_t fd, AsterStr s) {
    size_t done = 0;
    while (done < s.len) {
        ssize_t r = write(fd, s.ptr + done, s.len - done);
        if (r > 0) {
            done += (size_t)r;
        } else if (r == 0) {
            return -EIO;
        } else if (errno != EINTR) {
            return -errno;
        }
    }
    return (int64_t)done;
}

int64_t aster_fs_seek(int32_t fd, int64_t offset, int32_t whence) {
    int w;
    switch (whence) {
    case 0:
        w = SEEK_SET;
        break;
    case 1:
        w = SEEK_CUR;
        break;
    case 2:
        w = SEEK_END;
        break;
    default:
        return -EINVAL;
    }
    off_t pos = lseek(fd, (off_t)offset, w);
    if (pos < 0) {
        return -errno;
    }
    return (int64_t)pos;
}

int32_t aster_fs_sync(int32_t fd) {
    int rc;
    do {
        rc = fsync(fd);
    } while (rc < 0 && errno == EINTR);
    return rc == 0 ? 0 : -errno;
}

void aster_fs_close(int32_t fd) {
    close(fd);
}

static void fill_stat(const struct stat* st, int64_t* out) {
    out[0] = (int64_t)st->st_size;
    out[1] = (int64_t)(st->st_mode & 07777);
    int64_t kind = 0;
    if (S_ISREG(st->st_mode)) {
        kind = 1;
    } else if (S_ISDIR(st->st_mode)) {
        kind = 2;
    } else if (S_ISLNK(st->st_mode)) {
        kind = 3;
    }
    out[2] = kind;
#if defined(__APPLE__)
    out[3] = (int64_t)st->st_mtimespec.tv_sec * 1000 + st->st_mtimespec.tv_nsec / 1000000;
#else
    out[3] = (int64_t)st->st_mtim.tv_sec * 1000 + st->st_mtim.tv_nsec / 1000000;
#endif
}

int32_t aster_fs_stat(AsterStr path, int64_t* out) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = to_cstr(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        return -errno;
    }
    struct stat st;
    int rc = stat(cpath, &st);
    int err = rc == 0 ? 0 : errno;
    free(pheap);
    if (rc != 0) {
        return -err;
    }
    fill_stat(&st, out);
    return 0;
}

int32_t aster_fs_fstat(int32_t fd, int64_t* out) {
    struct stat st;
    if (fstat(fd, &st) != 0) {
        return -errno;
    }
    fill_stat(&st, out);
    return 0;
}

int32_t aster_fs_remove(AsterStr path) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = to_cstr(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        return -errno;
    }
    int rc = unlink(cpath);
    int err = rc == 0 ? 0 : errno;
    free(pheap);
    return rc == 0 ? 0 : -err;
}

int32_t aster_fs_remove_dir(AsterStr path) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = to_cstr(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        return -errno;
    }
    int rc = rmdir(cpath);
    int err = rc == 0 ? 0 : errno;
    free(pheap);
    return rc == 0 ? 0 : -err;
}

int32_t aster_fs_rename(AsterStr from, AsterStr to) {
    char fstack[256], tstack[256];
    char *fheap = NULL, *theap = NULL;
    const char* cfrom = to_cstr(from, fstack, sizeof fstack, &fheap);
    if (!cfrom) {
        return -errno;
    }
    const char* cto = to_cstr(to, tstack, sizeof tstack, &theap);
    if (!cto) {
        int err = errno;
        free(fheap);
        return -err;
    }
    int rc = rename(cfrom, cto);
    int err = rc == 0 ? 0 : errno;
    free(fheap);
    free(theap);
    return rc == 0 ? 0 : -err;
}

int32_t aster_fs_mkdir(AsterStr path) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = to_cstr(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        return -errno;
    }
    int rc = mkdir(cpath, 0777);
    int err = rc == 0 ? 0 : errno;
    free(pheap);
    return rc == 0 ? 0 : -err;
}

void* aster_fs_dir_open(AsterStr path) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = to_cstr(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        tls_os_errno = errno;
        return NULL;
    }
    DIR* d = opendir(cpath);
    int err = d ? 0 : errno;
    free(pheap);
    tls_os_errno = err;
    return d;
}

uint8_t* aster_fs_dir_next(void* dir) {
    DIR* d = (DIR*)dir;
    for (;;) {
        errno = 0;
        struct dirent* ent = readdir(d);
        if (!ent) {
            tls_os_errno = errno;
            return NULL;
        }
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) {
            continue;
        }
        tls_os_errno = 0;
        return dup_cstr(ent->d_name);
    }
}

void aster_fs_dir_close(void* dir) {
    if (dir) {
        closedir((DIR*)dir);
    }
}

uint64_t aster_time_monotonic_ns(void) {
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0 || ts.tv_sec < 0) {
        return 0;
    }
    return (uint64_t)ts.tv_sec * 1000000000ULL + (uint64_t)ts.tv_nsec;
}

void aster_time_realtime(int64_t* secs_out, uint32_t* nanos_out) {
    struct timespec ts;
    if (clock_gettime(CLOCK_REALTIME, &ts) != 0) {
        *secs_out = 0;
        *nanos_out = 0;
        return;
    }
    *secs_out = (int64_t)ts.tv_sec;
    *nanos_out = ts.tv_nsec < 0 ? 0 : (uint32_t)ts.tv_nsec;
}

void aster_time_sleep_ns(uint64_t ns) {
    if (ns == 0) {
        return;
    }
    uint64_t secs = ns / 1000000000ULL;
    uint64_t rem_ns = ns % 1000000000ULL;
    if (secs > (uint64_t)INT64_MAX) {
        secs = (uint64_t)INT64_MAX;
    }
    struct timespec req;
    req.tv_sec = (time_t)secs;
    req.tv_nsec = (long)rem_ns;
    struct timespec rem;
    while (nanosleep(&req, &rem) == -1 && errno == EINTR) {
        req = rem;
    }
}
