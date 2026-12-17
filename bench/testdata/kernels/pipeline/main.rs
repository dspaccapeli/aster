// std's channels have one receiver, so the workers share it through a mutex, the usual std-only way.
use std::sync::mpsc::sync_channel;
use std::sync::{Arc, Mutex};
use std::thread;

fn main() {
    let (job_tx, job_rx) = sync_channel::<i64>(256);
    let (res_tx, res_rx) = sync_channel::<i64>(256);
    let job_rx = Arc::new(Mutex::new(job_rx));
    let mut workers = Vec::new();
    for _ in 0..4 {
        let rx = Arc::clone(&job_rx);
        let tx = res_tx.clone();
        workers.push(thread::spawn(move || loop {
            let job = rx.lock().unwrap().recv();
            match job {
                Ok(n) => tx.send((n * n) % 1000003).unwrap(),
                Err(_) => break,
            }
        }));
    }
    drop(res_tx);
    let producer = thread::spawn(move || {
        for i in 0..2_000_000 {
            job_tx.send(i as i64).unwrap();
        }
    });
    let (mut total, mut count) = (0i64, 0i64);
    for r in res_rx {
        total += r;
        count += 1;
    }
    producer.join().unwrap();
    for w in workers {
        w.join().unwrap();
    }
    println!("{}", count);
    println!("{}", total);
}
