#[allow(dead_code)]
enum E {
    Bad(i64),
}

fn step(x: i64) -> Result<i64, E> {
    if x % 1000003 == 0 {
        return Err(E::Bad(x));
    }
    Ok(x % 1000)
}

fn main() {
    let v: Vec<i64> = (0..1000).map(|i| i * 7).collect();
    let (mut s, mut x) = (0i64, 1i64);
    for _ in 0..30_000_000 {
        x = (x * 1103515245 + 12345) % 2147483648;
        s += step(x).unwrap_or(-1);
        s += v.get((x % 1200) as usize).copied().unwrap_or(0);
    }
    println!("{}", s);
}
