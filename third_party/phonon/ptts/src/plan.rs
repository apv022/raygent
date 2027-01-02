// Modified for Raygent. See third_party/phonon/README.md.
//! Generation policy: how many frames to run, how much KV budget to reserve, and
//! when to stop.
//!
//! The local worker keeps the upstream text limits, fade-in and EOS countdown.

use crate::Tokenizer;
use crate::preprocess::Normalize;
use crate::tts_model::{prepare_text_prompt, split_into_best_sentences};
use crate::{Error, Result};

/// Extra KV-cache entries reserved on top of the text tokens and the generated
/// frames, covering the voice-prompt frames (~125 at 12.5Hz for a 10s prompt)
/// plus slack.
pub const PROMPT_SEQ_HEADROOM: usize = 512;

/// The most text tokens a chunk may have after [`fit`] cuts an oversized sentence, whatever
/// room a fixed budget leaves. Normal sentence grouping targets 50 tokens by default; that
/// target does not split a sentence on its own.
///
/// A chunk much longer than this outruns the length of speech the model learnt to say in one
/// go: it stops near that length anyway and skips words to get there.
pub const MAX_FIT_TOKENS: usize = 200;

/// Frames of audio to generate for a text prompt of `num_tokens` tokens.
///
/// Roughly three tokens per second of speech, plus two seconds of slack,
/// converted to frames at the codec frame rate. This is an upper bound: normal
/// generation stops earlier, when the model signals EOS (see [`EosPolicy`]).
///
/// `frame_rate` comes from `TTSConfig::mimi.frame_rate`. The frontends all
/// hardcoded `12.5`, which silently assumed the shipped config.
pub fn frame_budget(num_tokens: usize, frame_rate: f64) -> usize {
    ((num_tokens as f64 / 3.0 + 2.0) * frame_rate).ceil() as usize
}

/// KV-cache length to allocate for a single text chunk: its text tokens, the
/// frames it may generate, and [`PROMPT_SEQ_HEADROOM`] for the voice prompt.
///
/// A state is allocated once and reused across chunks, so callers with several
/// chunks should allocate the max over all of them.
pub fn seq_budget(num_tokens: usize, frame_budget: usize) -> usize {
    num_tokens + PROMPT_SEQ_HEADROOM + frame_budget
}

/// Tracks the tail of a generation: once the model reports EOS, a few more
/// frames are still emitted so the codec can close out the utterance cleanly.
///
/// `frames_after_eos` comes from [`crate::tts_model::prepare_text_prompt`] — 3
/// for very short prompts, 1 otherwise.
#[derive(Clone, Copy, Debug)]
pub struct EosPolicy {
    frames_after_eos: usize,
    countdown: Option<usize>,
}

impl EosPolicy {
    pub fn new(frames_after_eos: usize) -> Self {
        Self { frames_after_eos, countdown: None }
    }

    /// Records the EOS flag of the frame that was just generated and returns
    /// whether generation should stop now.
    ///
    /// Call this once per frame, *after* the frame has been handed to the
    /// decoder — the EOS frame itself is part of the output.
    pub fn should_stop(&mut self, is_eos: bool) -> bool {
        if is_eos && self.countdown.is_none() {
            self.countdown = Some(self.frames_after_eos);
        }
        match self.countdown.as_mut() {
            None => false,
            Some(0) => true,
            Some(countdown) => {
                *countdown -= 1;
                false
            }
        }
    }

    /// True once the model has signalled EOS, whether or not the tail has run out.
    pub fn saw_eos(&self) -> bool {
        self.countdown.is_some()
    }

    /// True if the next `should_stop` call is guaranteed to return `false` regardless of the
    /// upcoming frame's EOS flag (so an async GPU backend can overlap recording the following
    /// frame before blocking on this frame's readback with zero wasted work or RNG drift).
    pub fn has_guaranteed_next(&self) -> bool {
        match self.countdown {
            None => self.frames_after_eos > 0,
            Some(c) => c > 0,
        }
    }
}

/// Length of the fade-in at the start of each chunk's audio, in milliseconds.
pub const FADE_IN_MS: usize = 20;

/// Fades in the start of each chunk's audio.
///
/// The Mimi decoder starts every chunk from a blank state, and the first few milliseconds it
/// decodes from that state hold a short burst: a click in the silence before each sentence. The
/// speech itself starts well after the fade, so fading in removes the click and leaves the
/// speech alone.
///
/// `Synth` applies it itself; a frontend that decodes chunks on its own runs
/// each chunk's decoded audio through one, restarted wherever it resets the decoder.
#[derive(Clone, Debug)]
pub struct FadeIn {
    len: usize,
    pos: usize,
}

impl FadeIn {
    /// A fade of [`FADE_IN_MS`] at `sample_rate`, at the start of a chunk.
    pub fn new(sample_rate: usize) -> Self {
        Self { len: sample_rate * FADE_IN_MS / 1000, pos: 0 }
    }

    /// Start the fade again, for the next chunk.
    pub fn restart(&mut self) {
        self.pos = 0;
    }

    /// Fade in the next samples of the chunk, carrying on from where the last call stopped.
    pub fn apply(&mut self, pcm: &mut [f32]) {
        for sample in pcm.iter_mut().take(self.len.saturating_sub(self.pos)) {
            let t = self.pos as f32 / self.len as f32;
            *sample *= 0.5 - 0.5 * (std::f32::consts::PI * t).cos();
            self.pos += 1;
        }
    }
}

/// One piece of the text, ready to prompt the model with.
///
/// Built by [`chunks`] or [`Chunk::new`], so the budgets always match the tokens.
#[derive(Clone, Debug)]
#[non_exhaustive]
pub struct Chunk {
    /// The piece of normalized text, before [`crate::tts_model::prepare_text_prompt`]; empty
    /// for a chunk built from tokens alone.
    pub text: String,
    pub tokens: Vec<u32>,
    /// The tail [`EosPolicy`] runs after the model signals the end.
    pub frames_after_eos: usize,
    /// The most frames this chunk may generate, from [`frame_budget`].
    pub frame_budget: usize,
}

impl Chunk {
    /// Prepare and tokenize one piece of already normalized text.
    pub fn new(text: String, tokenizer: &dyn Tokenizer, frame_rate: f64) -> Result<Self> {
        let (prepared, frames_after_eos) = prepare_text_prompt(&text);
        let tokens = tokenizer.encode(&prepared)?;
        let frame_budget = frame_budget(tokens.len(), frame_rate);
        Ok(Self { text, tokens, frames_after_eos, frame_budget })
    }

    /// The KV-cache length this chunk needs, from [`seq_budget`].
    pub fn seq_budget(&self) -> usize {
        seq_budget(self.tokens.len(), self.frame_budget)
    }
}

/// Split `text` into chunks the way every frontend does.
///
/// The whole input is normalized first, since that rewrites the characters the sentence
/// splitter looks for. Then whole sentences are grouped into chunks of up to `max_tokens`
/// tokens ([`split_into_best_sentences`]); a single sentence longer than that stays one chunk.
/// Each chunk is then prepared and tokenized on its own.
pub fn chunks(
    tokenizer: &dyn Tokenizer,
    text: &str,
    normalize: Normalize,
    max_tokens: usize,
    frame_rate: f64,
) -> Result<Vec<Chunk>> {
    let text = normalize.apply(text);
    let chunks = split_into_best_sentences(tokenizer, &text, Some(max_tokens))?
        .into_iter()
        .map(|text| Chunk::new(text, tokenizer, frame_rate))
        .collect::<Result<Vec<_>>>()?;
    if chunks.is_empty() {
        return Err(Error::msg("nothing to synthesize: the text is empty"));
    }
    Ok(chunks)
}

/// Cut every chunk of more than `max` tokens until each piece fits, keeping their order.
///
/// [`chunks`] never cuts inside a sentence. A caller with a fixed KV budget, or a fixed number of
/// prompt rows, cuts what is left over with this, and should keep `max` at or under
/// [`MAX_FIT_TOKENS`].
///
/// A chunk is cut at the sentence end nearest its middle, if it holds more than one sentence.
/// Otherwise it is cut after the comma, semicolon or colon nearest its middle. Either way each
/// side must keep a quarter of `max`: a piece of a few words reads badly. A piece cut after a
/// comma keeps it, so [`prepare_text_prompt`] does not end it with a full stop, and the model does
/// not read it as a finished sentence. A sentence with no such mark is cut at the word nearest its
/// middle, and that piece does get the full stop. Every piece starts with a capital letter, but
/// otherwise holds the same words the sentence did. A single word longer than `max`, such as a
/// long run of digits, is cut between its characters. Only a single character longer than `max`
/// is left as it is, for the caller to refuse.
pub fn fit(
    chunks: Vec<Chunk>,
    max: usize,
    tokenizer: &dyn Tokenizer,
    frame_rate: f64,
) -> Result<Vec<Chunk>> {
    fit_with_word_limit(chunks, max, max, tokenizer, frame_rate)
}

/// Cut chunks toward `max` tokens while keeping a single word intact when it fits
/// `word_limit`. Use this when the model accepts a longer word than the preferred
/// chunk size. The result may contain single-word chunks over `max`, but never over
/// `word_limit` unless even one character is too large.
pub fn fit_with_word_limit(
    chunks: Vec<Chunk>,
    max: usize,
    word_limit: usize,
    tokenizer: &dyn Tokenizer,
    frame_rate: f64,
) -> Result<Vec<Chunk>> {
    let word_limit = word_limit.max(max);
    let mut fitted = Vec::with_capacity(chunks.len());
    let mut todo: Vec<Chunk> = chunks.into_iter().rev().collect();
    while let Some(chunk) = todo.pop() {
        if chunk.tokens.len() <= max {
            fitted.push(chunk);
            continue;
        }
        let words: Vec<&str> = chunk.text.split_whitespace().collect();
        let halves = if words.len() >= 2 {
            let (a, b) = words.split_at(cut(&words, max.div_ceil(4), tokenizer)?);
            [a.join(" "), b.join(" ")]
        } else {
            if chunk.tokens.len() <= word_limit {
                fitted.push(chunk);
                continue;
            }
            let word = chunk.text.trim();
            match word.char_indices().nth(word.chars().count() / 2) {
                Some((mid, _)) if mid > 0 => [word[..mid].to_string(), word[mid..].to_string()],
                _ => {
                    fitted.push(chunk);
                    continue;
                }
            }
        };
        for half in halves.into_iter().rev() {
            todo.push(Chunk::new(half, tokenizer, frame_rate)?);
        }
    }
    Ok(fitted)
}

/// Cut chunks to `max` tokens and reject a piece that cannot be split further.
///
/// Call this before sizing a KV cache from the chunks. [`fit`] leaves a single oversized character
/// untouched so callers with their own fixed prompt limit can report an appropriate error.
pub fn fit_or_error(
    chunks: Vec<Chunk>,
    max: usize,
    tokenizer: &dyn Tokenizer,
    frame_rate: f64,
) -> Result<Vec<Chunk>> {
    let chunks = fit(chunks, max, tokenizer, frame_rate)?;
    if let Some(chunk) = chunks.iter().find(|chunk| chunk.tokens.len() > max) {
        return Err(Error::msg(format!(
            "a text chunk is {} tokens and cannot fit the {max}-token limit; shorten or split it",
            chunk.tokens.len()
        )));
    }
    Ok(chunks)
}

/// Where to cut `words`, as the number of words before the cut: after the sentence end nearest
/// the middle in tokens that leaves `min_side` tokens on each side, else after such a clause mark,
/// else after the word nearest the middle. Takes at least two words, and always leaves at least
/// one on each side.
fn cut(words: &[&str], min_side: usize, tokenizer: &dyn Tokenizer) -> Result<usize> {
    // `ends[i]` is the number of tokens in `words[..=i]`.
    let mut ends = Vec::with_capacity(words.len());
    let mut total = 0;
    for word in words {
        total += tokenizer.encode(word)?.len();
        ends.push(total);
    }
    let inner = || ends[..words.len() - 1].iter().copied().enumerate();
    let imbalance = |&(_, end): &(usize, usize)| end.abs_diff(total - end);
    // A mark can sit inside closing quotes or brackets: `"yes,"`, `“yes,”`, `oui,»`.
    let closers = ['"', '\'', ')', ']', '”', '’', '»', '」', '』', '）'];
    let after = |marks: &[char]| {
        inner()
            .filter(|&(i, end)| {
                words[i].trim_end_matches(closers).ends_with(marks)
                    && end >= min_side
                    && total - end >= min_side
            })
            .min_by_key(imbalance)
    };
    let (i, _) = after(&['.', '!', '?', '。', '！', '？', '।', '؟'])
        .or_else(|| after(&[',', ';', ':', '、', '，', '；', '：', '،', '؛']))
        .or_else(|| inner().min_by_key(imbalance))
        .ok_or_else(|| Error::msg("nothing to cut: fewer than two words"))?;
    Ok(i + 1)
}

/// The most text tokens one chunk can have when `room` KV slots are left after the voice prompt:
/// the largest `n` with `n + frame_budget(n, frame_rate) <= room`.
pub fn max_tokens_for(room: usize, frame_rate: f64) -> usize {
    (0..=room).rev().find(|&n| n + frame_budget(n, frame_rate) <= room).unwrap_or(0)
}
