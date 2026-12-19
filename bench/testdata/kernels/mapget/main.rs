use std::collections::HashMap;

fn main() {
    let mut m: HashMap<i64, i64> = HashMap::new();
    for k in 0..1_000_000i64 {
        m.insert(k * 7, k);
    }
    let (mut s, mut x) = (0i64, 1i64);
    for _ in 0..20_000_000 {
        x = (x * 1103515245 + 12345) % 2147483648;
        let q = (x % 2_000_000) * 7 / 2 * 2;
        if let Some(v) = m.get(&q) {
            s += v;
        }
    }
    println!("{}", s);
}
