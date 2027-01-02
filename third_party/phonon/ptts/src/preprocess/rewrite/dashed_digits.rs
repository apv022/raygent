// Modified for Raygent. See third_party/phonon/README.md.
//! Digits in groups: "555-123-4567" becomes "555 123 4 5 6 7".

use super::split_suffix;
use crate::preprocess::Lang;

/// Digit sequences with at least two `-` or `_` separators, such as phone numbers, ISBNs, card
/// numbers or identifiers: dashes become spaces, underscores are spoken, groups of up to 3 digits
/// are kept as numbers and longer ones are spelled out digit by digit ("555 123 4 5 6 7", "978 3
/// 16 1 4 8 4 1 0 0", "555 underscore 123 underscore 4 5 6 7").
///
/// Dates written with dashes ("2024-05-12", "12-05-24") and sequences with a single separator
/// ("10-15", "2024-2025") are left alone.
pub(super) fn dashed_digits(word: &str, lang: Lang) -> Option<String> {
    let (body, suffix) = split_suffix(word);
    if !body.chars().all(|c| c.is_ascii_digit() || is_separator(c))
        || body.matches(is_separator).count() < 2
    {
        return None;
    }
    let groups = groups(body)?;
    // Only a dashed sequence can be a date: the underscores of "2024_05_12" should be heard.
    if !body.contains('_') && looks_like_date(&groups) {
        return None;
    }
    let mut words = vec![];
    for (group, separator) in groups {
        if group.len() >= 4 {
            words.extend((0..group.len()).map(|i| &group[i..=i]));
        } else {
            words.push(group);
        }
        if separator == Some('_') {
            words.push(lang.special_chars().underscore);
        }
    }
    Some(format!("{}{suffix}", words.join(" ")))
}

fn is_separator(c: char) -> bool {
    c == '-' || c == '_'
}

/// `body` cut at its separators, each group with the separator after it; `None` when a separator
/// is leading, trailing or doubled ("-5", "12-", "1--2").
fn groups(body: &str) -> Option<Vec<(&str, Option<char>)>> {
    let mut groups = vec![];
    let mut start = 0;
    for (i, c) in body.char_indices().filter(|&(_, c)| is_separator(c)) {
        if i == start {
            return None;
        }
        groups.push((&body[start..i], Some(c)));
        start = i + 1;
    }
    if start == body.len() {
        return None;
    }
    groups.push((&body[start..], None));
    Some(groups)
}

/// Whether three groups read as a date: `YYYY-MM-DD`, or `DD-MM-YYYY` / `MM-DD-YYYY` with a 2- or
/// 4-digit year, with a plausible day and month in either order.
fn looks_like_date(groups: &[(&str, Option<char>)]) -> bool {
    fn day_month(x: &str, y: &str) -> bool {
        if x.len() > 2 || y.len() > 2 {
            return false;
        }
        match (x.parse::<u32>(), y.parse::<u32>()) {
            (Ok(x), Ok(y)) => {
                ((1..=31).contains(&x) && (1..=12).contains(&y))
                    || ((1..=12).contains(&x) && (1..=31).contains(&y))
            }
            _ => false,
        }
    }
    match groups {
        [(a, _), (b, _), (c, _)] => {
            (a.len() == 4 && day_month(b, c)) || ((c.len() == 4 || c.len() == 2) && day_month(a, b))
        }
        _ => false,
    }
}
