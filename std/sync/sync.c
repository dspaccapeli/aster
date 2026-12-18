/* std/sync: shared blocks behind Mutex<T>, Shared<T>, Atomic, bounded channels, and select. */

#include "runtime.h"

/* Each block starts with the count of handles that reach it. A handle's clone adds one; dropping a handle takes one
   away, and the Aster code frees what the block holds when aster_handle_release says it was the last. */

typedef struct {
    atomic_size_t handles;
} AsterHandleBlock;

static void* aster_handle_new(size_t size) {
    AsterHandleBlock* b = (AsterHandleBlock*)aster_alloc(size);
    memset(b, 0, size);
    atomic_init(&b->handles, 1);
    return b;
}

void aster_handle_retain(void* raw) {
    atomic_fetch_add_explicit(&((AsterHandleBlock*)raw)->handles, 1, memory_order_relaxed);
}

/* True when the last handle is gone: the caller frees what the block holds, then the block. acq_rel rather than a
   release plus an acquire fence on the last one: the same guarantee, and ThreadSanitizer does not model fences. */
bool aster_handle_release(void* raw) {
    return atomic_fetch_sub_explicit(&((AsterHandleBlock*)raw)->handles, 1, memory_order_acq_rel) == 1;
}

void* aster_shared_new(void) {
    return aster_handle_new(sizeof(AsterHandleBlock));
}

void aster_shared_free(void* raw) {
    free(raw);
}

/* A Mutex hands the lock straight to the longest waiter, so a task waiting for it parks instead of holding its worker
   on a pthread mutex. guard protects the fields, and is never held while the value's closure runs. */
typedef struct {
    atomic_size_t handles;
    pthread_mutex_t guard;
    bool locked;
    uintptr_t owner; /* aster_exec_id() of the holder */
    AsterParker* head;
    AsterParker* tail;
} AsterMutexBlock;

void* aster_mutex_new(void) {
    AsterMutexBlock* m = (AsterMutexBlock*)aster_handle_new(sizeof(AsterMutexBlock));
    pthread_mutex_init(&m->guard, NULL);
    return m;
}

void aster_mutex_lock(void* raw) {
    AsterMutexBlock* m = (AsterMutexBlock*)raw;
    uintptr_t me = aster_exec_id();
    pthread_mutex_lock(&m->guard);
    if (!m->locked) {
        m->locked = true;
        m->owner = me;
        pthread_mutex_unlock(&m->guard);
        return;
    }
    if (m->owner == me) {
        pthread_mutex_unlock(&m->guard);
        aster_panic("Mutex locked again by the thread that holds it, inside its own lock call", __FILE__, __LINE__);
    }
    AsterParker p;
    aster_parker_init(&p);
    if (m->tail) {
        m->tail->next = &p;
    } else {
        m->head = &p;
    }
    m->tail = &p;
    aster_park(&p, &m->guard, -1); /* woken as the new owner */
    pthread_mutex_lock(&m->guard);   /* the unlocker woke p holding guard: once we have it, it is done with p */
    pthread_mutex_unlock(&m->guard);
    aster_parker_destroy(&p);
}

void aster_mutex_unlock(void* raw) {
    AsterMutexBlock* m = (AsterMutexBlock*)raw;
    pthread_mutex_lock(&m->guard);
    AsterParker* next = m->head;
    if (next) {
        m->head = next->next;
        if (!m->head) {
            m->tail = NULL;
        }
        m->owner = next->id;
        aster_unpark(next);
    } else {
        m->locked = false;
        m->owner = 0;
    }
    pthread_mutex_unlock(&m->guard);
}

void aster_mutex_free(void* raw) {
    AsterMutexBlock* m = (AsterMutexBlock*)raw;
    pthread_mutex_destroy(&m->guard);
    free(m);
}

typedef struct {
    atomic_size_t handles;
    _Atomic(int64_t) value;
} AsterAtomicBlock;

void* aster_atomic_new(int64_t init) {
    AsterAtomicBlock* a = (AsterAtomicBlock*)aster_handle_new(sizeof(AsterAtomicBlock));
    atomic_init(&a->value, init);
    return a;
}

int64_t aster_atomic_load(void* raw) {
    return atomic_load(&((AsterAtomicBlock*)raw)->value);
}

void aster_atomic_store(void* raw, int64_t v) {
    atomic_store(&((AsterAtomicBlock*)raw)->value, v);
}

/* Returns the new value, as Go's atomic Add does. */
int64_t aster_atomic_add(void* raw, int64_t delta) {
    int64_t old = atomic_fetch_add(&((AsterAtomicBlock*)raw)->value, delta);
    return (int64_t)((uint64_t)old + (uint64_t)delta);
}

bool aster_atomic_compare_exchange(void* raw, int64_t expected, int64_t desired) {
    return atomic_compare_exchange_strong(&((AsterAtomicBlock*)raw)->value, &expected, desired);
}

void aster_atomic_free(void* raw) {
    free(raw);
}

/* One select's parker on one channel's list. */
typedef struct AsterSelNode {
    AsterParker* w;
    struct AsterSelNode* next;
} AsterSelNode;

/* A channel: a lock-free ring of stamped slots, ported from Rust's bounded channel (library/std/src/sync/mpmc/array.rs,
   from crossbeam-channel; Copyright the Rust Project Developers and the Crossbeam Project Developers, MIT/Apache-2.0).
   The values live in the Aster side's buffer: C claims a slot and gives its index, Aster moves the value, and a second
   call publishes the slot's stamp. head and tail each hold an index (below mark) and a lap (from one_lap up); a slot's
   stamp is tail + 1 once filled on that lap, and head + one_lap once emptied. The mark bit in tail ends the channel:
   the last sender or the last receiver is gone (a sender made later clears it again). The lock is only for the
   waiters' lists and the counts of handles. */
#if defined(__APPLE__) && defined(__aarch64__)
#define ASTER_CACHE_LINE 128
#else
#define ASTER_CACHE_LINE 64
#endif

typedef struct {
    atomic_size_t handles;
    atomic_size_t refs; /* 1 for the Aster handle group + 1 per select currently referencing this block */
    _Atomic size_t* stamps;
    size_t cap, one_lap, mark;
    char pad0[ASTER_CACHE_LINE];
    _Atomic size_t head; /* receivers take from here */
    char pad1[ASTER_CACHE_LINE];
    _Atomic size_t tail; /* senders put here */
    char pad2[ASTER_CACHE_LINE];
    _Atomic size_t recv_waiting; /* parkers on recv_waiters, and selects: nonzero means a sender must wake one */
    _Atomic size_t send_waiting;
    pthread_mutex_t mu;
    AsterParker* recv_waiters; /* waiting for a value */
    AsterParker* send_waiters; /* waiting for room */
    AsterSelNode* selects;      /* the selects waiting for a value or the end of the stream */
    AsterSelNode* send_selects; /* the selects waiting for room to send or the end of the stream */
    size_t senders;
    size_t receivers;
} AsterChanBlock;

/* Rust's Backoff: a short spin that doubles, then yielding the thread. */
static void aster_backoff(unsigned* step, bool heavy) {
    if (!heavy || *step <= 6) {
        unsigned n = 1u << (*step < 6 ? *step : 6);
        for (unsigned i = 0; i < n; i++) {
#if defined(__aarch64__)
            __asm__ volatile("yield");
#elif defined(__x86_64__)
            __asm__ volatile("pause");
#endif
        }
    } else {
        sched_yield();
    }
    if (*step <= 10) {
        (*step)++;
    }
}

void* aster_chan_new(size_t cap) {
    if (cap == 0) {
        aster_panic("a channel needs a capacity of at least 1", __FILE__, __LINE__);
    }
    /* mark must stay a power of two >= cap + 1 with one_lap = mark * 2 fitting in size_t, and stamps must fit. */
    if (cap > (SIZE_MAX >> 2) || cap > PTRDIFF_MAX / sizeof(_Atomic size_t)) {
        aster_panic("channel capacity too large", __FILE__, __LINE__);
    }
    AsterChanBlock* c = (AsterChanBlock*)aster_handle_new(sizeof(AsterChanBlock));
    atomic_init(&c->refs, 1);
    atomic_init(&c->head, 0);
    atomic_init(&c->tail, 0);
    atomic_init(&c->recv_waiting, 0);
    atomic_init(&c->send_waiting, 0);
    size_t mark = 1;
    while (mark < cap + 1) {
        mark <<= 1;
    }
    c->cap = cap;
    c->mark = mark;
    c->one_lap = mark * 2;
    c->stamps = (_Atomic size_t*)aster_alloc(cap * sizeof(_Atomic size_t));
    for (size_t i = 0; i < cap; i++) {
        atomic_init(&c->stamps[i], i);
    }
    pthread_mutex_init(&c->mu, NULL);
    c->receivers = 1;
    return c;
}

/* With the channel's lock held: wakes and takes off the list the first waiter. */
static void aster_chan_wake_one(AsterParker** list, _Atomic size_t* count) {
    AsterParker* p = *list;
    if (p) {
        *list = p->next;
        p->next = NULL;
        p->listed = false;
        atomic_fetch_sub(count, 1);
        aster_unpark(p);
    }
}

/* With the channel's lock held: wakes every select waiting to recv on it. Lock order is always channel, then waiter. */
static void aster_chan_wake_selects(AsterChanBlock* c) {
    for (AsterSelNode* n = c->selects; n; n = n->next) {
        aster_unpark(n->w);
    }
}

/* With the channel's lock held: wakes every select waiting to send on it. */
static void aster_chan_wake_send_selects(AsterChanBlock* c) {
    for (AsterSelNode* n = c->send_selects; n; n = n->next) {
        aster_unpark(n->w);
    }
}

/* Wakes everyone waiting: the channel has ended for one side. */
static void aster_chan_wake_everyone(AsterChanBlock* c) {
    while (c->recv_waiters) {
        aster_chan_wake_one(&c->recv_waiters, &c->recv_waiting);
    }
    while (c->send_waiters) {
        aster_chan_wake_one(&c->send_waiters, &c->send_waiting);
    }
    aster_chan_wake_selects(c);
    aster_chan_wake_send_selects(c);
}

void aster_chan_add(void* raw, bool sender) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    aster_handle_retain(c);
    pthread_mutex_lock(&c->mu);
    if (sender) {
        if (c->senders++ == 0 && c->receivers > 0) {
            /* The stream ended with the last sender, or never started: a new one opens it again. No sender exists to
               race with this, and receivers only read tail. */
            atomic_fetch_and(&c->tail, ~c->mark);
        }
    } else {
        c->receivers++;
    }
    pthread_mutex_unlock(&c->mu);
}

/* Takes away one end. When the last sender or receiver goes, the channel ends and those waiting wake up. */
bool aster_chan_remove(void* raw, bool sender) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    pthread_mutex_lock(&c->mu);
    if (sender ? --c->senders == 0 : --c->receivers == 0) {
        atomic_fetch_or(&c->tail, c->mark);
        aster_chan_wake_everyone(c);
    }
    pthread_mutex_unlock(&c->mu);
    return aster_handle_release(c);
}

/* Claims a slot to fill: its index, -1 if the channel is full, or -2 if it has ended. Rust's start_send. */
int64_t aster_chan_try_send(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    unsigned step = 0;
    size_t tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
    for (;;) {
        if (tail & c->mark) {
            return -2;
        }
        size_t index = tail & (c->mark - 1);
        size_t lap = tail & ~(c->one_lap - 1);
        size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_acquire);
        if (tail == stamp) {
            size_t next = index + 1 < c->cap ? tail + 1 : lap + c->one_lap;
            if (atomic_compare_exchange_weak_explicit(&c->tail, &tail, next, memory_order_seq_cst,
                                                      memory_order_relaxed)) {
                return (int64_t)index;
            }
            aster_backoff(&step, false);
        } else if (stamp + c->one_lap == tail + 1) {
            atomic_thread_fence(memory_order_seq_cst);
            size_t head = atomic_load_explicit(&c->head, memory_order_relaxed);
            if (head + c->one_lap == tail) {
                return -1;
            }
            aster_backoff(&step, false);
            tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
        } else {
            aster_backoff(&step, true);
            tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
        }
    }
}

/* The value is in slot index: hands it to the receivers, and wakes one if any waits. */
void aster_chan_sent(void* raw, size_t index) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_relaxed);
    atomic_store_explicit(&c->stamps[index], stamp + 1, memory_order_release);
    if (atomic_load_explicit(&c->recv_waiting, memory_order_seq_cst) != 0) {
        aster_spin_lock(&c->mu);
        aster_chan_wake_one(&c->recv_waiters, &c->recv_waiting);
        aster_chan_wake_selects(c);
        pthread_mutex_unlock(&c->mu);
    }
}

/* Claims a slot to empty: its index, -1 if the channel is empty, or -2 if it is empty and has ended. Rust's
   start_recv. */
int64_t aster_chan_try_recv(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    unsigned step = 0;
    size_t head = atomic_load_explicit(&c->head, memory_order_relaxed);
    for (;;) {
        size_t index = head & (c->mark - 1);
        size_t lap = head & ~(c->one_lap - 1);
        size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_acquire);
        if (head + 1 == stamp) {
            size_t next = index + 1 < c->cap ? head + 1 : lap + c->one_lap;
            if (atomic_compare_exchange_weak_explicit(&c->head, &head, next, memory_order_seq_cst,
                                                      memory_order_relaxed)) {
                return (int64_t)index;
            }
            aster_backoff(&step, false);
        } else if (stamp == head) {
            atomic_thread_fence(memory_order_seq_cst);
            size_t tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
            if ((tail & ~c->mark) == head) {
                return (tail & c->mark) ? -2 : -1;
            }
            aster_backoff(&step, false);
            head = atomic_load_explicit(&c->head, memory_order_relaxed);
        } else {
            aster_backoff(&step, true);
            head = atomic_load_explicit(&c->head, memory_order_relaxed);
        }
    }
}

/* The value in slot index has been moved out: frees the slot for the senders, and wakes one if any waits. */
void aster_chan_received(void* raw, size_t index) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_relaxed);
    atomic_store_explicit(&c->stamps[index], stamp - 1 + c->one_lap, memory_order_release);
    if (atomic_load_explicit(&c->send_waiting, memory_order_seq_cst) != 0) {
        aster_spin_lock(&c->mu);
        aster_chan_wake_one(&c->send_waiters, &c->send_waiting);
        aster_chan_wake_send_selects(c);
        pthread_mutex_unlock(&c->mu);
    }
}

/* Whether a receiver would not have to wait: a value is queued or on its way, or the channel has ended. Its loads are
   sequentially consistent, as the count of waiters is, so a waiter that counted itself and then found the channel
   empty is seen by the sender that fills it. */
static bool aster_chan_recv_ready(AsterChanBlock* c) {
    size_t tail = atomic_load_explicit(&c->tail, memory_order_seq_cst);
    size_t head = atomic_load_explicit(&c->head, memory_order_seq_cst);
    return (tail & c->mark) || tail != head;
}

static bool aster_chan_send_ready(AsterChanBlock* c) {
    size_t tail = atomic_load_explicit(&c->tail, memory_order_seq_cst);
    size_t head = atomic_load_explicit(&c->head, memory_order_seq_cst);
    return (tail & c->mark) || head + c->one_lap != tail;
}

/* Waits for room or a value, unless there is some already. The caller tries again either way. */
void aster_chan_wait(void* raw, bool for_room) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    AsterParker p;
    aster_parker_init(&p);
    AsterParker** list = for_room ? &c->send_waiters : &c->recv_waiters;
    _Atomic size_t* count = for_room ? &c->send_waiting : &c->recv_waiting;
    aster_spin_lock(&c->mu);
    p.next = *list; /* last in, first woken: fine, since every waiter tries again */
    p.listed = true;
    *list = &p;
    atomic_fetch_add_explicit(count, 1, memory_order_seq_cst);
    if (for_room ? aster_chan_send_ready(c) : aster_chan_recv_ready(c)) {
        /* No need to wait. Off the list before the lock goes, so no sender wakes a task that is not parked (which
           would cut its next park short). */
        *list = p.next;
        atomic_fetch_sub(count, 1);
        pthread_mutex_unlock(&c->mu);
        aster_parker_destroy(&p);
        return;
    }
    aster_park(&p, &c->mu, -1);
    aster_spin_lock(&c->mu);
    if (p.listed) { /* only a waker takes it off, but be sure before p goes */
        for (AsterParker** at = list; *at; at = &(*at)->next) {
            if (*at == &p) {
                *at = p.next;
                atomic_fetch_sub(count, 1);
                break;
            }
        }
    }
    pthread_mutex_unlock(&c->mu);
    aster_parker_destroy(&p);
}

/* A different number on every call, for which select case goes first. */
uint64_t aster_select_seed(void) {
    static _Atomic(uint64_t) state = 0x9E3779B97F4A7C15ull;
    uint64_t x = atomic_fetch_add_explicit(&state, 0x9E3779B97F4A7C15ull, memory_order_relaxed);
    x ^= x >> 30;
    x *= 0xBF58476D1CE4E5B9ull;
    x ^= x >> 27;
    x *= 0x94D049BB133111EBull;
    return x ^ (x >> 31);
}

/* Sleeps until one of the n_recv channels has a value/ended, or one of the n_send channels has room/ended,
   or until deadline (aster_now_ms; -1 for none). Returns with the waiter taken off every list. */
void aster_select_wait(void** recv_chans, size_t n_recv, void** send_chans, size_t n_send, int64_t deadline) {
    AsterParker w;
    aster_parker_init(&w);
    size_t total = n_recv + n_send;
    AsterSelNode* nodes =
        (AsterSelNode*)aster_alloc(aster_array_size(total ? total : 1, sizeof(AsterSelNode), __FILE__, __LINE__));
    size_t reg_recv = 0;
    size_t reg_send = 0;
    bool ready = false;
    for (; reg_recv < n_recv; reg_recv++) {
        AsterChanBlock* c = (AsterChanBlock*)recv_chans[reg_recv];
        aster_spin_lock(&c->mu);
        nodes[reg_recv].w = &w;
        nodes[reg_recv].next = c->selects;
        c->selects = &nodes[reg_recv];
        atomic_fetch_add_explicit(&c->recv_waiting, 1, memory_order_seq_cst);
        pthread_mutex_unlock(&c->mu);
        if (aster_chan_recv_ready(c)) {
            reg_recv++;
            ready = true;
            break;
        }
    }
    if (!ready) {
        for (; reg_send < n_send; reg_send++) {
            AsterChanBlock* c = (AsterChanBlock*)send_chans[reg_send];
            AsterSelNode* node = &nodes[n_recv + reg_send];
            aster_spin_lock(&c->mu);
            node->w = &w;
            node->next = c->send_selects;
            c->send_selects = node;
            atomic_fetch_add_explicit(&c->send_waiting, 1, memory_order_seq_cst);
            pthread_mutex_unlock(&c->mu);
            if (aster_chan_send_ready(c)) {
                reg_send++;
                ready = true;
                break;
            }
        }
    }
    if (!ready) {
        aster_park(&w, NULL, deadline);
    }
    for (size_t i = 0; i < reg_recv; i++) {
        AsterChanBlock* c = (AsterChanBlock*)recv_chans[i];
        aster_spin_lock(&c->mu);
        for (AsterSelNode** p = &c->selects; *p; p = &(*p)->next) {
            if (*p == &nodes[i]) {
                *p = nodes[i].next;
                atomic_fetch_sub(&c->recv_waiting, 1);
                break;
            }
        }
        pthread_mutex_unlock(&c->mu);
    }
    for (size_t i = 0; i < reg_send; i++) {
        AsterChanBlock* c = (AsterChanBlock*)send_chans[i];
        AsterSelNode* node = &nodes[n_recv + i];
        aster_spin_lock(&c->mu);
        for (AsterSelNode** p = &c->send_selects; *p; p = &(*p)->next) {
            if (*p == node) {
                *p = node->next;
                atomic_fetch_sub(&c->send_waiting, 1);
                break;
            }
        }
        pthread_mutex_unlock(&c->mu);
    }
    if (ready && atomic_load(&w.woken)) {
        aster_park(&w, NULL, -1);
    }
    free(nodes);
    aster_parker_destroy(&w);
}

void aster_chan_retain_block(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    atomic_fetch_add_explicit(&c->refs, 1, memory_order_relaxed);
}

void aster_chan_release_block(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    if (atomic_fetch_sub_explicit(&c->refs, 1, memory_order_acq_rel) == 1) {
        pthread_mutex_destroy(&c->mu);
        free((void*)c->stamps);
        free(c);
    }
}

void aster_chan_free(void* raw) {
    aster_chan_release_block(raw);
}
