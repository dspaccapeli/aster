#include "runtime.h"

#ifdef ASTER_TRACE
#include <errno.h>
#include <spawn.h>
#include <sys/wait.h>
#include <unwind.h>
#ifdef __APPLE__
#include <mach-o/dyld.h>
#endif

/* --- The stack trace of a dev build ---
   A panic prints which calls led to it. Their addresses are easy to find here, but the functions and lines they are in take the
   debug information, which the compiler can read: the program starts it to print them (internal/trace). If it is gone, the
   message is all there is. */

#define TRACE_MAX 256

extern char** environ;

static const char* trace_aster; /* the compiler, or NULL for no trace */
static const char* trace_root;  /* the project's directory */

void aster_trace_with(const char* aster, const char* root) {
    trace_aster = aster;
    trace_root = root;
}

typedef struct {
    int n;
    uintptr_t at[TRACE_MAX + 1];
} Trace;

static _Unwind_Reason_Code trace_step(struct _Unwind_Context* frame, void* arg) {
    Trace* t = arg;
    uintptr_t at = _Unwind_GetIP(frame);
    if (at == 0 || t->n > TRACE_MAX) return _URC_END_OF_STACK;
    t->at[t->n++] = at;
    return _URC_NO_REASON;
}

static void trace_print(const char* file, int line) {
    Trace t = { 0 };
    _Unwind_Backtrace(trace_step, &t);

    char program[4096], where[4096], addresses[TRACE_MAX + 1][20];
#ifdef __APPLE__
    uint32_t size = sizeof program;
    if (_NSGetExecutablePath(program, &size) != 0) return;
#else
    snprintf(program, sizeof program, "/proc/%d/exe", (int)getpid());
#endif
    snprintf(where, sizeof where, "%s:%d", file, line);
    char* argv[TRACE_MAX + 8] = { (char*)trace_aster, "trace", program, where, (char*)trace_root };
    int n = 5;
    /* Where this function is, since the program may be anywhere in memory. */
    snprintf(addresses[TRACE_MAX], sizeof addresses[0], "%zx", (size_t)(uintptr_t)aster_trace_with);
    argv[n++] = addresses[TRACE_MAX];
    for (int i = 0; i < t.n && i < TRACE_MAX; i++) {
        snprintf(addresses[i], sizeof addresses[0], "%zx", (size_t)t.at[i]);
        argv[n++] = addresses[i];
    }
    if (t.n > TRACE_MAX) argv[n++] = "...";
    fflush(stderr);
    pid_t pid;
    int status;
    if (posix_spawn(&pid, trace_aster, NULL, NULL, argv, environ) == 0) {
        while (waitpid(pid, &status, 0) < 0 && errno == EINTR) {}
    }
}

_Noreturn void aster_abort(const char* file, int line) {
    if (trace_aster) {
        const char* wanted = getenv("ASTER_TRACE");
        if (!wanted || strcmp(wanted, "0") != 0) trace_print(file, line);
    }
    abort();
}
#endif
