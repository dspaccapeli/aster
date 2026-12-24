/* std/os: command-line arguments, environment variables, working directory, process exit, and running programs. */

#include "runtime.h"

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <signal.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <time.h>
#if defined(__APPLE__)
#include <mach-o/dyld.h>
#endif

extern char** environ;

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

/* The running program's own file, or NULL. */
uint8_t* aster_os_executable(void) {
#if defined(__APPLE__)
    char buf[4096];
    uint32_t cap = sizeof buf;
    char* path = _NSGetExecutablePath(buf, &cap) == 0 ? realpath(buf, NULL) : (errno = ENAMETOOLONG, NULL);
#else
    char* path = realpath("/proc/self/exe", NULL);
#endif
    aster_errno_set(path ? 0 : errno);
    return (uint8_t*)path;
}

/* --- Running programs --- */

bool aster_os_is_program(AsterStr path) {
    const char* p = aster_cstr(path);
    struct stat st;
    return p && stat(p, &st) == 0 && S_ISREG(st.st_mode) && access(p, X_OK) == 0;
}

/* Held from the first pipe that a program gets until it has been forked. Another program forked in between would hold the
   pipes too, and reading from one would then wait until that program ends as well. Also guards left. */
static pthread_mutex_t fork_mu = PTHREAD_MUTEX_INITIALIZER;

/* Programs that nobody will wait for. The system keeps each one that has ended until this process asks about it. */
static struct {
    pid_t* pids;
    size_t count, cap;
} left;

/* Forgets those that have ended. The caller holds fork_mu. */
static void reap_left(void) {
    size_t kept = 0;
    for (size_t i = 0; i < left.count; i++) {
        int status;
        if (waitpid(left.pids[i], &status, WNOHANG) == 0) {
            left.pids[kept++] = left.pids[i];
        }
    }
    left.count = kept;
}

/* Lets a program go on by itself. */
void aster_os_leave(int32_t pid) {
    pthread_mutex_lock(&fork_mu);
    if (left.count == left.cap) {
        left.cap = left.cap ? left.cap * 2 : 8;
        left.pids = (pid_t*)aster_realloc(left.pids, left.cap * sizeof *left.pids);
    }
    left.pids[left.count++] = pid;
    reap_left();
    pthread_mutex_unlock(&fork_mu);
}

static void close_fd(int* fd) {
    if (*fd >= 0) {
        close(*fd);
        *fd = -1;
    }
}

/* A pipe whose ends are closed by exec and are not 0, 1 or 2, which the child replaces. Returns 0 or -1. */
static int open_pipe(int ends[2]) {
    int fds[2];
    if (pipe(fds) != 0) {
        return -1;
    }
    for (int i = 0; i < 2; i++) {
        ends[i] = fcntl(fds[i], F_DUPFD_CLOEXEC, 3);
    }
    int err = errno;
    close(fds[0]);
    close(fds[1]);
    if (ends[0] < 0 || ends[1] < 0) {
        close_fd(&ends[0]);
        close_fd(&ends[1]);
        errno = err;
        return -1;
    }
    return 0;
}

/* Whether NAME=value entry sets the variable that var, also NAME=value, sets. */
static bool same_name(const char* entry, const char* var) {
    size_t n = strcspn(var, "=");
    return strncmp(entry, var, n) == 0 && entry[n] == '=';
}

/* This process's variables with those of vars added or in place of their own. The caller holds env_mu, and frees the array. */
static char** merge_env(char* const* vars, size_t nvars) {
    size_t have = 0;
    while (environ && environ[have]) {
        have++;
    }
    char** out = (char**)aster_alloc((have + nvars + 1) * sizeof *out);
    size_t n = 0;
    for (size_t i = 0; i < have + nvars; i++) {
        char* entry = i < have ? environ[i] : vars[i - have];
        bool replaced = false;
        for (size_t k = i < have ? 0 : i - have + 1; k < nvars && !replaced; k++) {
            replaced = same_name(entry, vars[k]);
        }
        if (!replaced) {
            out[n++] = entry;
        }
    }
    out[n] = NULL;
    return out;
}

/* n strings as C strings, with room for a NULL after them. NULL if one holds a NUL byte. The caller frees the array; the
   strings are those of s. */
static char** c_strings(const AsterStr* s, size_t n) {
    char** out = (char**)aster_alloc((n + 1) * sizeof *out);
    for (size_t i = 0; i < n; i++) {
        out[i] = (char*)aster_cstr(s[i]);
        if (!out[i]) {
            free(out);
            return NULL;
        }
    }
    out[n] = NULL;
    return out;
}

typedef struct {
    const char* path;
    const char* dir;
    char** argv;
    char** env;
    int in, out, err; /* what the program gets as 0, 1 and 2, or -1 for this process's own */
    int report;       /* where to write the error if the program cannot start */
} Child;

/* In the new process, which may only call functions that are safe in a signal handler: another thread may have held any lock
   when it was forked. */
static _Noreturn void run_child(const Child* c) {
    const int fds[] = { c->in, c->out, c->err };
    bool ok = true;
    for (int i = 0; i < 3 && ok; i++) {
        ok = fds[i] < 0 || dup2(fds[i], i) == i;
    }
    if (ok && c->dir[0]) {
        ok = chdir(c->dir) == 0;
    }
    if (ok) {
        sigset_t none;
        sigemptyset(&none);
        sigprocmask(SIG_SETMASK, &none, NULL);
        signal(SIGPIPE, SIG_DFL);
        execve(c->path, c->argv, c->env);
    }
    int err = errno;
    while (write(c->report, &err, sizeof err) < 0 && errno == EINTR) {
    }
    _exit(127);
}

static int64_t now_ms(void) {
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return (int64_t)t.tv_sec * 1000 + t.tv_nsec / 1000000;
}

/* The time ms from now, as the functions below take it: -1 for never, and 0 has always passed. */
int64_t aster_os_deadline(uint64_t ms) {
    return ms > INT64_MAX / 2 ? -1 : now_ms() + (int64_t)ms;
}

/* Milliseconds until deadline, for poll: -1 if there is none, 0 if it has passed. */
static int time_left(int64_t deadline) {
    if (deadline < 0) {
        return -1;
    }
    int64_t left = deadline - now_ms();
    return left <= 0 ? 0 : left > 60000 ? 60000 : (int)left;
}

/* write, without the SIGPIPE that would end this process if the program has closed its input. */
static ssize_t write_quietly(int fd, const char* buf, size_t n) {
#if defined(F_SETNOSIGPIPE)
    return write(fd, buf, n); /* set for fd when it was opened */
#else
    sigset_t pipe_only, before, pending;
    sigemptyset(&pipe_only);
    sigaddset(&pipe_only, SIGPIPE);
    sigpending(&pending);
    pthread_sigmask(SIG_BLOCK, &pipe_only, &before);
    ssize_t r = write(fd, buf, n);
    int err = errno;
    /* The signal also comes with a count, if the program closed its input after it had taken a part. */
    if (r < (ssize_t)n && !sigismember(&pending, SIGPIPE)) {
        const struct timespec at_once = { 0, 0 };
        while (sigtimedwait(&pipe_only, NULL, &at_once) < 0 && errno == EINTR) {
        }
    }
    pthread_sigmask(SIG_SETMASK, &before, NULL);
    errno = err;
    return r;
#endif
}

static int64_t write_all(int fd, const char* buf, size_t n) {
    size_t done = 0;
    while (done < n) {
        ssize_t r = write_quietly(fd, buf + done, n - done);
        if (r > 0) {
            done += (size_t)r;
        } else if (r < 0 && errno != EINTR) {
            return -errno;
        }
    }
    return (int64_t)done;
}

int64_t aster_os_pipe_write(int32_t fd, AsterStr s) {
    return write_all(fd, aster_str_ptr(&s), aster_str_len(&s));
}

int64_t aster_os_pipe_read(int32_t fd, uint8_t* buf, size_t n) {
    ssize_t r;
    do {
        r = read(fd, buf, n);
    } while (r < 0 && errno == EINTR);
    return r < 0 ? -errno : (int64_t)r;
}

void aster_os_pipe_close(int32_t fd) {
    close(fd);
}

typedef struct {
    int fd;
    size_t size;
    char data[];
} Feed;

static void* run_feed(void* p) {
    Feed* f = (Feed*)p;
    write_all(f->fd, f->data, f->size); /* an error means that the program does not want the rest */
    close(f->fd);
    free(f);
    return NULL;
}

/* Writes input to the pipe *fd and closes it, in a thread of its own, since the program may read it at any time. Takes *fd
   over. Returns 0 or an error code. */
static int feed(int* fd, AsterStr input) {
    size_t size = aster_str_len(&input);
    if (size == 0) {
        close_fd(fd);
        return 0;
    }
    Feed* f = (Feed*)aster_alloc(sizeof *f + size);
    f->fd = *fd;
    f->size = size;
    memcpy(f->data, aster_str_ptr(&input), size);
    pthread_t thread;
    int err = pthread_create(&thread, NULL, run_feed, f);
    if (err) {
        free(f);
        return err;
    }
    pthread_detach(thread);
    *fd = -1;
    return 0;
}

/* Reads the pipes out and err to their ends, or not at all where one is -1. They are read at the same time: a program that waits
   for one of them would otherwise wait forever. Returns false if the deadline passed before that. */
bool aster_os_collect(int32_t out, int32_t err, int64_t deadline, AsterStr* out_text, AsterStr* err_text) {
    struct {
        char* data;
        size_t used, cap;
    } bufs[2] = { { 0 }, { 0 } };
    struct pollfd p[] = { { out, POLLIN, 0 }, { err, POLLIN, 0 } }; /* poll skips -1 */
    bool in_time = true;
    while (in_time && (p[0].fd >= 0 || p[1].fd >= 0)) {
        int wait = time_left(deadline);
        int n = poll(p, 2, wait);
        in_time = n != 0 || wait != 0;
        for (int i = 0; i < 2 && n > 0; i++) {
            if (!p[i].revents) {
                continue;
            }
            if (bufs[i].cap - bufs[i].used < 4096) {
                bufs[i].cap = bufs[i].cap ? bufs[i].cap * 2 : 16384;
                bufs[i].data = (char*)aster_realloc(bufs[i].data, bufs[i].cap);
            }
            int64_t r = aster_os_pipe_read(p[i].fd, (uint8_t*)bufs[i].data + bufs[i].used, bufs[i].cap - bufs[i].used);
            if (r > 0) {
                bufs[i].used += (size_t)r;
            } else {
                p[i].fd = -1;
            }
        }
    }
    AsterStr* texts[] = { out_text, err_text };
    for (int i = 0; i < 2; i++) {
        if (bufs[i].used > 0) {
            *texts[i] = aster_str_from_bytes((const uint8_t*)bufs[i].data, bufs[i].used);
        }
        free(bufs[i].data);
    }
    return in_time;
}

enum { SIGNALED = 1000, RUNNING = 2000 }; /* as in command.aster */

/* Waits until the program ends or the deadline has passed. Returns its exit code, SIGNALED + a signal, or RUNNING, or the
   negative of an error code. */
int32_t aster_os_wait(int32_t pid, int64_t deadline) {
    long pause_ns = 200000;
    for (;;) {
        int status;
        pid_t r = waitpid(pid, &status, deadline < 0 ? 0 : WNOHANG);
        if (r == pid) {
            return WIFSIGNALED(status) ? SIGNALED + WTERMSIG(status) : WEXITSTATUS(status);
        }
        if (r < 0 && errno != EINTR) {
            return -errno;
        }
        if (r == 0) {
            if (time_left(deadline) == 0) {
                return RUNNING;
            }
            /* There is no portable way to wait for a program and a time at once. */
            struct timespec t = { 0, pause_ns };
            nanosleep(&t, NULL);
            pause_ns = pause_ns < 10000000 ? pause_ns * 2 : pause_ns;
        }
    }
}

int32_t aster_os_kill(int32_t pid, bool now) {
    return kill(pid, now ? SIGKILL : SIGTERM) == 0 ? 0 : -errno;
}

/* Forks c, with a pipe for each of its streams where ends has 0, which is then this process's end of it. Where ends has -1, the
   program shares this process's stream. An input is written to the first. Returns 0 or an error code. */
static int start(Child* c, int32_t* ends[3], const AsterStr* input, pid_t* pid) {
    int pipes[3][2] = { { -1, -1 }, { -1, -1 }, { -1, -1 } }, report[2] = { -1, -1 };
    pthread_mutex_lock(&fork_mu);
    reap_left();
    bool ok = open_pipe(report) == 0;
    for (int i = 0; i < 3 && ok; i++) {
        ok = *ends[i] < 0 || open_pipe(pipes[i]) == 0;
    }
#if defined(F_SETNOSIGPIPE)
    ok = ok && (*ends[0] < 0 || fcntl(pipes[0][1], F_SETNOSIGPIPE, 1) == 0);
#endif
    int failed = !ok ? errno : input ? feed(&pipes[0][1], *input) : 0;
    *pid = -1;
    if (!failed) {
        c->in = pipes[0][0];
        c->out = pipes[1][1];
        c->err = pipes[2][1];
        c->report = report[1];
        *pid = fork();
        if (*pid == 0) {
            run_child(c);
        }
        failed = *pid < 0 ? errno : 0;
    }
    pthread_mutex_unlock(&fork_mu);
    close_fd(&pipes[0][0]);
    close_fd(&pipes[1][1]);
    close_fd(&pipes[2][1]);
    close_fd(&report[1]);
    if (!failed) {
        /* exec closes the pipe, so this ends once the program runs, or could not. */
        int err;
        if (aster_os_pipe_read(report[0], (uint8_t*)&err, sizeof err) == (int64_t)sizeof err) {
            failed = err;
            aster_os_wait(*pid, -1);
        }
    }
    close_fd(&report[0]);
    for (int i = 0; i < 3; i++) {
        int* end = &pipes[i][i == 0];
        if (failed) {
            close_fd(end);
        }
        *ends[i] = *end;
    }
    return failed;
}

/* Starts a program. Returns its process id, or the negative of an error code. For in, out and err see start. */
int32_t aster_os_start(AsterStr path, const AsterStr* argv, size_t argc, const AsterStr* env, size_t env_count, AsterStr dir,
                       AsterStr input, bool has_input, int32_t* in, int32_t* out, int32_t* err) {
    Child c = { .path = aster_cstr(path), .dir = aster_cstr(dir), .argv = c_strings(argv, argc) };
    char** vars = c_strings(env, env_count);
    int failed = c.path && c.dir && c.argv && vars ? 0 : EINVAL;
    pid_t pid = -1;
    if (!failed) {
        /* What was printed before comes before what the program prints. Flushing stdin too would wait for a thread that reads it. */
        fflush(stdout);
        fflush(stderr);
        int32_t* ends[] = { in, out, err };
        pthread_mutex_lock(&env_mu);
        c.env = merge_env(vars, env_count);
        failed = start(&c, ends, has_input ? &input : NULL, &pid);
        pthread_mutex_unlock(&env_mu);
        free(c.env);
    }
    free(c.argv);
    free(vars);
    return failed ? -failed : pid;
}
