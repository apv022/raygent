// Modified for Raygent. See third_party/phonon/README.md.
use crate::conv::{
    PadMode, StreamingConv1d, StreamingConv1dState, StreamingConvTr1dState,
    StreamingConvTranspose1d,
};
use crate::q8::Q8Linear;
use xn::nn::var_builder::Path;
use xn::{Backend, Result, Tensor, WithDTypeF};

// ---- SEANetResnetBlock ----

pub struct SEANetResnetBlock<T: WithDTypeF, B: Backend> {
    convs: Vec<StreamingConv1d<T, B>>,
}

#[derive(Debug, Clone)]
pub struct SEANetResnetBlockState<T: WithDTypeF, B: Backend> {
    conv_states: Vec<StreamingConv1dState<T, B>>,
}

impl<T: WithDTypeF, B: Backend> SEANetResnetBlock<T, B> {
    pub fn load(
        vb: &Path<B>,
        dim: usize,
        kernel_sizes: &[usize],
        dilations: &[usize],
        pad_mode: PadMode,
        compress: usize,
    ) -> Result<Self> {
        if compress == 0 || compress > dim {
            xn::bail!("the config's SEANet compress is {compress}; it must be from 1 to {dim}")
        }
        let hidden = dim / compress;
        let mut convs = Vec::new();
        for (i, (&ks, &dil)) in kernel_sizes.iter().zip(dilations.iter()).enumerate() {
            let in_c = if i == 0 { dim } else { hidden };
            let out_c = if i == kernel_sizes.len() - 1 { dim } else { hidden };
            // block.{2*i+1} in Python (ELU at even indices, Conv at odd)
            let conv = StreamingConv1d::load(
                &vb.pp("block").pp(2 * i + 1),
                in_c,
                out_c,
                ks,
                1,
                dil,
                pad_mode,
                1,
                true,
            )?;
            convs.push(conv);
        }
        Ok(Self { convs })
    }

    pub fn init_state(&self, batch_size: usize) -> Result<SEANetResnetBlockState<T, B>> {
        let conv_states =
            self.convs.iter().map(|c| c.init_state(batch_size)).collect::<Result<Vec<_>>>()?;
        Ok(SEANetResnetBlockState { conv_states })
    }

    pub fn forward(
        &self,
        x: &Tensor<T, B>,
        state: &mut SEANetResnetBlockState<T, B>,
    ) -> Result<Tensor<T, B>> {
        let mut v = x.clone();
        for (conv, cs) in self.convs.iter().zip(state.conv_states.iter_mut()) {
            v = v.elu(1.0)?;
            v = conv.forward(&v, cs)?;
        }
        x.add(&v)
    }
}

// ---- SEANetDecoder ----

struct DecoderLayer<T: WithDTypeF, B: Backend> {
    upsample: StreamingConvTranspose1d<T, B>,
    residuals: Vec<SEANetResnetBlock<T, B>>,
}

pub struct SEANetDecoder<T: WithDTypeF, B: Backend> {
    init_conv: StreamingConv1d<T, B>,
    layers: Vec<DecoderLayer<T, B>>,
    final_conv: StreamingConv1d<T, B>,
}

type DecoderLayerState<T, B> = (StreamingConvTr1dState<T, B>, Vec<SEANetResnetBlockState<T, B>>);

#[derive(Debug, Clone)]
pub struct SEANetDecoderState<T: WithDTypeF, B: Backend> {
    init_conv_state: StreamingConv1dState<T, B>,
    layer_states: Vec<DecoderLayerState<T, B>>,
    final_conv_state: StreamingConv1dState<T, B>,
}

impl<T: WithDTypeF, B: Backend> SEANetDecoder<T, B> {
    #[allow(clippy::too_many_arguments)]
    pub fn load(
        vb: &Path<B>,
        channels: usize,
        dimension: usize,
        n_filters: usize,
        n_residual_layers: usize,
        ratios: &[usize],
        kernel_size: usize,
        last_kernel_size: usize,
        residual_kernel_size: usize,
        dilation_base: usize,
        pad_mode: PadMode,
        compress: usize,
    ) -> Result<Self> {
        let mut mult = 1 << ratios.len();

        let init_conv = StreamingConv1d::load(
            &vb.pp("model").pp(0),
            dimension,
            mult * n_filters,
            kernel_size,
            1,
            1,
            pad_mode,
            1,
            true,
        )?;

        let mut layers = Vec::new();
        let mut layer_idx = 1usize;

        for &ratio in ratios {
            // ELU at layer_idx, upsample at layer_idx+1
            let upsample = StreamingConvTranspose1d::load(
                &vb.pp("model").pp(layer_idx + 1),
                mult * n_filters,
                mult * n_filters / 2,
                ratio * 2,
                ratio,
                1,
                true,
            )?;
            layer_idx += 2;

            let mut residuals = Vec::new();
            for j in 0..n_residual_layers {
                let dilation = dilation_base.pow(j as u32);
                let block = SEANetResnetBlock::load(
                    &vb.pp("model").pp(layer_idx),
                    mult * n_filters / 2,
                    &[residual_kernel_size, 1],
                    &[dilation, 1],
                    pad_mode,
                    compress,
                )?;
                residuals.push(block);
                layer_idx += 1;
            }

            layers.push(DecoderLayer { upsample, residuals });
            mult /= 2;
        }

        // ELU at layer_idx, final conv at layer_idx+1
        let final_conv = StreamingConv1d::load(
            &vb.pp("model").pp(layer_idx + 1),
            n_filters,
            channels,
            last_kernel_size,
            1,
            1,
            pad_mode,
            1,
            true,
        )?;

        Ok(Self { init_conv, layers, final_conv })
    }

    /// The q8_0 weights of the two widest convolutions, the first conv and the first
    /// upsampling, for [`Self::apply_q8`]. The later ones stay f32: they are narrow and run at
    /// high sample rates, where the int8 matmul is no faster, and the last residual block's 1x1
    /// conv adds audible noise when its input is quantized. CPU only.
    pub(crate) fn prepare_q8(&self) -> Result<(Q8Linear, Option<Q8Linear>)> {
        let upsample = self.layers.first().map(|l| l.upsample.convtr.prepare_q8()).transpose()?;
        Ok((self.init_conv.conv.prepare_q8()?, upsample))
    }

    pub(crate) fn apply_q8(&mut self, (init, upsample): (Q8Linear, Option<Q8Linear>)) {
        self.init_conv.conv.q8 = Some(init);
        if let Some(layer) = self.layers.first_mut() {
            layer.upsample.convtr.q8 = upsample;
        }
    }

    pub fn init_state(&self, batch_size: usize) -> Result<SEANetDecoderState<T, B>> {
        let init_conv_state = self.init_conv.init_state(batch_size)?;
        let layer_states = self
            .layers
            .iter()
            .map(|l| {
                let up = l.upsample.init_state(batch_size)?;
                let res = l
                    .residuals
                    .iter()
                    .map(|r| r.init_state(batch_size))
                    .collect::<Result<Vec<_>>>()?;
                Ok((up, res))
            })
            .collect::<Result<Vec<_>>>()?;
        let final_conv_state = self.final_conv.init_state(batch_size)?;
        Ok(SEANetDecoderState { init_conv_state, layer_states, final_conv_state })
    }

    pub fn forward(
        &self,
        z: &Tensor<T, B>,
        state: &mut SEANetDecoderState<T, B>,
    ) -> Result<Tensor<T, B>> {
        let mut z = self.init_conv.forward(z, &mut state.init_conv_state)?;
        for (layer, (up_state, res_states)) in self.layers.iter().zip(state.layer_states.iter_mut())
        {
            z = z.elu(1.0)?;
            z = layer.upsample.forward(&z, up_state)?;
            for (res, rs) in layer.residuals.iter().zip(res_states.iter_mut()) {
                z = res.forward(&z, rs)?;
            }
        }
        z = z.elu(1.0)?;
        self.final_conv.forward(&z, &mut state.final_conv_state)
    }
}
