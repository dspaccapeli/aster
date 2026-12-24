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
   pipes too, and reading from one would then wait until that program ends as well. */
static pthread_mutex_t fork_mu = PTHREAD_MUTEX_INITIALIZER;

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

/* Milliseconds until deadline, for poll: -1 if there is none, 0 if it has passed. */
static int time_left(int64_t deadline) {
    if (deadline < 0) {
        return -1;
    }
    int64_t left = deadline - now_ms();
    return left <= 0 ? 0 : left > 60000 ? 60000 : (int)left;
}

/* write, without the SIGPIPE that would end this process if the program does not read all of its input. */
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
    if (r < 0 && err == EPIPE && !sigismember(&pending, SIGPIPE)) {
        const struct timespec at_once = { 0, 0 };
        while (sigtimedwait(&pipe_only, NULL, &at_once) < 0 && errno == EINTR) {
        }
    }
    pthread_sigmask(SIG_SETMASK, &before, NULL);
    errno = err;
    return r;
#endif
}

typedef struct {
    char* data;
    size_t used, cap;
} Buffer;

/* Reads what is there from *fd into b. Closes *fd at the end, or after an error. */
static void read_some(int* fd, Buffer* b) {
    if (b->cap - b->used < 4096) {
        b->cap = b->cap ? b->cap * 2 : 16384;
        b->data = (char*)aster_realloc(b->data, b->cap);
    }
    ssize_t r = read(*fd, b->data + b->used, b->cap - b->used);
    if (r > 0) {
        b->used += (size_t)r;
    } else if (r == 0 || (errno != EINTR && errno != EAGAIN)) {
        close_fd(fd);
    }
}

/* Writes the input to *in and reads *out and *err, all at the same time: a program that waits for one of them would otherwise
   wait forever. Returns when the program has closed them all, or false once the deadline has passed. */
static bool exchange(int* in, int* out, int* err, const char* input, size_t left, Buffer bufs[2], int64_t deadline) {
    while (*in >= 0 || *out >= 0 || *err >= 0) {
        struct pollfd p[] = { { *in, POLLOUT, 0 }, { *out, POLLIN, 0 }, { *err, POLLIN, 0 } }; /* poll skips -1 */
        int wait = time_left(deadline);
        int n = poll(p, 3, wait);
        if (n == 0 && wait == 0) {
            return false;
        }
        if (n <= 0) {
            continue;
        }
        if (p[0].revents) {
            ssize_t r = write_quietly(*in, input, left);
            if (r > 0) {
                input += r;
                left -= (size_t)r;
            }
            if (left == 0 || (r < 0 && errno != EINTR && errno != EAGAIN)) {
                close_fd(in);
            }
        }
        if (p[1].revents) {
            read_some(out, &bufs[0]);
        }
        if (p[2].revents) {
            read_some(err, &bufs[1]);
        }
    }
    return true;
}

/* Waits until the program ends and returns its status, or false once the deadline has passed. */
static bool wait_for(pid_t pid, int* status, int64_t deadline) {
    long pause_ns = 200000;
    for (;;) {
        pid_t r = waitpid(pid, status, deadline < 0 ? 0 : WNOHANG);
        if (r == pid) {
            return true;
        }
        if (r < 0 && errno != EINTR) { /* somebody else has waited for it */
            *status = 0;
            return true;
        }
        if (r == 0) {
            if (time_left(deadline) == 0) {
                return false;
            }
            /* There is no portable way to wait for a program and a time at once. */
            struct timespec t = { 0, pause_ns };
            nanosleep(&t, NULL);
            pause_ns = pause_ns < 10000000 ? pause_ns * 2 : pause_ns;
        }
    }
}

/* Forks c, whose streams are set up here: `in`, `out` and `err` are this process's ends. Returns 0 or an error code. */
static int start(Child* c, bool has_input, bool capture, int* in, int* out, int* err, pid_t* pid) {
    int ins[2] = { -1, -1 }, outs[2] = { -1, -1 }, errs[2] = { -1, -1 }, reports[2] = { -1, -1 };
    pthread_mutex_lock(&fork_mu);
    bool ok = open_pipe(reports) == 0 && (!has_input || open_pipe(ins) == 0) &&
              (!capture || (open_pipe(outs) == 0 && open_pipe(errs) == 0));
    if (ok && capture && !has_input) {
        ins[0] = open("/dev/null", O_RDONLY | O_CLOEXEC);
        ok = ins[0] >= 0;
    }
    if (ok && has_input) {
#if defined(F_SETNOSIGPIPE)
        ok = fcntl(ins[1], F_SETNOSIGPIPE, 1) == 0;
#endif
        ok = ok && fcntl(ins[1], F_SETFL, O_NONBLOCK) == 0;
    }
    *pid = -1;
    if (ok) {
        *c = (Child){ c->path, c->dir, c->argv, c->env, ins[0], outs[1], errs[1], reports[1] };
        *pid = fork();
        if (*pid == 0) {
            run_child(c);
        }
    }
    int failed = *pid < 0 ? errno : 0;
    pthread_mutex_unlock(&fork_mu);
    close_fd(&ins[0]);
    close_fd(&outs[1]);
    close_fd(&errs[1]);
    close_fd(&reports[1]);
    if (*pid > 0) {
        /* exec closes the pipe, so this ends once the program runs, or could not. */
        ssize_t r;
        do {
            r = read(reports[0], &failed, sizeof failed);
        } while (r < 0 && errno == EINTR);
        if (r == (ssize_t)sizeof failed) {
            int status;
            wait_for(*pid, &status, -1);
        } else {
            failed = 0;
        }
    }
    close_fd(&reports[0]);
    if (failed) {
        close_fd(&ins[1]);
        close_fd(&outs[0]);
        close_fd(&errs[0]);
    }
    *in = ins[1];
    *out = outs[0];
    *err = errs[0];
    return failed;
}

enum { SIGNALED = 1000, TIMED_OUT = 2000 }; /* as in command.aster */

/* Runs a program until it ends. Returns its exit code, SIGNALED + a signal, or TIMED_OUT, or the negative of an error code if
   it could not start. */
int32_t aster_os_run(AsterStr path, const AsterStr* argv, size_t argc, const AsterStr* env, size_t env_count, AsterStr dir,
                     AsterStr input, bool has_input, bool capture, uint64_t timeout_ms, AsterStr* out, AsterStr* err) {
    int64_t deadline = timeout_ms == 0 || timeout_ms > INT32_MAX ? -1 : now_ms() + (int64_t)timeout_ms;
    Child c = { .path = aster_cstr(path), .dir = aster_cstr(dir), .argv = c_strings(argv, argc) };
    char** vars = c_strings(env, env_count);
    int failed = c.path && c.dir && c.argv && vars ? 0 : EINVAL;
    int in = -1, outs[2] = { -1, -1 };
    pid_t pid = -1;
    if (!failed) {
        fflush(NULL); /* what was printed before comes before what the program prints */
        pthread_mutex_lock(&env_mu);
        c.env = merge_env(vars, env_count);
        failed = start(&c, has_input, capture, &in, &outs[0], &outs[1], &pid);
        pthread_mutex_unlock(&env_mu);
        free(c.env);
    }
    free(c.argv);
    free(vars);
    if (failed) {
        return -failed;
    }

    Buffer bufs[2] = { { 0 }, { 0 } };
    if (aster_str_len(&input) == 0) {
        close_fd(&in);
    }
    int status = 0;
    bool ended = exchange(&in, &outs[0], &outs[1], aster_str_ptr(&input), aster_str_len(&input), bufs, deadline) &&
                 wait_for(pid, &status, deadline);
    if (!ended) {
        kill(pid, SIGKILL);
        wait_for(pid, &status, -1);
    }
    close_fd(&in);
    AsterStr* results[] = { out, err };
    for (int i = 0; i < 2; i++) {
        close_fd(&outs[i]);
        if (bufs[i].used > 0) {
            *results[i] = aster_str_from_bytes((const uint8_t*)bufs[i].data, bufs[i].used);
        }
        free(bufs[i].data);
    }
    return !ended ? TIMED_OUT : WIFSIGNALED(status) ? SIGNALED + WTERMSIG(status) : WEXITSTATUS(status);
}
