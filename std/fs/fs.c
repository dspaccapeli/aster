/* std/fs: POSIX filesystem operations. */

#include "runtime.h"

#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <sys/stat.h>

/* mode: 0 = read, 1 = create/truncate write, 2 = append, 3 = read/write create */
int32_t aster_fs_open(AsterStr path, int32_t mode) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = aster_cstr_copy(path, pstack, sizeof pstack, &pheap);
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
    const char* cpath = aster_cstr_copy(path, pstack, sizeof pstack, &pheap);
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
    const char* cpath = aster_cstr_copy(path, pstack, sizeof pstack, &pheap);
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
    const char* cpath = aster_cstr_copy(path, pstack, sizeof pstack, &pheap);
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
    const char* cfrom = aster_cstr_copy(from, fstack, sizeof fstack, &fheap);
    if (!cfrom) {
        return -errno;
    }
    const char* cto = aster_cstr_copy(to, tstack, sizeof tstack, &theap);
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
    const char* cpath = aster_cstr_copy(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        return -errno;
    }
    int rc = mkdir(cpath, 0777);
    int err = rc == 0 ? 0 : errno;
    free(pheap);
    return rc == 0 ? 0 : -err;
}

uint8_t* aster_fs_dir_open(AsterStr path) {
    char pstack[256];
    char* pheap = NULL;
    const char* cpath = aster_cstr_copy(path, pstack, sizeof pstack, &pheap);
    if (!cpath) {
        aster_errno_set(errno);
        return NULL;
    }
    DIR* d = opendir(cpath);
    int err = d ? 0 : errno;
    free(pheap);
    aster_errno_set(err);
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
