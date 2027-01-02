// Modified for Raygent. See third_party/phonon/README.md.
//! Gradium ptts 0.10.2's inline CPU path, specialized for the local q8
//! checkpoint and catalog. Keep one model and one primed speaker prefix.
//! The caller consumes each Mimi frame synchronously, with backpressure.
use crate::flow_lm::{FlowLMState, NormalRng, StepInput};
use crate::loader;
use crate::plan::{self, EosPolicy, FadeIn};
use crate::preprocess::Lang;
use crate::tts_model::{MAX_TOKENS_PER_CHUNK, TTSConfig, TTSModel, TTSState};
use crate::{Error, Result, Tokenizer};
use std::collections::HashMap;
use std::path::Path;
use xn::quantized::Q80F32 as Q;
use xn::{BackendQ, Tensor};

type Device = <Q as BackendQ>::B;

struct Speaker {
    name: String,
    prefix: TTSState<Q>,
    prompt: usize,
}

pub struct Synth {
    model: TTSModel<Q>,
    config: TTSConfig,
    lang: Lang,
    conditions: Option<Tensor<f32, Device>>,
    speaker: Option<Speaker>,
}

impl Synth {
    pub fn load(
        config: TTSConfig,
        path: &Path,
        lang: Lang,
        tokenizer: Box<dyn Tokenizer + Send + Sync>,
    ) -> Result<Self> {
        if !config.takes_voice_prompt() || !config.voices.is_empty() {
            return Err(Error::msg("a checkpoint with external voices is required"));
        }
        let mut values = HashMap::new();
        if config.conditioners.iter().any(|c| c.name() == "lang") {
            values.insert("lang".to_string(), lang.as_str().to_string());
        }
        let vb = loader::load_weights::<Q>(path, &xn::CPU)?;
        let model = TTSModel::<Q>::load(&vb, tokenizer, &config, &values)?;
        let conditions = loader::load_conditions(&vb, &config, &values)?;
        vb.check_all_used_with_ignore(loader::is_unused_by_tts_model)?;
        Ok(Self {
            model,
            config,
            lang,
            conditions,
            speaker: None,
        })
    }

    pub fn select(&mut self, name: &str, path: &Path) -> Result<()> {
        if self.speaker.as_ref().is_some_and(|s| s.name == name) {
            return Ok(());
        }
        let emb = loader::load_voice_emb(
            path,
            self.config.embeddings_ext.as_deref(),
            self.model.speaker_proj(),
            &xn::CPU,
        )?;
        let prompt = emb.dim(1usize)?;
        if prompt == 0 {
            return Err(Error::msg("empty speaker embedding"));
        }
        let frames = self.model.voice_prompt_len(prompt);
        let mut prefix = self.model.init_flow_lm_state(1, frames)?;
        prefix.flow_lm_state.conditions = self.conditions.clone();
        self.model.prompt_audio(&mut prefix, &emb)?;
        self.speaker = Some(Speaker {
            name: name.into(),
            prefix,
            prompt,
        });
        Ok(())
    }

    /// The same normalization, chunk budget, sampling and stopping rules as
    /// Synth::stream_with in inline mode. False from emit means cancellation.
    pub fn stream(
        &self,
        text: &str,
        seed: u64,
        temperature: f32,
        mut emit: impl FnMut(&[f32]) -> std::io::Result<bool>,
    ) -> Result<()> {
        let speaker = self
            .speaker
            .as_ref()
            .ok_or_else(|| Error::msg("missing voice"))?;
        let tokenizer = self
            .model
            .flow_lm
            .conditioner
            .tokenizer
            .as_deref()
            .ok_or_else(|| Error::msg("missing tokenizer"))?;
        let rate = self.config.mimi.frame_rate;
        let chunks = plan::chunks(
            tokenizer,
            text,
            self.lang.into(),
            MAX_TOKENS_PER_CHUNK,
            rate,
        )?;
        let chunks = plan::fit_or_error(chunks, plan::MAX_FIT_TOKENS, tokenizer, rate)?;
        let text_budget = chunks
            .iter()
            .map(|c| c.tokens.len() + c.frame_budget)
            .max()
            .unwrap_or(0);
        let budget = text_budget + speaker.prompt.max(plan::PROMPT_SEQ_HEADROOM);
        let prefix = &speaker.prefix.flow_lm_state;
        let mut rng = NormalRng::new(temperature, seed)?;
        for chunk in chunks {
            // Never generate into the cached prefix. Its filled positions are
            // copied into fresh KV storage for each new chunk.
            let transformer = prefix.transformer_state.with_seq_budget(budget)?;
            let mut state = TTSState {
                flow_lm_state: FlowLMState::new(transformer, prefix.conditions.clone()),
            };
            self.model.prompt_text_and_bos(&mut state, &chunk.tokens)?;
            let mut mimi = self.model.init_mimi_state(1)?;
            let mut fade = FadeIn::new(self.model.sample_rate());
            let mut eos = EosPolicy::new(chunk.frames_after_eos);
            let mut prev = None;
            for _ in 0..chunk.frame_budget {
                let input = match &prev {
                    None => StepInput::Bos { batch: 1 },
                    Some(t) => StepInput::Latent(t),
                };
                let (next, stop) = self.model.generate_step(&mut state, input, &mut rng)?;
                let mut pcm = self.model.decode_latent(&next, &mut mimi)?.to_vec()?;
                fade.apply(&mut pcm);
                if !emit(&pcm)? {
                    return Ok(());
                }
                if eos.should_stop(stop) {
                    break;
                }
                prev = Some(next);
            }
        }
        Ok(())
    }
}
