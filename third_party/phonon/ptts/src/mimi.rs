// Modified for Raygent. See third_party/phonon/README.md.
//! The Mimi neural audio codec.
//!
//! [`MimiDecoder`] turns the flow LM's latents into PCM at the checkpoint's sample rate, one
//! frame at a time, keeping its streaming state in [`MimiDecoderState`].

use crate::conv::StreamingConvTr1dState;
use crate::dummy_quantizer::DummyQuantizer;
use crate::resample::ConvTrUpsample1d;
use crate::seanet::{SEANetDecoder, SEANetDecoderState};
use crate::transformer::{
    Attention, Gelu, ProjectedTransformer, StreamingTransformer, StreamingTransformerState,
};
use xn::nn::var_builder::Path;
use xn::{Backend, BackendQ, Result, Tensor, Unquantized, WithDTypeF};

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct MimiConfig {
    pub channels: usize,
    pub sample_rate: usize,
    pub frame_rate: f64,
    pub dimension: usize,
    pub quantizer_dimension: usize,
    pub quantizer_output_dimension: usize,
    pub n_filters: usize,
    pub n_residual_layers: usize,
    pub ratios: Vec<usize>,
    pub kernel_size: usize,
    pub last_kernel_size: usize,
    pub residual_kernel_size: usize,
    pub dilation_base: usize,
    pub compress: usize,
    // Transformer params
    pub transformer_d_model: usize,
    pub transformer_num_heads: usize,
    pub transformer_num_layers: usize,
    pub transformer_layer_scale: f64,
    pub transformer_context: usize,
    pub transformer_max_period: f32,
    pub transformer_dim_feedforward: usize,
    #[serde(default)]
    pub downsample_channel_wise: bool,
    /// Width of the SEANet decoder and of the decoder transformer's output, when it differs from
    /// `dimension` (small decoders distilled from a larger codec). Unset: `dimension`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub decoder_dimension: Option<usize>,
    /// Width of the encoder's latents, which its downsample projects to; `dimension` when absent.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub inner_dim: Option<usize>,
    /// FFN activation of the encoder and decoder transformers.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub gelu: Option<crate::transformer::Gelu>,
}

/// The encoder and decoder must agree on how many samples one latent represents.
#[derive(Clone, Copy, Debug)]
pub(crate) struct ValidatedMimi<'a> {
    cfg: &'a MimiConfig,
    attention: Attention,
    pub(crate) gelu: Gelu,
    stride: Option<usize>,
}

impl MimiConfig {
    pub(crate) fn validate(&self, default_gelu: Gelu) -> Result<ValidatedMimi<'_>> {
        if self.sample_rate == 0 || !self.frame_rate.is_finite() || self.frame_rate <= 0.0 {
            xn::bail!("sample_rate and frame_rate must be finite and positive")
        }
        if self.transformer_context == 0 {
            xn::bail!("transformer_context must be positive")
        }
        let attention = crate::transformer::Kind::Mimi
            .validate(self.transformer_d_model, self.transformer_num_heads)?;
        if self.channels == 0
            || self.n_filters == 0
            || self.dimension == 0
            || self.decoder_dimension == Some(0)
            || self.encoder_latent_dim() == 0
        {
            xn::bail!("codec dimensions must be positive")
        }
        if self.kernel_size == 0
            || self.last_kernel_size == 0
            || (self.n_residual_layers > 0 && self.residual_kernel_size == 0)
        {
            xn::bail!("convolution kernel sizes must be positive")
        }
        // Each SEANet stage doubles the channel width and multiplies the hop by its ratio.
        let (mut width, mut hop) = (self.n_filters, 1usize);
        for &ratio in &self.ratios {
            if ratio == 0 {
                xn::bail!("ratios must be positive")
            }
            width = width
                .checked_mul(2)
                .ok_or_else(|| xn::Error::msg("SEANet channel width overflow"))?;
            hop = hop
                .checked_mul(ratio)
                .ok_or_else(|| xn::Error::msg("encoder hop length overflow"))?;
        }
        // Keep the checkpoint loader's tolerance for a codec without resampling.
        let rate = self.sample_rate as f64 / hop as f64;
        let stride =
            ((rate - self.frame_rate).abs() > 0.01).then_some((rate / self.frame_rate) as usize);
        let frame_size = (self.sample_rate as f64 / self.frame_rate).round() as usize;
        // The resampling and SEANet convolutions use kernels twice their stride.
        if self.ratios.iter().chain(&stride).any(|s| s.checked_mul(2).is_none()) {
            xn::bail!("codec stride overflows its convolution kernel size")
        }
        if frame_size == 0 || hop.checked_mul(stride.unwrap_or(1)) != Some(frame_size) {
            xn::bail!(
                "frame_rate {} at {} Hz is incompatible with the encoder hop of {hop} samples",
                self.frame_rate,
                self.sample_rate
            )
        }
        let gelu = self.gelu.unwrap_or(default_gelu);
        Ok(ValidatedMimi { cfg: self, attention, gelu, stride })
    }

    /// Width of the latents [`MimiEncoder::encode_to_latent`] returns.
    pub fn encoder_latent_dim(&self) -> usize {
        self.inner_dim.unwrap_or(self.dimension)
    }
}

impl ValidatedMimi<'_> {
    fn transformer<Q: BackendQ>(
        &self,
        vb: &Path<Q::B>,
        output: usize,
    ) -> Result<ProjectedTransformer<Q>> {
        let cfg = self.cfg;
        let mut transformer = StreamingTransformer::load_validated(
            &vb.pp("transformer"),
            self.attention,
            cfg.transformer_num_layers,
            Some(cfg.transformer_layer_scale),
            cfg.transformer_dim_feedforward,
            Some(cfg.transformer_context),
            cfg.transformer_max_period,
        )?;
        transformer.set_gelu(self.gelu);
        ProjectedTransformer::with_projections(
            vb,
            transformer,
            cfg.transformer_d_model,
            cfg.dimension,
            &[output],
        )
    }
}

pub struct MimiDecoder<Q: BackendQ> {
    decoder: SEANetDecoder<Q::T, Q::B>,
    decoder_transformer: ProjectedTransformer<Q>,
    upsample: Option<ConvTrUpsample1d<Q::T, Q::B>>,
    pub(crate) quantizer: DummyQuantizer<Q::T, Q::B>,
    pub sample_rate: usize,
    pub frame_rate: f64,
}

#[derive(Debug, Clone)]
pub struct MimiDecoderState<T: WithDTypeF, B: Backend> {
    decoder_state: SEANetDecoderState<T, B>,
    decoder_transformer_state: StreamingTransformerState<T, B>,
    upsample_state: Option<StreamingConvTr1dState<T, B>>,
}

impl<B: Backend> MimiDecoder<Unquantized<f32, B>> {
    /// Run the decoder transformer and the two widest SEANet convolutions in q8_0; see
    /// [`crate::tts_model::TTSModel::quantize_mimi`]. Every weight is quantized before any is
    /// switched over, so on error the decoder is left as it was. CPU only.
    pub fn quantize_q8(&mut self) -> Result<()> {
        let transformer = self.decoder_transformer.transformer.prepare_q8()?;
        let convs = self.decoder.prepare_q8()?;
        self.decoder_transformer.transformer.apply_q8(transformer);
        self.decoder.apply_q8(convs);
        Ok(())
    }
}

impl<Q: BackendQ> MimiDecoder<Q> {
    pub fn load(vb: &Path<Q::B>, cfg: &MimiConfig) -> Result<Self> {
        Self::load_validated(vb, cfg.validate(Gelu::default())?)
    }

    pub(crate) fn load_validated(vb: &Path<Q::B>, checked: ValidatedMimi<'_>) -> Result<Self> {
        let cfg = checked.cfg;
        let pad_mode = crate::conv::PadMode::Constant;
        let decoder_dimension = cfg.decoder_dimension.unwrap_or(cfg.dimension);

        let decoder = SEANetDecoder::load(
            &vb.pp("decoder"),
            cfg.channels,
            decoder_dimension,
            cfg.n_filters,
            cfg.n_residual_layers,
            &cfg.ratios,
            cfg.kernel_size,
            cfg.last_kernel_size,
            cfg.residual_kernel_size,
            cfg.dilation_base,
            pad_mode,
            cfg.compress,
        )?;

        let quantizer = DummyQuantizer::load(
            &vb.pp("quantizer"),
            cfg.quantizer_dimension,
            cfg.quantizer_output_dimension,
        )?;
        let decoder_transformer =
            checked.transformer(&vb.pp("decoder_transformer"), decoder_dimension)?;
        let upsample = checked
            .stride
            .map(|stride| ConvTrUpsample1d::load(&vb.pp("upsample"), stride, cfg.dimension))
            .transpose()?;
        Ok(Self {
            decoder,
            decoder_transformer,
            upsample,
            quantizer,
            sample_rate: cfg.sample_rate,
            frame_rate: cfg.frame_rate,
        })
    }

    pub fn init_state(
        &self,
        batch_size: usize,
        sequence_length: usize,
    ) -> Result<MimiDecoderState<Q::T, Q::B>> {
        let upsample_state = match &self.upsample {
            Some(us) => Some(us.init_state(batch_size)?),
            None => None,
        };
        let s = MimiDecoderState {
            decoder_state: self.decoder.init_state(batch_size)?,
            decoder_transformer_state: self
                .decoder_transformer
                .init_state(batch_size, sequence_length)?,
            upsample_state,
        };
        Ok(s)
    }

    /// Decode from latent to audio (streaming). Input: [B, C, T'].
    pub fn decode_from_latent_step(
        &self,
        latent: &Tensor<Q::T, Q::B>,
        state: &mut MimiDecoderState<Q::T, Q::B>,
    ) -> Result<Tensor<Q::T, Q::B>> {
        // Upsample to encoder frame rate
        let emb = match (&self.upsample, &mut state.upsample_state) {
            (Some(us), Some(us_state)) => us.forward(latent, us_state)?,
            _ => latent.clone(),
        };

        let outs = self.decoder_transformer.forward(&emb, &mut state.decoder_transformer_state)?;
        self.decoder.forward(&outs[0], &mut state.decoder_state)
    }
}
