// The exact Unigram + Metaspace + byte fallback profile in Phonon's
// tokenizer.json. No general tokenizer registry, regex engine or hub client.
// Raygent rejects NUL input, so the NUL-prefixed special tokens never match.
use ptts::Tokenizer;
use serde_json::{Value, json};
use std::collections::HashMap;

pub struct LocalTokenizer {
    vocab: Vec<(String, f64)>,
    ids: HashMap<String, u32>,
    bytes: u32,
    width: usize,
    unknown: f64,
}

impl LocalTokenizer {
    pub fn load(data: &[u8], bins: usize) -> Result<Self, Box<dyn std::error::Error>> {
        let mut root: Value = serde_json::from_slice(data)?;
        let space =
            json!({"type":"Metaspace", "replacement":"▁", "prepend_scheme":"always", "split":true});
        if root["normalizer"] != json!({"type":"Prepend","prepend":"▁"})
            || root["pre_tokenizer"] != space
            || root["decoder"]
                != json!({"type":"Sequence","decoders":[space,{"type":"ByteFallback"},{"type":"Fuse"}]})
            || !root["post_processor"].is_null()
            || !root["padding"].is_null()
            || !root["truncation"].is_null()
            || root["model"]["type"] != "Unigram"
            || root["model"]["unk_id"] != 0
            || root["model"]["byte_fallback"] != true
        {
            return Err("unsupported tokenizer profile".into());
        }
        let vocab: Vec<(String, f64)> = serde_json::from_value(root["model"]["vocab"].take())?;
        let width = vocab.iter().map(|(p, _)| p.len()).max().unwrap_or(0);
        if vocab.len() != bins || bins > 65536 || width > 128 || width == 0 {
            return Err("invalid vocabulary".into());
        }
        for special in root["added_tokens"]
            .as_array()
            .ok_or("missing special tokens")?
        {
            let id = special["id"].as_u64().ok_or("missing id")? as usize;
            let piece = &vocab.get(id).ok_or("invalid special token")?.0;
            if special["special"] != true
                || !piece.starts_with('\0')
                || special["content"] != *piece
            {
                return Err("unsupported special token".into());
            }
        }
        let ids: HashMap<_, _> = vocab
            .iter()
            .enumerate()
            .map(|(i, (p, _))| (p.clone(), i as u32))
            .collect();
        let bytes = *ids.get("<0x00>").ok_or("missing byte tokens")?;
        if (0..=255).any(|b| ids.get(&format!("<0x{b:02X}>")) != Some(&(bytes + b))) {
            return Err("invalid byte tokens".into());
        }
        let unknown = vocab.iter().map(|p| p.1).fold(0.0, f64::min) - 10.;
        Ok(Self {
            vocab,
            ids,
            bytes,
            width,
            unknown,
        })
    }

    // Highest scoring segmentation for a single metaspace-delimited word.
    // Scan left to right. Ties keep the earlier starting piece, like HF.
    fn word(&self, word: &str, ids: &mut Vec<u32>) {
        let mut best = vec![(f64::NEG_INFINITY, 0, 0); word.len() + 1];
        best[0].0 = 0.0;
        for (i, ch) in word.char_indices() {
            let limit = (i + self.width).min(word.len());
            let first = i + ch.len_utf8();
            let mut found = false;
            for j in first..=limit {
                if let Some(&id) = word.get(i..j).and_then(|s| self.ids.get(s)) {
                    let score = best[i].0 + self.vocab[id as usize].1;
                    if score > best[j].0 {
                        best[j] = (score, i, id);
                    }
                    found |= j == first;
                }
            }
            if !found && best[i].0 + self.unknown > best[first].0 {
                best[first] = (best[i].0 + self.unknown, i, 0);
            }
        }
        let start = ids.len();
        let mut j = word.len();
        while j != 0 {
            let (_, i, id) = best[j];
            if id == 0 {
                ids.extend(
                    word.as_bytes()[i..j]
                        .iter()
                        .rev()
                        .map(|b| self.bytes + *b as u32),
                );
            } else {
                ids.push(id);
            }
            j = i;
        }
        ids[start..].reverse();
    }
}

impl Tokenizer for LocalTokenizer {
    fn encode(&self, text: &str) -> xn::Result<Vec<u32>> {
        if text.contains('\0') {
            xn::bail!("invalid input")
        }
        let mut ids = Vec::new();
        if !text.is_empty() {
            for word in text.split([' ', '▁']) {
                self.word(&format!("▁{word}"), &mut ids);
            }
        }
        Ok(ids)
    }

    fn decode(&self, ids: &[u32]) -> xn::Result<String> {
        let mut out = String::new();
        let mut bytes = vec![];
        let flush = |bytes: &mut Vec<u8>, out: &mut String| {
            if let Ok(s) = std::str::from_utf8(bytes) {
                out.push_str(s);
            } else {
                out.extend(std::iter::repeat_n('\u{fffd}', bytes.len()));
            }
            bytes.clear();
        };
        for (i, &id) in ids.iter().enumerate() {
            if (self.bytes..self.bytes + 256).contains(&id) {
                bytes.push((id - self.bytes) as u8);
            } else {
                flush(&mut bytes, &mut out);
                let Some((piece, _)) = self.vocab.get(id as usize) else {
                    xn::bail!("invalid token")
                };
                if !piece.starts_with('\0') {
                    out.push_str(&piece.replace('▁', if i == 0 { "" } else { " " }));
                }
            }
        }
        flush(&mut bytes, &mut out);
        Ok(out)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{self, BufRead};

    // Golden vectors from tokenizers 0.23.1 (encode without special tokens,
    // decode skipping special tokens), run against the actual checkpoint.
    #[test]
    fn pinned_unigram() {
        let Ok(path) = std::env::var("RAYGENT_TOKENIZER") else {
            return;
        };
        let tok = LocalTokenizer::load(&std::fs::read(path).unwrap(), 4000).unwrap();
        for (text, expected) in [
            (
                "Wait, really? Well, I thought you'd call on Friday, not today. I'm glad you did.",
                &[
                    3731, 661, 660, 739, 691, 888, 661, 666, 660, 843, 674, 669, 664, 706, 962,
                    689, 660, 2690, 661, 702, 976, 663, 666, 664, 684, 2701, 669, 826, 663,
                ][..],
            ),
            (
                "   hello there!   ",
                &[660, 660, 660, 2229, 805, 715, 1367, 660, 660, 660][..],
            ),
            (
                "café 🐈‍⬛  ☺",
                &[
                    723, 2758, 1053, 660, 644, 563, 548, 540, 630, 532, 545, 630, 576, 559, 660,
                    660, 630, 556, 590,
                ][..],
            ),
        ] {
            assert_eq!(tok.encode(text).unwrap(), expected);
            assert_eq!(tok.decode(expected).unwrap(), text);
        }
        assert!(tok.encode("\0").is_err());
        if let Ok(reference) = std::env::var("RAYGENT_TOKENIZER_REFERENCE") {
            let f = std::fs::File::open(reference).unwrap();
            for line in io::BufReader::new(f).lines() {
                let (text, ids, decoded): (String, Vec<u32>, String) =
                    serde_json::from_str(&line.unwrap()).unwrap();
                assert_eq!(tok.encode(&text).unwrap(), ids, "encode: {text}");
                assert_eq!(tok.decode(&ids).unwrap(), decoded, "decode: {text}");
            }
        }
    }
}
