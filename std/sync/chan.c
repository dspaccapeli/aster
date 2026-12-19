/* std/sync: lock-free bounded MPMC channels and select. */

#include "sync_internal.h"

/* One select's parker on one channel's list. */
typedef struct AsterSelNode {
    AsterParker* w;
    struct AsterChanBlock* c;
    struct AsterChanWaiters* on;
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

/* Who waits at one end of a channel: receivers for a value, or senders for room. Either also waits for the end of the
   stream. */
typedef struct AsterChanWaiters {
    _Atomic size_t waiting; /* parkers on the list, and selects: nonzero means the other end must wake one */
    AsterParker* parkers;
    AsterSelNode* selects;
} AsterChanWaiters;

typedef struct AsterChanBlock {
    atomic_size_t handles;
    atomic_size_t refs; /* 1 for the Aster handle group + 1 per select currently referencing this block */
    _Atomic size_t* stamps;
    size_t cap, one_lap, mark;
    char pad0[ASTER_CACHE_LINE];
    _Atomic size_t head; /* receivers take from here */
    char pad1[ASTER_CACHE_LINE];
    _Atomic size_t tail; /* senders put here */
    char pad2[ASTER_CACHE_LINE];
    pthread_mutex_t mu;
    /* Measured: separating mu, for_value, and for_room avoids a channel/select slowdown under contention. */
    char pad3[ASTER_CACHE_LINE];
    AsterChanWaiters for_value;
    char pad4[ASTER_CACHE_LINE];
    AsterChanWaiters for_room;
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
    atomic_init(&c->for_value.waiting, 0);
    atomic_init(&c->for_room.waiting, 0);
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

/* With the channel's lock held: wakes the first parker, taking it off the list. False if there is none. */
static bool aster_chan_wake_parker(AsterChanWaiters* w) {
    AsterParker* p = w->parkers;
    if (!p) {
        return false;
    }
    w->parkers = p->next;
    p->next = NULL;
    p->listed = false;
    atomic_fetch_sub(&w->waiting, 1);
    aster_unpark(p);
    return true;
}

/* With the channel's lock held: wakes every select. Lock order is always channel, then waiter. */
static void aster_chan_wake_selects(AsterChanWaiters* w) {
    for (AsterSelNode* n = w->selects; n; n = n->next) {
        aster_unpark(n->w);
    }
}

/* Something came for one waiter: wakes a parker, and every select, if anyone waits. */
static void aster_chan_wake_one(AsterChanBlock* c, AsterChanWaiters* w) {
    if (atomic_load_explicit(&w->waiting, memory_order_seq_cst) != 0) {
        aster_spin_lock(&c->mu);
        aster_chan_wake_parker(w);
        aster_chan_wake_selects(w);
        pthread_mutex_unlock(&c->mu);
    }
}

/* With the channel's lock held: wakes everyone, because the channel has ended. */
static void aster_chan_wake_all(AsterChanWaiters* w) {
    while (aster_chan_wake_parker(w)) {
    }
    aster_chan_wake_selects(w);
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
        aster_chan_wake_all(&c->for_value);
        aster_chan_wake_all(&c->for_room);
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
    aster_chan_wake_one(c, &c->for_value);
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
    aster_chan_wake_one(c, &c->for_room);
}

/* Whether who waits in w would not have to: there is a value queued or on its way (or room for one), or the channel has
   ended. Its loads are sequentially consistent, as the count of waiters is, so a waiter that counted itself and then
   found the channel empty is seen by the sender that fills it. */
static bool aster_chan_ready(AsterChanBlock* c, const AsterChanWaiters* w) {
    size_t tail = atomic_load_explicit(&c->tail, memory_order_seq_cst);
    size_t head = atomic_load_explicit(&c->head, memory_order_seq_cst);
    return (tail & c->mark) || tail != (w == &c->for_room ? head + c->one_lap : head);
}

/* Waits for room or a value, unless there is some already. The caller tries again either way. */
void aster_chan_wait(void* raw, bool for_room) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    AsterChanWaiters* w = for_room ? &c->for_room : &c->for_value;
    AsterParker p;
    aster_parker_init(&p);
    aster_spin_lock(&c->mu);
    p.next = w->parkers; /* last in, first woken: fine, since every waiter tries again */
    p.listed = true;
    w->parkers = &p;
    atomic_fetch_add_explicit(&w->waiting, 1, memory_order_seq_cst);
    if (!aster_chan_ready(c, w)) {
        aster_park(&p, &c->mu, -1);
        aster_spin_lock(&c->mu);
    }
    /* If there was no need to wait, p goes off the list before the lock does, so no sender wakes a task that is not
       parked (which would cut its next park short). After a park the waker took it off, but be sure before p goes. */
    for (AsterParker** at = &w->parkers; p.listed && *at; at = &(*at)->next) {
        if (*at == &p) {
            *at = p.next;
            atomic_fetch_sub(&w->waiting, 1);
            break;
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
    size_t listed = 0;
    bool ready = false;
    while (listed < total && !ready) {
        AsterSelNode* node = &nodes[listed];
        bool recv = listed < n_recv;
        AsterChanBlock* c = (AsterChanBlock*)(recv ? recv_chans[listed] : send_chans[listed - n_recv]);
        node->c = c;
        node->on = recv ? &c->for_value : &c->for_room;
        node->w = &w;
        aster_spin_lock(&c->mu);
        node->next = node->on->selects;
        node->on->selects = node;
        atomic_fetch_add_explicit(&node->on->waiting, 1, memory_order_seq_cst);
        pthread_mutex_unlock(&c->mu);
        listed++;
        ready = aster_chan_ready(c, node->on);
    }
    if (!ready) {
        aster_park(&w, NULL, deadline);
    }
    for (AsterSelNode* node = nodes; node < nodes + listed; node++) {
        aster_spin_lock(&node->c->mu);
        for (AsterSelNode** p = &node->on->selects; *p; p = &(*p)->next) {
            if (*p == node) {
                *p = node->next;
                atomic_fetch_sub(&node->on->waiting, 1);
                break;
            }
        }
        pthread_mutex_unlock(&node->c->mu);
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
