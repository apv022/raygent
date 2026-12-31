// A single offline process for the selected runner. No files, network or shell.
// Each line is "mode byte_count vocabulary\n", followed by exact PCM16 bytes.
// P starts a preview, A appends a verified suffix, F fully re-decodes a turn.
use std::io::{self, BufRead, Read, Write};
use tinyasr::{Event, Files, Models, Session, Transcription, Word};

const LIMIT: usize = 45 * 32000;

fn append(text: &mut String, words: Vec<Word>) {
    for w in words {
        if !text.is_empty() && !w.join { text.push(' '); }
        text.push_str(&w.text);
    }
}

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let mut m = Models::load(Files {
        asr: include_bytes!(env!("RAYGENT_ASR")),
        vad: include_bytes!(env!("RAYGENT_VAD")),
    })?;
    let threads = std::env::args().nth(1).ok_or("threads")?.parse::<usize>()?;
    m.set_threads(threads.clamp(1,4));
    let mut input = io::stdin().lock();
    let mut output = io::stdout().lock();
    let (mut session, mut committed, mut partial, mut used) =
        (None, String::new(), String::new(), 0usize);
    loop {
        let mut line = String::new();
        if input.by_ref().take(1024).read_line(&mut line)? == 0 { return Ok(()); }
        let mut fields = line.strip_suffix('\n').ok_or("line")?.splitn(3,' ');
        let mode = fields.next().ok_or("mode")?;
        let n = fields.next().ok_or("length")?.parse::<usize>()?;
        let prompt = fields.next().ok_or("prompt")?;
        if n == 0 || n > LIMIT || n%2 != 0 { return Err("invalid PCM".into()); }
        let mut buf = vec![0; n];
        input.read_exact(&mut buf)?;
        let pcm: Vec<_> = buf.chunks_exact(2).map(|b| i16::from_le_bytes([b[0],b[1]]) as f32 / 32768.).collect();
        if mode != "A" {
            session = None;
            committed.clear();
            partial.clear();
            used = 0;
        }
        used += n;
        if used > LIMIT { return Err("too long".into()); }
        let mut text = String::new();
        match mode {
            "F" => {
                let mut f = Transcription::new(&m,"en",4)?;
                // This is a bounded list from voice.Prompt, not prose. Include
                // spoken spacing variants already recognized by voice.Canonical.
                let mut names: Vec<_> = prompt.trim_end_matches('.').split(", ").collect();
                names.extend(["Sol Drive", "Ray Gent"]);
                f.set_context_phrases(&names, 3.5);
                for chunk in pcm.chunks(16000) {
                    f.push(chunk);
                    for words in f.by_ref() { append(&mut text,words); }
                }
                f.finish();
                for words in f { append(&mut text,words); }
            }
            "P" | "A" => {
                if mode == "P" { session = Some(Session::new(&m,"en",Default::default())?); }
                let s = session.as_mut().ok_or("no session")?;
                for chunk in pcm.chunks(320) {
                    for event in s.push(chunk) {
                        match event {
                            Event::Commit(words) => { append(&mut committed, words); partial.clear(); }
                            Event::Partial{open,tail} => {
                                partial.clear();
                                append(&mut partial,open);
                                append(&mut partial,tail);
                            }
                            Event::Replace(words) => { committed.clear(); append(&mut committed,words); partial.clear(); }
                            Event::Eou{..} => {}
                        }
                    }
                }
                text.push_str(&committed);
                if !partial.is_empty() { text.push(' '); text.push_str(&partial); }
            }
            _ => return Err("mode".into())
        }
        if text.len()>8192 { return Err("output".into()); }
        writeln!(output,"{}",text.split_whitespace().collect::<Vec<_>>().join(" "))?;
        output.flush()?;
    }
}
