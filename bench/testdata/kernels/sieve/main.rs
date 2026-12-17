fn main() {
    let n: usize = 50_000_000;
    let mut composite: Vec<bool> = Vec::with_capacity(n + 1);
    for _ in 0..=n {
        composite.push(false);
    }
    let mut count: i64 = 0;
    let mut i = 2;
    while i <= n {
        if !composite[i] {
            count += 1;
            let mut j = i * i;
            while j <= n {
                composite[j] = true;
                j += i;
            }
        }
        i += 1;
    }
    println!("{}", count);
}
