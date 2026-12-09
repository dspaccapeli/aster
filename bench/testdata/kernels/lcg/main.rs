fn run(iters: u64) -> u64 {
    let (mut x, mut sum) = (1u64, 0u64);
    for _ in 0..iters {
        x = (x.wrapping_mul(1103515245).wrapping_add(12345)) % 2147483648;
        sum = sum.wrapping_add(x % 1000);
    }
    sum
}
fn main() { println!("{}", run(400000000)); }
