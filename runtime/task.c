/* Tasks: many lightweight threads on one worker thread per CPU (D12, option B). Compiled once per program and
   linked in, because the scheduler's state must exist once; runtime.h, which every package includes, declares what
   it offers. See docs/slices/19-tasks.md.

   A task runs on its own stack until it finishes or waits. Waiting goes through a parker (runtime.h), which switches
   a task out and blocks a plain thread on a condition variable, so channels, Mutex and select serve both. */

#include "runtime.h"

#include <sys/mman.h>

/* The sanitizers must be told about every stack switch. clang says it is building for one with __has_feature, gcc
   (before 14 without __has_feature) with __SANITIZE_ADDRESS__ and __SANITIZE_THREAD__. */
#if defined(__has_feature)
#if __has_feature(address_sanitizer)
#define ASTER_ASAN 1
#endif
#if __has_feature(thread_sanitizer)
#define ASTER_TSAN 1
#endif
#endif
#if defined(__SANITIZE_ADDRESS__) && !defined(ASTER_ASAN)
#define ASTER_ASAN 1
#endif
#if defined(__SANITIZE_THREAD__) && !defined(ASTER_TSAN)
#define ASTER_TSAN 1
#endif
#if ASTER_ASAN
#include <sanitizer/common_interface_defs.h>
#endif
#if ASTER_TSAN
#include <sanitizer/tsan_interface.h>
#endif

/* ASTER_NO_TASK_SWITCH forces the fallback, for testing it. */
#if !defined(ASTER_NO_TASK_SWITCH) && !defined(__TINYC__) && \
    (defined(__aarch64__) || (defined(__x86_64__) && !defined(_WIN32)))
#define ASTER_TASK_SWITCH 1
#endif

/* --- Who is running: a task, or a plain thread --- */

typedef struct AsterWorker AsterWorker;

static _Thread_local AsterTask* tls_task;
static _Thread_local AsterWorker* tls_worker;

/* Read through functions the compiler cannot inline: a task can resume on another thread, so the address of a
   thread-local must not be kept across a switch. */
__attribute__((noinline)) static AsterTask* current_task(void) {
    __asm__ volatile("" ::: "memory");
    return tls_task;
}

__attribute__((noinline)) static AsterWorker* current_worker(void) {
    __asm__ volatile("" ::: "memory");
    return tls_worker;
}

bool aster_in_task(void) {
    return current_task() != NULL;
}

uintptr_t aster_exec_id(void) {
    AsterTask* t = current_task();
    return t ? (uintptr_t)t : (uintptr_t)pthread_self();
}

/* --- Tasks and workers --- */

enum {
    TASK_RUNNABLE,
    TASK_RUNNING,
    TASK_PARKING,      /* switching out to wait */
    TASK_PARKED,
    TASK_WAKE_PENDING, /* woken before it finished switching out */
    TASK_YIELDING,
    TASK_DONE,
};

struct AsterTask {
    void* sp;
    uint8_t* stack; /* the whole mapping, guard page first */
    size_t stack_size;
    _Atomic int state;
    AsterOwnedClosure fn;
    pthread_mutex_t mu; /* guards done, result and joiner */
    bool done;
    int32_t result;
    AsterParker* joiner;
    atomic_int refs; /* the running task and its handle */
    struct AsterTask* next;
#if ASTER_TSAN
    void* tsan_fiber;
#endif
#if ASTER_ASAN
    void* asan_fake_stack;
#endif
};

struct AsterWorker {
    void* sp;
    /* A task woken by the task running here runs here next, with no shared queue and no other thread involved. The
       timer thread moves one left waiting too long (its worker stuck in a blocking C call) to the shared queue. */
    _Atomic(AsterTask*) runnext;
    _Atomic(int64_t) runnext_since;
#if ASTER_TSAN
    void* tsan_fiber;
#endif
#if ASTER_ASAN
    const void* stack_bottom;
    size_t stack_size;
    void* asan_fake_stack;
#endif
};

static void task_release(AsterTask* t);

#if ASTER_TASK_SWITCH

/* --- Switching stacks ---
   aster_ctx_switch(save, to) pushes the callee-saved registers, stores the stack pointer in *save, loads `to`, pops the
   registers saved there and returns into that context. A new task's stack is laid out as if it had called
   aster_ctx_switch, returning into aster_task_trampoline with the task in a callee-saved register. */

void aster_ctx_switch(void** save, void* to);
void aster_task_trampoline(void);

#if defined(__APPLE__)
#define ASM_SYM(name) "_" #name
#else
#define ASM_SYM(name) #name
#endif

#if defined(__aarch64__)
__asm__(".text\n"
        ".p2align 2\n"
        ".globl " ASM_SYM(aster_ctx_switch) "\n" ASM_SYM(aster_ctx_switch) ":\n"
        "    sub sp, sp, #176\n"
        "    stp x19, x20, [sp, #0]\n"
        "    stp x21, x22, [sp, #16]\n"
        "    stp x23, x24, [sp, #32]\n"
        "    stp x25, x26, [sp, #48]\n"
        "    stp x27, x28, [sp, #64]\n"
        "    stp x29, x30, [sp, #80]\n"
        "    stp d8, d9, [sp, #96]\n"
        "    stp d10, d11, [sp, #112]\n"
        "    stp d12, d13, [sp, #128]\n"
        "    stp d14, d15, [sp, #144]\n"
        "    mov x2, sp\n"
        "    str x2, [x0]\n"
        "    mov sp, x1\n"
        "    ldp x19, x20, [sp, #0]\n"
        "    ldp x21, x22, [sp, #16]\n"
        "    ldp x23, x24, [sp, #32]\n"
        "    ldp x25, x26, [sp, #48]\n"
        "    ldp x27, x28, [sp, #64]\n"
        "    ldp x29, x30, [sp, #80]\n"
        "    ldp d8, d9, [sp, #96]\n"
        "    ldp d10, d11, [sp, #112]\n"
        "    ldp d12, d13, [sp, #128]\n"
        "    ldp d14, d15, [sp, #144]\n"
        "    add sp, sp, #176\n"
        "    ret\n"
        ".globl " ASM_SYM(aster_task_trampoline) "\n" ASM_SYM(aster_task_trampoline) ":\n"
        "    mov x0, x19\n"
        "    bl " ASM_SYM(aster_task_main) "\n"
        "    brk #0\n");

enum { FRAME_SIZE = 176 };

static void* initial_frame(uint8_t* top, AsterTask* t) {
    uint64_t* f = (uint64_t*)(top - FRAME_SIZE);
    memset(f, 0, FRAME_SIZE);
    f[0] = (uint64_t)(uintptr_t)t;                         /* x19 */
    f[11] = (uint64_t)(uintptr_t)aster_task_trampoline; /* x30 */
    return f;
}
#else /* x86-64, System V */
__asm__(".text\n"
        ".globl " ASM_SYM(aster_ctx_switch) "\n" ASM_SYM(aster_ctx_switch) ":\n"
        "    pushq %rbp\n"
        "    pushq %rbx\n"
        "    pushq %r12\n"
        "    pushq %r13\n"
        "    pushq %r14\n"
        "    pushq %r15\n"
        "    subq $8, %rsp\n"
        "    stmxcsr (%rsp)\n"
        "    fnstcw 4(%rsp)\n"
        "    movq %rsp, (%rdi)\n"
        "    movq %rsi, %rsp\n"
        "    ldmxcsr (%rsp)\n"
        "    fldcw 4(%rsp)\n"
        "    addq $8, %rsp\n"
        "    popq %r15\n"
        "    popq %r14\n"
        "    popq %r13\n"
        "    popq %r12\n"
        "    popq %rbx\n"
        "    popq %rbp\n"
        "    ret\n"
        ".globl " ASM_SYM(aster_task_trampoline) "\n" ASM_SYM(aster_task_trampoline) ":\n"
        "    movq %rbx, %rdi\n"
        "    call " ASM_SYM(aster_task_main) "\n"
        "    ud2\n");

enum { FRAME_SIZE = 64 };

static void* initial_frame(uint8_t* top, AsterTask* t) {
    uint64_t* f = (uint64_t*)(top - FRAME_SIZE);
    memset(f, 0, FRAME_SIZE);
    f[0] = 0x1F80 | ((uint64_t)0x037F << 32);              /* MXCSR, x87 control word: their defaults */
    f[5] = (uint64_t)(uintptr_t)t;                         /* rbx */
    f[7] = (uint64_t)(uintptr_t)aster_task_trampoline; /* return address */
    return f;
}
#endif

/* --- Stacks: reserved address space with a guard page below, reused through a pool --- */

enum { STACK_SIZE = 512 * 1024, STACK_POOL_MAX = 256 };

static pthread_mutex_t stack_pool_mu = PTHREAD_MUTEX_INITIALIZER;
static uint8_t* stack_pool[STACK_POOL_MAX];
static size_t stack_pool_len;

static size_t page_size(void) {
    static size_t ps;
    if (!ps) {
        ps = (size_t)sysconf(_SC_PAGESIZE);
    }
    return ps;
}

static uint8_t* stack_get(void) {
    pthread_mutex_lock(&stack_pool_mu);
    if (stack_pool_len > 0) {
        uint8_t* s = stack_pool[--stack_pool_len];
        pthread_mutex_unlock(&stack_pool_mu);
        return s;
    }
    pthread_mutex_unlock(&stack_pool_mu);
    void* m = mmap(NULL, STACK_SIZE, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
    if (m == MAP_FAILED) {
        aster_panic("out of memory for a task stack", __FILE__, __LINE__);
    }
    mprotect(m, page_size(), PROT_NONE);
    return (uint8_t*)m;
}

static void stack_put(uint8_t* s) {
    pthread_mutex_lock(&stack_pool_mu);
    if (stack_pool_len < STACK_POOL_MAX) {
        stack_pool[stack_pool_len++] = s;
        s = NULL;
    }
    pthread_mutex_unlock(&stack_pool_mu);
    if (s) {
        munmap(s, STACK_SIZE);
    }
}

/* --- The run queue and the workers --- */

static pthread_mutex_t runq_mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t runq_cv = PTHREAD_COND_INITIALIZER;
static AsterTask* runq_head;
static AsterTask* runq_tail;
static atomic_int runq_len;
static int runq_sleepers; /* workers waiting on runq_cv, under runq_mu */
static atomic_int runq_spinners; /* idle workers polling the queue before they sleep */
static pthread_once_t workers_once = PTHREAD_ONCE_INIT;

/* An idle worker polls the queue this long before it sleeps, so a task woken by another task is usually picked up
   with no system call, as Go's spinning threads do. At most MAX_SPINNERS poll at once. */
enum { SPIN_ROUNDS = 4000, MAX_SPINNERS = 2 };

static inline void cpu_relax(void) {
#if defined(__aarch64__)
    __asm__ volatile("yield");
#elif defined(__x86_64__)
    __asm__ volatile("pause");
#endif
}

static void runq_push(AsterTask* t) {
    atomic_store(&t->state, TASK_RUNNABLE);
    t->next = NULL;
    pthread_mutex_lock(&runq_mu);
    if (runq_tail) {
        runq_tail->next = t;
    } else {
        runq_head = t;
    }
    runq_tail = t;
    atomic_fetch_add(&runq_len, 1);
    /* A spinning worker will take it; otherwise wake a sleeping one. */
    if (runq_sleepers > 0 && atomic_load(&runq_spinners) == 0) {
        pthread_cond_signal(&runq_cv);
    }
    pthread_mutex_unlock(&runq_mu);
}

/* With runq_mu held. */
static AsterTask* runq_take(void) {
    AsterTask* t = runq_head;
    if (t) {
        runq_head = t->next;
        if (!runq_head) {
            runq_tail = NULL;
        }
        atomic_fetch_sub(&runq_len, 1);
    }
    return t;
}

/* A worker that found work while more is queued wakes another, so no task waits behind a busy one. */
static void runq_wake_more(void) {
    if (atomic_load(&runq_len) > 0) {
        pthread_mutex_lock(&runq_mu);
        if (runq_head && runq_sleepers > 0) {
            pthread_cond_signal(&runq_cv);
        }
        pthread_mutex_unlock(&runq_mu);
    }
}

static AsterTask* runq_pop(void) {
    pthread_mutex_lock(&runq_mu);
    AsterTask* t = runq_take();
    pthread_mutex_unlock(&runq_mu);
    if (t) {
        runq_wake_more();
        return t;
    }
    if (atomic_fetch_add(&runq_spinners, 1) < MAX_SPINNERS) {
        for (int i = 0; i < SPIN_ROUNDS; i++) {
            if (atomic_load_explicit(&runq_len, memory_order_relaxed) > 0) {
                pthread_mutex_lock(&runq_mu);
                t = runq_take();
                pthread_mutex_unlock(&runq_mu);
                if (t) {
                    break;
                }
            }
            cpu_relax();
        }
    }
    atomic_fetch_sub(&runq_spinners, 1);
    if (t) {
        runq_wake_more();
        return t;
    }
    pthread_mutex_lock(&runq_mu);
    while (!(t = runq_take())) {
        runq_sleepers++;
        pthread_cond_wait(&runq_cv, &runq_mu);
        runq_sleepers--;
    }
    pthread_mutex_unlock(&runq_mu);
    return t;
}

/* Switches from the worker into t, and back when t finishes or waits. */
static void run_task(AsterWorker* w, AsterTask* t) {
    tls_task = t;
    atomic_store(&t->state, TASK_RUNNING);
#if ASTER_TSAN
    __tsan_switch_to_fiber(t->tsan_fiber, 0);
#endif
#if ASTER_ASAN
    __sanitizer_start_switch_fiber(&w->asan_fake_stack, t->stack + page_size(), STACK_SIZE - page_size());
#endif
    aster_ctx_switch(&w->sp, t->sp);
#if ASTER_ASAN
    __sanitizer_finish_switch_fiber(w->asan_fake_stack, NULL, NULL);
#endif
    tls_task = NULL;
    switch (atomic_load(&t->state)) {
    case TASK_DONE:
#if ASTER_TSAN
        __tsan_destroy_fiber(t->tsan_fiber);
#endif
        stack_put(t->stack);
        t->stack = NULL;
        task_release(t);
        break;
    case TASK_YIELDING:
    case TASK_WAKE_PENDING: /* woken after it unlocked and before it had switched out */
        runq_push(t);
        break;
    case TASK_PARKING: {
        int parking = TASK_PARKING;
        if (!atomic_compare_exchange_strong(&t->state, &parking, TASK_PARKED)) {
            runq_push(t); /* woken while it was switching out */
        }
        break;
    }
    default:
        aster_panic("task switched out in an unexpected state", __FILE__, __LINE__);
    }
}

enum { MAX_WORKERS = 1024, RUNNEXT_WAIT_MS = 10 };
static _Atomic(AsterWorker*) all_workers[MAX_WORKERS]; /* NULL until the worker has stored itself */
static atomic_int n_workers;

static AsterTask* runnext_take(AsterWorker* w) {
    return atomic_exchange(&w->runnext, NULL);
}

/* Puts t, woken by the task running on w, in w's runnext slot; a task already there goes to the shared queue. */
static void runnext_put(AsterWorker* w, AsterTask* t) {
    atomic_store(&t->state, TASK_RUNNABLE);
    atomic_store(&w->runnext_since, aster_now_ms());
    AsterTask* old = atomic_exchange(&w->runnext, t);
    if (old) {
        runq_push(old);
    }
}

/* Called by the timer thread: tasks left in a runnext slot too long go to the shared queue. */
static void rescue_runnext(int64_t now) {
    int n = atomic_load(&n_workers);
    for (int i = 0; i < n; i++) {
        AsterWorker* w = atomic_load(&all_workers[i]);
        if (!w) {
            continue;
        }
        AsterTask* t = atomic_load(&w->runnext);
        if (t && now - atomic_load(&w->runnext_since) >= RUNNEXT_WAIT_MS &&
            atomic_compare_exchange_strong(&w->runnext, &t, NULL)) {
            runq_push(t);
        }
    }
}

static void* worker_main(void* arg) {
    (void)arg;
    AsterWorker w;
    memset(&w, 0, sizeof w);
#if ASTER_TSAN
    w.tsan_fiber = __tsan_get_current_fiber();
#endif
    tls_worker = &w;
    int i = atomic_fetch_add(&n_workers, 1);
    atomic_store(&all_workers[i], &w);
    for (;;) {
        AsterTask* t = runnext_take(&w);
        run_task(&w, t ? t : runq_pop());
    }
    return NULL;
}

static void start_timer_once(void);

static void start_workers(void) {
    start_timer_once();
    int n = aster_cpu_count();
    if (n > MAX_WORKERS) {
        n = MAX_WORKERS;
    }
    for (int i = 0; i < n; i++) {
        pthread_t tid;
        pthread_attr_t attr;
        pthread_attr_init(&attr);
        pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
        if (pthread_create(&tid, &attr, worker_main, NULL) != 0) {
            aster_panic("could not start the task workers", __FILE__, __LINE__);
        }
        pthread_attr_destroy(&attr);
    }
}

/* Leaves the running task for its worker, in the state the caller has set. */
static void switch_to_worker(AsterTask* t) {
    AsterWorker* w = current_worker();
#if ASTER_TSAN
    __tsan_switch_to_fiber(w->tsan_fiber, 0);
#endif
#if ASTER_ASAN
    /* A finished task never comes back: NULL tells ASan to drop its fake stack. */
    bool done = atomic_load(&t->state) == TASK_DONE;
    __sanitizer_start_switch_fiber(done ? NULL : &t->asan_fake_stack, w->stack_bottom, w->stack_size);
#endif
    aster_ctx_switch(&t->sp, w->sp);
#if ASTER_ASAN
    AsterWorker* now = current_worker(); /* maybe another worker than before */
    __sanitizer_finish_switch_fiber(t->asan_fake_stack, &now->stack_bottom, &now->stack_size);
#endif
}

void aster_task_main(AsterTask* t);

void aster_task_main(AsterTask* t) {
#if ASTER_ASAN
    AsterWorker* w = current_worker();
    __sanitizer_finish_switch_fiber(NULL, &w->stack_bottom, &w->stack_size);
#endif
    int32_t r = ((int32_t (*)(void*))t->fn.fn)(t->fn.env);
    pthread_mutex_lock(&t->mu);
    t->result = r;
    t->done = true;
    if (t->joiner) {
        aster_unpark(t->joiner);
    }
    pthread_mutex_unlock(&t->mu);
    atomic_store(&t->state, TASK_DONE);
    switch_to_worker(t);
    __builtin_unreachable();
}

#endif /* ASTER_TASK_SWITCH */

static bool wake(AsterParker* p, bool timeout);

/* --- Timers: parked tasks with a deadline, in deadline order --- */

static pthread_mutex_t timer_mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t timer_cv = PTHREAD_COND_INITIALIZER;
static AsterParker* timers;
static pthread_once_t timer_once = PTHREAD_ONCE_INIT;

static void* timer_main(void* arg) {
    (void)arg;
    pthread_mutex_lock(&timer_mu);
    for (;;) {
        int64_t now = aster_now_ms();
#if ASTER_TASK_SWITCH
        rescue_runnext(now);
        int64_t left = RUNNEXT_WAIT_MS;
        if (timers && timers->deadline - now < left) {
            left = timers->deadline - now;
        }
#else
        if (!timers) {
            pthread_cond_wait(&timer_cv, &timer_mu);
            continue;
        }
        int64_t left = timers->deadline - now;
#endif
        if (timers && timers->deadline <= now) {
            AsterParker* p = timers;
            timers = p->timer_next;
            p->in_timer = false;
            wake(p, true);
            continue;
        }
        struct timespec ts;
        clock_gettime(CLOCK_REALTIME, &ts);
        ts.tv_sec += left / 1000;
        ts.tv_nsec += (left % 1000) * 1000000;
        if (ts.tv_nsec >= 1000000000) {
            ts.tv_sec++;
            ts.tv_nsec -= 1000000000;
        }
        pthread_cond_timedwait(&timer_cv, &timer_mu, &ts);
    }
    return NULL;
}

static void start_timer(void) {
    pthread_t tid;
    pthread_attr_t attr;
    pthread_attr_init(&attr);
    pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
    if (pthread_create(&tid, &attr, timer_main, NULL) != 0) {
        aster_panic("could not start the timer thread", __FILE__, __LINE__);
    }
    pthread_attr_destroy(&attr);
}

static void start_timer_once(void) {
    pthread_once(&timer_once, start_timer);
}

static void timer_add(AsterParker* p) {
    start_timer_once();
    pthread_mutex_lock(&timer_mu);
    AsterParker** at = &timers;
    while (*at && (*at)->deadline <= p->deadline) {
        at = &(*at)->timer_next;
    }
    p->timer_next = *at;
    *at = p;
    p->in_timer = true;
    if (timers == p) {
        pthread_cond_signal(&timer_cv);
    }
    pthread_mutex_unlock(&timer_mu);
}

static void timer_remove(AsterParker* p) {
    pthread_mutex_lock(&timer_mu);
    if (p->in_timer) {
        for (AsterParker** at = &timers; *at; at = &(*at)->timer_next) {
            if (*at == p) {
                *at = p->timer_next;
                break;
            }
        }
        p->in_timer = false;
    }
    pthread_mutex_unlock(&timer_mu);
}

/* --- Parkers --- */

void aster_parker_init(AsterParker* p) {
    memset(p, 0, sizeof *p);
    p->task = current_task();
    p->id = aster_exec_id();
    if (!p->task) {
        pthread_mutex_init(&p->mu, NULL);
        pthread_cond_init(&p->cv, NULL);
    }
}

void aster_parker_destroy(AsterParker* p) {
    if (!p->task) {
        pthread_mutex_destroy(&p->mu);
        pthread_cond_destroy(&p->cv);
    }
}

/* Wakes p if nobody has yet, recording whether it was its timeout. */
static bool wake(AsterParker* p, bool timeout) {
    if (!p->task) {
        pthread_mutex_lock(&p->mu);
        bool did = atomic_load(&p->woken) == 0;
        if (did) {
            atomic_store(&p->woken, 1);
            pthread_cond_signal(&p->cv);
        }
        pthread_mutex_unlock(&p->mu);
        return did;
    }
#if ASTER_TASK_SWITCH
    int zero = 0;
    if (!atomic_compare_exchange_strong(&p->woken, &zero, 1)) {
        return false;
    }
    p->timed_out = timeout; /* before the task can run and read it */
    AsterTask* t = p->task;
    for (;;) {
        int s = atomic_load(&t->state);
        if (s == TASK_PARKED) {
            if (atomic_compare_exchange_strong(&t->state, &s, TASK_RUNNABLE)) {
                AsterWorker* w = current_task() ? current_worker() : NULL;
                if (w) {
                    runnext_put(w, t);
                } else {
                    runq_push(t);
                }
                return true;
            }
        } else if (atomic_compare_exchange_strong(&t->state, &s, TASK_WAKE_PENDING)) {
            return true; /* still running or switching out: it, or its worker, sees this */
        }
    }
#else
    (void)timeout;
    return false;
#endif
}

bool aster_unpark(AsterParker* p) {
    return wake(p, false);
}

bool aster_park(AsterParker* p, pthread_mutex_t* held, int64_t deadline) {
    if (!p->task) {
        pthread_mutex_lock(&p->mu);
        if (held) {
            pthread_mutex_unlock(held);
        }
        bool woken = true;
        while (atomic_load(&p->woken) == 0) {
            if (deadline < 0) {
                pthread_cond_wait(&p->cv, &p->mu);
                continue;
            }
            int64_t left = deadline - aster_now_ms();
            if (left <= 0) {
                atomic_store(&p->woken, 1); /* nobody else can wake it now */
                woken = false;
                break;
            }
            struct timespec ts;
            clock_gettime(CLOCK_REALTIME, &ts);
            ts.tv_sec += left / 1000;
            ts.tv_nsec += (left % 1000) * 1000000;
            if (ts.tv_nsec >= 1000000000) {
                ts.tv_sec++;
                ts.tv_nsec -= 1000000000;
            }
            pthread_cond_timedwait(&p->cv, &p->mu, &ts);
        }
        pthread_mutex_unlock(&p->mu);
        return woken;
    }
#if ASTER_TASK_SWITCH
    AsterTask* t = p->task;
    if (deadline >= 0) {
        p->deadline = deadline;
        timer_add(p);
    }
    int running = TASK_RUNNING;
    if (atomic_compare_exchange_strong(&t->state, &running, TASK_PARKING)) {
        /* Unlocked here, on the task's own stack, so sanitizers see the same thread lock and unlock it. A wakeup from
           now on finds TASK_PARKING and leaves TASK_WAKE_PENDING, which its worker sees once it has switched out. */
        if (held) {
            pthread_mutex_unlock(held);
        }
        switch_to_worker(t);
    } else {
        /* Woken before it could park. */
        atomic_store(&t->state, TASK_RUNNING);
        if (held) {
            pthread_mutex_unlock(held);
        }
    }
    if (deadline >= 0) {
        timer_remove(p);
    }
    return !p->timed_out;
#else
    (void)held;
    (void)deadline;
    return false;
#endif
}

/* --- What std/task calls --- */

static void task_release(AsterTask* t) {
    if (atomic_fetch_sub(&t->refs, 1) == 1) {
        pthread_mutex_destroy(&t->mu);
        free(t);
    }
}

#if !ASTER_TASK_SWITCH
/* With no way to switch stacks here, a task is a thread (D12). */
static void* task_thread_main(void* arg) {
    AsterTask* t = (AsterTask*)arg;
    int32_t r = ((int32_t (*)(void*))t->fn.fn)(t->fn.env);
    pthread_mutex_lock(&t->mu);
    t->result = r;
    t->done = true;
    if (t->joiner) {
        aster_unpark(t->joiner);
    }
    pthread_mutex_unlock(&t->mu);
    task_release(t);
    return NULL;
}
#endif

void* aster_task_spawn(AsterOwnedClosure f) {
    AsterTask* t = (AsterTask*)aster_alloc(sizeof(AsterTask));
    memset(t, 0, sizeof *t);
    t->fn = f;
    pthread_mutex_init(&t->mu, NULL);
    atomic_init(&t->refs, 2);
#if ASTER_TASK_SWITCH
    pthread_once(&workers_once, start_workers);
    t->stack = stack_get();
    t->stack_size = STACK_SIZE;
    uint8_t* top = (uint8_t*)(((uintptr_t)(t->stack + STACK_SIZE)) & ~(uintptr_t)15);
    t->sp = initial_frame(top, t);
#if ASTER_TSAN
    t->tsan_fiber = __tsan_create_fiber(0);
#endif
    runq_push(t);
#else
    pthread_t tid;
    pthread_attr_t attr;
    pthread_attr_init(&attr);
    pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
    if (pthread_create(&tid, &attr, task_thread_main, t) != 0) {
        aster_panic("could not start a task: here every task is an OS thread, and the system allows no more", __FILE__,
                    __LINE__);
    }
    pthread_attr_destroy(&attr);
#endif
    return t;
}

int32_t aster_task_join(void* raw) {
    AsterTask* t = (AsterTask*)raw;
    pthread_mutex_lock(&t->mu);
    if (!t->done) {
        AsterParker p;
        aster_parker_init(&p);
        t->joiner = &p;
        aster_park(&p, &t->mu, -1);
        pthread_mutex_lock(&t->mu);
        t->joiner = NULL;
        aster_parker_destroy(&p);
    }
    int32_t r = t->result;
    pthread_mutex_unlock(&t->mu);
    return r;
}

void aster_task_release(void* raw) {
    task_release((AsterTask*)raw);
}

void aster_task_sleep_ms(int64_t ms) {
    AsterParker p;
    aster_parker_init(&p);
    aster_park(&p, NULL, aster_now_ms() + (ms > 0 ? ms : 0));
    aster_parker_destroy(&p);
}

void aster_task_yield(void) {
#if ASTER_TASK_SWITCH
    AsterTask* t = current_task();
    if (t) {
        atomic_store(&t->state, TASK_YIELDING);
        switch_to_worker(t);
        return;
    }
#endif
    sched_yield();
}
