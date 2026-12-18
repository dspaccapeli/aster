package tests

import (
	"strings"
	"testing"
)

const timeProgram = `
import "std/core"
import "std/io"
import "std/time"

fn fmt_dur(d: time.Duration) -> str {
    var b = core.Builder.new()
    b.push(d)
    return b.to_str()
}

fn main() -> i32 {
    // Duration constructors and accessors
    let z = time.Duration.zero()
    if !z.is_zero() || z.as_nanos() != 0 { return 1 }
    let d1 = time.Duration.from_millis(1250)
    if d1.as_secs() != 1 || d1.as_millis() != 1250 || d1.as_micros() != 1250000 || d1.as_nanos() != 1250000000 { return 2 }
    if d1.subsec_millis() != 250 || d1.subsec_nanos() != 250000000 { return 3 }
    if d1.as_secs_f64() != 1.25 { return 4 }

    // Overflow saturation in constructors
    let huge = time.Duration.from_secs(0xFFFFFFFFFFFFFFFF)
    if huge.as_nanos() != 0xFFFFFFFFFFFFFFFF { return 5 }
    if time.Duration.from_millis(0xFFFFFFFFFFFFFFFF).as_nanos() != 0xFFFFFFFFFFFFFFFF { return 6 }
    if time.Duration.from_micros(0xFFFFFFFFFFFFFFFF).as_nanos() != 0xFFFFFFFFFFFFFFFF { return 7 }

    // from_secs_f64
    match time.Duration.from_secs_f64(0.5) {
        Option.Some(d) => { if d.as_millis() != 500 { return 8 } }
        Option.None => { return 9 }
    }
    match time.Duration.from_secs_f64(-0.1) {
        Option.Some(d) => { return 10 }
        Option.None => {}
    }
    let zero_f: f64 = 0.0
    let nan_f = zero_f / zero_f
    let inf_f = 1.0 / zero_f
    match time.Duration.from_secs_f64(nan_f) {
        Option.Some(d) => { return 11 }
        Option.None => {}
    }
    match time.Duration.from_secs_f64(inf_f) {
        Option.Some(d) => { return 12 }
        Option.None => {}
    }
    match time.Duration.from_secs_f64(1.0e20) {
        Option.Some(d) => { return 13 }
        Option.None => {}
    }

    // Checked & saturating arithmetic
    let a = time.Duration.from_millis(200)
    let b = time.Duration.from_millis(350)
    match a.checked_add(b) {
        Option.Some(s) => { if s.as_millis() != 550 { return 14 } }
        Option.None => { return 15 }
    }
    match a.checked_sub(b) {
        Option.Some(s) => { return 16 }
        Option.None => {}
    }
    if a.saturating_sub(b).as_nanos() != 0 { return 17 }
    match huge.checked_add(time.Duration.from_nanos(1)) {
        Option.Some(s) => { return 18 }
        Option.None => {}
    }
    if huge.saturating_add(time.Duration.from_nanos(1)).as_nanos() != 0xFFFFFFFFFFFFFFFF { return 19 }

    // Ord & Display
    if a.cmp(b) >= 0 || b.cmp(a) <= 0 || a.cmp(a) != 0 { return 20 }
    if fmt_dur(z) != "0ns" { return 21 }
    if fmt_dur(time.Duration.from_nanos(500)) != "500ns" { return 22 }
    if fmt_dur(time.Duration.from_nanos(1500)) != "1.5us" { return 23 }
    if fmt_dur(time.Duration.from_micros(42)) != "42us" { return 24 }
    if fmt_dur(time.Duration.from_millis(150)) != "150ms" { return 25 }
    if fmt_dur(d1) != "1.25s" { return 26 }
    if fmt_dur(time.Duration.from_secs(2)) != "2s" { return 27 }
    if fmt_dur(time.Duration.from_nanos(1000000001)) != "1.000000001s" { return 28 }

    // Instant & sleep
    let t0 = time.now()
    time.sleep(time.Duration.from_millis(15))
    let t1 = time.Instant.now()
    if t1.cmp(t0) < 0 { return 29 }
    let elapsed = t1.duration_since(t0)
    if elapsed.as_millis() < 10 { return 30 }
    if t0.elapsed().as_millis() < 10 { return 31 }
    if t0.duration_since(t1).as_nanos() != 0 { return 32 }
    match t0.checked_duration_since(t1) {
        Option.Some(d) => { if !d.is_zero() { return 33 } }
        Option.None => {}
    }
    match t0.checked_add(time.Duration.from_secs(5)) {
        Option.Some(t2) => {
            match t2.checked_sub(time.Duration.from_secs(5)) {
                Option.Some(t3) => { if !t3.eq(t0) { return 34 } }
                Option.None => { return 35 }
            }
        }
        Option.None => { return 36 }
    }

    // SystemTime
    let st = time.system_now()
    if st.unix_secs() < 1700000000 { return 37 }
    if st.subsec_nanos() >= 1000000000 { return 38 }
    if st.unix_millis() < 1700000000000 { return 39 }

    // Negative Unix millis normalization
    let neg = time.SystemTime.from_unix_millis(-1500)
    if neg.unix_secs() != -2 || neg.subsec_nanos() != 500000000 { return 40 }
    if neg.unix_millis() != -1500 { return 41 }

    // SystemTime arithmetic & duration_since with nanosecond borrow
    let s1 = time.SystemTime.from_unix_millis(1000800)
    let s2 = time.SystemTime.from_unix_millis(1001200)
    match s2.duration_since(s1) {
        Option.Some(d) => { if d.as_millis() != 400 { return 42 } }
        Option.None => { return 43 }
    }
    match s1.duration_since(s2) {
        Option.Some(d) => { return 44 }
        Option.None => {}
    }
    match s1.checked_add(time.Duration.from_millis(400)) {
        Option.Some(s3) => { if !s3.eq(s2) { return 45 } }
        Option.None => { return 46 }
    }
    match s2.checked_sub(time.Duration.from_millis(400)) {
        Option.Some(s4) => { if !s4.eq(s1) { return 47 } }
        Option.None => { return 48 }
    }
    // Overflow & underflow boundaries on SystemTime
    let st_max = time.SystemTime.from_unix_secs(9223372036854775807)
    match st_max.checked_add(time.Duration.from_secs(1)) {
        Option.Some(x) => { return 49 }
        Option.None => {}
    }
    let st_min = time.SystemTime.from_unix_secs(-9223372036854775807 - 1)
    match st_min.checked_sub(time.Duration.from_secs(1)) {
        Option.Some(x) => { return 50 }
        Option.None => {}
    }

    io.println("time ok")
    return 0
}
`

func TestStdTime(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, timeProgram, san))
			if code != 0 || !strings.Contains(out, "time ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

const timeTaskSleepProgram = `
import "std/io"
import "@aster/task"
import "std/time"
import "std/vec"

fn main() -> i32 {
    let start = time.now()
    var handles = vec.Vec<task.Task<i32>>.new()
    for i in 0..40 {
        handles.push(task.spawn([i] || {
            time.sleep(time.Duration.from_millis(25))
            return i
        }))
    }
    var sum = 0
    while handles.len() > 0 {
        match handles.pop() {
            Option.Some(h) => { sum += h.join() }
            Option.None => {}
        }
    }
    if sum != 780 { return 1 }
    if start.elapsed().as_millis() < 20 { return 2 }
    io.println("task sleep ok")
    return 0
}
`

func TestStdTimeSleepParksTasks(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, timeTaskSleepProgram, san))
			if code != 0 || !strings.Contains(out, "task sleep ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}
