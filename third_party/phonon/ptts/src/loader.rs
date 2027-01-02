// Modified for Raygent. See third_party/phonon/README.md.
//! Reading checkpoints and voice embeddings off disk.
//!
use crate::tts_model::TTSConfig;
use crate::{Error, Result};
use std::collections::HashMap;
use xn::nn::{Linear, Path, VB};
use xn::{Backend, BackendQ, Tensor, WithDTypeF};

/// Maps upstream checkpoint names onto the names this crate's modules expect, dropping the
/// tensors the runtime has no use for.
pub fn remap_key(name: &str) -> Option<String> {
    // Skip keys we don't need.
    if name.contains("flow.w_s_t")
        || name.contains("quantizer.vq")
        || name.contains("quantizer.logvar_proj")
    {
        return None;
    }

    let mut name = name.to_string();

    // Order matters: more specific replacements first.
    name = name.replace(
        "flow_lm.condition_provider.conditioners.speaker_wavs.output_proj.weight",
        "flow_lm.speaker_proj_weight",
    );
    name = name.replace(
        "flow_lm.condition_provider.conditioners.transcript_in_segment.",
        "flow_lm.conditioner.",
    );
    name = name.replace("flow_lm.backbone.", "flow_lm.transformer.");
    name = name.replace("flow_lm.flow.", "flow_lm.flow_net.");
    name = name.replace("mimi.model.", "mimi.");

    Some(name)
}

/// Tensors that [`crate::tts_model::TTSModel::load`] legitimately leaves untouched: the encoder
/// side is only pulled in later by `MimiEnc::load`, and the quantizer is replaced by a dummy
/// one.
///
/// Pass to `check_all_used_with_ignore` so a genuinely unused tensor is still an error.
pub fn is_unused_by_tts_model(name: &str) -> bool {
    name == "flow_lm.condition_provider.conditioners.speaker_wavs.learnt_padding"
        || name.starts_with("mimi.quantizer")
        || name.starts_with("mimi.encoder")
        || name.starts_with("speaker_mimi")
        || name.starts_with("mimi_speaker.encoder.")
        || name.starts_with("mimi_speaker.encoder_transformer.")
        || name.starts_with("mimi_speaker.downsample.")
        // A prefix, not the single `conv.conv.weight` the examples used to name: the ws-server
        // already matched it this way, and taking the union keeps every caller as permissive as
        // it was.
        || name.starts_with("mimi.downsample.")
}

/// Raygent only opens the digest-pinned local GGUF checkpoint.
pub fn load_weights<Q: BackendQ>(path: &std::path::Path, dev: &Q::B) -> Result<Path<Q::B>> {
    let reader = std::io::BufReader::new(std::fs::File::open(path)?);
    Ok(VB::load_gguf_with_key_map(reader, dev.clone(), remap_key)?.root())
}

/// Name of the speaker projection weight, as [`remap_key`] spells it.
pub const SPEAKER_PROJ_WEIGHT: &str = "flow_lm.speaker_proj_weight";

/// The checkpoint's speaker projection, when it has one: the linear map from speaker-Mimi
/// latents (`speaker_mimi_cfg().encoder_latent_dim()` wide) to the flow LM's `d_model`. It turns
/// stored `speaker_wavs` latents into the voice embedding the flow LM is conditioned on, see
/// [`load_voice_emb`]. Kept in f32 like the embeddings it produces.
pub fn load_speaker_proj<B: Backend>(
    vb: &Path<B>,
    cfg: &TTSConfig,
) -> Result<Option<Linear<f32, B>>> {
    if !vb.contains(SPEAKER_PROJ_WEIGHT) {
        return Ok(None);
    }
    let shape = (
        cfg.flow_lm.d_model,
        cfg.speaker_mimi_cfg().encoder_latent_dim(),
    );
    let weight = vb.tensor(SPEAKER_PROJ_WEIGHT, shape)?;
    Ok(Some(Linear::new(weight)))
}

/// The pinned catalog contains exactly one 1×512×125 f32 tensor and a
/// 128-byte JSON header. Do not interpret user-provided offsets, dimensions
/// or filenames. Keeping this single profile removes the generic serializer
/// and its memory mapping and ownership dependencies.
pub fn load_voice_emb<B: Backend>(
    path: &std::path::Path,
    embeddings_ext: Option<&[String]>,
    speaker_proj: Option<&Linear<f32, B>>,
    dev: &B,
) -> Result<Tensor<f32, B>> {
    use std::io::Read;
    const SIZE: usize = 8 + 128 + 512 * 125 * 4;
    let mut file = std::fs::File::open(path)?;
    let mut bytes = vec![0; SIZE];
    file.read_exact(&mut bytes)?;
    if file.read(&mut [0])? != 0 || bytes[..8] != 128u64.to_le_bytes() {
        return Err(Error::msg("wrong catalog file size"));
    }
    let header: serde_json::Value = serde_json::from_slice(&bytes[8..136]).map_err(Error::msg)?;
    if header
        != serde_json::json!({
            "speaker_wavs": {"dtype":"F32", "shape":[1,512,125], "data_offsets":[0,256000]},
            "__metadata__":{"sig":"ba7a5a45","epoch":"300"}
        })
        || !embeddings_ext.is_some_and(|ext| ext.iter().any(|s| s == "ba7a5a45@300"))
    {
        return Err(Error::msg("incompatible speaker data"));
    }
    let data: Vec<f32> = bytes[136..]
        .chunks_exact(4)
        .map(|n| f32::from_le_bytes([n[0], n[1], n[2], n[3]]))
        .collect();
    if !data.iter().all(|n| n.is_finite()) {
        return Err(Error::msg("non-finite speaker data"));
    }
    let tensor = Tensor::from_vec(data, (1, 512, 125), dev)?;
    // Gradium speaker projection: [1, channels, frames] -> [1, frames, channels].
    let latents = tensor.transpose(1, 2)?.contiguous()?;
    let Some(proj) = speaker_proj else {
        return Err(Error::msg("missing speaker projection"));
    };
    if latents.dim(2usize)? != proj.weight().dims()[1] {
        return Err(Error::msg("wrong speaker channel count"));
    }
    proj.forward(&latents)
}

pub fn load_conditions<T: WithDTypeF, B: Backend>(
    vb: &Path<B>,
    cfg: &TTSConfig,
    values: &HashMap<String, String>,
) -> Result<Option<Tensor<T, B>>> {
    let vb = vb.pp("flow_lm.condition_provider.conditioners");
    Ok(crate::conditioners::load_summed_conditions(
        &vb, cfg, values,
    )?)
}
