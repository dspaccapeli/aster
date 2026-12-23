use std::cmp::Ordering;

#[derive(Clone, Copy, PartialEq, Eq)]
struct Item {
    key: i64,
    id: i64,
}

impl Ord for Item {
    fn cmp(&self, other: &Self) -> Ordering {
        self.key.cmp(&other.key)
    }
}

impl PartialOrd for Item {
    fn partial_cmp(&self, other: &Self) -> Option<Ordering> {
        Some(self.cmp(other))
    }
}

fn quick<T: Ord>(v: &mut Vec<T>, lo: usize, hi: usize) {
    if hi - lo < 2 {
        return;
    }
    v.swap(lo, lo + (hi - lo) / 2);
    let mut at = lo;
    for i in lo + 1..hi {
        if v[i] < v[lo] {
            at += 1;
            v.swap(at, i);
        }
    }
    v.swap(lo, at);
    quick(v, lo, at);
    quick(v, at + 1, hi);
}

fn main() {
    let n: usize = 1_000_000;
    let mut longs: Vec<i64> = Vec::new();
    let mut ints: Vec<i32> = Vec::new();
    let mut items: Vec<Item> = Vec::new();
    let mut x: i64 = 12345;
    for i in 0..n {
        x = (x * 1103515245 + 12345) % 2147483648;
        longs.push(x);
        ints.push(x as i32);
        items.push(Item { key: x, id: i as i64 });
    }
    quick(&mut longs, 0, n);
    quick(&mut ints, 0, n);
    quick(&mut items, 0, n);
    let mut total: i64 = 0;
    for i in 0..n {
        total = (total * 31 + longs[i] + ints[i] as i64 + items[i].key) % 1_000_000_007;
    }
    println!("{}", total);
}
