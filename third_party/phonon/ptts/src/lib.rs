// Modified for Raygent. See third_party/phonon/README.md.
//! Raygent's CPU-only Phonon inference core. See ../../README.md.
mod conditioners;
pub mod conv;
mod dummy_quantizer;
pub mod flow_lm;
mod layer_scale;
pub mod loader;
pub mod mimi;
mod mlp;
pub mod plan;
pub mod preprocess;
mod q8;
mod resample;
mod rope;
pub mod seanet;
pub mod synth;
pub mod transformer;
pub mod tts_model;

pub use xn::{Error, Result};

pub trait Tokenizer {
    fn encode(&self, text: &str) -> xn::Result<Vec<u32>>;
    fn decode(&self, tokens: &[u32]) -> xn::Result<String>;
}
