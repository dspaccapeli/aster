/* std/fs: POSIX filesystem operations. */

#include "runtime.h"

#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <sys/file.h>
#include <sys/stat.h>

/* What a system call returned, or the negative of its error code. */
static int32_t result(int rc) {
    return rc < 0 ? -errno : rc;
}

/* mode: 0 = read, 1 = create/truncate write, 2 = append, 3 = read/write create */
int32_t aster_fs_open(AsterStr path, int32_t mode) {
    static const int flags[] = {
        O_RDONLY,
        O_WRONLY | O_CREAT | O_TRUNC,
        O_WRONLY | O_CREAT | O_APPEND,
        O_RDWR | O_CREAT,
    };
    if (mode < 0 || mode > 3) {
        return -EINVAL;
    }
    const char* p = aster_cstr(path);
    if (!p) {
        return -errno;
    }
    int fd;
    do {
        fd = open(p, flags[mode] | O_CLOEXEC, 0666);
    } while (fd < 0 && errno == EINTR);
    return result(fd);
}

int64_t aster_fs_read(int32_t fd, uint8_t* buf, size_t n) {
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

int64_t aster_fs_write_bytes(int32_t fd, const uint8_t* buf, size_t n) {
    size_t done = 0;
    while (done < n) {
        ssize_t r = write(fd, buf + done, n - done);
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

int64_t aster_fs_write(int32_t fd, AsterStr s) {
    return aster_fs_write_bytes(fd, (const uint8_t*)aster_str_ptr(&s), aster_str_len(&s));
}

int64_t aster_fs_seek(int32_t fd, int64_t offset, int32_t whence) {
    static const int from[] = { SEEK_SET, SEEK_CUR, SEEK_END };
    if (whence < 0 || whence > 2) {
        return -EINVAL;
    }
    off_t pos = lseek(fd, (off_t)offset, from[whence]);
    return pos < 0 ? -errno : (int64_t)pos;
}

int32_t aster_fs_sync(int32_t fd) {
    int rc;
    do {
        rc = fsync(fd);
    } while (rc < 0 && errno == EINTR);
    return result(rc);
}

/* Acquires an exclusive advisory lock on fd (file or directory).
   Returns 1 on success, 0 if !wait and already locked, or -errno on error. */
int32_t aster_fs_lock(int32_t fd, bool wait) {
    int op = wait ? LOCK_EX : (LOCK_EX | LOCK_NB);
    int rc;
    do {
        rc = flock(fd, op);
    } while (rc < 0 && errno == EINTR);
    if (rc == 0) {
        return 1;
    }
    if (!wait && (errno == EWOULDBLOCK || errno == EAGAIN)) {
        return 0;
    }
    return -errno;
}

void aster_fs_close(int32_t fd) {
    close(fd);
}

/* Stats fd when fd >= 0, otherwise path, and what it leads to if it is a symlink and follow is set. */
int32_t aster_fs_stat(int32_t fd, AsterStr path, bool follow, uint64_t* size_bytes, uint32_t* mode_bits, int32_t* kind,
                      int64_t* mtime) {
    struct stat st;
    int rc;
    if (fd >= 0) {
        rc = fstat(fd, &st);
    } else {
        const char* p = aster_cstr(path);
        rc = !p ? -1 : follow ? stat(p, &st) : lstat(p, &st);
    }
    if (rc == 0) {
        *size_bytes = (uint64_t)st.st_size;
        *mode_bits = (uint32_t)(st.st_mode & 07777);
        *kind = 0;
        if (S_ISREG(st.st_mode)) {
            *kind = 1;
        } else if (S_ISDIR(st.st_mode)) {
            *kind = 2;
        } else if (S_ISLNK(st.st_mode)) {
            *kind = 3;
        }
#if defined(__APPLE__)
        const struct timespec* t = &st.st_mtimespec;
#else
        const struct timespec* t = &st.st_mtim;
#endif
        *mtime = (int64_t)t->tv_sec * 1000 + t->tv_nsec / 1000000;
    }
    return result(rc);
}

int32_t aster_fs_remove(AsterStr path) {
    const char* p = aster_cstr(path);
    return result(p ? unlink(p) : -1);
}

int32_t aster_fs_remove_dir(AsterStr path) {
    const char* p = aster_cstr(path);
    return result(p ? rmdir(p) : -1);
}

/* Removes name in the directory dirfd, and what is in it. A directory is opened without following a symlink, and what is in
   it is named relative to the open directory: nobody can swap one for a symlink meanwhile and have this remove files
   elsewhere. Returns 0 or -1. */
static int remove_tree(int dirfd, const char* name) {
    if (unlinkat(dirfd, name, 0) == 0 || errno == ENOENT) {
        return 0;
    }
    int err = errno; /* EISDIR or EPERM for a directory */
    int fd = openat(dirfd, name, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC);
    if (fd < 0) {
        if (errno == ENOTDIR || errno == ELOOP) {
            errno = err;
        }
        return -1;
    }
    DIR* d = fdopendir(fd);
    if (!d) {
        close(fd);
        return -1;
    }
    /* Removing entries while reading them may skip some, so it reads again until nothing is left. */
    err = 0;
    for (bool removed = true; removed && !err;) {
        removed = false;
        rewinddir(d);
        struct dirent* ent;
        while (!err && (errno = 0, ent = readdir(d)) != NULL) {
            if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) {
                continue;
            }
            removed = true;
            if (remove_tree(fd, ent->d_name) != 0) {
                err = errno;
            }
        }
        if (!err) {
            err = errno;
        }
    }
    closedir(d);
    if (err) {
        errno = err;
        return -1;
    }
    return unlinkat(dirfd, name, AT_REMOVEDIR) == 0 || errno == ENOENT ? 0 : -1;
}

int32_t aster_fs_remove_all(AsterStr path) {
    const char* p = aster_cstr(path);
    return result(p ? remove_tree(AT_FDCWD, p) : -1);
}

int32_t aster_fs_symlink(AsterStr target, AsterStr path) {
    const char* t = aster_cstr(target);
    const char* p = aster_cstr(path);
    return result(t && p ? symlink(t, p) : -1);
}

uint8_t* aster_fs_read_link(AsterStr path) {
    const char* p = aster_cstr(path);
    if (!p) {
        aster_errno_set(errno);
        return NULL;
    }
    for (size_t cap = 256;; cap *= 2) {
        char* buf = (char*)aster_alloc(cap);
        ssize_t n = readlink(p, buf, cap);
        if (n >= 0 && (size_t)n < cap) {
            buf[n] = '\0';
            return (uint8_t*)buf;
        }
        int err = errno;
        free(buf);
        if (n < 0) {
            aster_errno_set(err);
            return NULL;
        }
    }
}

uint8_t* aster_fs_real_path(AsterStr path) {
    const char* p = aster_cstr(path);
    char* real = p ? realpath(p, NULL) : NULL;
    aster_errno_set(real ? 0 : errno);
    return (uint8_t*)real;
}

/* Makes an empty file, or a directory, whose path is prefix and six more characters. */
uint8_t* aster_fs_make_temp(AsterStr prefix, bool dir) {
    const char* p = aster_cstr(prefix);
    if (!p) {
        aster_errno_set(errno);
        return NULL;
    }
    size_t n = strlen(p);
    char* path = (char*)aster_alloc(n + 7);
    memcpy(path, p, n);
    memcpy(path + n, "XXXXXX", 7);
    int fd = dir ? (mkdtemp(path) ? 0 : -1) : mkstemp(path);
    if (fd < 0) {
        aster_errno_set(errno);
        free(path);
        return NULL;
    }
    if (!dir) {
        close(fd);
    }
    return (uint8_t*)path;
}

int32_t aster_fs_rename(AsterStr from, AsterStr to) {
    const char* f = aster_cstr(from);
    const char* t = aster_cstr(to);
    return result(f && t ? rename(f, t) : -1);
}

int32_t aster_fs_mkdir(AsterStr path) {
    const char* p = aster_cstr(path);
    return result(p ? mkdir(p, 0777) : -1);
}

uint8_t* aster_fs_dir_open(AsterStr path) {
    const char* p = aster_cstr(path);
    DIR* d = p ? opendir(p) : NULL;
    aster_errno_set(d ? 0 : errno);
    return (uint8_t*)d;
}

uint8_t* aster_fs_dir_next(uint8_t* dir) {
    DIR* d = (DIR*)dir;
    for (;;) {
        errno = 0;
        struct dirent* ent = readdir(d);
        if (!ent) {
            aster_errno_set(errno);
            return NULL;
        }
        if (strcmp(ent->d_name, ".") == 0 || strcmp(ent->d_name, "..") == 0) {
            continue;
        }
        aster_errno_set(0);
        return aster_cstr_dup(ent->d_name);
    }
}

void aster_fs_dir_close(uint8_t* dir) {
    if (dir) {
        closedir((DIR*)dir);
    }
}
