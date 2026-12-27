package tests

import "testing"

// threadHandleProgram joins some threads and drops the handles of others: a dropped handle detaches its thread, which
// runs to the end on its own, and nothing leaks either way (the sanitizers check).
const threadHandleProgram = `
import "std/io"
import "std/sync"
import "std/thread"
import "std/time"

fn main() -> i32 {
    var total = 0
    for i in 0..100 {
        let h = thread.spawn([sink i] || { return i })
        total += h.join()
    }
    io.println(total)
    // Handles dropped without join: the threads run to the end on their own.
    let done = sync.Atomic.new(0)
    for i in 0..100 {
        let d = done.clone()
        thread.spawn([sink d] || {
            d.add(1)
            return 0
        })
    }
    while done.load() < 100 { time.sleep(time.Duration.from_millis(1)) }
    io.println(done.load())
    return 0
}
`

const threadHandleWant = "4950\n100\n"

func TestThreadHandles(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": threadHandleProgram}), "app")
	if code != 0 || out != threadHandleWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, threadHandleWant)
	}
}

func TestThreadHandlesUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, threadHandleProgram, san))
		if code != 0 || out != threadHandleWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
