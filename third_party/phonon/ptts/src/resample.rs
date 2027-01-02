// Modified for Raygent. See third_party/phonon/README.md.
use crate::conv::{
    StreamingConvTr1dState,
    StreamingConvTranspose1d,
};
use xn::nn::var_builder::Path;
use xn::{Backend, Result, Tensor, WithDTypeF};

pub struct ConvTrUpsample1d<T: WithDTypeF, B: Backend> {
    convtr: StreamingConvTranspose1d<T, B>,
}

impl<T: WithDTypeF, B: Backend> ConvTrUpsample1d<T, B> {
    pub fn load(vb: &Path<B>, stride: usize, dimension: usize) -> Result<Self> {
        let convtr = StreamingConvTranspose1d::load(
            &vb.pp("convtr"),
            dimension,
            dimension,
            2 * stride,
            stride,
            dimension, // groups = dimension (depthwise)
            false,
        )?;
        Ok(Self { convtr })
    }

    pub fn init_state(&self, batch_size: usize) -> Result<StreamingConvTr1dState<T, B>> {
        self.convtr.init_state(batch_size)
    }

    pub fn forward(
        &self,
        x: &Tensor<T, B>,
        state: &mut StreamingConvTr1dState<T, B>,
    ) -> Result<Tensor<T, B>> {
        self.convtr.forward(x, state)
    }
}
