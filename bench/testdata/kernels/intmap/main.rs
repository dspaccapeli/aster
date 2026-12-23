use std::collections::HashMap;

fn main() {
    let mut m: HashMap<i64, i64> = HashMap::new();
    let mut x: i64 = 12345;
    for _ in 0..3_000_000 {
        x = (x * 1103515245 + 12345) % 2147483648;
        *m.entry(x % 1_000_003).or_insert(0) += 1;
    }
    let mut hits: i64 = 0;
    for _ in 0..3_000_000 {
        x = (x * 1103515245 + 12345) % 2147483648;
        if m.contains_key(&(x % 2_000_003)) {
            hits += 1;
        }
    }
    println!("{}\n{}", m.len(), hits);
}
