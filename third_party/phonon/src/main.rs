// Raygent's private, one-request-at-a-time CPU worker. The parent verifies
// local assets and sets the pack directory. The worker bounds its CPU pool.
// stdin: little-endian byte count, 16 ASCII catalog ID bytes and UTF-8 text.
// The ID alone checks compatibility. Zero cancels the last request.
// stdout: repeated little-endian byte count and mono PCM16LE at 24000 Hz.
// Zero terminates a request, including after cancellation.
// A malformed request or synthesis failure closes the pipe, never a short
// "successful" utterance. There is no text or telemetry on either output.
mod tokenizer;

use ptts::preprocess::Lang;
use ptts::synth::Synth;
use ptts::tts_model::TTSConfig;
use std::io::{self, Read, Write};
use std::path::Path;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, mpsc};
use tokenizer::LocalTokenizer;

type Result<T> = std::result::Result<T, Box<dyn std::error::Error>>;

const ID: usize = 16;
const MAX_TEXT: usize = 1800;
const SEED: u64 = 4_242_424_242_424_242;
const SAMPLES: usize = 1920; // 80 ms at the model's 12.5 fps

fn load(lang: Lang) -> Result<Synth> {
    let config: TTSConfig = serde_json::from_slice(&std::fs::read("config.json")?)?;
    if config.mimi.sample_rate != 24000
        || config.mimi.channels != 1
        || config.mimi.frame_rate != 12.5
        || config.closed_voices()
        || !config.languages.iter().any(|s| s == lang.as_str())
        || !config
            .embeddings_ext
            .as_ref()
            .is_some_and(|ext| ext.iter().any(|s| s == "ba7a5a45@300"))
    {
        return Err("incompatible pack".into());
    }
    let tokenizer = LocalTokenizer::load(&std::fs::read("tokenizer.json")?, config.flow_lm.n_bins)?;
    Ok(Synth::load(
        config,
        Path::new("model.q8.gguf"),
        lang,
        Box::new(tokenizer),
    )?)
}

struct Job {
    id: String,
    text: String,
    cancel: Arc<AtomicBool>,
}

fn input(mut reader: impl Read, tx: mpsc::SyncSender<Job>) -> Result<()> {
    let mut active = Arc::new(AtomicBool::new(false));
    loop {
        let mut len = [0; 4];
        reader.read_exact(&mut len)?;
        let size = u32::from_le_bytes(len) as usize;
        if size == 0 {
            active.store(true, Ordering::Release);
            continue;
        }
        if !(ID..=ID + MAX_TEXT).contains(&size) {
            return Err("invalid length".into());
        }
        let mut payload = vec![0; size];
        reader.read_exact(&mut payload)?;
        if !payload[..ID]
            .iter()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_'))
        {
            return Err("invalid catalog ID".into());
        }
        let text = String::from_utf8(payload.split_off(ID))?;
        if (!text.is_empty() && text.trim().is_empty()) || text.contains('\0') {
            return Err("invalid text".into());
        }
        active = Arc::new(AtomicBool::new(false));
        tx.send(Job {
            id: String::from_utf8(payload)?,
            text,
            cancel: active.clone(),
        })?;
    }
}

fn speak(tts: &mut Synth, job: Job, out: &mut impl Write) -> Result<()> {
    let file = format!("voices/{}.safetensors", job.id);
    if !job.cancel.load(Ordering::Acquire) {
        tts.select(&job.id, Path::new(&file))?;
    }
    if !job.text.is_empty() && !job.cancel.load(Ordering::Acquire) {
        let mut buf = [0; SAMPLES * 2];
        tts.stream(&job.text, SEED, 0.3, |frame| {
            if job.cancel.load(Ordering::Acquire) {
                return Ok(false);
            }
            for chunk in frame.chunks(SAMPLES) {
                for (sample, dst) in chunk.iter().zip(buf.chunks_exact_mut(2)) {
                    if !sample.is_finite() {
                        return Err(io::Error::new(io::ErrorKind::InvalidData, "invalid audio"));
                    }
                    dst.copy_from_slice(&((sample * 32768.0).round() as i16).to_le_bytes());
                }
                let len = chunk.len() * 2;
                out.write_all(&(len as u32).to_le_bytes())?;
                out.write_all(&buf[..len])?;
                out.flush()?;
            }
            Ok(true)
        })?;
    }
    out.write_all(&0u32.to_le_bytes())?;
    out.flush()?;
    Ok(())
}

fn run() -> Result<()> {
    let mut tts = load(std::env::args().nth(1).ok_or("missing language")?.parse()?)?;
    let (tx, rx) = mpsc::sync_channel(1);
    std::thread::spawn(move || {
        let _ = input(io::stdin().lock(), tx);
    });
    let mut out = io::BufWriter::new(io::stdout().lock());
    for job in rx {
        speak(&mut tts, job, &mut out)?;
    }
    Ok(())
}

fn main() {
    if let Err(err) = run() {
        eprintln!("Phonon unavailable: {err}");
        std::process::exit(1);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    const TOBY: &[u8] = b"dME3IWyZBvmh1n1q";

    fn request(data: &[u8]) -> Vec<u8> {
        let mut bytes = (data.len() as u32).to_le_bytes().to_vec();
        bytes.extend(data);
        bytes
    }

    #[test]
    fn cancellation_targets_only_the_previous_job() {
        let (tx, rx) = mpsc::sync_channel(2);
        let mut bytes = request(&[TOBY, b"First"].concat());
        bytes.extend(request(&[]));
        bytes.extend(request(TOBY));
        assert!(input(bytes.as_slice(), tx).is_err()); // EOF
        let first = rx.recv().unwrap();
        let second = rx.recv().unwrap();
        assert_eq!(first.text, "First");
        assert!(first.cancel.load(Ordering::Acquire));
        assert!(!second.cancel.load(Ordering::Acquire));
        assert!(second.text.is_empty());
        assert!(rx.recv().is_err());
    }

    #[test]
    fn invalid_frames_never_reach_the_model() {
        for data in [
            request(b"short"),
            request(b"../../../badpath"),
            request(&[TOBY, b"\0"].concat()),
            request(&[TOBY, b"\xff"].concat()),
            request(&[TOBY, b"   "].concat()),
            request(&vec![b'x'; ID + MAX_TEXT + 1]),
            u32::MAX.to_le_bytes().to_vec(),
            request(TOBY)[..8].to_vec(),
        ] {
            let (tx, rx) = mpsc::sync_channel(1);
            assert!(input(data.as_slice(), tx).is_err());
            assert!(rx.recv().is_err());
        }
    }
}
