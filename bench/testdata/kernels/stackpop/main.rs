fn main() {
    let mut total: i64 = 0;
    for round in 0..10i64 {
        let mut v: Vec<i64> = Vec::new();
        for i in 0..5_000_000i64 {
            v.push(i * 3 + round);
        }
        for &x in &v {
            total = (total + x) % 1_000_000_007;
        }
        while let Some(x) = v.pop() {
            total = (total * 7 + x) % 1_000_000_007;
        }
    }
    println!("{}", total);
}
