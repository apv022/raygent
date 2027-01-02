// Modified for Raygent. See third_party/phonon/README.md.
//! [`TTSModel`], the flow LM and the Mimi decoder together, and [`TTSConfig`], a checkpoint's
//! `config.json`.
//!
//! It exposes generation one step at a time: prompt the state with a voice and text, step out
//! latents, decode them. [`crate::synth`] drives these steps inline. A caller with its
//! own event loop, such as the browser build, drives them directly.

pub use crate::conditioners::{
    ConditionerConfig, ContinuousConditionerConfig, FuserConfig, LutConditionerConfig,
};
use crate::flow_lm::{FlowLM, FlowLMConfig, FlowLMState};
use crate::mimi::{MimiConfig, MimiDecoder, MimiDecoderState, ValidatedMimi};
use std::collections::HashMap;
use xn::nn::{Linear, var_builder::Path};
use xn::{BackendQ, Result, Tensor, Unquantized};

fn default_audio_prompt_min_duration() -> f32 {
    10.0
}

fn default_audio_prompt_max_duration() -> f32 {
    10.0
}

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct ModelId {
    pub sig: String,
    pub epoch: usize,
}

/// Optional separate Mimi codec used only for speaker (voice-prompt) encoding.
/// When set, `MimiEnc` loads its encoder weights from `prefix` and uses
/// `mimi` as the codec config, instead of the main `TTSConfig.mimi`.
#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct SpeakerMimiConfig {
    /// Weight-name prefix for the speaker mimi (e.g. `"speaker_mimi"`).
    pub prefix: String,
    pub mimi: MimiConfig,
}

/// A voice built into a checkpoint: the values of the conditioners it is spoken with and, when
/// the checkpoint takes a voice prompt, the weights tensor holding its prompt.
#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct VoiceConfig {
    pub name: String,
    #[serde(default)]
    pub conditions: HashMap<String, String>,
    /// The voice prompt's tensor. `None` for a voice with no prompt, see
    /// [`TTSConfig::table_voices`].
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub prefix: Option<String>,
}

/// The conditioner whose values name the voices of a checkpoint that takes no voice prompt.
pub const VOICE_CONDITIONER: &str = "voice_name";

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize)]
pub struct TTSConfig {
    pub flow_lm: FlowLMConfig,
    pub mimi: MimiConfig,
    pub lsd_decode_steps: usize,
    pub eos_threshold: f32,
    pub model_id: Option<ModelId>,
    #[serde(default = "default_audio_prompt_min_duration")]
    pub audio_prompt_min_duration: f32,
    #[serde(default = "default_audio_prompt_max_duration")]
    pub audio_prompt_max_duration: f32,
    #[serde(default)]
    pub cfg_null_audio_empty: bool,
    /// If true, the CFG null branch gets no text at all. That is what a dropped transcript gives
    /// in training with the fuser's packed prefix (`pad_prepend` false): its masked positions are
    /// removed, so nothing of it reaches the model. If false, the null text is the text
    /// conditioner's learnt padding row, which preserves the historical behavior.
    #[serde(default)]
    pub cfg_null_text_empty: bool,
    /// Learnt tokens in front of the `speaker_wavs` and `transcript_in_segment` conditionings.
    #[serde(default, skip_serializing_if = "std::collections::BTreeMap::is_empty")]
    pub prefix_sinks: std::collections::BTreeMap<String, PrefixSinkConfig>,
    #[serde(default)]
    pub speaker_mimi: Option<SpeakerMimiConfig>,
    #[serde(default)]
    pub conditioners: Vec<ConditionerConfig>,
    #[serde(default)]
    pub fuser: Option<FuserConfig>,
    #[serde(default)]
    pub voices: Vec<VoiceConfig>,
    #[serde(default)]
    pub languages: Vec<String>,
    #[serde(default)]
    pub embeddings_ext: Option<Vec<String>>,
    #[serde(default)]
    pub audio_delay: usize,
}

/// Checked dimensions tied to the config so they cannot outlive an edit to it.
#[derive(Debug)]
pub struct ValidatedConfig<'a> {
    config: &'a TTSConfig,
    flow: crate::transformer::Attention,
    pub(crate) mimi: ValidatedMimi<'a>,
}

impl TTSConfig {
    /// Check the dimensions and frame timing the model requires before opening its weights.
    pub fn validate(&self) -> Result<ValidatedConfig<'_>> {
        let flow = &self.flow_lm;
        let attention = flow.attention().map_err(|e| xn::Error::msg(format!("flow_lm: {e}")))?;
        if flow.ldim == 0 || flow.ldim != self.mimi.quantizer_dimension {
            xn::bail!("flow_lm.ldim must be positive and match mimi.quantizer_dimension")
        }
        if self.mimi.quantizer_output_dimension != self.mimi.dimension {
            xn::bail!("mimi.quantizer_output_dimension must match mimi.dimension")
        }
        let gelu = self.default_gelu();
        let mimi = self.mimi.validate(gelu).map_err(|e| xn::Error::msg(format!("mimi: {e}")))?;
        let _ = match &self.speaker_mimi {
            Some(s) => {
                s.mimi.validate(gelu).map_err(|e| xn::Error::msg(format!("speaker_mimi: {e}")))?
            }
            None => mimi,
        };
        Ok(ValidatedConfig { config: self, flow: attention, mimi })
    }

    /// The FFN activation when the config names none: tanh for Pocket TTS checkpoints (no
    /// `model_id`), erf otherwise.
    pub fn default_gelu(&self) -> crate::transformer::Gelu {
        use crate::transformer::Gelu;
        if self.model_id.is_some() { Gelu::Erf } else { Gelu::Tanh }
    }

    pub fn model_ext(&self) -> Option<String> {
        self.model_id.as_ref().map(|id| format!("{}@{}", id.sig, id.epoch))
    }

    /// Returns the `MimiConfig` used to encode the voice prompt — the
    /// dedicated `speaker_mimi.mimi` if set, otherwise the main `mimi`.
    pub fn speaker_mimi_cfg(&self) -> &MimiConfig {
        match self.speaker_mimi.as_ref() {
            Some(s) => &s.mimi,
            None => &self.mimi,
        }
    }

    /// Whether the checkpoint is prompted with a voice (`speaker_wavs`). A config whose fuser
    /// does not say what goes in front of the frames is taken to be, as every older one is.
    pub fn takes_voice_prompt(&self) -> bool {
        match self.fuser.as_ref().and_then(|f| f.prepend.as_ref()) {
            Some(prepend) => prepend.iter().any(|p| p == "speaker_wavs"),
            None => true,
        }
    }

    /// The voices of a checkpoint that takes no voice prompt but is conditioned on a
    /// [`VOICE_CONDITIONER`] table: one for each of the table's values, named by the value, with
    /// no prompt. The default voice comes first: the table's `default_value` when it is one of
    /// its values, else the first value listed. Empty for any other checkpoint.
    pub fn table_voices(&self) -> Vec<VoiceConfig> {
        if self.takes_voice_prompt() {
            return vec![];
        }
        let lut = self.conditioners.iter().find_map(|c| match c {
            ConditionerConfig::Lut { name, lut } if name == VOICE_CONDITIONER => Some(lut),
            _ => None,
        });
        let Some(lut) = lut else { return vec![] };
        let mut values = lut.possible_values.clone().unwrap_or_default();
        let default = lut.default_value.as_ref().and_then(|d| values.iter().position(|v| v == d));
        if let Some(i) = default {
            let value = values.remove(i);
            values.insert(0, value);
        }
        values
            .into_iter()
            .map(|value| VoiceConfig {
                name: value.clone(),
                conditions: HashMap::from([(VOICE_CONDITIONER.to_string(), value)]),
                prefix: None,
            })
            .collect()
    }

    /// The config with [`Self::table_voices`] as its `voices`, when it lists none of its own.
    /// The local worker requires an external catalog voice.
    pub fn with_table_voices(mut self) -> Self {
        if self.voices.is_empty() {
            self.voices = self.table_voices();
        }
        self
    }

    /// Whether the checkpoint speaks only the voices its config lists, each with its own
    /// conditioning, and takes no voice file.
    pub fn closed_voices(&self) -> bool {
        self.voices.iter().any(|v| !v.conditions.is_empty())
    }

    /// Returns the weight-name prefix used to load the speaker encoder.
    pub fn speaker_mimi_prefix(&self) -> &str {
        match self.speaker_mimi.as_ref() {
            Some(s) => s.prefix.as_str(),
            None => "mimi",
        }
    }
}

pub struct TTSModel<Q: BackendQ> {
    pub flow_lm: FlowLM<Q>,
    pub mimi: MimiDecoder<Unquantized<f32, Q::B>>,
    speaker_proj: Option<Linear<f32, Q::B>>,
    lsd_decode_steps: usize,
    eos_threshold: f32,
    cfg_null_text_empty: bool,
    speaker_sink: Option<PrefixSink<Q>>,
    text_sink: Option<PrefixSink<Q>>,
    /// Set by [`Self::move_mimi_to`].
    mimi_on: Option<MimiOn<Q>>,
}

/// The device handle Mimi runs on, when not the flow LM's, with the latent denormalization on
/// it.
struct MimiOn<Q: BackendQ> {
    device: Q::B,
    emb_std: Tensor<Q::T, Q::B>,
    emb_mean: Tensor<Q::T, Q::B>,
}

/// A latent on its way from the flow LM to Mimi. With Mimi on a device handle of its own it
/// crosses through the host, and the decoding side uploads it: an upload from pageable memory
/// waits for the stream it goes to, and the flow LM must not wait for Mimi's.
pub enum MimiLatent<Q: BackendQ> {
    Device(Tensor<Q::T, Q::B>),
    Host(Vec<Q::T>, Vec<usize>),
}

#[derive(Clone, Debug, Default, serde::Serialize, serde::Deserialize)]
pub struct PrefixSinkConfig {
    /// Whether a `sink_dropped` token replaces the sink when the conditioning is empty.
    #[serde(default)]
    pub dropped_token: bool,
}

struct PrefixSink<Q: BackendQ> {
    sink: Tensor<Q::T, Q::B>,
    dropped: Option<Tensor<Q::T, Q::B>>,
}

impl<Q: BackendQ> PrefixSink<Q> {
    fn load(vb: &Path<Q::B>, prefix: &str, cfg: &PrefixSinkConfig, d_model: usize) -> Result<Self> {
        let sink = vb.tensor(&format!("{prefix}.sink"), (1, 1, d_model))?;
        let dropped = cfg
            .dropped_token
            .then(|| vb.tensor(&format!("{prefix}.sink_dropped"), (1, 1, d_model)))
            .transpose()?;
        Ok(Self { sink, dropped })
    }

    fn token(&self, present: bool) -> &Tensor<Q::T, Q::B> {
        match (&self.dropped, present) {
            (Some(dropped), false) => dropped,
            _ => &self.sink,
        }
    }
}

#[derive(Clone, Debug)]
pub struct TTSState<Q: BackendQ> {
    pub flow_lm_state: FlowLMState<Q>,
}

impl<Q: BackendQ> TTSModel<Q> {
    pub fn load(
        vb: &Path<Q::B>,
        tokenizer: Box<dyn crate::Tokenizer + Send + Sync>,
        cfg: &TTSConfig,
        conditions: &HashMap<String, String>,
    ) -> Result<Self> {
        Self::load_validated(vb, tokenizer, &cfg.validate()?, conditions)
    }

    /// Load after checking the config before reading weights.
    pub fn load_validated(
        vb: &Path<Q::B>,
        tokenizer: Box<dyn crate::Tokenizer + Send + Sync>,
        checked: &ValidatedConfig<'_>,
        conditions: &HashMap<String, String>,
    ) -> Result<Self> {
        let cfg = checked.config;
        let flow_lm =
            FlowLM::load_validated(&vb.pp("flow_lm"), tokenizer, cfg, conditions, checked.flow)?;
        let mimi = MimiDecoder::load_validated(&vb.pp("mimi"), checked.mimi)?;
        let speaker_proj = crate::loader::load_speaker_proj(vb, cfg)?;
        let (mut speaker_sink, mut text_sink) = (None, None);
        for (name, sink) in cfg.prefix_sinks.iter() {
            let (prefix, slot) = match name.as_str() {
                "speaker_wavs" => {
                    ("flow_lm.condition_provider.conditioners.speaker_wavs", &mut speaker_sink)
                }
                "transcript_in_segment" => ("flow_lm.conditioner", &mut text_sink),
                other => xn::bail!("unsupported prefix sink {other:?}"),
            };
            *slot = Some(PrefixSink::load(vb, prefix, sink, cfg.flow_lm.d_model)?);
        }
        if !cfg.prefix_sinks.is_empty() && !cfg.cfg_null_audio_empty {
            xn::bail!("a checkpoint with prefix_sinks needs cfg_null_audio_empty: true")
        }

        Ok(Self {
            flow_lm,
            mimi,
            speaker_proj,
            lsd_decode_steps: cfg.lsd_decode_steps,
            eos_threshold: cfg.eos_threshold,
            cfg_null_text_empty: cfg.cfg_null_text_empty,
            speaker_sink,
            text_sink,
            mimi_on: None,
        })
    }

    /// Run the Mimi decoder's transformer and its two widest convolutions in q8_0, quantized
    /// in process from the loaded weights. The rest of the decoder stays f32. Faster on CPUs
    /// with fast int8 matmuls, at a small cost in audio fidelity, so it is opt-in. The f32
    /// weights stay loaded beside the q8_0 copies, so memory use grows. On error nothing is
    /// changed. CPU only.
    pub fn quantize_mimi(&mut self) -> Result<()> {
        self.mimi.quantize_q8()
    }

    #[allow(dead_code)]
    pub(crate) fn lsd_decode_steps(&self) -> usize {
        self.lsd_decode_steps
    }

    /// Run Mimi from weights in `vb`, on its device rather than the flow LM's.
    pub fn move_mimi_to(&mut self, vb: &Path<Q::B>, cfg: &TTSConfig) -> Result<()> {
        self.move_mimi_validated(vb, cfg.mimi.validate(cfg.default_gelu())?, cfg.flow_lm.ldim)
    }

    pub(crate) fn move_mimi_validated(
        &mut self,
        vb: &Path<Q::B>,
        mimi: ValidatedMimi<'_>,
        ldim: usize,
    ) -> Result<()> {
        self.mimi = MimiDecoder::load_validated(&vb.pp("mimi"), mimi)?;
        let emb_std = vb.tensor("flow_lm.emb_std", (ldim,))?;
        let emb_mean = vb.tensor("flow_lm.emb_mean", (ldim,))?;
        self.mimi_on = Some(MimiOn { device: vb.device().clone(), emb_std, emb_mean });
        Ok(())
    }

    /// The device Mimi runs on.
    pub fn mimi_device(&self) -> &Q::B {
        match &self.mimi_on {
            Some(on) => &on.device,
            None => self.device(),
        }
    }

    /// A latent from [`Self::generate_step`], to hand to the thread that decodes it, which
    /// takes it with [`Self::mimi_latent`].
    pub fn latent_for_mimi(&self, latent: &Tensor<Q::T, Q::B>) -> Result<MimiLatent<Q>> {
        match &self.mimi_on {
            None => Ok(MimiLatent::Device(latent.clone())),
            Some(_) => Ok(MimiLatent::Host(latent.to_vec()?, latent.dims().to_vec())),
        }
    }

    /// The latent, on the device [`Self::decode_latent`] wants it on.
    pub fn mimi_latent(&self, latent: MimiLatent<Q>) -> Result<Tensor<Q::T, Q::B>> {
        match latent {
            MimiLatent::Device(latent) => Ok(latent),
            MimiLatent::Host(data, dims) => Tensor::from_vec(data, dims, self.mimi_device()),
        }
    }

    pub fn with_eos_threshold(mut self, eos_threshold: f32) -> Self {
        self.eos_threshold = eos_threshold;
        self
    }

    pub fn sample_rate(&self) -> usize {
        self.mimi.sample_rate
    }

    /// The checkpoint's speaker projection, when it has one. Voice files holding stored
    /// speaker latents go through it in [`crate::loader::load_voice_emb`].
    pub fn speaker_proj(&self) -> Option<&Linear<f32, Q::B>> {
        self.speaker_proj.as_ref()
    }

    /// Initialize flow LM state with the given sequence length budget.
    pub fn init_flow_lm_state(
        &self,
        batch_size: usize,
        sequence_length: usize,
    ) -> Result<TTSState<Q>> {
        Ok(TTSState { flow_lm_state: self.flow_lm.init_state(batch_size, sequence_length)? })
    }

    /// Run flow LM step with text tokens. Increments state.
    pub fn prompt_text(&self, state: &mut TTSState<Q>, text_tokens: &[u32]) -> Result<()> {
        let text_embeddings = self.flow_lm.conditioner.embed_tokens(text_tokens)?;
        let text_embeddings = match &self.text_sink {
            Some(sink) => Tensor::cat(&[sink.token(!text_tokens.is_empty()), &text_embeddings], 1)?,
            None => text_embeddings,
        };
        let dev = text_embeddings.device();
        let empty_latents = Tensor::zeros((1, 0, self.flow_lm.ldim), dev)?;
        self.run_backbone_and_increment(state, &text_embeddings, &empty_latents)?;
        Ok(())
    }

    /// As [`Self::prompt_text`], folding the first frame's BOS position into the same batched
    /// prefill pass so the first [`Self::generate_step`] (`StepInput::Bos`) skips a full
    /// single-row pass over the transformer weights.
    pub fn prompt_text_and_bos(&self, state: &mut TTSState<Q>, text_tokens: &[u32]) -> Result<()> {
        let text_embeddings = self.flow_lm.conditioner.embed_tokens(text_tokens)?;
        let text_embeddings = match &self.text_sink {
            Some(sink) => Tensor::cat(&[sink.token(!text_tokens.is_empty()), &text_embeddings], 1)?,
            None => text_embeddings,
        };
        self.flow_lm.prompt_text_and_bos(&text_embeddings, &mut state.flow_lm_state)
    }

    /// The CFG null branch's text: nothing with `cfg_null_text_empty`, as training's packed
    /// prefix gives for a dropped transcript, else the text conditioner's learnt padding row.
    pub fn prompt_text_null(&self, state: &mut TTSState<Q>) -> Result<()> {
        if let Some(sink) = &self.text_sink {
            let token = sink.token(false);
            let empty_latents = Tensor::zeros((1, 0, self.flow_lm.ldim), token.device())?;
            return self.run_backbone_and_increment(state, token, &empty_latents);
        }
        if self.cfg_null_text_empty {
            return Ok(());
        }
        let empty_text = match self.flow_lm.conditioner.learnt_padding() {
            None => xn::bail!("Model does not support null text prompt"),
            Some(p) => p,
        };
        let dev = empty_text.device();
        let empty_latents = Tensor::zeros((1, 0, self.flow_lm.ldim), dev)?;
        self.run_backbone_and_increment(state, empty_text, &empty_latents)?;
        Ok(())
    }

    /// As [`Self::prompt_text_null`], folding the first frame's BOS position into the prefill.
    pub fn prompt_text_null_and_bos(&self, state: &mut TTSState<Q>) -> Result<()> {
        if let Some(sink) = &self.text_sink {
            return self.flow_lm.prompt_text_and_bos(sink.token(false), &mut state.flow_lm_state);
        }
        if self.cfg_null_text_empty {
            return self.flow_lm.prompt_text_and_bos(&self.empty_text()?, &mut state.flow_lm_state);
        }
        let empty_text = match self.flow_lm.conditioner.learnt_padding() {
            None => xn::bail!("Model does not support null text prompt"),
            Some(p) => p,
        };
        self.flow_lm.prompt_text_and_bos(empty_text, &mut state.flow_lm_state)
    }

    /// Positions [`Self::prompt_audio`] fills for a `frames`-long voice prompt.
    pub fn voice_prompt_len(&self, frames: usize) -> usize {
        frames + usize::from(self.speaker_sink.is_some())
    }

    /// Prompt with no voice, which only adds the voice sink's dropped token, if any.
    pub fn prompt_no_voice(&self, state: &mut TTSState<Q>) -> Result<()> {
        match self.speaker_sink {
            Some(_) => self.prompt_audio(state, &self.empty_text()?),
            None => Ok(()),
        }
    }

    /// Run flow LM step with audio conditioning. Increments state.
    pub fn prompt_audio(
        &self,
        state: &mut TTSState<Q>,
        audio_conditioning: &Tensor<Q::T, Q::B>,
    ) -> Result<()> {
        let dev = audio_conditioning.device();
        let empty_latents = Tensor::zeros((1, 0, self.flow_lm.ldim), dev)?;
        let text_embeddings = match &self.speaker_sink {
            Some(sink) => {
                let present = audio_conditioning.dims3()?.1 > 0;
                Tensor::cat(&[&self.empty_text()?, sink.token(present), audio_conditioning], 1)?
            }
            None => Tensor::cat(&[&self.empty_text()?, audio_conditioning], 1)?,
        };
        self.run_backbone_and_increment(state, &text_embeddings, &empty_latents)?;
        Ok(())
    }

    /// One autoregressive step, returning the latent and the *raw* eos logit.
    /// Reads nothing back, so this is the entry point a browser can drive.
    #[allow(clippy::type_complexity)]
    pub fn generate_step_parts(
        &self,
        state: &mut TTSState<Q>,
        input: crate::flow_lm::StepInput<'_, Q>,
        rng: &mut impl crate::flow_lm::Rng,
    ) -> Result<(Tensor<Q::T, Q::B>, Tensor<Q::T, Q::B>)> {
        self.flow_lm.sample_next_latent_parts(
            input,
            &self.empty_text()?,
            &mut state.flow_lm_state,
            self.lsd_decode_steps,
            rng,
        )
    }

    /// Run one autoregressive generation step.
    /// Returns (next_latent [B, 1, ldim], is_eos).
    #[allow(clippy::type_complexity)]
    pub fn generate_step(
        &self,
        state: &mut TTSState<Q>,
        input: crate::flow_lm::StepInput<'_, Q>,
        rng: &mut impl crate::flow_lm::Rng,
    ) -> Result<(Tensor<Q::T, Q::B>, bool)> {
        let (latent, eos_logit) = self.generate_step_parts(state, input, rng)?;
        Ok((latent, self.eos_from_logit(&eos_logit.to_vec()?)))
    }

    /// Threshold an eos logit the caller has brought back to the host.
    pub fn eos_from_logit(&self, eos_val: &[Q::T]) -> bool {
        crate::flow_lm::FlowLM::<Q>::eos_from_logit(eos_val, self.eos_threshold)
    }

    /// As [`Self::generate_step`], with classifier-free guidance. Reads the eos
    /// logit back every step, so unlike [`Self::generate_step_parts`] it is not
    /// browser-safe.
    #[allow(clippy::type_complexity)]
    pub fn generate_step_cfg(
        &self,
        state: &mut TTSState<Q>,
        null_state: &mut TTSState<Q>,
        cfg_coef: f32,
        input: crate::flow_lm::StepInput<'_, Q>,
        rng: &mut impl crate::flow_lm::Rng,
    ) -> Result<(Tensor<Q::T, Q::B>, bool)> {
        let (latent, is_eos) = self.flow_lm.sample_next_latent_cfg(
            input,
            &self.empty_text()?,
            &mut state.flow_lm_state,
            &mut null_state.flow_lm_state,
            cfg_coef,
            self.lsd_decode_steps,
            rng,
            self.eos_threshold,
        )?;

        Ok((latent, is_eos))
    }

    /// Decode latent to audio using mimi (streaming).
    pub fn decode_latent(
        &self,
        latent: &Tensor<Q::T, Q::B>,
        mimi_state: &mut MimiDecoderState<f32, Q::B>,
    ) -> Result<Tensor<f32, Q::B>> {
        let (std, mean) = match &self.mimi_on {
            Some(on) => (&on.emb_std, &on.emb_mean),
            None => (&self.flow_lm.emb_std, &self.flow_lm.emb_mean),
        };
        let denorm = latent.broadcast_mul(std)?.broadcast_add(mean)?;

        // [B, T, C] -> [B, C, T]
        let transposed = denorm.transpose(1, 2)?.contiguous()?;
        // Convert from Q::T to f32 for mimi
        let f32_transposed = transposed.to()?;
        let quantized = self.mimi.quantizer.forward(&f32_transposed)?;
        self.mimi.decode_from_latent_step(&quantized, mimi_state)
    }

    /// Initialize mimi streaming state.
    ///
    /// The decoder transformer's context window is fixed at load time from
    /// `MimiConfig::transformer_context`; nothing about this state is sized per call, so unlike
    /// [`Self::init_flow_lm_state`] there is no budget to pass.
    pub fn init_mimi_state(&self, batch_size: usize) -> Result<MimiDecoderState<f32, Q::B>> {
        // `sequence_length` reaches only the flow-LM attention kind, which a Mimi decoder has
        // none of, so any value here is discarded.
        self.mimi.init_state(batch_size, 0)
    }

    fn run_backbone_and_increment(
        &self,
        state: &mut TTSState<Q>,
        text_embeddings: &Tensor<Q::T, Q::B>,
        backbone_input_latents: &Tensor<Q::T, Q::B>,
    ) -> Result<()> {
        state.flow_lm_state.pending_bos_out = None;
        let input = if backbone_input_latents.dim(1usize)? == 0 {
            text_embeddings.clone()
        } else {
            let lat = self.flow_lm.input_linear.forward(backbone_input_latents)?;
            Tensor::cat(&[text_embeddings, &lat], 1)?
        };
        let _out =
            self.flow_lm.transformer.forward(&input, &mut state.flow_lm_state.transformer_state)?;
        Ok(())
    }

    pub fn device(&self) -> &Q::B {
        self.flow_lm.input_linear.device()
    }

    /// The empty text prefix a step with no new tokens is conditioned on.
    fn empty_text(&self) -> Result<Tensor<Q::T, Q::B>> {
        Tensor::zeros((1, 0, self.flow_lm.conditioner.output_dim), self.device())
    }
}

pub const MAX_TOKENS_PER_CHUNK: usize = 50;

/// Split text into sentence-aligned chunks that fit within a token budget.
///
/// This mirrors the Python `split_into_best_sentences` function: it prepares the text,
/// tokenizes it, finds sentence boundaries (after the tokens of [`SENTENCE_ENDS`]), then
/// greedily groups sentences into chunks of at most `max_tokens` tokens each.
pub fn split_into_best_sentences(
    tokenizer: &dyn crate::Tokenizer,
    text: &str,
    max_tokens: Option<usize>,
) -> Result<Vec<String>> {
    let max_tokens = max_tokens.unwrap_or(MAX_TOKENS_PER_CHUNK);
    let (prepared, _) = prepare_text_prompt(text);
    let prepared = prepared.trim().to_string();
    let tokens = tokenizer.encode(&prepared)?;

    // A token ends a sentence when its piece is one of the marks, which the tokenizers keep as
    // pieces of their own, and which a tokenizer without a piece for a mark never produces.
    let mut pieces = std::collections::HashMap::new();
    let mut is_eos = |token: u32| -> Result<bool> {
        Ok(match pieces.get(&token) {
            Some(&eos) => eos,
            None => {
                let eos = SENTENCE_ENDS.contains(&tokenizer.decode(&[token])?.trim());
                pieces.insert(token, eos);
                eos
            }
        })
    };

    // Find sentence boundary indices: positions where a non-EOS token follows one or more EOS tokens.
    let mut sentence_boundaries = vec![0usize];
    let mut prev_was_eos = false;

    for (idx, &token) in tokens.iter().enumerate() {
        if is_eos(token)? {
            prev_was_eos = true;
        } else {
            if prev_was_eos {
                sentence_boundaries.push(idx);
            }
            prev_was_eos = false;
        }
    }
    sentence_boundaries.push(tokens.len());

    // Build (token_count, sentence_text) pairs by decoding each token sub-range.
    let mut sentences = Vec::new();
    for window in sentence_boundaries.windows(2) {
        let (start, end) = (window[0], window[1]);
        let text = tokenizer.decode(&tokens[start..end])?;
        sentences.push((end - start, text));
    }

    // Greedily group sentences into chunks that stay under max_tokens.
    let mut chunks = Vec::new();
    let mut current_chunk = String::new();
    let mut current_token_count = 0;

    for (nb_tokens, sentence) in sentences {
        if current_chunk.is_empty() {
            current_chunk = sentence;
            current_token_count = nb_tokens;
            continue;
        }

        if current_token_count + nb_tokens > max_tokens {
            chunks.push(current_chunk.trim().to_string());
            current_chunk = sentence;
            current_token_count = nb_tokens;
        } else {
            current_chunk.push(' ');
            current_chunk.push_str(&sentence);
            current_token_count += nb_tokens;
        }
    }

    if !current_chunk.is_empty() {
        chunks.push(current_chunk.trim().to_string());
    }

    Ok(chunks)
}

/// The marks a sentence ends with: `.`, `!`, `...` and `?`, then `。`, `！` and `？` in Japanese
/// and Chinese, the danda in Hindi and the question mark in Arabic.
pub const SENTENCE_ENDS: &[&str] = &[".", "!", "...", "?", "。", "！", "？", "।", "؟"];

/// The full stop of the script `c` is written in: `。` after kana and ideographs, the danda after
/// Devanagari, `.` otherwise.
fn full_stop(c: char) -> char {
    match c as u32 {
        0x0900..=0x097F => '।',
        0x3040..=0x30FF
        | 0x3400..=0x9FFF
        | 0xF900..=0xFAFF
        | 0xFF66..=0xFF9F
        | 0x20000..=0x2FA1F => '。',
        _ => '.',
    }
}

/// Prepare text for generation: collapse whitespace, capitalize and end with punctuation. Also
/// returns how many frames to generate after end of speech, more for short text.
pub fn prepare_text_prompt(text: &str) -> (String, usize) {
    let text = text.trim().to_string();
    if text.is_empty() {
        return (text, 3);
    }
    let text = text.replace(['\n', '\r'], " ");
    let mut text: String = text.split_whitespace().collect::<Vec<_>>().join(" ");

    let number_of_words = text.split_whitespace().count();
    let frames_after_eos = if number_of_words <= 4 { 3 } else { 1 };
    let mut chars = text.chars();
    if let Some(first) = chars.next() {
        text = first.to_uppercase().to_string() + chars.as_str();
    }
    if let Some(last) = text.chars().last().filter(|c| c.is_alphanumeric()) {
        let stop = full_stop(last);
        // Text spaced one character at a time, as Japanese is, keeps its `。` spaced too.
        if stop == '。' && text.chars().rev().nth(1) == Some(' ') {
            text.push(' ');
        }
        text.push(stop);
    }
    (text, frames_after_eos)
}
