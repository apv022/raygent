// Modified for Raygent. See third_party/phonon/README.md.
// Only the Q8_0 kernels are used. Every entry point is guarded by
// runtime AVX2, FMA and F16C detection in k_quants.
use super::k_quants::{BlockQ8_0, QK8_0};
use crate::Result;
use core::arch::x86_64::*;
use half::f16;

pub(super) fn available() -> bool {
    is_x86_feature_detected!("avx2")
        && is_x86_feature_detected!("fma")
        && is_x86_feature_detected!("f16c")
}

#[inline(always)]
pub(crate) unsafe fn sum_i16_pairs_float(x: __m256i) -> __m256 {
    unsafe {
        let ones = _mm256_set1_epi16(1);
        let summed_pairs = _mm256_madd_epi16(ones, x);
        _mm256_cvtepi32_ps(summed_pairs)
    }
}

#[inline(always)]
pub(crate) unsafe fn mul_sum_us8_pairs_float(ax: __m256i, sy: __m256i) -> __m256 {
    unsafe {
        let dot = _mm256_maddubs_epi16(ax, sy);
        sum_i16_pairs_float(dot)
    }
}

#[inline(always)]
pub(crate) unsafe fn hsum_float_8(x: __m256) -> f32 {
    unsafe {
        let res = _mm256_extractf128_ps(x, 1);
        let res = _mm_add_ps(res, _mm256_castps256_ps128(x));
        let res = _mm_add_ps(res, _mm_movehl_ps(res, res));
        let res = _mm_add_ss(res, _mm_movehdup_ps(res));
        _mm_cvtss_f32(res)
    }
}

#[inline(always)]
pub(crate) unsafe fn mul_sum_i8_pairs_float(x: __m256i, y: __m256i) -> __m256 {
    unsafe {
        let ax = _mm256_sign_epi8(x, x);
        let sy = _mm256_sign_epi8(y, x);
        mul_sum_us8_pairs_float(ax, sy)
    }
}

#[target_feature(enable = "avx2,fma,f16c")]
pub(super) unsafe fn vec_dot_q8_0_q8_0(
    n: usize,
    xs: &[BlockQ8_0],
    ys: &[BlockQ8_0],
) -> Result<f32> {
    let qk = QK8_0;
    if !n.is_multiple_of(QK8_0) {
        crate::bail!("vec_dot_q8_0_q8_0: {n} is not divisible by {qk}")
    }
    unsafe {
        let mut acc = _mm256_setzero_ps();
        for (x, y) in xs.iter().zip(ys.iter()) {
            let d = _mm256_set1_ps(f16::to_f32(x.d) * f16::to_f32(y.d));
            let bx = _mm256_loadu_si256(x.qs.as_ptr() as *const __m256i);
            let by = _mm256_loadu_si256(y.qs.as_ptr() as *const __m256i);
            let q = mul_sum_i8_pairs_float(bx, by);
            acc = _mm256_fmadd_ps(d, q, acc);
        }
        Ok(hsum_float_8(acc))
    }
}

/// Raw-pointer entry point for `sgemm_q8_0_q8_0` used by the parallel
/// `BlockQ8_0::matmul` override. The caller is responsible for bounds and
/// for ensuring different `ith` values write to disjoint output tiles.
#[allow(clippy::too_many_arguments)]
#[target_feature(enable = "avx2,fma,f16c")]
pub(super) unsafe fn sgemm_q8_0_q8_0_raw(
    m: usize,
    n: usize,
    k: usize,
    a: *const BlockQ8_0,
    lda: usize,
    b: *const BlockQ8_0,
    ldb: usize,
    c: *mut f32,
    ldc: usize,
    ith: usize,
    nth: usize,
) {
    let blas = TinyBlasQ0Avx {
        k,
        a,
        lda,
        b,
        ldb,
        c,
        ldc,
        ith,
        nth,
    };
    unsafe { blas.matmul(m, n) };
}

struct TinyBlasQ0Avx {
    k: usize,
    a: *const BlockQ8_0,
    lda: usize,
    b: *const BlockQ8_0,
    ldb: usize,
    c: *mut f32,
    ldc: usize,
    ith: usize,
    nth: usize,
}

impl TinyBlasQ0Avx {
    #[inline]
    #[target_feature(enable = "avx2,fma,f16c")]
    unsafe fn matmul(&self, m: usize, n: usize) {
        self.mnpack(0, m, 0, n)
    }

    #[inline(never)]
    #[target_feature(enable = "avx2,fma,f16c")]
    unsafe fn mnpack(&self, m0: usize, m: usize, n0: usize, n: usize) {
        let mr = (m - m0).min(4);
        let nr = (n - n0).min(4);
        // 16-YMM-register dispatch from cpp (no `VECTOR_REGISTERS == 32`):
        // 4×N tiles collapse to 4×2, N×4 to 2×4, etc.
        let (mc, nc) = match (mr << 4) | nr {
            0x42..=0x44 => {
                self.gemm::<4, 2>(m0, m, n0, n);
                (4, 2)
            }
            0x34 | 0x24 => {
                self.gemm::<2, 4>(m0, m, n0, n);
                (2, 4)
            }
            0x33 | 0x32 => {
                self.gemm::<3, 2>(m0, m, n0, n);
                (3, 2)
            }
            0x23 => {
                self.gemm::<2, 3>(m0, m, n0, n);
                (2, 3)
            }
            0x41 => {
                self.gemm::<4, 1>(m0, m, n0, n);
                (4, 1)
            }
            0x22 => {
                self.gemm::<2, 2>(m0, m, n0, n);
                (2, 2)
            }
            0x14 => {
                self.gemm::<1, 4>(m0, m, n0, n);
                (1, 4)
            }
            0x31 => {
                self.gemm::<3, 1>(m0, m, n0, n);
                (3, 1)
            }
            0x13 => {
                self.gemm::<1, 3>(m0, m, n0, n);
                (1, 3)
            }
            0x21 => {
                self.gemm::<2, 1>(m0, m, n0, n);
                (2, 1)
            }
            0x12 => {
                self.gemm::<1, 2>(m0, m, n0, n);
                (1, 2)
            }
            0x11 => {
                self.gemm::<1, 1>(m0, m, n0, n);
                (1, 1)
            }
            _ => return,
        };
        let mp = m0 + (m - m0) / mc * mc;
        let np = n0 + (n - n0) / nc * nc;
        self.mnpack(mp, m, n0, np);
        self.mnpack(m0, m, np, n);
    }

    #[inline(never)]
    #[target_feature(enable = "avx2,fma,f16c")]
    unsafe fn gemm<const RM: usize, const RN: usize>(
        &self,
        m0: usize,
        m: usize,
        n0: usize,
        n: usize,
    ) {
        let ytiles = (m - m0) / RM;
        let xtiles = (n - n0) / RN;
        let tiles = xtiles * ytiles;
        if tiles == 0 {
            return;
        }
        let duty = tiles.div_ceil(self.nth);
        let start = duty * self.ith;
        let end = (start + duty).min(tiles);
        let zero = _mm256_setzero_ps();
        for job in start..end {
            let ii = m0 + job / xtiles * RM;
            let jj = n0 + job % xtiles * RN;
            let mut cv = [[zero; RM]; RN];
            for l in 0..self.k {
                for (j, cv) in cv.iter_mut().enumerate() {
                    for (i, cv) in cv.iter_mut().enumerate() {
                        let a = &*self.a.add(self.lda * (ii + i) + l);
                        let b = &*self.b.add(self.ldb * (jj + j) + l);
                        let av = _mm256_loadu_si256(a.qs.as_ptr() as *const __m256i);
                        let bv = _mm256_loadu_si256(b.qs.as_ptr() as *const __m256i);
                        // Matches cpp's `updot(sign(a, a), sign(b, a))` AVX2
                        // path: the abs-then-flip-sign trick that turns the
                        // int8×int8 dot product into the unsigned form
                        // supported by `vpmaddubsw`.
                        let dot = mul_sum_i8_pairs_float(av, bv);
                        let scale = _mm256_set1_ps(f16::to_f32(a.d) * f16::to_f32(b.d));
                        *cv = _mm256_fmadd_ps(scale, dot, *cv);
                    }
                }
            }
            for (j, cv) in cv.iter().enumerate() {
                for (i, cv) in cv.iter().enumerate() {
                    *self.c.add(self.ldc * (jj + j) + (ii + i)) = hsum_float_8(*cv);
                }
            }
        }
    }
}
