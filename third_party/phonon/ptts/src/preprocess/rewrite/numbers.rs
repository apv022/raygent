// Modified for Raygent. See third_party/phonon/README.md.
//! Numbers read out with their scale words.
//!
//! The digits stay and the scale words go in between them, "1 thousand 234": the models read
//! digits below a thousand (ten thousand in Japanese and Korean) on their own, with the
//! agreement and the sound changes of the language, and lose their place above that. Hindi is
//! the exception: its model reads round numbers in English ("500" as "five hundred"), so every
//! number is spelled out in words there, years included. Japanese writes the digits that are
//! left in kanji at the end of the normalization, after these rules.

use super::{all_digits, split_suffix, suffix};
use crate::preprocess::Lang;

/// Large numbers with their scale words: "1,234.56" becomes "1 thousand 234 point 56", and in
/// French "1234,56" becomes "mille 234 virgule 56". Values under a thousand and years stay as
/// digits, and a leading zero marks a code, not a quantity. Korean spells a decimal out in
/// words, "65.4" as "육십오 점 사".
pub(super) fn numbers(word: &str, lang: Lang) -> Option<String> {
    let (body, end) = split_suffix(word);
    if body.len() >= 2 && body.starts_with('0') && all_digits(body) {
        return Some(format!("{}{end}", spell(body, lang)));
    }
    if is_identifier(body, lang) {
        return Some(format!("{}{end}", spell(body, lang)));
    }
    // Korean needs no rewriting below ten thousand: the model reads "1,000" as written.
    if lang == Lang::Ko
        && body.chars().all(|c| c.is_ascii_digit() || c == ',')
        && body.replace(',', "").parse::<u32>().is_ok_and(|n| n < 10_000)
    {
        return None;
    }
    if let Some(range) = range(body, lang) {
        return Some(format!("{range}{end}"));
    }
    if lang == Lang::En
        && let Some(read) = ratio(body).or_else(|| version(body))
    {
        return Some(format!("{read}{end}"));
    }
    // Arabic marks a year's calendar with a letter: "2024م" (Gregorian) is read as the year
    // alone, "1445هـ" with the calendar's name.
    if lang == Lang::Ar {
        if let Some(year) = body.strip_suffix('م').filter(|y| y.len() == 4 && all_digits(y)) {
            return Some(format!("{year}{end}"));
        }
        if let Some(year) =
            body.strip_suffix("هـ").filter(|y| (3..=4).contains(&y.len()) && all_digits(y))
        {
            return Some(format!("{year} هجري{end}"));
        }
    }
    // The Spanish ordinals written "1.er" and "3.er", which the URL rule would otherwise read
    // as a domain.
    if lang == Lang::Es {
        match body.strip_suffix("er").map(|n| n.strip_suffix('.').unwrap_or(n)) {
            Some("1") => return Some(format!("primer{end}")),
            Some("3") => return Some(format!("tercer{end}")),
            _ => {}
        }
    }
    if lang == Lang::No
        && let Some(read) = standard(body)
    {
        return Some(format!("{read}{end}"));
    }
    if let Some((words, suffix)) = number_words(word, lang) {
        return Some(format!("{words}{suffix}"));
    }
    let (head, tail) = word.split_at(word.find('-')?);
    if !tail[1..].starts_with(|c: char| c.is_alphabetic()) {
        return None;
    }
    match number_words(head, lang)? {
        (words, "") => Some(format!("{words}{tail}")),
        _ => None,
    }
}

/// A Norwegian standard's number, "802.11n" or "802.11ac-standarden": the first part digit by
/// digit, then "punkt" and the rest as written, "åtte null to punkt 11 n". Norwegian writes its
/// decimals with a comma, so a point between digits with letters after them is a name, which the
/// model otherwise loses its way in. Not a unit after them: "100.5km" is a decimal written the
/// English way.
fn standard(body: &str) -> Option<String> {
    const UNITS: &[&str] = &[
        "m", "km", "cm", "mm", "g", "kg", "mg", "l", "ml", "dl", "cl", "s", "ms", "h", "t", "w",
        "kw", "kb", "mb", "gb", "tb", "hz",
    ];
    let (name, tail) = match body.split_once('-') {
        Some((name, tail)) if tail.starts_with(|c: char| c.is_alphabetic()) => {
            (name, &body[name.len()..])
        }
        Some(_) => return None,
        None => (body, ""),
    };
    let (first, rest) = name.split_once('.')?;
    let digits = rest.bytes().take_while(u8::is_ascii_digit).count();
    let (second, letters) = rest.split_at(digits);
    let fits = first.len() >= 3
        && all_digits(first)
        && (1..=2).contains(&second.len())
        && (1..=2).contains(&letters.len())
        && letters.bytes().all(|b| b.is_ascii_lowercase())
        && !UNITS.contains(&letters);
    fits.then(|| format!("{} punkt {second} {letters}{tail}", spell(first, Lang::No)))
}

/// The languages whose readings follow the serving stack's, quirks included.
fn serving(lang: Lang) -> bool {
    matches!(lang, Lang::En | Lang::Fr | Lang::De | Lang::Es | Lang::Pt)
}

/// Whether `body`, a plain run of seven or more digits, is an identifier, an order or a case
/// number, read digit by digit. A quantity that long is grouped ("1,234,567", "1 234 567"), so
/// an ungrouped one is a code; in English a round one, "1000000", is still a quantity. The other
/// languages the serving stack reads keep its reading as a quantity. Japanese and Korean decide
/// by the counter after the digits, in [`super::rewrite_word`].
pub(super) fn is_identifier(body: &str, lang: Lang) -> bool {
    let code = match lang {
        Lang::En => !body.ends_with("000"),
        _ => !serving(lang) && !matches!(lang, Lang::Ja | Lang::Ko),
    };
    code && body.len() >= 7 && all_digits(body)
}

fn range(body: &str, lang: Lang) -> Option<String> {
    let (from, to) = body.split_once('-')?;
    if let Some(range) = decimal_range(from, to, lang) {
        return Some(range);
    }
    // German and English ranges start from a single digit too: "8-10 Stunden", "3-5 days".
    let shortest = if matches!(lang, Lang::De | Lang::En) { 1 } else { 2 };
    let small = |s: &str| {
        (shortest..=3).contains(&s.len()) && all_digits(s) && (s.len() == 1 || !s.starts_with('0'))
    };
    let year =
        |s: &str| s.len() == 4 && all_digits(s) && (s.starts_with("1") || s.starts_with("20"));
    let ok = match (from.len(), to.len()) {
        _ if small(from) && small(to) => from.parse::<u32>().ok()? < to.parse::<u32>().ok()?,
        (4, 4) => year(from) && year(to) && from < to,
        // "2024-25"; in the new languages only a few years on, as "nr. 2026-77" is a code.
        (4, 2) => {
            year(from)
                && all_digits(to)
                && &from[2..] < to
                && (serving(lang) || to.parse::<u32>().ok()? <= from[2..].parse::<u32>().ok()? + 10)
        }
        _ => false,
    };
    if !ok {
        return None;
    }
    Some(format!("{from} {} {to}", range_word(lang)?))
}

/// English readings that need the word before: opening hours, "open 9-5" read "open 9 to 5"
/// though the range runs down, and a unit after a number, "180 hp" read "180 horsepower", "2 m"
/// "2 meters" and "5,000 mAh" "5 thousand milliamp hours".
pub(super) fn after(prev: Option<&str>, word: &str) -> Option<String> {
    let prev = prev?;
    let (body, end) = split_suffix(word);
    let hour =
        |s: &str| s.len() <= 2 && all_digits(s) && (1..=12).contains(&s.parse().unwrap_or(0));
    let open = ["open", "opens", "hours"].contains(&split_suffix(prev).0.to_lowercase().as_str());
    if open && let Some((from, to)) = body.split_once('-').filter(|(f, t)| hour(f) && hour(t)) {
        return Some(format!("{from} to {to}{end}"));
    }
    let scale = ["thousand", "million", "billion"].iter().any(|s| prev.ends_with(&format!(" {s}")));
    if !prev.ends_with(|c: char| c.is_ascii_digit()) && !scale {
        return None;
    }
    let one = prev == "1";
    let unit = match body {
        "hp" => "horsepower",
        "m" if one => "meter",
        "m" => "meters",
        "mAh" => "milliamp hours",
        "kWh" => "kilowatt hours",
        "ml" | "mL" if one => "milliliter",
        "ml" | "mL" => "milliliters",
        "L" if one => "liter",
        "L" => "liters",
        _ => return None,
    };
    Some(format!("{unit}{end}"))
}

/// A French decade, "années 60": its tens in words, "années soixante", which the model otherwise
/// reads as a year, "années mille neuf cent soixante". Only the twenties to the nineties, the
/// decades written with two digits.
pub(super) fn french_decade(prev: Option<&str>, word: &str) -> Option<String> {
    if !prev.is_some_and(|p| p.to_lowercase() == "années") {
        return None;
    }
    let (body, end) = split_suffix(word);
    let tens = match body {
        "20" => "vingt",
        "30" => "trente",
        "40" => "quarante",
        "50" => "cinquante",
        "60" => "soixante",
        "70" => "soixante-dix",
        "80" => "quatre-vingt",
        "90" => "quatre-vingt-dix",
        _ => return None,
    };
    Some(format!("{tens}{end}"))
}

/// The minutes of a French time written with a spaced "h", "11 h 05" or "11 h 00", when they
/// start with a zero: the number without it, or `None` for the full hour ("11 h 00" is "11 h"),
/// with the punctuation after them. A digit run with a leading zero is otherwise a code, read
/// digit by digit: "11 h zéro cinq".
pub(super) fn french_minutes<'a>(
    hour: Option<&str>,
    h: Option<&str>,
    word: &'a str,
) -> Option<(Option<&'a str>, &'a str)> {
    let hour = hour.filter(|_| h == Some("h"))?;
    if hour.is_empty() || hour.len() > 2 || !all_digits(hour) || hour.parse::<u8>().ok()? > 24 {
        return None;
    }
    let (body, end) = split_suffix(word);
    let minute = body.strip_prefix('0').filter(|m| m.len() == 1 && all_digits(m))?;
    Some(((minute != "0").then_some(minute), end))
}

/// A ratio, "16:9", "1:25,000": a colon before a single digit or a grouped number, which no time
/// has, read "16 to 9".
fn ratio(body: &str) -> Option<String> {
    let (from, to) = body.split_once(':')?;
    let grouped = to.contains(',') && number_words(to, Lang::En)?.1.is_empty();
    let fits = (1..=3).contains(&from.len()) && all_digits(from) && (to.len() == 1 || grouped);
    fits.then(|| format!("{from} to {}", number_words(to, Lang::En).map_or(to.into(), |r| r.0)))
}

/// A version with one point after a "v", "v2.4", read "V 2 point 4": the model otherwise runs
/// the digits together. A part after the point with a leading zero is read digit by digit,
/// "v10.04" as "V 10 point oh 4".
fn version(body: &str) -> Option<String> {
    let rest = body.strip_prefix(['v', 'V'])?;
    let (major, minor) = rest.split_once('.')?;
    if !(all_digits(major) && all_digits(minor)) {
        return None;
    }
    let minor = match minor.len() > 1 && minor.starts_with('0') {
        true => minor.chars().map(|c| if c == '0' { "oh".into() } else { c.to_string() }),
        false => return Some(format!("V {major} point {minor}")),
    };
    Some(format!("V {major} point {}", minor.collect::<Vec<_>>().join(" ")))
}

/// A range with a decimal at either end, "4,2-3,9 milioni" or "1-2.5 kg", each end read as the
/// number it is. Such a range can run downwards, "4.2-3.9 million years ago". Three digits after a
/// comma are a thousand, as Spanish writes it in the Americas: "1,000-2,000 pesos" is no decimal.
fn decimal_range(from: &str, to: &str, lang: Lang) -> Option<String> {
    let point = match lang {
        Lang::En | Lang::Ar | Lang::Hi | Lang::Ja | Lang::Ko => '.',
        _ => ',',
    };
    let number = |s: &str| {
        let (int, decimals) = s.split_once(point).unwrap_or((s, "0"));
        (1..=3).contains(&int.len())
            && all_digits(int)
            && (int.len() == 1 || !int.starts_with('0'))
            && decimals.len() <= if point == ',' { 2 } else { 3 }
            && all_digits(decimals)
    };
    if !(from.contains(point) || to.contains(point)) || !number(from) || !number(to) {
        return None;
    }
    // Finnish, which has no word to put between, reads the dash as a pause; a hyphen would be
    // "miinus".
    let word = if lang == Lang::Fi { "–" } else { range_word(lang)? };
    let read = |s: &str| number_words(s, lang).map_or_else(|| s.to_string(), |(words, _)| words);
    Some(format!("{} {word} {}", read(from), read(to)))
}

/// The word read between the ends of a range, "20 to 25".
fn range_word(lang: Lang) -> Option<&'static str> {
    Some(match lang {
        Lang::En => "to",
        Lang::Fr => "à",
        Lang::De => "bis",
        Lang::Es | Lang::Pt | Lang::It => "a",
        Lang::Ar => "إلى",
        Lang::Hi => "से",
        Lang::Ja => "から",
        Lang::Sv => "till",
        Lang::No => "til",
        Lang::Nl => "tot",
        Lang::Pl => "do",
        // Finnish reads a range in two cases or with a pause: nothing to put between.
        _ => return None,
    })
}

pub(super) fn spell(s: &str, lang: Lang) -> String {
    let words: [&str; 10] = match lang {
        Lang::En => {
            ["zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"]
        }
        Lang::Fr => {
            ["zéro", "un", "deux", "trois", "quatre", "cinq", "six", "sept", "huit", "neuf"]
        }
        Lang::De => {
            ["null", "eins", "zwei", "drei", "vier", "fünf", "sechs", "sieben", "acht", "neun"]
        }
        Lang::Es => {
            ["cero", "uno", "dos", "tres", "cuatro", "cinco", "seis", "siete", "ocho", "nueve"]
        }
        Lang::Pt => {
            ["zero", "um", "dois", "três", "quatro", "cinco", "seis", "sete", "oito", "nove"]
        }
        Lang::Ar => {
            ["صفر", "واحد", "اثنان", "ثلاثة", "أربعة", "خمسة", "ستة", "سبعة", "ثمانية", "تسعة"]
        }
        Lang::Hi => {
            return s
                .chars()
                .filter(|&c| c != '-')
                .map(|c| match c.to_digit(10) {
                    Some(d) => HINDI[d as usize].to_string(),
                    None => c.to_string(),
                })
                .collect::<Vec<_>>()
                .join(" ");
        }
        Lang::Ja => ["ゼロ", "いち", "に", "さん", "よん", "ご", "ろく", "なな", "はち", "きゅう"],
        // The zero of a digit string, not of a quantity.
        Lang::Ko => ["공", "일", "이", "삼", "사", "오", "육", "칠", "팔", "구"],
        Lang::Fi => [
            "nolla",
            "yksi",
            "kaksi",
            "kolme",
            "neljä",
            "viisi",
            "kuusi",
            "seitsemän",
            "kahdeksan",
            "yhdeksän",
        ],
        Lang::Sv => ["noll", "ett", "två", "tre", "fyra", "fem", "sex", "sju", "åtta", "nio"],
        Lang::No => ["null", "en", "to", "tre", "fire", "fem", "seks", "sju", "åtte", "ni"],
        Lang::It => {
            ["zero", "uno", "due", "tre", "quattro", "cinque", "sei", "sette", "otto", "nove"]
        }
        Lang::Nl => ["nul", "een", "twee", "drie", "vier", "vijf", "zes", "zeven", "acht", "negen"],
        Lang::Pl => [
            "zero",
            "jeden",
            "dwa",
            "trzy",
            "cztery",
            "pięć",
            "sześć",
            "siedem",
            "osiem",
            "dziewięć",
        ],
    };
    let spoken = s.chars().filter(|&c| c != '-').map(|c| match c.to_digit(10) {
        Some(d) => words[d as usize].to_string(),
        None => c.to_string(),
    });
    spoken.collect::<Vec<_>>().join(" ")
}

/// A number of a million or more with its thousands spaced, "5 000 000", "12 345 678,5", read as
/// one number in the languages that space them: a head of one or two digits and two groups of
/// three digits or more. A head of three digits, or a longer group after them, is a code, which
/// [`digit_run`] reads.
pub(super) fn spaced_thousands(words: &[&str], lang: Lang) -> Option<(String, usize)> {
    if !matches!(lang, Lang::Fi | Lang::Sv | Lang::No | Lang::Pl | Lang::Nl) {
        return None;
    }
    let head = *words.first()?;
    if !(1..=2).contains(&head.len()) || !all_digits(head) || head.starts_with('0') {
        return None;
    }
    let mut joined = head.to_string();
    let mut n = 1;
    for word in &words[1..] {
        let digits = word.bytes().take_while(u8::is_ascii_digit).count();
        if digits != 3 {
            break;
        }
        joined.push_str(word);
        n += 1;
        if word.len() > 3 {
            break;
        }
    }
    let groups = n - 1;
    let more = words.get(n).is_some_and(|w| w.starts_with(|c: char| c.is_ascii_digit()));
    if groups < 2 || more && !words[n - 1].contains(|c: char| !c.is_ascii_digit()) {
        return None;
    }
    let (spoken, end) = number_words(&joined, lang)?;
    Some((format!("{spoken}{end}"), n))
}

pub(super) fn digit_run(words: &[&str], lang: Lang) -> Option<(String, usize)> {
    let group = |s: &str| {
        (1..=8).contains(&s.len())
            && s.bytes().all(|b| b.is_ascii_digit() || b.is_ascii_uppercase())
            && s.bytes().any(|b| b.is_ascii_digit())
    };
    let plus = words.first()?.starts_with('+');
    let mut bodies = vec![];
    let mut end = "";
    for word in words {
        let (body, suffix) = split_suffix(word);
        let body = if bodies.is_empty() && plus { &body[1..] } else { body };
        if !group(body) {
            break;
        }
        bodies.push(body);
        if !suffix.is_empty() {
            end = suffix;
            break;
        }
    }
    let years = bodies.iter().all(|b| b.len() == 4 && matches!(&b[..2], "19" | "20"));
    let long = bodies.len() >= 3 && !years;
    if !long && !(bodies.len() == 2 && (plus || bodies.iter().any(|b| b.starts_with('0')))) {
        return None;
    }
    let spelled = bodies.iter().map(|b| spell(b, lang)).collect::<Vec<_>>().join(", ");
    let spelled = if plus { format!("{} {spelled}", lang.special_chars().plus) } else { spelled };
    Some((format!("{spelled}{end}"), bodies.len()))
}

pub(super) fn ending_in(prev: Option<&str>, words: &[&str], lang: Lang) -> Option<(String, usize)> {
    let prev = prev?.to_lowercase();
    if !matches!(prev.as_str(), "ending" | "ends" | "ended") || *words.first()? != "in" {
        return None;
    }
    let (body, end) = split_suffix(words.get(1)?);
    let code = body.strip_prefix('-')?;
    let ok = |b: u8| b.is_ascii_digit() || b.is_ascii_uppercase() || b == b'-';
    if !code.bytes().any(|b| b.is_ascii_digit()) || !code.bytes().all(ok) {
        return None;
    }
    Some((format!("in {}{end}", spell(code, lang)), 2))
}

/// What [`numbers`] reads `word` as, and the trailing punctuation it carries through, kept apart
/// so that an amount of money can put its currency in between.
pub(super) fn number_words(word: &str, lang: Lang) -> Option<(String, &str)> {
    let mut lead = word.chars();
    if lead.next() == Some('0') && lead.next().is_some_and(|c| c.is_ascii_digit()) {
        return None;
    }
    // English, Arabic, Hindi, Japanese and Korean group thousands with commas and mark decimals
    // with a dot. French, Finnish, Swedish, Norwegian and Polish do neither, once the character
    // pass has joined the groups they space. The others mark decimals with a comma and may group
    // with dots, but a dot only groups when every group after the first has three digits:
    // "1.234" is a thousand, "1.23" is not a number at all.
    let (group, point) = match lang {
        Lang::En | Lang::Ar | Lang::Hi | Lang::Ja | Lang::Ko => (Some(','), '.'),
        Lang::Fr | Lang::Fi | Lang::Sv | Lang::No | Lang::Pl => (None, ','),
        _ => {
            let int = word.rsplit_once(',').map_or(word, |(before, _)| before);
            let grouped = int.contains('.')
                && int.split('.').enumerate().all(|(i, g)| i == 0 || g.len() == 3);
            (grouped.then_some('.'), ',')
        }
    };
    let (negative, rest) = match word.strip_prefix('-') {
        Some(rest) => (true, rest),
        None => (false, word),
    };
    let end = rest.find(|c: char| !c.is_ascii_digit() && Some(c) != group).unwrap_or(rest.len());
    let int = rest[..end].trim_end_matches(|c: char| Some(c) == group);
    if int.is_empty() {
        return None;
    }
    let rest = &rest[int.len()..];
    let (decimal, rest) = match rest.strip_prefix(point) {
        Some(after) => match after.find(|c: char| !c.is_ascii_digit()).unwrap_or(after.len()) {
            0 => (None, rest),
            end => (Some(&after[..end]), &after[end..]),
        },
        None => (None, rest),
    };
    let suffix = suffix(rest)?;
    let digits: String = int.chars().filter(char::is_ascii_digit).collect();
    let value: i64 = digits.parse().ok()?;
    if value >= 1_000_000_000_000 {
        return None;
    }
    // Japanese and Korean count in myriads, so their first scale word is at ten thousand.
    let small = if matches!(lang, Lang::Ja | Lang::Ko) { 10_000 } else { 1000 };
    // Korean decimals are spelled out in Sino-Korean, "65.4" as "육십오 점 사": the models misread
    // the digits after the point, most of all in a cloned voice.
    if lang == Lang::Ko
        && let Some(decimal) = decimal
    {
        let fraction: String =
            decimal.bytes().map(|d| SINO_DIGITS[usize::from(d - b'0')]).collect();
        let words = format!("{} 점 {fraction}", sino_korean(value));
        return Some((if negative { format!("{} {words}", minus(lang)) } else { words }, suffix));
    }
    let mut words = if lang == Lang::Hi {
        hindi_words(value)
    } else if value < small || (1900..2100).contains(&value) {
        value.to_string()
    } else {
        with_scales(value, lang)
    };
    if let Some(decimal) = decimal {
        // Hindi spells the digits after the point one by one; Japanese and Korean read them one
        // by one too, which the models only do when they stand apart ("3 点 1 0", not "3 点 10").
        let decimal = match lang {
            Lang::Hi => spell(decimal, lang),
            Lang::Ja | Lang::Ko => decimal.chars().map(String::from).collect::<Vec<_>>().join(" "),
            _ => decimal.to_string(),
        };
        words = format!("{words} {} {decimal}", lang.decimal_separator());
    }
    if negative {
        words = format!("{} {words}", minus(lang));
    }
    Some((words, suffix))
}

fn minus(lang: Lang) -> &'static str {
    match lang {
        Lang::Fr => "moins",
        Lang::Es | Lang::Pt => "menos",
        Lang::Fi => "miinus",
        Lang::It => "meno",
        Lang::Nl => "min",
        Lang::Ar => "سالب",
        Lang::Hi => "माइनस",
        Lang::Ja => "マイナス",
        Lang::Ko => "마이너스",
        _ => "minus",
    }
}

/// `value`, a thousand or more, with its scale words between its groups of digits: "1 thousand
/// 234", "12 लाख 34 हजार 567", "123万4567".
fn with_scales(value: i64, lang: Lang) -> String {
    match lang {
        Lang::Ja | Lang::Ko => myriads(value, lang),
        Lang::Hi => hindi_words(value),
        _ => thousands(value, lang),
    }
}

/// Groups of a thousand, each with its scale word: a milliard, a million, a thousand.
/// Norwegian says "og" before a last group under a hundred: "tusen og én".
fn thousands(value: i64, lang: Lang) -> String {
    let mut parts: Vec<String> = [1_000_000_000, 1_000_000, 1000]
        .into_iter()
        .enumerate()
        .filter_map(|(scale, div)| match (value / div) % 1000 {
            0 => None,
            n => Some(scale_words(n, scale, lang)),
        })
        .collect();
    if value % 1000 != 0 {
        if lang == Lang::No && value % 1000 < 100 {
            parts.push("og".to_string());
        }
        parts.push((value % 1000).to_string());
    }
    // Arabic joins every group to the one before with و: "ألف و 100", "مليونين و 500 ألف".
    if lang == Lang::Ar {
        return parts.join(" و ");
    }
    parts.join(" ")
}

/// `n` of the scale `scale`, 0 a milliard, 1 a million and 2 a thousand, with the form the
/// count takes in `lang`: the bare word for one where the language says it so ("mille",
/// "tusen"), an article where it needs one ("eine Million", "en miljon"), the Arabic dual for
/// two and plural from three to ten, and the Polish few form from two to four.
pub(super) fn scale_words(n: i64, scale: usize, lang: Lang) -> String {
    let (one, many): ([&str; 3], [&str; 3]) = match lang {
        Lang::En => (["1 billion", "1 million", "1 thousand"], ["billion", "million", "thousand"]),
        Lang::Fr => (["1 milliard", "1 million", "mille"], ["milliards", "millions", "mille"]),
        Lang::De => (
            ["eine Milliarde", "eine Million", "ein Tausend"],
            ["Milliarden", "Millionen", "Tausend"],
        ),
        Lang::Es => (["1 mil millones", "1 millón", "mil"], ["mil millones", "millones", "mil"]),
        Lang::Pt => (["1 bilhão", "1 milhão", "mil"], ["bilhões", "milhões", "mil"]),
        Lang::Ar => (["مليار", "مليون", "ألف"], ["مليار", "مليون", "ألف"]),
        Lang::Fi => (["miljardi", "miljoona", "tuhat"], ["miljardia", "miljoonaa", "tuhatta"]),
        Lang::Sv => (["en miljard", "en miljon", "tusen"], ["miljarder", "miljoner", "tusen"]),
        Lang::No => (["en milliard", "en million", "tusen"], ["milliarder", "millioner", "tusen"]),
        Lang::It => (["1 miliardo", "1 milione", "mille"], ["miliardi", "milioni", "mila"]),
        Lang::Nl => (["1 miljard", "1 miljoen", "duizend"], ["miljard", "miljoen", "duizend"]),
        Lang::Pl => (["miliard", "milion", "tysiąc"], ["miliardów", "milionów", "tysięcy"]),
        // Hindi, Japanese and Korean group differently: see `indian` and `myriads`.
        Lang::Hi | Lang::Ja | Lang::Ko => {
            return format!("{n} {}", ["billion", "million", "thousand"][scale]);
        }
    };
    let word = match (lang, n) {
        (_, 1) => return one[scale].to_string(),
        (Lang::Ar, 2) => return ["مليارين", "مليونين", "ألفين"][scale].to_string(),
        (Lang::Ar, 3..=10) => ["مليارات", "ملايين", "آلاف"][scale],
        (Lang::Pl, n) if polish_few(n) => ["miliardy", "miliony", "tysiące"][scale],
        _ => many[scale],
    };
    format!("{n} {word}")
}

/// Whether a Polish count takes the few form of its noun, "2 tysiące" against "5 tysięcy": a
/// last digit from 2 to 4, except in the teens.
pub(super) fn polish_few(n: i64) -> bool {
    matches!(n % 10, 2..=4) && !matches!(n % 100, 12..=14)
}

/// The Hindi numbers up to ninety-nine, each a word of its own.
const HINDI: [&str; 100] = [
    "शून्य",
    "एक",
    "दो",
    "तीन",
    "चार",
    "पाँच",
    "छह",
    "सात",
    "आठ",
    "नौ",
    "दस",
    "ग्यारह",
    "बारह",
    "तेरह",
    "चौदह",
    "पन्द्रह",
    "सोलह",
    "सत्रह",
    "अठारह",
    "उन्नीस",
    "बीस",
    "इक्कीस",
    "बाईस",
    "तेईस",
    "चौबीस",
    "पच्चीस",
    "छब्बीस",
    "सत्ताईस",
    "अट्ठाईस",
    "उनतीस",
    "तीस",
    "इकतीस",
    "बत्तीस",
    "तैंतीस",
    "चौंतीस",
    "पैंतीस",
    "छत्तीस",
    "सैंतीस",
    "अड़तीस",
    "उनतालीस",
    "चालीस",
    "इकतालीस",
    "बयालीस",
    "तैंतालीस",
    "चौवालीस",
    "पैंतालीस",
    "छियालीस",
    "सैंतालीस",
    "अड़तालीस",
    "उनचास",
    "पचास",
    "इक्यावन",
    "बावन",
    "तिरेपन",
    "चौवन",
    "पचपन",
    "छप्पन",
    "सत्तावन",
    "अट्ठावन",
    "उनसठ",
    "साठ",
    "इकसठ",
    "बासठ",
    "तिरेसठ",
    "चौंसठ",
    "पैंसठ",
    "छियासठ",
    "सड़सठ",
    "अड़सठ",
    "उनहत्तर",
    "सत्तर",
    "इकहत्तर",
    "बहत्तर",
    "तिहत्तर",
    "चौहत्तर",
    "पचहत्तर",
    "छिहत्तर",
    "सतहत्तर",
    "अठहत्तर",
    "उनासी",
    "अस्सी",
    "इक्यासी",
    "बयासी",
    "तिरासी",
    "चौरासी",
    "पचासी",
    "छियासी",
    "सत्तासी",
    "अट्ठासी",
    "नवासी",
    "नब्बे",
    "इक्यानबे",
    "बानबे",
    "तिरानबे",
    "चौरानबे",
    "पंचानबे",
    "छियानबे",
    "सत्तानबे",
    "अट्ठानबे",
    "निन्यानबे",
];

/// `n`, under a thousand, in Hindi words: "नौ सौ निन्यानबे".
pub(super) fn hindi_group(n: i64) -> String {
    match (n / 100, n % 100) {
        (0, rest) => HINDI[rest as usize].to_string(),
        (hundreds, 0) => format!("{} सौ", HINDI[hundreds as usize]),
        (hundreds, rest) => format!("{} सौ {}", HINDI[hundreds as usize], HINDI[rest as usize]),
    }
}

/// `value` in Hindi words, in groups of a hundred above a thousand as Hindi counts: a kharab,
/// an arab, a crore, a lakh, a thousand, "बारह लाख चौंतीस हजार पाँच सौ सड़सठ". The years of the
/// last century are read in hundreds: "उन्नीस सौ पचासी".
pub(super) fn hindi_words(value: i64) -> String {
    if (1900..2000).contains(&value) {
        return match value % 100 {
            0 => "उन्नीस सौ".to_string(),
            rest => format!("उन्नीस सौ {}", HINDI[rest as usize]),
        };
    }
    let scales = [
        (100_000_000_000, 100, "खरब"),
        (1_000_000_000, 100, "अरब"),
        (10_000_000, 100, "करोड़"),
        (100_000, 100, "लाख"),
        (1000, 100, "हजार"),
    ];
    let mut parts: Vec<String> = scales
        .into_iter()
        .filter_map(|(div, modulus, word)| match (value / div) % modulus {
            0 => None,
            n => Some(format!("{} {word}", hindi_group(n))),
        })
        .collect();
    if value % 1000 != 0 || value == 0 {
        parts.push(hindi_group(value % 1000));
    }
    parts.join(" ")
}

/// The Sino-Korean digits, zero as a quantity's.
const SINO_DIGITS: [&str; 10] = ["영", "일", "이", "삼", "사", "오", "육", "칠", "팔", "구"];

/// `value`, under a trillion, in Sino-Korean words: "육십오", "천이백삼십사", "만 이천삼백사십오",
/// "일억 이천만". A one is left out before 십, 백, 천 and a first 만, as it is said.
fn sino_korean(value: i64) -> String {
    let group = |n: i64| -> String {
        let mut out = String::new();
        for (unit, word) in [(1000, "천"), (100, "백"), (10, "십"), (1, "")] {
            let digit = (n / unit % 10) as usize;
            if digit > 1 || (digit == 1 && unit == 1) {
                out.push_str(SINO_DIGITS[digit]);
            }
            if digit > 0 {
                out.push_str(word);
            }
        }
        out
    };
    if value == 0 {
        return SINO_DIGITS[0].to_string();
    }
    let mut parts = Vec::new();
    for (div, word) in [(100_000_000, "억"), (10_000, "만")] {
        match value / div % 10_000 {
            0 => {}
            1 if word == "만" && value < 100_000_000 => parts.push(word.to_string()),
            n => parts.push(format!("{}{word}", group(n))),
        }
    }
    if value % 10_000 != 0 {
        parts.push(group(value % 10_000));
    }
    parts.join(" ")
}

/// Groups of ten thousand, as Japanese and Korean count: "123万4567", "1억 2345만 6789". Korean
/// spaces the groups, as its spelling rules have it.
fn myriads(value: i64, lang: Lang) -> String {
    let (words, between) = match lang {
        Lang::Ja => (["億", "万"], ""),
        _ => (["억", "만"], " "),
    };
    let mut parts: Vec<String> = [100_000_000, 10_000]
        .into_iter()
        .zip(words)
        .filter_map(|(div, word)| match (value / div) % 10_000 {
            0 => None,
            n => Some(format!("{n}{word}")),
        })
        .collect();
    if value % 10_000 != 0 {
        parts.push((value % 10_000).to_string());
    }
    parts.join(between)
}

/// Hindi reads a half or a quarter before a scale word by its own name: "1.5 लाख" is "डेढ़ लाख",
/// "2.5 करोड़" "ढाई करोड़", "3.5 हजार" "साढ़े 3 हजार", "1.25 लाख" "सवा लाख" and "1.75 लाख"
/// "पौने 2 लाख".
pub(super) fn hindi_fraction(words: &[&str], lang: Lang) -> Option<(String, usize)> {
    let [word, next, ..] = words else { return None };
    let scale = split_suffix(next).0;
    if lang != Lang::Hi || !matches!(scale, "सौ" | "हजार" | "हज़ार" | "लाख" | "करोड़" | "अरब")
    {
        return None;
    }
    let (body, end) = split_suffix(word);
    let (int, fraction) = body.split_once('.')?;
    if !(1..=3).contains(&int.len()) || !all_digits(int) || int.starts_with('0') {
        return None;
    }
    let n: i64 = int.parse().ok()?;
    let spoken = match (fraction, n) {
        ("5", 1) => "डेढ़".to_string(),
        ("5", 2) => "ढाई".to_string(),
        ("5", n) => format!("साढ़े {}", hindi_group(n)),
        ("25", 1) => "सवा".to_string(),
        ("25", n) => format!("सवा {}", hindi_group(n)),
        ("75", n) => format!("पौने {}", hindi_group(n + 1)),
        _ => return None,
    };
    Some((format!("{spoken}{end}"), 1))
}
