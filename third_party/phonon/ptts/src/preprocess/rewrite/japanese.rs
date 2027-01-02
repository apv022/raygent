// Modified for Raygent. See third_party/phonon/README.md.
//! The shapes digits take in Japanese text, written the way Japanese writes them out: a date
//! "2026/03/14" becomes "2026年3月14日", a time "07:05" "7時5分", a fraction "1/4" "4分の1", a
//! range "3-5" or "8〜10" "3から5", a version "2.0.3" "2 点 0 点 3", and a phone or order number
//! "090-7946-0018" its digits in kana, each group joined by の.
//!
//! The digits stay before a counter, to be written in kanji at the end of the normalization;
//! the separators go, since the model reads a slash, a colon, a dash or a wave dash between
//! digits as noise.

use super::{all_digits, numbers, split_suffix};
use crate::preprocess::Lang;

/// A run of digits and separators inside a Japanese word, as [`super::rewrite_runs`] cuts it,
/// rewritten; or `None` to leave it to the other rules. `before` and `after` are the text of
/// the word around it. Codes go by `codes`, the rest by `numbers`.
pub(super) fn run(
    run: &str,
    before: &str,
    after: &str,
    numbers: bool,
    codes: bool,
) -> Option<String> {
    let read = if numbers {
        None.or_else(|| date(run))
            .or_else(|| expiry(run, before))
            .or_else(|| slashed(run))
            .or_else(|| time_range(run))
            .or_else(|| time(run, after))
            .or_else(|| version(run))
            .or_else(|| range(run, before, after))
    } else {
        None
    };
    read.or_else(|| codes.then(|| code(run)).flatten())
}

/// A version after its "v", "v2.4.1".
pub(super) fn version_after_v(run: &str, numbers: bool) -> Option<String> {
    numbers.then(|| version(run)).flatten()
}

/// `word`, a Japanese word that is all ASCII, rewritten as [`run`] would: "090-7946-0018" on its
/// own, between spaces.
pub(super) fn ascii_word(word: &str, numbers: bool, codes: bool) -> Option<String> {
    let (body, end) = split_suffix(word);
    let rewritten = run(body, "", end, numbers, codes)?;
    Some(format!("{}{end}", rewritten.trim()))
}

/// The wave dash of a range between two numbers read から, "8〜10時間", "11月3日〜17日", a
/// weekday in brackets after a date read in full, "5日（月）", and a country code at the end of
/// the word, "海外からは+81", read digit by digit; or `None` when `word` has none of them.
pub(super) fn marks(word: &str) -> Option<String> {
    let chars: Vec<char> = word.chars().collect();
    let mut out = String::with_capacity(word.len());
    let mut changed = false;
    let mut i = 0;
    while i < chars.len() {
        let c = chars[i];
        let prev = i.checked_sub(1).map(|j| chars[j]);
        if matches!(c, '〜' | '～')
            && prev.is_some_and(char::is_alphanumeric)
            && chars.get(i + 1).is_some_and(char::is_ascii_digit)
        {
            out.push_str("から");
            changed = true;
        } else if c == '+'
            && !prev.is_some_and(|p| p.is_ascii_digit())
            && (2..=4).contains(&(chars.len() - i))
            && chars[i + 1..].iter().all(char::is_ascii_digit)
        {
            // A country code at the end of a word, before the rest of the phone number.
            let code: String = chars[i + 1..].iter().collect();
            out.push_str(&format!(
                "{} {}、",
                Lang::Ja.special_chars().plus,
                numbers::spell(&code, Lang::Ja)
            ));
            changed = true;
            break;
        } else if c == '（'
            && prev == Some('日')
            && chars.get(i + 2) == Some(&'）')
            && is_weekday(chars[i + 1])
        {
            out.push_str(&format!("（{}曜日）", chars[i + 1]));
            changed = true;
            i += 3;
            continue;
        } else {
            out.push(c);
        }
        i += 1;
    }
    changed.then_some(out)
}

/// A month and a day before a weekday the character pass cut out of its brackets, "1/2, 火,":
/// a date, though "1/2" alone is a half. The word may start with other text, "会議は1/2,".
pub(super) fn date_before_weekday(words: &[&str]) -> Option<(String, usize)> {
    let (body, end) = split_suffix(words.first()?);
    let (next, _) = split_suffix(words.get(1)?);
    let mut chars = next.chars();
    if !chars.next().is_some_and(is_weekday) || chars.next().is_some() {
        return None;
    }
    let start = body
        .rfind(|c: char| !c.is_ascii_digit() && c != '/')
        .map_or(0, |i| i + body[i..].chars().next().map_or(1, char::len_utf8));
    let (text, run) = body.split_at(start);
    let [month, day] = groups(run, '/')?[..] else { return None };
    Some((format!("{text}{}{end}", month_day(month, day)?), 1))
}

/// A weekday the character pass cut out of its brackets after a date, "5日, 月,", read in full:
/// the word after `prev` when `prev` ends on 日 and the word is a weekday alone.
pub(super) fn weekday(prev: Option<&str>, words: &[&str]) -> Option<(String, usize)> {
    let (day, _) = split_suffix(prev?);
    let (body, end) = split_suffix(words.first()?);
    let mut chars = body.chars();
    let c = chars.next().filter(|&c| is_weekday(c))?;
    (day.ends_with('日') && chars.next().is_none()).then(|| (format!("{c}曜日{end}"), 1))
}

/// A country code, "+81", before the rest of a phone number, read digit by digit in kana.
pub(super) fn country_code(words: &[&str]) -> Option<(String, usize)> {
    let code = words.first()?.strip_prefix('+')?;
    let next = words.get(1)?;
    if !(1..=3).contains(&code.len())
        || !all_digits(code)
        || !next.starts_with(|c: char| c.is_ascii_digit())
    {
        return None;
    }
    Some((format!("{} {}、", Lang::Ja.special_chars().plus, numbers::spell(code, Lang::Ja)), 1))
}

fn is_weekday(c: char) -> bool {
    "月火水木金土日".contains(c)
}

/// The groups of `run` cut at `separator`, when every group is digits.
fn groups(run: &str, separator: char) -> Option<Vec<&str>> {
    let groups: Vec<&str> = run.split(separator).collect();
    (groups.len() >= 2 && groups.iter().all(|g| all_digits(g))).then_some(groups)
}

/// `s` without its leading zeros, "0" for zero.
fn value(s: &str) -> &str {
    let trimmed = s.trim_start_matches('0');
    if trimmed.is_empty() { "0" } else { trimmed }
}

/// A month and a day, each one or two digits, read "3月14日".
fn month_day(month: &str, day: &str) -> Option<String> {
    let ok =
        |s: &str, max: u32| s.len() <= 2 && s.parse::<u32>().is_ok_and(|n| (1..=max).contains(&n));
    (ok(month, 12) && ok(day, 31)).then(|| format!("{}月{}日", value(month), value(day)))
}

/// A year, a month and a day, "2026/03/14", "2026-03-14" or "2026.03.14".
fn date(run: &str) -> Option<String> {
    let separator = run.chars().find(|c| matches!(c, '/' | '-' | '.'))?;
    match groups(run, separator)?.as_slice() {
        [year, month, day] if year.len() == 4 => {
            Some(format!("{year}年{}", month_day(month, day)?))
        }
        _ => None,
    }
}

/// A card's expiry, "08/27" after 有効期限, read as a month of a year.
fn expiry(run: &str, before: &str) -> Option<String> {
    if !before.trim_end_matches('は').ends_with("有効期限") {
        return None;
    }
    match groups(run, '/')?.as_slice() {
        [month, year] if month.len() == 2 && year.len() == 2 => {
            month_day(month, "1")?;
            Some(format!("20{year}年{}月", value(month)))
        }
        _ => None,
    }
}

/// Two numbers with a slash: a half, a third or a quarter in lowest terms, "1/4" read "4分の1",
/// and a month and a day otherwise, "3/5", "3/15", "10/12" or "07/01".
fn slashed(run: &str) -> Option<String> {
    let [a, b] = groups(run, '/')?[..] else { return None };
    let padded = (a.len() > 1 && a.starts_with('0')) || (b.len() > 1 && b.starts_with('0'));
    if !padded && a.len() <= 2 && b.len() <= 2 {
        let (x, y) = (a.parse::<u32>().ok()?, b.parse::<u32>().ok()?);
        if 0 < x && x < y && y <= 4 && gcd(x, y) == 1 {
            return Some(format!("{b}分の{a}"));
        }
    }
    month_day(a, b)
}

fn gcd(a: u32, b: u32) -> u32 {
    if b == 0 { a } else { gcd(b, a % b) }
}

/// A time of day, `H:MM`, read "7時5分", or "7時" on the hour. More than 24 hours is a duration
/// in minutes and seconds, "48:12" read "48分12秒", unless it is a late-night hour of a schedule
/// before に, から or まで: "25:00に" is "25時に".
fn time(run: &str, after: &str) -> Option<String> {
    let [h, m] = groups(run, ':')?[..] else { return None };
    if h.len() > 2 || m.len() != 2 || m.parse::<u32>().ok()? >= 60 {
        return None;
    }
    let (h, m) = (value(h), value(m));
    let hours = h.parse::<u32>().ok()?;
    let late_night = hours < 30 && ["に", "から", "まで"].iter().any(|w| after.starts_with(w));
    if hours > 24 && !late_night {
        return Some(format!("{h}分{m}秒"));
    }
    Some(if m == "0" { format!("{h}時") } else { format!("{h}時{m}分") })
}

/// Two times with a dash, "14:00-16:00".
fn time_range(run: &str) -> Option<String> {
    let (from, to) = run.split_once('-')?;
    Some(format!("{}から{}", time(from, "")?, time(to, "")?))
}

/// A version or an address with two points or more, "2.0.3" read "2 点 0 点 3". A part with a
/// leading zero, or as long as a code, is read digit by digit.
fn version(run: &str) -> Option<String> {
    let parts = groups(run, '.')?;
    if parts.len() < 3 {
        return None;
    }
    let read = |p: &&str| {
        if (p.len() > 1 && p.starts_with('0')) || p.len() > 4 {
            p.chars().map(String::from).collect::<Vec<_>>().join(" ")
        } else {
            p.to_string()
        }
    };
    Some(format!(" {} ", parts.iter().map(read).collect::<Vec<_>>().join(" 点 ")))
}

/// Two numbers with a dash: a range when the first is the smaller and both are short or years,
/// "3-5" read "3から5"; a score, "3-2で" or "スコア3-2", read "3対2"; and a section, "2-1", read
/// "2の1". Longer groups are a code: see [`code`].
fn range(run: &str, before: &str, after: &str) -> Option<String> {
    let [a, b] = groups(run, '-')?[..] else { return None };
    let short = |s: &str| s.len() <= 3 && (s.len() == 1 || !s.starts_with('0'));
    let year = |s: &str| s.len() == 4 && (s.starts_with("19") || s.starts_with("20"));
    let (x, y) = (a.parse::<u32>().ok()?, b.parse::<u32>().ok()?);
    // A score whichever side won: "2-3で負けた", "スコア 1-4".
    let won_or_lost = ["で勝", "で負", "で引き分け"].iter().any(|w| after.starts_with(w));
    if (won_or_lost || before.ends_with("スコア")) && a.len() <= 2 && b.len() <= 2 {
        return Some(format!("{a}対{b}"));
    }
    // "2024-25" a few years on, as the numbers rule reads it; "2026-77" is a code.
    let years_on = year(a) && b.len() == 2 && (x % 100 < y && y <= x % 100 + 10);
    if ((short(a) && short(b)) || (year(a) && year(b))) && x < y || years_on {
        return Some(format!("{a}から{b}"));
    }
    if a.len() <= 2 && b.len() <= 2 && short(a) && short(b) {
        let score = after.starts_with('で') || before.ends_with("スコア");
        let joint = if score { "対" } else { "の" };
        return Some(format!("{a}{joint}{b}"));
    }
    None
}

/// A phone, order or case number, groups of digits with dashes or slashes, "090-7946-0018":
/// every digit in kana, the groups joined by の, as it is read out. A date is not one.
fn code(run: &str) -> Option<String> {
    let separator = run.chars().find(|c| matches!(c, '-' | '/'))?;
    let groups = groups(run, separator)?;
    if groups.iter().map(|g| g.len()).sum::<usize>() < 4 || date(run).is_some() {
        return None;
    }
    let spelled: Vec<String> = groups.iter().map(|g| numbers::spell(g, Lang::Ja)).collect();
    Some(format!(" {} ", spelled.join(" の ")))
}
