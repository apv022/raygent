// Modified for Raygent. See third_party/phonon/README.md.
//! Times of day: "3:45PM" becomes "3-45 PM", "08:20" in German "8 Uhr 20".

use super::{digits, suffix};
use crate::preprocess::Lang;

/// A time of day in the way `lang` writes it, read the way it is spoken. Spanish and Portuguese
/// times are left alone.
pub(super) fn times(word: &str, lang: Lang) -> Option<String> {
    match lang {
        Lang::En => en(word),
        Lang::Fr => fr(word),
        Lang::De => de(word),
        _ => None,
    }
}

/// `H:MM` or `H.MM`, with an optional `AM` / `PM`, read "H-MM PM", or "H PM" on the hour. A dot
/// needs the `AM` / `PM`: "12.30" is as likely a decimal number.
fn en(word: &str) -> Option<String> {
    let (hour, minutes, separator, rest) = parse(word, &[':', '.'])?;
    let meridiem =
        ["AM", "PM", "am", "pm"].into_iter().find_map(|m| Some((m, rest.strip_prefix(m)?)));
    let (meridiem, rest) = meridiem.unwrap_or(("", rest));
    let suffix = suffix(rest)?;
    if separator == '.' && meridiem.is_empty() {
        return None;
    }
    let time = if minutes == "00" { hour.to_string() } else { format!("{hour}-{minutes}") };
    match meridiem {
        "" => Some(format!("{time}{suffix}")),
        meridiem => Some(format!("{time} {}{suffix}", meridiem.to_uppercase())),
    }
}

/// `H:MM` or `HhMM`, read "HhMM".
fn fr(word: &str) -> Option<String> {
    let (hour, minutes, _, rest) = parse(word, &[':', 'h', 'H'])?;
    Some(format!("{hour}h{minutes}{}", suffix(rest)?))
}

/// `H:MM` or `H.MM`, read "H Uhr MM", or "H Uhr" on the hour.
fn de(word: &str) -> Option<String> {
    let (hour, minutes, _, rest) = parse(word, &[':', '.'])?;
    let suffix = suffix(rest)?;
    match minutes {
        "00" => Some(format!("{hour} Uhr{suffix}")),
        minutes => Some(format!("{hour} Uhr {minutes}{suffix}")),
    }
}

/// One or two digits of hours, one of `separators`, two to four digits of minutes, and the rest
/// of `word`. A leading zero is dropped from the hours.
fn parse<'a>(word: &'a str, separators: &[char]) -> Option<(&'a str, &'a str, char, &'a str)> {
    let (hour, rest) = digits(word, 1, 2)?;
    let separator = rest.chars().next().filter(|c| separators.contains(c))?;
    let (minutes, rest) = digits(&rest[separator.len_utf8()..], 2, 4)?;
    let hour = if hour.len() == 2 { hour.strip_prefix('0').unwrap_or(hour) } else { hour };
    Some((hour, minutes, separator, rest))
}
