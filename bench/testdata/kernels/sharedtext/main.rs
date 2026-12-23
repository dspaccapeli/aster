use std::sync::Arc;
use std::thread;

struct Row {
    name: Arc<str>,
    n: i64,
}

fn work(s: Arc<str>) -> i64 {
    let mut row = Row { name: s.clone(), n: 0 };
    for _ in 0..2_000_000 {
        row = Row { name: s.clone(), n: row.n + 1 };
    }
    row.n + row.name.len() as i64
}

fn main() {
    let text: Arc<str> = format!("text made at run time {}", 12345).into();
    let threads: Vec<_> = (0..4)
        .map(|_| {
            let mine = text.clone();
            thread::spawn(move || work(mine))
        })
        .collect();
    let total: i64 = threads.into_iter().map(|t| t.join().unwrap()).sum();
    println!("{}", total);
}
