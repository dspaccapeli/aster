# Slice 17: Fork-join (concurrency, option A, part 2)

**Status: done.** Second step of D12 ([concurrency-options.md](../concurrency-options.md)), after
[slice 16](16-sync.md): running work in parallel over data the caller already has, without copying it or wrapping it
in a `Mutex`.

## What a program writes

```
fn scale(inout s: Slice<f64>, k: f64) {
    if s.len() <= 4096 {
        for i in 0..s.len() { s[i] *= k }
        return
    }
    core.split_at(inout s, s.len() / 2, |lo, hi| {
        thread.join(|| scale(inout lo, k), || scale(inout hi, k))
    })
}
scale(inout v.as_slice(), 2.0)
```

## Pieces

1. **`thread.join(f: scoped fn(), g: scoped fn())`.** It runs `f` on the calling thread and `g` on a new one, and
   returns when both are done. Since neither outlives the call, plain scoped closures are enough: they borrow the
   caller's variables (D4, D10), and results come back through captured variables. While as many join threads run as
   there are CPUs, `g` runs on the calling thread after `f`, so a recursive divide-and-conquer never starts more threads
   than can run. Calling a closure from C needed one rule change: an `extern "C"` function may take a `scoped fn`
   (calling one is unsafe anyway, and the C side must not keep it).
2. **Writable halves of one slice.**
   - `inout v.as_slice()` and `v.as_slice()[i] = x` are now allowed when `v` is mutable, and borrow `v` as `inout` for
     the call. This is the rule `borrow [i]` already had (P5); before, a `Vec`'s elements could not be changed through a
     slice at all.
   - `s.as_ptr()` (unsafe) gives a slice's pointer, and `inout p.as_slice(n)` passes a pointer's view to a call.
   - With those, `core.split_at(inout s, mid, f)` is ten lines of ordinary Aster: it calls `f` with `s[0..mid]` and
     `s[mid..]` as two `inout` slices.
3. **Two closures in one call** may not both use a variable that either one changes. This was already enforced
   (slice 08: each capture counts as an argument for exclusivity), so it needed tests, not code. It is the whole data
   race argument: reads may be shared, writes are exclusive. The one obligation left is on library code: a type whose
   read-only methods change memory through `Ptr` must make that thread-safe, as `std/sync`'s types do (SPEC §10.2).

## As built

- Fixed on the way: a closure given `inout` slices by generic code (`split_at`'s `f`) copied them instead of pointing
  at them, and an `inout` view passed to a generic function took the address of a temporary C value.
- Measured: a quicksort of 2,000,000 `i64` with `join` takes 0.40 s of wall time on 8 CPUs, against 0.49 s sequential.
  That includes building the input and the sequential top-level partition, so the sorting itself gains more; a
  benchmark of its own is a follow-up.
- No work-stealing pool: every `join` below the CPU limit creates an OS thread (about 10–20 µs), so a cutoff such as
  4096 elements matters. Option B's tasks make a pool cheap later.
- No `thread.each(xs, f)` yet: `split_at` plus `join` covers it, and a parallel loop can be a library function later.
