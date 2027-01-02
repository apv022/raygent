// Modified for Raygent. See third_party/phonon/README.md.
//! Word-level rewrites run by [`super::normalize_text`], one whitespace-separated word at a
//! time. The first rule in [`RULES`] that claims a word wins, and rules are never chained.

use super::Lang;

mod abbreviations;
mod codes;
mod currency;
mod dashed_digits;
mod dates;
mod elongations;
mod emails;
mod french;
mod hindi;
mod japanese;
mod letters;
mod local_dates;
mod numbers;
mod phones;
mod times;
mod tlds;
mod urls;

pub(super) use currency::is_symbol as is_currency_symbol;

/// A rule: it rewrites a whole word in a language, or declines it.
type Rewrite = fn(&str, Lang) -> Option<String>;

/// A row of [`RULES`].
struct Rule {
    /// What the rule goes by in the frontends' `--rewrites` flag.
    name: &'static str,
    rewrite: Rewrite,
    /// Whether [`Rules::DEFAULT`] runs it.
    default: bool,
}

/// Every rule, in the order they are tried. Adding a rule is a module and a row here.
///
/// Phone numbers, times and dates are left out of the defaults, as the serving stack leaves them
/// out: "1/2" is as often a fraction as a date, and a run of digits as often a quantity as a phone
/// number. Numbers and times are the only rules that claim the same words, German ones like
/// "1.234", and numbers come first so that those read as a thousand rather than a time.
/// Swedish and Norwegian dates and times have a rule of their own, on by default, which reads
/// only the shapes that cannot be anything else.
const RULES: &[Rule] = &[
    Rule { name: "numbers", rewrite: numbers::numbers, default: true },
    Rule { name: "currency", rewrite: currency::currency, default: true },
    Rule { name: "dashed-digits", rewrite: dashed_digits::dashed_digits, default: true },
    Rule { name: "codes", rewrite: codes::codes, default: true },
    Rule { name: "emails", rewrite: emails::emails, default: true },
    Rule { name: "urls", rewrite: urls::urls, default: true },
    Rule { name: "abbreviations", rewrite: abbreviations::abbreviations, default: true },
    Rule { name: "elongations", rewrite: elongations::elongations, default: true },
    Rule { name: "local-dates", rewrite: local_dates::local_dates, default: true },
    // Claims only a whole text, in `rewrite_text`, never a word.
    Rule { name: "letters", rewrite: |_, _| None, default: true },
    Rule { name: "phones", rewrite: phones::phones, default: false },
    Rule { name: "times", rewrite: times::times, default: false },
    Rule { name: "dates", rewrite: dates::dates, default: false },
];

/// Which of the rewrite rules run, on top of the character normalization.
///
/// It travels on [`super::Normalize`] rather than beside it, so that callers which tokenize by
/// hand cannot pick up the language and forget the rules.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Rules(u32);

impl Rules {
    /// No rewrites: the character pass alone.
    pub const NONE: Self = Self(0);

    /// The rules that run unless a caller picks others: every rule but phone numbers, times and
    /// dates.
    pub const DEFAULT: Self = {
        let mut bits = 0;
        let mut i = 0;
        while i < RULES.len() {
            if RULES[i].default {
                bits |= 1 << i;
            }
            i += 1;
        }
        Self(bits)
    };

    /// Every rule this version implements.
    pub const ALL: Self = Self((1 << RULES.len()) - 1);
}

/// Parse the frontends' `--rewrites` flag: `default`, `all`, `none`, or a comma-separated list
/// of rule names.
impl std::str::FromStr for Rules {
    type Err = crate::Error;

    fn from_str(s: &str) -> crate::Result<Self> {
        match s.trim().to_lowercase().as_str() {
            "default" => Ok(Self::DEFAULT),
            "all" => Ok(Self::ALL),
            "none" | "off" => Ok(Self::NONE),
            list => list.split(',').try_fold(Self::NONE, |set, name| {
                match RULES.iter().position(|rule| rule.name == name.trim()) {
                    Some(i) => Ok(Self(set.0 | 1 << i)),
                    None => Err(crate::Error::msg(format!(
                        "unknown rewrite rule: {name}; expected default, all, none, or any of: {}",
                        RULES.iter().map(|rule| rule.name).collect::<Vec<_>>().join(", ")
                    ))),
                }
            }),
        }
    }
}

/// Rewrite `word` under `rules`, or `None` when no rule claims it.
pub fn rewrite_word(word: &str, lang: Lang, rules: Rules) -> Option<String> {
    // Egyptian spelling writes the final ي of a few common words as ى, which reads as another
    // word: "فى" (in) as "fa". Only words where ى cannot be meant.
    if lang == Lang::Ar {
        let (body, end) = split_suffix(word);
        let fixed = match body {
            "فى" => Some("في"),
            "الذى" => Some("الذي"),
            "التى" => Some("التي"),
            _ => None,
        };
        if let Some(fixed) = fixed {
            return Some(format!("{fixed}{end}"));
        }
    }
    // Japanese and Korean join a number to the word around it, "12345人", "5,000원입니다": the
    // rules read each run of digits inside such a word on its own. A Korean percentage is such a
    // word too, "2.5%", so that its decimal is read as one joined to a word is.
    if matches!(lang, Lang::Ja | Lang::Ko)
        && (!word.is_ascii() || (lang == Lang::Ko && word.contains('%')))
    {
        let marked = (lang == Lang::Ja && rules.has("numbers")).then(|| japanese::marks(word));
        let marked = marked.flatten();
        let word = marked.as_deref().unwrap_or(word);
        return codes::within(word, lang, rules)
            .or_else(|| rewrite_runs(word, lang, rules))
            .or(marked);
    }
    if lang == Lang::Ja {
        let ascii = japanese::ascii_word(word, rules.has("numbers"), rules.has("dashed-digits"));
        if ascii.is_some() {
            return ascii;
        }
    }
    // A plain run of seven digits or more on its own is a code there too.
    if matches!(lang, Lang::Ja | Lang::Ko) && rules.has("numbers") {
        let (body, end) = split_suffix(word);
        if body.len() >= 7 && all_digits(body) {
            return Some(format!("{}{end}", numbers::spell(body, lang)));
        }
    }
    claim(word, lang, rules)
}

/// Whether `word` is a month and a day with a point that names a Korean event, "3.1운동", "4.19
/// 혁명", "5.18 민주화운동", "6.25 전쟁", read as the event's name and not as a decimal.
fn korean_event(word: &str, next: Option<&&str>) -> bool {
    const EVENTS: &[&str] = &[
        "운동",
        "혁명",
        "전쟁",
        "사태",
        "항쟁",
        "민주",
        "선언",
        "정변",
        "사변",
        "쿠데타",
        "의거",
        "참사",
        "광복",
    ];
    let digits = word.bytes().take_while(|b| b.is_ascii_digit() || *b == b'.').count();
    let (date, tail) = word.split_at(digits);
    let Some((month, day)) = date.split_once('.') else { return false };
    let number = |s: &str, top: u32| {
        (1..=2).contains(&s.len())
            && all_digits(s)
            && s.parse::<u32>().is_ok_and(|n| (1..=top).contains(&n))
    };
    let rest = if tail.is_empty() { next.copied().unwrap_or("") } else { tail };
    number(month, 12) && number(day, 31) && EVENTS.iter().any(|e| rest.starts_with(e))
}

/// Whether `prev`, the word before, is a number sign: "nr.", "No.", "nummer". Hindi spells
/// every number out, so it keeps its rule there too, and the languages the serving stack reads
/// keep its readings.
fn numbered(prev: Option<&str>, lang: Lang) -> bool {
    let Some(prev) = prev else { return false };
    let prev = prev.to_lowercase();
    !matches!(lang, Lang::Hi | Lang::En | Lang::Fr | Lang::De | Lang::Es | Lang::Pt)
        && (matches!(prev.as_str(), "nr" | "nr." | "nro" | "nro." | "no." | "n." | "nº" | "#")
            || prev.ends_with(".nr.")
            || prev == lang.number_sign())
}

/// Whether `word` is a year from 1000 to 1899 that `prev`, a Norwegian word like "i" or "år",
/// dates.
fn old_year(prev: Option<&str>, word: &str) -> bool {
    const DATING: &[&str] =
        &["i", "år", "året", "siden", "innen", "anno", "våren", "sommeren", "høsten", "vinteren"];
    let body = split_suffix(word).0;
    prev.is_some_and(|p| DATING.contains(&p.to_lowercase().as_str()))
        && body.len() == 4
        && all_digits(body)
        && (1000..1900).contains(&body.parse::<u32>().unwrap_or(0))
}

/// The counters a Japanese or Korean count is written before.
fn counters(lang: Lang) -> &'static str {
    match lang {
        Lang::Ja => "人名円個件本枚台冊回年歳点匹杯分秒時日月倍万億",
        Lang::Ko => "명원개건권대장회년살세분초시월배점만억",
        _ => "",
    }
}

/// Whether `body`, a word without its closing point, is a short address rather than a dotted
/// abbreviation: a first part of two letters or more and a common top-level domain, "rai.it",
/// "nu.nl". Abbreviations start with a single letter ("t.ex", "m.in") or end on one that is no
/// such domain ("ref.nr").
fn ends_a_sentence_as_address(body: &str) -> bool {
    const COMMON: &[&str] = &[
        "com", "org", "net", "info", "eu", "io", "it", "nl", "se", "no", "fi", "pl", "dk", "de",
        "fr", "es", "pt", "uk", "in", "jp", "kr", "ae", "sa", "eg", "ma",
    ];
    let labels: Vec<&str> = body.split('.').collect();
    labels.len() >= 2
        && labels[0].len() >= 2
        && labels.last().is_some_and(|tld| COMMON.contains(&tld.to_lowercase().as_str()))
}

/// What the first rule of `rules` that claims `word` makes of it.
fn claim(word: &str, lang: Lang, rules: Rules) -> Option<String> {
    // Swedish and Norwegian abbreviations are dotted words like the ones below, but read out.
    if rules.has("abbreviations")
        && let Some(read) = abbreviations::nordic(word, lang)
    {
        return Some(read);
    }
    // A dotted abbreviation, "ref.nr.", "t.ex.", is not an address: every part short letters and
    // a closing point. An address that ends a sentence, "rai.it.", still is one.
    let body = word.strip_suffix('.');
    if !matches!(lang, Lang::En | Lang::Fr | Lang::De | Lang::Es | Lang::Pt)
        && word.contains('.')
        && body.is_some_and(|w| {
            w.split('.').all(|p| (1..=4).contains(&p.len()) && p.chars().all(char::is_alphabetic))
        })
        && !body.is_some_and(ends_a_sentence_as_address)
    {
        return None;
    }
    RULES
        .iter()
        .enumerate()
        .filter(|(i, _)| rules.0 & (1 << i) != 0)
        .find_map(|(_, rule)| (rule.rewrite)(word, lang))
}

/// `word` with every run of digits inside it rewritten as a word of its own, or `None` when no
/// run changes. A run holds digits and the points, commas, colons, slashes and dashes between
/// them, and takes a minus or a currency symbol before it ("-3.5", "¥1500"), a symbol after
/// it, and the currency unit written right after it ("1,500円"). A run after a Latin letter is
/// a code ("ABC123") and stays.
fn rewrite_runs(word: &str, lang: Lang, rules: Rules) -> Option<String> {
    let units: &[&str] = match lang {
        Lang::Ja => &["円", "ドル", "ユーロ"],
        Lang::Ko => &["원", "달러", "유로", "엔"],
        _ => &[],
    };
    let chars: Vec<(usize, char)> = word.char_indices().collect();
    let mut out = String::new();
    let mut changed = false;
    let mut i = 0;
    while i < chars.len() {
        let (start, c) = chars[i];
        let before_digit = chars.get(i + 1).is_some_and(|(_, d)| d.is_ascii_digit());
        let after_mark =
            !chars.get(i.wrapping_sub(1)).is_some_and(|(_, p)| p.is_ascii_alphanumeric());
        let leads = before_digit && (is_currency_symbol(c) || (c == '-' && after_mark));
        if !c.is_ascii_digit() && !leads {
            out.push(c);
            i += 1;
            continue;
        }
        let mut j = i + 1;
        while j < chars.len() {
            let c = chars[j].1;
            let joins = matches!(c, '.' | ',' | ':' | '-' | '/')
                && chars.get(j + 1).is_some_and(|(_, d)| d.is_ascii_digit());
            if !c.is_ascii_digit() && !joins {
                break;
            }
            j += 1;
        }
        let mut end = chars.get(j).map_or(word.len(), |(k, _)| *k);
        if let Some(unit) = units.iter().find(|unit| word[end..].starts_with(*unit)) {
            end += unit.len();
        } else if let Some(symbol) =
            chars.get(j).map(|(_, c)| *c).filter(|&c| is_currency_symbol(c))
        {
            end += symbol.len_utf8();
        }
        let segment = &word[start..end];
        let after_letter = i > 0 && matches!(chars[i - 1].1, 'a'..='z' | 'A'..='Z' | '#');
        // Japanese dates, times, ranges and codes; after a "v", a version alone.
        let next = chars.iter().position(|(k, _)| *k >= end).unwrap_or(chars.len());
        if lang == Lang::Ja {
            let (numbers, codes) = (rules.has("numbers"), rules.has("dashed-digits"));
            let version = matches!(chars.get(i.wrapping_sub(1)), Some((_, 'v' | 'V')));
            let read = match (after_letter, version) {
                (false, _) => japanese::run(segment, &word[..start], &word[end..], numbers, codes),
                (true, true) => japanese::version_after_v(segment, numbers),
                (true, false) => None,
            };
            if let Some(read) = read {
                out.push_str(&read);
                changed = true;
                i = next;
                continue;
            }
        }
        // Seven digits or more are a count before a counter ("1234567人") and a code otherwise
        // ("番号は48213907です").
        if rules.has("numbers") && segment.len() >= 7 && all_digits(segment) && !after_letter {
            let counter = word[end..].chars().next().is_some_and(|c| counters(lang).contains(c));
            if !counter {
                out.push_str(&format!(" {} ", numbers::spell(segment, lang)));
                changed = true;
                i = chars.iter().position(|(k, _)| *k >= end).unwrap_or(chars.len());
                continue;
            }
        }
        match claim(segment, lang, rules).filter(|rewritten| !after_letter && rewritten != segment)
        {
            Some(rewritten) => {
                out.push_str(&rewritten);
                changed = true;
            }
            None => out.push_str(segment),
        }
        i = chars.iter().position(|(k, _)| *k >= end).unwrap_or(chars.len());
    }
    // A code spelled at either end of the word would leave a second space beside the one that
    // joins the words.
    changed.then(|| out.trim().to_string())
}

impl Rules {
    pub(super) fn has(self, name: &str) -> bool {
        RULES.iter().position(|rule| rule.name == name).is_some_and(|i| self.0 & (1 << i) != 0)
    }
}

pub(super) fn rewrite_text(
    text: &str,
    lang: Lang,
    rules: Rules,
    unclaimed: impl Fn(&str) -> String,
) -> String {
    // A text that is one Arabic letter is the letter's name, as a screen reader spells a word.
    if lang == Lang::Ar
        && rules.has("letters")
        && let Some(name) = letters::arabic_alone(text)
    {
        return name;
    }
    let words: Vec<&str> = text.split(' ').collect();
    let mut out: Vec<String> = Vec::with_capacity(words.len());
    let mut i = 0;
    while i < words.len() {
        let prev = out.last().map(String::as_str);
        // A length unit with its power written as a digit after a number, "3136 mm2", "9174 mi2":
        // an area or a volume, as the superscript is in the character pass.
        if rules.has("numbers") && prev.is_some_and(|p| p.ends_with(|c: char| c.is_ascii_digit())) {
            // In Japanese and Korean the unit runs on into the next characters: "mm2）が".
            let lead = words[i].bytes().take_while(u8::is_ascii_alphanumeric).count();
            let (body, end) = match words[i][lead..].starts_with(|c: char| !c.is_ascii()) {
                true => words[i].split_at(lead),
                false => split_suffix(words[i]),
            };
            let split = body.len().saturating_sub(1);
            if body.is_ascii()
                && body.len() >= 2
                && let Some(area) = lang.area_unit(&body[..split], &body[split..])
            {
                out.push(format!("{area}{end}"));
                i += 1;
                continue;
            }
        }
        if rules.has("abbreviations")
            && let Some(read) = abbreviations::so_called(prev, words[i], lang)
        {
            out.push(read);
            i += 1;
            continue;
        }
        if lang == Lang::Fr
            && rules.has("numbers")
            && let Some(read) = numbers::french_decade(prev, words[i])
        {
            out.push(read);
            i += 1;
            continue;
        }
        if lang == Lang::Fr
            && rules.has("numbers")
            && let Some((minutes, end)) =
                numbers::french_minutes(i.checked_sub(2).map(|j| words[j]), prev, words[i])
        {
            match minutes {
                Some(minutes) => out.push(format!("{minutes}{end}")),
                // The full hour: only the punctuation is left, after the "h".
                None => out.last_mut().into_iter().for_each(|h| h.push_str(end)),
            }
            i += 1;
            continue;
        }
        if lang == Lang::En
            && rules.has("numbers")
            && let Some(read) = numbers::after(prev, words[i])
        {
            out.push(read);
            i += 1;
            continue;
        }
        // A number after a number sign is a code, read as written: "nr. 4471", "No. 12".
        if numbered(prev, lang) && split_suffix(words[i]).0.bytes().all(|b| b.is_ascii_digit()) {
            out.push(unclaimed(words[i]));
            i += 1;
            continue;
        }
        // A Norwegian year before 1900 stays as written after a word that dates it, "i 1895", as
        // the later years do everywhere: the numbers rule would read it as a quantity, "tusen
        // 895", which the model loses its way in.
        if lang == Lang::No && rules.has("numbers") && old_year(prev, words[i]) {
            out.push(unclaimed(words[i]));
            i += 1;
            continue;
        }
        let span = None
            .or_else(|| {
                (lang == Lang::Fr).then(|| french::span(&words[..i], &words[i..], rules)).flatten()
            })
            .or_else(|| {
                rules.has("currency").then(|| currency::scaled(&words[i..], lang)).flatten()
            })
            .or_else(|| {
                rules.has("currency").then(|| currency::unit_after(&words[i..], lang)).flatten()
            })
            .or_else(|| {
                let before = i.checked_sub(1).map(|j| words[j]);
                (lang == Lang::Hi && rules.has("numbers"))
                    .then(|| hindi::span(before, &words[i..]))
                    .flatten()
            })
            .or_else(|| {
                rules.has("numbers").then(|| numbers::hindi_fraction(&words[i..], lang)).flatten()
            })
            .or_else(|| {
                rules.has("numbers").then(|| numbers::spaced_thousands(&words[i..], lang)).flatten()
            })
            .or_else(|| {
                rules.has("numbers").then(|| numbers::digit_run(&words[i..], lang)).flatten()
            })
            .or_else(|| {
                rules.has("numbers").then(|| numbers::ending_in(prev, &words[i..], lang)).flatten()
            })
            .or_else(|| {
                rules
                    .has("abbreviations")
                    .then(|| abbreviations::ranks(&words[i..], lang))
                    .flatten()
            })
            .or_else(|| {
                (lang == Lang::En && rules.has("abbreviations"))
                    .then(|| abbreviations::english(prev, &words[i..]))
                    .flatten()
            })
            .or_else(|| {
                rules
                    .has("local-dates")
                    .then(|| local_dates::span(prev, &words[i..], lang))
                    .flatten()
            })
            .or_else(|| {
                (lang == Lang::Ja && rules.has("numbers"))
                    .then(|| {
                        japanese::date_before_weekday(&words[i..])
                            .or_else(|| japanese::weekday(prev, &words[i..]))
                            .or_else(|| japanese::country_code(&words[i..]))
                    })
                    .flatten()
            });
        if let Some((rewritten, used)) = span {
            out.push(rewritten);
            i += used;
            continue;
        }
        // A Korean event named by its date, "3.1운동", "5.18 민주화운동", is no decimal.
        if lang == Lang::Ko && rules.has("numbers") && korean_event(words[i], words.get(i + 1)) {
            out.push(unclaimed(words[i]));
            i += 1;
            continue;
        }
        // A Japanese or Korean word a rule rewrote inside may still carry symbols to spell.
        let spelled =
            |w: String| if matches!(lang, Lang::Ja | Lang::Ko) { unclaimed(&w) } else { w };
        out.push(rewrite_word(words[i], lang, rules).map_or_else(|| unclaimed(words[i]), spelled));
        i += 1;
    }
    out.join(" ")
}

/// The sentence punctuation a rule carries through at the end of a word, the other scripts'
/// marks included: the Hindi danda, the Arabic comma and question mark, the Japanese stops.
const PUNCTUATION: &str = "!?.:,;…।॥،؟؛。、！？，";

/// The trailing punctuation a rule carries through, or `None` when `rest` is anything else --
/// which means the rule did not account for the whole word and must not fire.
fn suffix(rest: &str) -> Option<&str> {
    rest.chars().all(|c| PUNCTUATION.contains(c)).then_some(rest)
}

/// `word` without its trailing punctuation, and that punctuation.
fn split_suffix(word: &str) -> (&str, &str) {
    let body = word.trim_end_matches(|c| PUNCTUATION.contains(c));
    (body, &word[body.len()..])
}

/// The ASCII digits `s` starts with, as many as there are up to `max`, and the rest of `s`; or
/// `None` when there are fewer than `min`.
fn digits(s: &str, min: usize, max: usize) -> Option<(&str, &str)> {
    let n = s.bytes().take_while(u8::is_ascii_digit).count().min(max);
    (n >= min).then(|| s.split_at(n))
}

/// Whether `s` is a run of ASCII digits.
fn all_digits(s: &str) -> bool {
    !s.is_empty() && s.bytes().all(|b| b.is_ascii_digit())
}

/// A two-letter part of an address spelled out, as an abbreviation reads: "fr" becomes "F-R",
/// and "www" "W-W-W". Anything else is read as a word.
fn spell_short(word: &str) -> std::borrow::Cow<'_, str> {
    match word.as_bytes() {
        b"www" | b"WWW" => "W-W-W".into(),
        [a, b] if a.is_ascii() && b.is_ascii() => {
            format!("{}-{}", a.to_ascii_uppercase() as char, b.to_ascii_uppercase() as char).into()
        }
        _ => word.into(),
    }
}
