use std::collections::HashMap;
use std::fmt::Write;

fn main() {
    let mut counts: HashMap<String, i64> = HashMap::new();
    let mut x: i64 = 12345;
    for _ in 0..2_000_000 {
        x = (x * 1103515245 + 12345) % 2147483648;
        let mut b = String::new();
        b.push('w');
        write!(b, "{}", x % 100000).unwrap();
        *counts.entry(b).or_insert(0) += 1;
    }
    let most = counts.values().copied().max().unwrap_or(0);
    println!("{}", counts.len());
    println!("{}", most);
}
