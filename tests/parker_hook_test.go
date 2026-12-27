package tests

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// TestRuntimeParkerHookContract verifies the runtime.h extension ABI (ASTER_RUNTIME_ABI and
// AsterParkerOps / aster_parker_register) directly using a synthetic companion .c package,
// without depending on external @aster/task or @aster/net packages.
func TestRuntimeParkerHookContract(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"mockparker/mockparker.c": `
#include "runtime.h"
#include <stdatomic.h>

#if ASTER_RUNTIME_ABI != 2
#error "unexpected ASTER_RUNTIME_ABI"
#endif

static _Atomic int64_t g_parks = 0;
static _Atomic int64_t g_unparks = 0;
static _Thread_local int g_fake_task = 0;

static AsterTask* mock_current(void) {
    return g_fake_task ? (AsterTask*)(uintptr_t)0x1234 : NULL;
}

static bool mock_park(AsterParker* p, pthread_mutex_t* held, int64_t deadline) {
    atomic_fetch_add(&g_parks, 1);
    pthread_mutex_lock(&p->mu);
    if (held) pthread_mutex_unlock(held);
    while (!atomic_load_explicit(&p->woken, memory_order_acquire)) {
        if (deadline >= 0) {
            int64_t left = deadline - aster_now_ms();
            if (left <= 0) {
                pthread_mutex_unlock(&p->mu);
                return false;
            }
            aster_cond_timedwait_ms(&p->cv, &p->mu, left);
        } else {
            pthread_cond_wait(&p->cv, &p->mu);
        }
    }
    pthread_mutex_unlock(&p->mu);
    return true;
}

static bool mock_unpark(AsterParker* p) {
    if (atomic_exchange_explicit(&p->woken, 1, memory_order_acq_rel) != 0) {
        return false;
    }
    atomic_fetch_add(&g_unparks, 1);
    pthread_mutex_lock(&p->mu);
    pthread_cond_signal(&p->cv);
    pthread_mutex_unlock(&p->mu);
    return true;
}

static const AsterParkerOps mock_ops = { mock_current, mock_park, mock_unpark };

void mock_parker_install(void) {
    aster_parker_register(&mock_ops);
}

void mock_parker_set_task(bool on) {
    g_fake_task = on ? 1 : 0;
}

bool mock_parker_in_task(void) {
    return aster_in_task();
}

int64_t mock_parker_parks(void) {
    return atomic_load(&g_parks);
}

int64_t mock_parker_unparks(void) {
    return atomic_load(&g_unparks);
}

bool mock_cstr_empty_ok(void) {
    AsterStr none = aster_str_lit(NULL, 0);
    const char* z = aster_cstr(none);
    return z && z[0] == '\0';
}
`,
		"mockparker/mock.h": `
#include <stdbool.h>
#include <stdint.h>
void mock_parker_install(void);
void mock_parker_set_task(bool on);
bool mock_parker_in_task(void);
int64_t mock_parker_parks(void);
int64_t mock_parker_unparks(void);
bool mock_cstr_empty_ok(void);
`,
		"mockparker/mockparker.aster": `
extern "C" fn mock_parker_install()
extern "C" fn mock_parker_set_task(on: bool)
extern "C" fn mock_parker_in_task() -> bool
extern "C" fn mock_parker_parks() -> i64
extern "C" fn mock_parker_unparks() -> i64
extern "C" fn mock_cstr_empty_ok() -> bool

pub fn install() { unsafe { mock_parker_install() } }
pub fn set_task(on: bool) { unsafe { mock_parker_set_task(on) } }
pub fn in_task() -> bool { unsafe { return mock_parker_in_task() } }
pub fn parks() -> i64 { unsafe { return mock_parker_parks() } }
pub fn unparks() -> i64 { unsafe { return mock_parker_unparks() } }
pub fn cstr_empty_ok() -> bool { unsafe { return mock_cstr_empty_ok() } }
`,
		"app/main.aster": `
import "mockparker"
import "std/io"
import "std/sync"
import "std/thread"
import "std/time"

fn main() -> i32 {
    mockparker.install()
    mockparker.set_task(true)
    if !mockparker.in_task() {
        io.println("FAIL: not in task")
        return 1
    }
    let rx = sync.Receiver<i32>.new(1)
    let tx = rx.sender()
    let t = thread.spawn([sink tx] || {
        time.sleep(time.Duration.from_millis(30))
        let _ = tx.send(42)
        return 0
    })
    let v = rx.recv().unwrap()
    let _ = t.join()
    mockparker.set_task(false)
    if v != 42 || mockparker.parks() < 1 || mockparker.unparks() < 1 || !mockparker.cstr_empty_ok() {
        io.println("FAIL: hook or cstr empty check failed")
        return 1
    }
    io.println("parker hook ok")
    return 0
}
`,
	})

	for _, san := range append([]string{""}, sanitizerModes()...) {
		bopts := testBuildOpts(t, san)
		bopts.Output = filepath.Join(tmp, "app_"+san)
		rep, err := driver.BuildProject(tmp, "app", bopts)
		if err != nil {
			t.Fatalf("sanitizer %q: BuildProject failed: %v", san, err)
		}
		out, err := exec.Command(rep.OutputBin).CombinedOutput()
		if err != nil {
			t.Fatalf("sanitizer %q: run failed: %v\n%s", san, err, out)
		}
		if strings.TrimSpace(string(out)) != "parker hook ok" {
			t.Fatalf("sanitizer %q: got %q, want %q", san, string(out), "parker hook ok")
		}
	}
}
