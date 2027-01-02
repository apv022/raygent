// Modified for Raygent. See third_party/phonon/README.md.
//! A persistent worker pool for fan-out inside a single operator.
//!
//! Batch-1 decode is a long sequence of individually tiny kernels: a 12-layer backbone issues
//! roughly fifty quantized matmuls per token, each a few tens of microseconds. Handing each one
//! to `rayon::join`-style work stealing means paying a fork/join per kernel -- measured on an M5
//! at about 10 us with 3 workers and 34 us with 8, against kernels that take 25-70 us. That is
//! why adding threads past three makes decode *slower*: the dispatch grows faster than the work
//! shrinks.
//!
//! ggml avoids it by never dispatching per operator. `ggml_graph_compute_kickoff` wakes the pool
//! once for a whole graph and the workers then walk the node list together, meeting at
//! `ggml_barrier` between nodes -- two atomics and a `yield` spin, comfortably under a
//! microsecond. xn is eager and has no graph to hand a pool, so this module takes the other half
//! of the idea: the workers are permanent and park only when the stream goes quiet, so a
//! dispatch is a sequence-number bump plus a spin, not a task submission.
//!
//! [`dispatch`] is deliberately shaped like the `ith`/`nth` split the kernels already use, so
//! call sites change by one line.

use std::sync::atomic::{AtomicBool, AtomicU64, AtomicUsize, Ordering};
use std::sync::{Condvar, Mutex, OnceLock};

// Upstream default. Keep the same scheduling on all four release targets.
const DEFAULT_SPIN_BUDGET: u32 = 5_000;

type Job = dyn Fn(usize, usize) + Sync;

struct Shared {
    /// Bumped once per published job; workers compare it against what they last ran.
    seq: AtomicU64,
    /// Borrowed for exactly as long as `seq` designates an unfinished job. The publisher blocks
    /// until every participating worker has incremented `done`, which is the last thing they do
    /// after their final read, so the reference cannot outlive the caller's frame.
    job: std::cell::UnsafeCell<Option<*const Job>>,
    /// Workers (excluding the publisher) that have finished the current job.
    ///
    /// *Every* worker acknowledges *every* job, even one whose share is empty. That is what
    /// makes reading `job` safe: a worker latches `seq`, then reads the slot, and the publisher
    /// cannot have moved on in between because it is still waiting for this worker's
    /// acknowledgement. Letting some workers skip the count reintroduces that window, and a
    /// lagging worker then runs the *next* job twice and double-counts it.
    done: AtomicUsize,
    /// Set if any worker panicked; the publisher re-raises so a panic is not silently swallowed.
    panicked: AtomicBool,
    quit: AtomicBool,
    /// Park slot for workers whose spin budget ran out.
    lock: Mutex<()>,
    wake: Condvar,
}

// SAFETY: `job` is only read by workers between a `seq` bump (Release) and their `done` bump,
// and only written by the publisher while no worker is inside that window.
unsafe impl Sync for Shared {}
unsafe impl Send for Shared {}

struct Pool {
    shared: &'static Shared,
    /// Total participants including the publisher, i.e. `workers.len() + 1`.
    size: usize,
    /// There is one job slot, so one publisher at a time. Claimed for the whole dispatch.
    ///
    /// Contention means a second thread is already driving the pool -- another stream in the
    /// same process, say. Waiting would be pointless: the cores are busy either way. So a
    /// contended dispatch runs serially on its own thread instead of queueing.
    ///
    /// A plain flag rather than a `Mutex`, because a panic escaping a dispatch would poison a
    /// mutex and silently demote every later dispatch to single-threaded. There is no data
    /// under this lock to be left inconsistent, so poisoning has nothing to protect.
    publish: AtomicBool,
}

thread_local! {
    /// Set while this thread is running a pool job. Nested dispatches run serially rather than
    /// deadlocking against a pool that is already fully occupied.
    static IN_JOB: std::cell::Cell<bool> = const { std::cell::Cell::new(false) };
}

static POOL: OnceLock<Pool> = OnceLock::new();

fn new_shared() -> &'static Shared {
    Box::leak(Box::new(Shared {
        seq: AtomicU64::new(0),
        job: std::cell::UnsafeCell::new(None),
        done: AtomicUsize::new(0),
        panicked: AtomicBool::new(false),
        quit: AtomicBool::new(false),
        lock: Mutex::new(()),
        wake: Condvar::new(),
    }))
}

// This is a native-only process with one inference stream. Use xn's
// existing pool and the same two compute threads as the audition. The
// single-thread case is also covered in an isolated test run per target.
fn pool() -> &'static Pool {
    POOL.get_or_init(|| {
        let shared = new_shared();
        #[cfg(test)]
        let serial = std::env::var("XN_TEST_THREADS").as_deref() == Ok("1");
        #[cfg(not(test))]
        let serial = false;
        let parallel = !serial
            && std::thread::Builder::new()
                .name("xn-worker-1".into())
                .spawn(move || worker(shared, 1, 2, DEFAULT_SPIN_BUDGET))
                .is_ok();
        Pool {
            shared,
            size: if parallel { 2 } else { 1 },
            publish: AtomicBool::new(false),
        }
    })
}

/// `nth` is fixed for the lifetime of the pool, so a worker never has to read it.
fn worker(shared: &'static Shared, ith: usize, nth: usize, budget: u32) {
    let mut last = 0u64;
    loop {
        // Spin first: between two operators of the same layer the next job usually lands within
        // a few microseconds, and catching it here is what keeps dispatch cheap.
        let mut seq = shared.seq.load(Ordering::Acquire);
        let mut spins = 0u32;
        while seq == last && !shared.quit.load(Ordering::Relaxed) {
            if spins < budget {
                spins += 1;
                std::hint::spin_loop();
            } else {
                // The stream has gone quiet; give the core back.
                let guard = shared.lock.lock().unwrap_or_else(|e| e.into_inner());
                if shared.seq.load(Ordering::Acquire) == last
                    && !shared.quit.load(Ordering::Relaxed)
                {
                    let _unused = shared.wake.wait(guard).unwrap_or_else(|e| e.into_inner());
                }
                spins = 0;
            }
            seq = shared.seq.load(Ordering::Acquire);
        }
        if shared.quit.load(Ordering::Relaxed) {
            return;
        }
        last = seq;

        // SAFETY: the publisher wrote `job` before the Release bump of `seq` we just acquired,
        // and cannot publish another until this worker bumps `done` below.
        let job = unsafe {
            (*shared.job.get()).expect("a latched sequence number always has a job behind it")
        };
        let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
            IN_JOB.with(|f| f.set(true));
            // SAFETY: same window as above; the publisher's frame outlives this call.
            unsafe { (*job)(ith, nth) };
        }));
        IN_JOB.with(|f| f.set(false));
        if result.is_err() {
            shared.panicked.store(true, Ordering::Relaxed);
        }
        shared.done.fetch_add(1, Ordering::Release);
    }
}

/// The threshold [`set_min_parallel_work`] holds. `0`, the default, fans out every size.
static MIN_PARALLEL_WORK: AtomicUsize = AtomicUsize::new(0);

/// The smallest operator, in multiply-adds or elements, that [`threads_for`] and
/// [`dispatch_work`] will fan out. `0`, the default, fans out every size.
///
pub fn set_min_parallel_work(work: usize) {
    MIN_PARALLEL_WORK.store(work, Ordering::Relaxed);
}

/// Threads worth putting on an operator of `work` multiply-adds (or elements).
///
/// [`size`] once `work` reaches [`set_min_parallel_work`]'s threshold, which by default is
/// every operator; `1` below it, since a fan-out that costs more than the operator is a loss.
pub(crate) fn threads_for(work: usize) -> usize {
    if work < MIN_PARALLEL_WORK.load(Ordering::Relaxed) {
        return 1;
    }
    size()
}

/// Holds the right to drive the pool, releasing it even if the dispatch unwinds.
struct PublishGuard(&'static Pool);

impl PublishGuard {
    fn claim(pool: &'static Pool) -> Option<Self> {
        // `then_some` would be wrong here: it builds its argument eagerly, so a *failed* claim
        // would still construct a guard, and dropping it would release the token whichever
        // other thread is currently holding -- two publishers, one job slot.
        if pool
            .publish
            .compare_exchange(false, true, Ordering::Acquire, Ordering::Relaxed)
            .is_ok()
        {
            Some(Self(pool))
        } else {
            None
        }
    }
}

impl Drop for PublishGuard {
    fn drop(&mut self) {
        self.0.publish.store(false, Ordering::Release);
    }
}

/// Threads available to put on one operator, including the calling thread.
pub fn size() -> usize {
    pool().size
}

/// [`dispatch`] for an operator whose size the caller knows, in multiply-adds or elements.
///
/// Runs it on [`threads_for`] threads, so with no threshold set this is [`dispatch`].
pub fn dispatch_work<F: Fn(usize, usize) + Sync>(work: usize, f: F) {
    let nth = threads_for(work);
    if nth <= 1 {
        f(0, 1);
        return;
    }
    dispatch(f);
}

/// Run `f(ith, nth)` on every participant and return once all of them have finished.
///
/// `nth` is always [`size`]; the caller is participant 0 and runs its share inline. Splitting
/// the work is the callee's job, and a share that comes out empty is free -- that is cheaper
/// than varying the participant count, which would let a lagging worker read a job that has
/// already been replaced.
///
/// `f` must give each `ith` a disjoint slice of the output: the pool provides the barrier, not
/// mutual exclusion.
pub fn dispatch<F: Fn(usize, usize) + Sync>(f: F) {
    let pool = pool();
    // A job that dispatches again would wait on workers already inside this job.
    if IN_JOB.with(|f| f.get()) {
        f(0, 1);
        return;
    }
    let nth = pool.size;
    if nth <= 1 {
        f(0, 1);
        return;
    }
    let Some(_publish) = PublishGuard::claim(pool) else {
        // Another thread owns the pool; see the field's documentation.
        f(0, 1);
        return;
    };
    let shared = pool.shared;

    let borrowed: &(dyn Fn(usize, usize) + Sync + '_) = &f;
    // Erase the lifetime. Sound because this frame does not return until every worker has
    // bumped `done`, which happens strictly after its last use of the reference.
    let job: *const Job = unsafe {
        std::mem::transmute::<*const (dyn Fn(usize, usize) + Sync + '_), *const Job>(borrowed)
    };

    // SAFETY: no worker can be reading `job` here -- the previous dispatch did not return until
    // every worker had acknowledged it, and this one is not published yet.
    unsafe { *shared.job.get() = Some(job) };
    shared.done.store(0, Ordering::Relaxed);
    shared.panicked.store(false, Ordering::Relaxed);
    // Release: everything above is visible to any worker that observes the new sequence number.
    shared.seq.fetch_add(1, Ordering::Release);
    // Only costs anything if a worker actually parked.
    {
        let _guard = shared.lock.lock().unwrap_or_else(|e| e.into_inner());
        shared.wake.notify_all();
    }

    let own = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| f(0, nth)));

    let want = nth - 1;
    let mut spins = 0u32;
    while shared.done.load(Ordering::Acquire) < want {
        if spins < DEFAULT_SPIN_BUDGET {
            spins += 1;
            std::hint::spin_loop();
        } else {
            std::thread::yield_now();
        }
    }
    // Clear before returning so a stale pointer is never observable.
    // SAFETY: every worker has acknowledged; nobody is reading `job`.
    unsafe { *shared.job.get() = None };

    if let Err(payload) = own {
        std::panic::resume_unwind(payload);
    }
    if shared.panicked.load(Ordering::Relaxed) {
        panic!("an xn worker panicked while running a parallel operator");
    }
}

/// Run `f(lo, hi)` over `n` items in pieces of `unit`, on the pool when an operator of
/// `work` is worth splitting and on the calling thread otherwise.
///
/// The piece is the caller's unit of disjointness -- output channels, column blocks -- so it
/// says how to cut the work and this decides whether to.
pub fn par_units_by<F: Fn(usize, usize) + Sync>(work: usize, n: usize, unit: usize, f: F) {
    let units = n.div_ceil(unit.max(1));
    if threads_for(work).min(units) <= 1 {
        f(0, n);
        return;
    }
    par_units(units, |u| f(u * unit, ((u + 1) * unit).min(n)));
}

/// Run `f(i)` for every `i` in `0..n`, handing indices out on demand.
///
/// The counterpart to [`dispatch`], which splits statically. A static split is only right when
/// every participant runs at the same speed, and on a hybrid CPU it never does: an efficiency
/// core takes several times longer over an equal share, and the barrier waits for it. That
/// shows up as a long tail rather than a slow mean -- p95 and max frame times blow out while
/// p50 barely moves. Pulling from a shared counter lets the fast cores absorb the difference,
/// which is what ggml's `current_chunk` does for its own matmuls.
///
/// Indices are handed out in small consecutive runs so the atomic is touched a handful of
/// times per worker rather than once per index, while still leaving enough runs to balance.
pub fn par_units<F: Fn(usize) + Sync>(n: usize, f: F) {
    if n == 0 {
        return;
    }
    let nth = size();
    if n == 1 || nth == 1 {
        (0..n).for_each(&f);
        return;
    }
    // Enough runs to rebalance (a straggler costs at most one run), few enough that the
    // counter is not the bottleneck.
    let runs = (nth * 8).min(n);
    let batch = n.div_ceil(runs);
    let next = AtomicUsize::new(0);
    dispatch(|_, _| {
        loop {
            let start = next.fetch_add(batch, Ordering::Relaxed);
            if start >= n {
                break;
            }
            for i in start..(start + batch).min(n) {
                f(i);
            }
        }
    });
}

/// Split `dst` into `chunk`-sized pieces and run `f(index, piece)` on all of them.
///
/// The pool replacement for `dst.par_chunks_mut(chunk).enumerate().for_each(..)`. Each worker
/// takes a contiguous run of pieces, so a worker's writes stay in one region.
pub fn par_chunks_mut<T: Send + Sync, F>(dst: &mut [T], chunk: usize, f: F)
where
    F: Fn(usize, &mut [T]) + Sync,
{
    par_chunks_mut_by(dst.len(), dst, chunk, f)
}

/// [`par_chunks_mut`] for a call whose output elements cost more than a pass over them.
///
/// `dst.len()` says how to cut the output, `work` says how much there is to do: a matmul row
/// of `n` columns `k` deep is `n * k`, not `n`. They differ only for an embedder that set
/// [`set_min_parallel_work`], which weighs the latter.
pub fn par_chunks_mut_by<T: Send + Sync, F>(work: usize, dst: &mut [T], chunk: usize, f: F)
where
    F: Fn(usize, &mut [T]) + Sync,
{
    if chunk == 0 {
        return;
    }
    let len = dst.len();
    let nchunks = len.div_ceil(chunk);
    if nchunks <= 1 || threads_for(work) == 1 {
        for (i, d) in dst.chunks_mut(chunk).enumerate() {
            f(i, d);
        }
        return;
    }
    let base = dst.as_mut_ptr() as usize;
    par_units(nchunks, |c| {
        let start = c * chunk;
        let end = ((c + 1) * chunk).min(len);
        // SAFETY: each index is handed to exactly one worker, so the pieces do not overlap,
        // and every piece lies inside the original slice.
        let piece =
            unsafe { std::slice::from_raw_parts_mut((base as *mut T).add(start), end - start) };
        f(c, piece);
    });
}

/// As [`par_chunks_mut`], but walking a read-only slice in step with the output.
///
/// The pool replacement for `src.par_chunks(chunk).zip(dst.par_chunks_mut(chunk)).for_each(..)`.
/// `src` is chunked by `src_chunk`, which lets the two sides have different row widths.
pub fn par_chunks_zip<T: Send + Sync, U: Sync, F>(
    dst: &mut [T],
    chunk: usize,
    src: &[U],
    src_chunk: usize,
    f: F,
) where
    F: Fn(usize, &mut [T], &[U]) + Sync,
{
    if chunk == 0 {
        return;
    }
    let len = dst.len();
    let src_len = src.len();
    let nchunks = len.div_ceil(chunk);
    if nchunks <= 1 || threads_for(len) == 1 {
        for (i, d) in dst.chunks_mut(chunk).enumerate() {
            let s = (i * src_chunk).min(src_len);
            let e = ((i + 1) * src_chunk).min(src_len);
            f(i, d, &src[s..e]);
        }
        return;
    }
    let base = dst.as_mut_ptr() as usize;
    let sbase = src.as_ptr() as usize;
    par_units(nchunks, |c| {
        let start = c * chunk;
        let end = ((c + 1) * chunk).min(len);
        let sstart = (c * src_chunk).min(src_len);
        let send = ((c + 1) * src_chunk).min(src_len);
        // SAFETY: output pieces go to exactly one worker each and lie inside `dst`; the input
        // pieces lie inside `src` and are only read.
        let (piece, spiece) = unsafe {
            (
                std::slice::from_raw_parts_mut((base as *mut T).add(start), end - start),
                std::slice::from_raw_parts((sbase as *const U).add(sstart), send - sstart),
            )
        };
        f(c, piece, spiece);
    });
}

/// Run `f(i)` for every `i` in `0..n`, split into contiguous runs across the pool.
///
/// The pool replacement for `(0..n).into_par_iter().for_each(..)`.
pub fn par_range<F: Fn(usize) + Sync>(n: usize, f: F) {
    if n <= 1 || threads_for(n) == 1 {
        (0..n).for_each(&f);
        return;
    }
    par_units(n, f);
}

#[cfg(test)]
mod tests {
    #[test]
    fn native_thread_budget() {
        let serial = std::env::var("XN_TEST_THREADS").as_deref() == Ok("1");
        assert_eq!(super::size(), if serial { 1 } else { 2 });
    }

    /// Below the threshold an operator runs on the calling thread, above it on the pool.
    #[test]
    fn work_below_the_threshold_does_not_fan_out() {
        // The threshold is process-wide, so put it back even if an assertion below fails.
        struct Restore;
        impl Drop for Restore {
            fn drop(&mut self) {
                super::set_min_parallel_work(0);
            }
        }
        let _restore = Restore;
        super::set_min_parallel_work(1 << 20);
        assert_eq!(super::threads_for(1), 1);
        assert_eq!(super::threads_for(1 << 20), super::size());
        let seen = std::sync::atomic::AtomicUsize::new(0);
        super::dispatch_work(1, |_, nth| {
            seen.store(nth, std::sync::atomic::Ordering::Relaxed);
        });
        assert_eq!(seen.load(std::sync::atomic::Ordering::Relaxed), 1);
        super::set_min_parallel_work(0);
        assert_eq!(super::threads_for(1), super::size());
    }
}
