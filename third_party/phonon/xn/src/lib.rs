// Modified for Raygent. See third_party/phonon/README.md.
pub mod backend;
pub mod convert;
pub mod cpu_backend;
pub mod display;
pub mod dtype;
pub mod error;
pub mod inplace_ops;
#[cfg(all(target_arch = "aarch64", target_feature = "neon"))]
pub(crate) mod neon_conv;
#[cfg(all(target_arch = "aarch64", target_feature = "neon"))]
pub(crate) mod neon_gemm;
pub mod nn;
pub mod ops;
pub mod quantized;
pub mod shape;
#[cfg(all(target_arch = "aarch64", target_feature = "neon"))]
pub(crate) mod simd_math;
pub mod streaming;
pub mod tensor;
pub mod tensor_view;
pub mod threadpool;

pub use backend::{Backend, ThreadSafe};
pub use dtype::{DType, DTypeQ, WithDType, WithDTypeF};
pub use error::{Context, Error, Result};
pub use shape::{D, Dim, Shape};
pub use tensor::{Tensor, TypedTensor};
pub use tensor_view::{TensorOrView, TensorView};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub struct CpuDevice;
pub type CpuTensor<T> = Tensor<T, CpuDevice>;

pub const CPU: CpuDevice = CpuDevice;

pub(crate) use inplace_ops::{BinaryOp, UnaryOp};

pub trait Module {
    fn forward<T: WithDType, B: Backend>(&self, xs: &Tensor<T, B>) -> Result<Tensor<T, B>>;
}

impl<M: Module> Module for Option<&M> {
    fn forward<T: WithDType, B: Backend>(&self, xs: &Tensor<T, B>) -> Result<Tensor<T, B>> {
        match self {
            None => Ok(xs.clone()),
            Some(m) => m.forward(xs),
        }
    }
}

pub trait ModuleT {
    type T: WithDTypeF;
    type B: Backend;

    fn forward(&self, xs: &Tensor<Self::T, Self::B>) -> Result<Tensor<Self::T, Self::B>>;
}

impl<M: ModuleT> ModuleT for Option<&M> {
    type T = M::T;
    type B = M::B;
    fn forward(&self, xs: &Tensor<Self::T, Self::B>) -> Result<Tensor<Self::T, Self::B>> {
        match self {
            None => Ok(xs.clone()),
            Some(m) => m.forward(xs),
        }
    }
}

pub trait BackendQ: Clone + 'static {
    type T: WithDTypeF;
    type B: Backend;
    type LinearQ: ModuleT<T = Self::T, B = Self::B> + crate::backend::ThreadSafe;

    fn from_linear(l: nn::Linear<Self::T, Self::B>) -> Result<Self::LinearQ>;

    fn linear_load<V: std::borrow::Borrow<nn::Path<Self::B>>>(
        vb: V,
        in_features: usize,
        out_features: usize,
    ) -> Result<Self::LinearQ> {
        let l = nn::Linear::load(vb, in_features, out_features)?;
        Self::from_linear(l)
    }
}

#[derive(Clone)]
pub struct Unquantized<T: WithDTypeF, B: Backend> {
    _marker1: std::marker::PhantomData<(T, B)>,
}

impl<T: WithDTypeF, B: Backend> BackendQ for Unquantized<T, B> {
    type T = T;
    type B = B;
    type LinearQ = nn::Linear<T, B>;
    fn from_linear(l: nn::Linear<Self::T, Self::B>) -> Result<Self::LinearQ> {
        Ok(l)
    }
}
