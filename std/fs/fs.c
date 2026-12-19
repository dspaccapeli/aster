/* std/fs: POSIX filesystem operations. */

#include "runtime.h"

#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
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
    return aster_fs_write_bytes(fd, (const uint8_t*)s.ptr, s.len);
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

void aster_fs_close(int32_t fd) {
    close(fd);
}

static int32_t stat_result(int rc, const struct stat* st, uint64_t* size_bytes, uint32_t* mode_bits, int32_t* kind,
                           int64_t* mtime) {
    if (rc == 0) {
        *size_bytes = (uint64_t)st->st_size;
        *mode_bits = (uint32_t)(st->st_mode & 07777);
        *kind = 0;
        if (S_ISREG(st->st_mode)) {
            *kind = 1;
        } else if (S_ISDIR(st->st_mode)) {
            *kind = 2;
        } else if (S_ISLNK(st->st_mode)) {
            *kind = 3;
        }
#if defined(__APPLE__)
        const struct timespec* t = &st->st_mtimespec;
#else
        const struct timespec* t = &st->st_mtim;
#endif
        *mtime = (int64_t)t->tv_sec * 1000 + t->tv_nsec / 1000000;
    }
    return result(rc);
}

int32_t aster_fs_stat(AsterStr path, uint64_t* size_bytes, uint32_t* mode_bits, int32_t* kind, int64_t* mtime) {
    const char* p = aster_cstr(path);
    struct stat st;
    return stat_result(p ? stat(p, &st) : -1, &st, size_bytes, mode_bits, kind, mtime);
}

int32_t aster_fs_fstat(int32_t fd, uint64_t* size_bytes, uint32_t* mode_bits, int32_t* kind, int64_t* mtime) {
    struct stat st;
    return stat_result(fstat(fd, &st), &st, size_bytes, mode_bits, kind, mtime);
}

int32_t aster_fs_remove(AsterStr path) {
    const char* p = aster_cstr(path);
    return result(p ? unlink(p) : -1);
}

int32_t aster_fs_remove_dir(AsterStr path) {
    const char* p = aster_cstr(path);
    return result(p ? rmdir(p) : -1);
}

int32_t aster_fs_rename(AsterStr from, AsterStr to) {
    const char* f = aster_cstr(from);
    if (!f) {
        return -errno;
    }
    const char* t = aster_cstr(to);
    return result(t ? rename(f, t) : -1);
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
