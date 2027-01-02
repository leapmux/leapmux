//! Date and time controls expose their parts in display order. Meaning and ranges
//! determine the input. A completed write requires a read of every part.
use super::target::{replace_with_keys, wait_until, ActionTarget, Desktop, NativeElement};
use crate::backend::BackendError;
use crate::proto::leapmux::v1::RpcErrorReason;
use crate::session::InputPermit;
use std::collections::BTreeMap;
use std::time::Duration;

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub(super) enum Part {
    Year,
    Month,
    Day,
    Hour,
    Minute,
    Period,
}
use Part::{Day, Hour, Minute, Month, Period, Year};

type Values = BTreeMap<Part, u32>;
type Handle<D> = <<D as Desktop>::Element as NativeElement>::Handle;

#[derive(Debug)]
pub(super) struct Segment<H> {
    pub handle: H,
    pub label: String,
    pub range: Option<(u32, u32)>,
    pub shown: String,
}

pub(super) struct Field<H> {
    pub parts: Vec<Segment<H>>,
    pub pattern: String,
    pub segmented: bool,
}

impl<H> Default for Field<H> {
    fn default() -> Self {
        Self {
            parts: Vec::new(),
            pattern: String::new(),
            segmented: false,
        }
    }
}

fn failure(message: &str) -> BackendError {
    BackendError::failed_precondition(RpcErrorReason::Unspecified, message)
}

fn unknown() -> BackendError {
    failure("LeapMux entered nothing. This date or time layout is not verified. Click each part in the order shown, use press for each digit, then press Tab and check the result.")
}

#[cfg(any(target_os = "windows", target_os = "linux", test))]
pub(crate) fn part_value(
    label: Option<String>,
    range: Option<(u32, u32)>,
    current: impl FnOnce() -> Option<u32>,
) -> Option<String> {
    // A browser can speak a localized month name while exposing its number separately.
    // An empty month can report zero, outside the range of the control.
    current()
        .filter(|n| range.is_some_and(|(low, high)| (low..=high).contains(n)))
        .map(|n| n.to_string())
        .or_else(|| label.filter(|s| !s.is_empty()))
}

#[test]
fn month_reads_the_numeric_value_behind_a_localized_name() {
    for (name, n) in [("May", 5), ("Oktober", 10), ("五月", 5), ("10월", 10)] {
        assert_eq!(
            part_value(Some(name.into()), Some((1, 12)), || Some(n)),
            Some(n.to_string())
        );
    }
    assert_eq!(
        part_value(Some("May".into()), Some((1, 12)), || Some(0)),
        Some("May".into())
    );
}

fn number(text: &str) -> Option<u32> {
    text.trim()
        .trim_end_matches(['년', '월', '일', '시', '분', '年', '月', '日', '時'])
        .trim()
        .parse()
        .ok()
}

fn valid_date(year: u32, month: u32, day: u32) -> bool {
    let leap = year.is_multiple_of(4) && (!year.is_multiple_of(100) || year.is_multiple_of(400));
    let last = match month {
        2 => 28 + u32::from(leap),
        4 | 6 | 9 | 11 => 30,
        _ => 31,
    };
    year > 0 && (1..=12).contains(&month) && (1..=last).contains(&day)
}

pub(super) fn iso(text: &str) -> Option<Result<Values, BackendError>> {
    if !text.is_ascii() {
        return None;
    }
    let shape: String = text
        .chars()
        .map(|c| if c.is_ascii_digit() { '0' } else { c })
        .collect();
    let mut values = Values::new();
    if !matches!(
        shape.as_str(),
        "0000-00" | "0000-00-00" | "00:00" | "0000-00-00T00:00"
    ) {
        return None;
    }
    let invalid = || {
        Err(failure(
            "The ISO date or time is outside its valid range. Nothing was entered.",
        ))
    };
    if shape.starts_with("0000-") {
        let year = number(&text[..4])?;
        let month = number(&text[5..7])?;
        let day = if text.len() >= 10 {
            number(&text[8..10])?
        } else {
            1
        };
        if !valid_date(year, month, day) {
            return Some(invalid());
        }
        values.insert(Year, year);
        values.insert(Month, month);
        if text.len() >= 10 {
            values.insert(Day, day);
        }
    }
    if shape.ends_with("00:00") {
        let time = &text[text.len() - 5..];
        let hour = number(&time[..2])?;
        let minute = number(&time[3..])?;
        if hour >= 24 || minute >= 60 {
            return Some(invalid());
        }
        values.insert(Hour, hour);
        values.insert(Minute, minute);
    }
    Some(Ok(values))
}

pub(crate) fn is_period(value: &str) -> bool {
    matches!(
        value.trim().to_lowercase().as_str(),
        "am/pm"
            | "a.m."
            | "p.m."
            | "am"
            | "pm"
            | "오전/오후"
            | "오전"
            | "오후"
            | "午前/午後"
            | "午前"
            | "午後"
    )
}
impl<H> Segment<H> {
    fn kind(&self) -> Option<Part> {
        let lower = self.label.trim().to_lowercase();
        let token = lower.split([' ', ':', '(', '（', ',']).next()?;
        if token.is_empty() && is_period(&self.shown) {
            return Some(Period);
        }
        let by_label = match token {
            "year" | "jahr" | "baujahr" | "년" | "연도" | "年" | "西暦" => Some(Year),
            "month" | "monat" | "월" | "月" => Some(Month),
            "day" | "tag" | "일" | "日" => Some(Day),
            "hour" | "hours" | "stunde" | "stunden" | "시" | "시간" | "時" | "時間" => {
                Some(Hour)
            }
            "minute" | "minutes" | "minuten" | "분" | "分" => Some(Minute),
            "am/pm" | "am" | "pm" | "오전/오후" | "오전" | "오후" | "午前/午後" | "午前"
            | "午後" => Some(Period),
            _ => None,
        };
        let by_range = match self.range {
            Some((1, 28..=31)) => Some(Day),
            Some((0, 23)) => Some(Hour),
            Some((0, 59)) => Some(Minute),
            Some((1, 2) | (0, 1)) => Some(Period),
            Some((_, max)) if max >= 1000 => Some(Year),
            // Both the hour and the month can have this range.
            Some((1, 12)) => return by_label.filter(|k| matches!(k, Hour | Month)),
            _ => None,
        };
        if by_label.is_some() && by_range.is_some() && by_label != by_range {
            return None;
        }
        by_label.or(by_range)
    }

    fn value(&self, part: Part) -> Option<u32> {
        if part == Period {
            match self.shown.trim().to_lowercase().as_str() {
                "am" | "a.m." | "오전" | "午前" => return Some(1),
                "pm" | "p.m." | "오후" | "午後" => return Some(2),
                _ => {}
            }
            if self.range == Some((0, 1)) {
                return number(&self.shown)?.checked_add(1);
            }
        }
        number(&self.shown)
    }
}

fn plan<H>(parts: &[Segment<H>], mut wanted: Values) -> Result<Values, BackendError> {
    let mut known = Values::new();
    for p in parts {
        let kind = p.kind().ok_or_else(|| {
            failure("A date or time part has no identifiable meaning. Nothing was entered.")
        })?;
        if known.insert(kind, 0).is_some() {
            return Err(failure(
                "Two date or time parts have the same meaning. Nothing was entered.",
            ));
        }
    }
    if known.contains_key(&Period) {
        let hour = wanted.get_mut(&Hour).ok_or_else(unknown)?;
        let period = 1 + u32::from(*hour >= 12);
        *hour = (*hour + 11) % 12 + 1;
        wanted.insert(Period, period);
    }
    if !known.keys().eq(wanted.keys()) {
        return Err(failure(
            "The available date or time parts do not match the ISO input. Nothing was entered.",
        ));
    }
    for p in parts {
        let kind = p.kind().ok_or_else(unknown)?;
        let value = wanted[&kind];
        if let Some((low, high)) = p.range {
            if kind == Hour && (high == 12) != known.contains_key(&Period) {
                return Err(unknown());
            }
            if kind != Period && !(low..=high).contains(&value) {
                return Err(failure("The requested value is outside the range of a date or time part. Nothing was entered."));
            }
        }
    }
    Ok(wanted)
}

fn read_all<H>(parts: &[Segment<H>]) -> Option<Values> {
    let mut values = Values::new();
    for p in parts {
        let key = p.kind()?;
        if values.insert(key, p.value(key)?).is_some() {
            return None;
        }
    }
    Some(values)
}

/// The part order is the accessibility order. Uppercase M means month,
/// lowercase m means minute, and P is the AM/PM control. A text pattern
/// is a separate kind of field and never matches a list of parts.
const VERIFIED: &[(&str, &str, &[&str])] = &[
    (
        "com.apple.Safari",
        "AXDateTimeArea",
        &[
            "MDY", "DMY", "YMD", "hm", "hmP", "Phm", "MDYhmP", "DMYhm", "YMDPhm", "YMDhm",
        ],
    ),
    ("com.apple.Safari", "AXTextField", &["dd.mm.yyyy"]),
    (
        "com.google.Chrome",
        "AXDateField",
        &[
            "MDY", "DMY", "YMD", "MY", "YM", "MDYhmP", "DMYhm", "YMDPhm", "YMDhm",
        ],
    ),
    ("com.google.Chrome", "AXTimeField", &["hmP", "hm", "Phm"]),
    ("com.google.Chrome", "AXTextField", &["dd.mm.yyyy"]),
    (
        "msedge.exe",
        "Edit",
        &[
            "MDY",
            "DMY",
            "YMD",
            "MY",
            "YM",
            "MDYhmP",
            "DMYhm",
            "YMDPhm",
            "YMDhm",
            "dd.mm.yyyy",
        ],
    ),
    ("msedge.exe", "Element", &["hmP", "hm", "Phm"]),
    (
        "google-chrome",
        "date editor",
        &[
            "MDY", "DMY", "YMD", "MY", "YM", "hmP", "Phm", "hm", "MDYhmP", "DMYhm", "YMDPhm",
            "YMDhm",
        ],
    ),
    ("google-chrome", "entry", &["dd.mm.yyyy"]),
    (
        "Navigator.firefox_firefox",
        "date editor",
        &["MDY", "DMY", "YMD", "MDYhmP", "DMYhm", "YMDPhm", "YMDhm"],
    ),
    ("Navigator.firefox_firefox", "panel", &["hmP", "Phm", "hm"]),
    (
        "Navigator.firefox_firefox",
        "entry",
        &["yyyy-mm", "dd.mm.yyyy"],
    ),
    ("Navigator.firefox", "date editor", &["MDY", "MDYhmP"]),
    ("Navigator.firefox", "panel", &["hmP"]),
    ("Navigator.firefox", "entry", &["yyyy-mm", "dd.mm.yyyy"]),
];

fn supported(app: &str, role: &str, order: &str) -> bool {
    VERIFIED.iter().any(|(application, control, orders)| {
        app == *application && role == *control && orders.contains(&order)
    })
}

fn layout<H>(field: &Field<H>) -> Option<String> {
    if field.parts.is_empty() {
        return (!field.segmented && !field.pattern.is_empty()).then(|| field.pattern.clone());
    }
    field
        .parts
        .iter()
        .map(|part| {
            Some(match part.kind()? {
                Year => 'Y',
                Month => 'M',
                Day => 'D',
                Hour => 'h',
                Minute => 'm',
                Period => 'P',
            })
        })
        .collect()
}
pub(super) fn pattern_hint(text: &str) -> String {
    text.trim().to_ascii_lowercase()
}

fn patterned(pattern: &str, values: &Values) -> Option<String> {
    if pattern == "yyyy-mm" && values.len() == 2 {
        return Some(format!(
            "{:04}-{:02}",
            values.get(&Year)?,
            values.get(&Month)?
        ));
    }
    if pattern != "dd.mm.yyyy" || values.len() != 3 {
        return None;
    }
    Some(format!(
        "{:02}.{:02}.{:04}",
        values.get(&Day)?,
        values.get(&Month)?,
        values.get(&Year)?
    ))
}

fn show_pattern(value: &str) -> Option<String> {
    if value.len() == 7 && iso(value).is_some_and(|date| date.is_ok()) {
        return Some(format!("The field now shows {value}."));
    }
    if value.is_empty() {
        return Some("The field is empty.".into());
    }
    let (day, rest) = value.split_once('.')?;
    let (month, year) = rest.split_once('.')?;
    let date = format!("{year}-{month}-{day}");
    iso(&date)?.ok()?;
    Some(format!("The field now shows {value}."))
}

fn same_field<H: PartialEq>(first: &[Segment<H>], second: &[Segment<H>]) -> bool {
    first.len() == second.len()
        && first
            .iter()
            .zip(second)
            .all(|(a, b)| a.handle == b.handle && a.kind() == b.kind() && a.label == b.label)
}

fn current<D: Desktop>(
    desktop: &D,
    field: &Handle<D>,
    parts: &[Segment<Handle<D>>],
) -> Option<Values> {
    let state = desktop.calendar(field);
    if !same_field(parts, &state.parts) {
        return None;
    }
    read_all(&state.parts)
}

// Safari can describe a blank period as AM or PM before a key commits the choice.
fn period_selected(current: Option<u32>, wanted: u32, steps: usize, explicit: bool) -> bool {
    current == Some(wanted) && (!explicit || steps > 0)
}
#[test]
fn a_gray_period_is_not_a_committed_choice() {
    assert!(!period_selected(Some(2), 2, 0, true));
    assert!(period_selected(Some(2), 2, 2, true));
    assert!(period_selected(Some(1), 1, 0, false));
}
fn keys_for(part: Part, value: u32) -> String {
    match part {
        Period => "Up".into(),
        Year => format!("{value:04}"),
        _ => format!("{value:02}"),
    }
}

fn enter<D: Desktop>(
    desktop: &mut D,
    permit: &InputPermit,
    field: &Handle<D>,
    parts: &[Segment<Handle<D>>],
    values: &Values,
) -> Result<(), BackendError> {
    for (&part, &value) in values {
        permit.check()?;
        let segment = parts
            .iter()
            .find(|s| s.kind() == Some(part))
            .ok_or_else(unknown)?;
        let target = desktop.read(&segment.handle).map_err(|_| unknown())?;
        if target.is_password() || target.name() != segment.label {
            return Err(unknown());
        }
        let point = desktop.click_point(&target).ok_or_else(unknown)?;
        if desktop.cover(point, &target).is_some() {
            return Err(failure("Another window covers a date or time part."));
        }
        permit.check()?;
        desktop.click(permit, point)?;
        if !wait_until(desktop, permit, super::target::FOCUS_LIMIT, |d| {
            d.has_focus(&segment.handle)
        })? {
            return Err(failure("The selected part did not receive keyboard focus."));
        }
        let keys = keys_for(part, value);
        if part == Period {
            // A blank two-state spinner can first select AM. Read it after each step.
            let read_period = |d: &D| {
                let latest = d.calendar(field);
                let part = latest
                    .parts
                    .iter()
                    .find(|p| p.handle == segment.handle && p.kind() == Some(Period))?;
                part.value(Period)
            };
            let mut now = read_period(desktop);
            for step in 0..2 {
                if period_selected(now, value, step, segment.label.is_empty()) {
                    break;
                }
                permit.check()?;
                if !desktop.has_focus(field) && !desktop.has_focus(&segment.handle) {
                    return Err(failure("The date or time field lost focus."));
                }
                desktop.press_part(permit, &keys)?;
                if !wait_until(desktop, permit, super::target::FOCUS_LIMIT, |d| {
                    read_period(d).is_some_and(|v| matches!(v, 1 | 2) && Some(v) != now)
                })? {
                    return Err(failure(
                        "The application did not report a change to AM or PM.",
                    ));
                }
                now = read_period(desktop);
            }
            continue;
        }
        for key in keys.chars() {
            permit.check()?;
            if !desktop.has_focus(field) && !desktop.has_focus(&segment.handle) {
                return Err(failure("The date or time field lost focus."));
            }
            desktop.press_part(permit, &key.to_string())?;
        }
        // A web view can process a later click before the last digit. Wait for
        // this control to publish its number before selecting the next part.
        if !wait_until(
            desktop,
            permit,
            super::target::TEXT_LIMIT.max(Duration::from_millis(600)),
            |d| {
                let observed = d.calendar(field);
                observed.parts.iter().any(|p| {
                    p.handle == segment.handle
                        && p.kind() == Some(part)
                        && p.value(part) == Some(value)
                })
            },
        )? {
            return Err(failure(
                "The selected part did not show the requested number.",
            ));
        }
    }
    // Verify while focus can still permit a restore, then check the committed result too.
    if !wait_until(
        desktop,
        permit,
        super::target::TEXT_LIMIT.max(Duration::from_millis(750)),
        |d| current(d, field, parts).as_ref() == Some(values),
    )? {
        return Err(failure(
            "The date or time parts do not match the requested value.",
        ));
    }
    // Firefox exposes edited parts before committing the last one to the form.
    // Tab leaves that part. Never send it after focus has left the field.
    permit.check()?;
    if !same_field(parts, &desktop.calendar(field).parts) || !desktop.has_focus(field) {
        return Err(failure(
            "The date or time field lost focus before the last part was committed.",
        ));
    }
    permit.check()?;
    desktop.press_part(permit, "Tab")?;
    if wait_until(
        desktop,
        permit,
        super::target::TEXT_LIMIT.max(Duration::from_millis(750)),
        |d| current(d, field, parts).as_ref() == Some(values),
    )? {
        Ok(())
    } else {
        Err(failure(
            "The complete date or time does not match the requested value.",
        ))
    }
}

fn describe(values: &Values) -> String {
    if !valid_previous(values) {
        return "unreadable".into();
    }
    let mut result = String::new();
    if let Some(year) = values.get(&Year) {
        result = format!("{year:04}-{:02}", values[&Month]);
        if let Some(day) = values.get(&Day) {
            result.push_str(&format!("-{day:02}"));
        }
    }
    if let Some(&hour) = values.get(&Hour) {
        if !result.is_empty() {
            result.push('T');
        }
        let hour = match values.get(&Period) {
            Some(1) => hour % 12,
            Some(2) => hour % 12 + 12,
            _ => hour,
        };
        result.push_str(&format!("{hour:02}:{:02}", values[&Minute]));
    }
    result
}

pub(super) enum Outcome {
    Ordinary,
    Verified(String),
}

pub(super) fn fill<D: Desktop>(
    desktop: &mut D,
    permit: &InputPermit,
    target: &ActionTarget<D::Element>,
    point: (f64, f64),
    text: &str,
) -> Result<Outcome, BackendError> {
    let Some(parsed) = iso(text) else {
        return Ok(Outcome::Ordinary);
    };
    let field = target.element.handle().ok_or_else(unknown)?;
    let is_same = |d: &D| {
        d.read(field).is_ok_and(|el| {
            !el.is_password()
                && el.handle() == Some(field)
                && el.application() == target.element.application()
                && el.role() == target.element.role()
                && el.name() == target.element.name()
        })
    };
    let requested = parsed?;
    let state = desktop.calendar(field);
    permit.check()?;
    let Some(order) = layout(&state) else {
        return Err(unknown());
    };
    if !supported(target.element.application(), target.element.role(), &order) || !is_same(desktop)
    {
        return Err(unknown());
    }
    if state.parts.is_empty() {
        let values = requested;
        let formatted = patterned(&state.pattern, &values).ok_or_else(unknown)?;
        let read = |d: &D| match d.shown_text(field) {
            std::task::Poll::Ready(text) => text,
            std::task::Poll::Pending => None,
        };
        let old = read(desktop);
        let result = replace_with_keys(desktop, permit, target, point, &formatted);
        permit.check()?;
        if result.is_ok()
            && wait_until(
                desktop,
                permit,
                super::target::TEXT_LIMIT.max(Duration::from_millis(750)),
                |d| read(d).as_ref() == Some(&formatted),
            )?
            && is_same(desktop)
        {
            return Ok(Outcome::Verified(text.into()));
        }
        // A restore must never take focus back from another control.
        if let Some(old) = old.filter(|old| read(desktop).as_ref() != Some(old)) {
            if let Ok(live) = desktop.read(field) {
                if !live.is_password()
                    && live.handle() == Some(field)
                    && live.name() == target.element.name()
                    && live.application() == target.element.application()
                    && live.role() == target.element.role()
                    && desktop.has_focus(field)
                {
                    permit.check()?;
                    if desktop.replace_text(&live, &old).is_ok() {
                        wait_until(
                            desktop,
                            permit,
                            super::target::TEXT_LIMIT.max(Duration::from_millis(750)),
                            |d| read(d).as_ref() == Some(&old),
                        )?;
                    }
                }
            }
        }
        permit.check()?;
        let now = read(desktop);
        let report = now
            .as_deref()
            .and_then(show_pattern)
            .unwrap_or_else(|| "The field cannot be read.".into());
        return Err(failure(&format!(
            "The date or time did not match. {report}"
        )));
    }
    let values = plan(&state.parts, requested)?;
    // A missing or covered part must fail before the first key, including a part
    // that the application exposes only after opening a separate picker.
    for segment in &state.parts {
        permit.check()?;
        let el = desktop
            .read(&segment.handle)
            .map_err(|_| failure("A date or time part disappeared before input."))?;
        let point = desktop.click_point(&el).ok_or_else(|| {
            failure("A date or time part is outside the visible area. Nothing was entered.")
        })?;
        if el.is_password() || el.name() != segment.label || desktop.cover(point, &el).is_some() {
            return Err(failure(
                "A date or time part changed or is covered. Nothing was entered.",
            ));
        }
    }
    let previous = read_all(&state.parts);
    if let Err(error) = enter(desktop, permit, field, &state.parts, &values) {
        permit.check()?;
        let mut restored = false;
        if let Some(old) = previous.filter(valid_previous) {
            let latest = desktop.calendar(field);
            if same_field(&state.parts, &latest.parts)
                && is_same(desktop)
                && desktop.has_focus(field)
            {
                restored = enter(desktop, permit, field, &state.parts, &old).is_ok();
            }
        }
        permit.check()?;
        let now = current(desktop, field, &state.parts)
            .filter(valid_previous)
            .as_ref()
            .map_or_else(
                || "The field cannot be read.".to_owned(),
                |v| format!("The field now shows {}.", describe(v)),
            );
        let status = if restored {
            "LeapMux restored the previous value."
        } else {
            "LeapMux could not verify a restore."
        };
        return Err(failure(&format!("{} {status} {now}", error.message)));
    }
    // enter returns only after a complete read matches every requested part.
    Ok(Outcome::Verified(describe(&values)))
}

fn valid_previous(values: &Values) -> bool {
    values
        .get(&Year)
        .is_none_or(|&year| valid_date(year, values[&Month], *values.get(&Day).unwrap_or(&1)))
        && values.get(&Hour).is_none_or(|&hour| {
            values[&Minute] < 60
                && match values.get(&Period) {
                    None => hour < 24,
                    Some(p) => matches!(p, 1 | 2) && (1..=12).contains(&hour),
                }
        })
}

#[cfg(test)]
mod tests {
    use super::*;
    fn part(label: &str, range: (u32, u32), shown: &str) -> Segment<()> {
        Segment {
            label: label.into(),
            handle: (),
            range: Some(range),
            shown: shown.into(),
        }
    }
    #[test]
    fn unreadable_parts_never_become_a_time_in_a_failure() {
        let bad = Values::from([(Hour, 0), (Minute, 93)]);
        assert_eq!(describe(&bad), "unreadable");
        assert_eq!(show_pattern("29.02.2027"), None);
        let bad = Values::from([(Year, 1), (Month, 0), (Day, 15)]);
        assert_eq!(describe(&bad), "unreadable");
    }

    #[test]
    fn valid_iso_requires_real_calendar_values() {
        for bad in [
            "2027-02-29",
            "1900-02-29",
            "2027-04-31",
            "0000-01",
            "2027-13",
            "24:00",
            "23:60",
            "2027-01-15T24:00",
        ] {
            assert!(iso(bad).unwrap().is_err(), "{bad}");
        }
        for good in [
            "2000-02-29",
            "2027-01",
            "00:00",
            "23:59",
            "2027-01-15T14:30",
        ] {
            assert_eq!(describe(&iso(good).unwrap().unwrap()), good);
        }
        for other in ["", "Jan", "2027-1-1", "한글"] {
            assert!(iso(other).is_none());
        }
    }
    #[test]
    fn roles_and_ranges_identify_parts_in_any_order() {
        for (month, day, year) in [
            ("Month", "Day", "Year"),
            ("Monat", "Tag", "Baujahr"),
            ("월", "일", "년"),
            ("月", "日", "年"),
        ] {
            let mut parts = [
                part(day, (1, 31), "15"),
                part(year, (1, 275_760), "2027"),
                part(month, (1, 12), "01"),
            ];
            let target = iso("2027-01-15").unwrap().unwrap();
            assert_eq!(
                plan(&parts, target.clone()).unwrap(),
                read_all(&parts).unwrap()
            );
            assert!(plan(&parts[1..], target.clone()).is_err());
            parts[0].label = "Month".into();
            assert!(plan(&parts, target).is_err());
        }
    }
    #[test]
    fn safari_period_has_a_description_without_a_label() {
        let segment = Segment {
            handle: (),
            label: String::new(),
            range: None,
            shown: "AM".into(),
        };
        assert_eq!(segment.kind(), Some(Period));
        assert_eq!(segment.value(Period), Some(1));
    }
    #[test]
    fn period_uses_the_spin_control_in_every_language() {
        // Korean Chrome ignores A and P. One Up changes an existing period to the other one.
        assert_eq!(keys_for(Period, 2), "Up");
    }
    #[test]
    fn a_localized_month_name_is_read_as_a_number() {
        let displayed = part_value(Some("November".into()), Some((1, 12)), || Some(11)).unwrap();
        let month = part("Month Month of issue", (1, 12), &displayed);
        assert_eq!(month.value(Month), Some(11));
    }
    #[test]
    fn twelve_hour_clock_requires_the_period() {
        let parts = [
            part("AM/PM", (1, 2), "PM"),
            part("Hours", (1, 12), "02"),
            part("Minutes", (0, 59), "30"),
        ];
        for (input, hour, period) in [("00:00", 12, 1), ("12:00", 12, 2), ("14:30", 2, 2)] {
            let target = iso(input).unwrap().unwrap();
            assert!(plan(&parts[1..], target.clone()).is_err());
            let expected = plan(&parts, target).unwrap();
            assert_eq!((expected[&Hour], expected[&Period]), (hour, period));
            assert_eq!(describe(&expected), input);
        }
        assert_eq!(describe(&read_all(&parts).unwrap()), "14:30");
    }
    #[test]
    fn an_explicit_pattern_requires_all_parts() {
        let values = iso("2027-01-15").unwrap().unwrap();
        assert_eq!(
            patterned("dd.mm.yyyy", &values).as_deref(),
            Some("15.01.2027")
        );
        assert!(patterned("mm/dd/yyyy", &values).is_none());
        assert!(patterned("dd.mm.yyyy", &iso("2027-01").unwrap().unwrap()).is_none());
    }

    #[test]
    fn verified_orders_have_a_complete_input_and_readback() {
        for (app, role, orders) in VERIFIED {
            for &order in *orders {
                let input = match order {
                    "MDY" | "DMY" | "YMD" | "dd.mm.yyyy" => "2028-02-29",
                    "MY" | "YM" | "yyyy-mm" => "2028-02",
                    "hm" | "hmP" | "Phm" => "14:30",
                    "MDYhmP" | "DMYhm" | "YMDhm" | "YMDPhm" => "2028-02-29T14:30",
                    _ => panic!("unrecognized order"),
                };
                let values = iso(input).unwrap().unwrap();
                if order == "yyyy-mm" {
                    assert_eq!(patterned(order, &values).as_deref(), Some(input));
                    continue;
                }
                if order == "dd.mm.yyyy" {
                    assert_eq!(patterned(order, &values).as_deref(), Some("29.02.2028"));
                    continue;
                }
                let parts = order
                    .chars()
                    .map(|code| match code {
                        'Y' => part("Year", (1, 275_760), "2028"),
                        'M' => part("Month", (1, 12), "2"),
                        'D' => part("Day", (1, 31), "29"),
                        'h' if order.contains('P') => part("Hours", (1, 12), "2"),
                        'h' => part("Hours", (0, 23), "14"),
                        'm' => part("Minutes", (0, 59), "30"),
                        'P' => part("AM/PM", (1, 2), "PM"),
                        _ => panic!("unknown part"),
                    })
                    .collect();
                let field = Field {
                    parts,
                    segmented: true,
                    pattern: String::new(),
                };
                let observed = layout(&field).unwrap();
                assert!(supported(app, role, &observed));
                assert_eq!(observed, order);
                let expected = plan(&field.parts, values).unwrap();
                assert_eq!(read_all(&field.parts), Some(expected.clone()));
                assert_eq!(describe(&expected), input);
            }
        }
    }

    #[test]
    fn each_unverified_browser_role_or_order_refuses_input() {
        for (app, role, orders) in VERIFIED {
            for order in *orders {
                assert!(!supported("unknown", role, order));
                assert!(!supported(app, "wrong", order));
                assert!(!supported(app, role, &format!("{order}Y")));
            }
        }
        assert!(!supported("com.apple.Safari", "AXDateTimeArea", "hPm"));
        assert!(!supported("com.apple.Safari", "AXDateTimeArea", "MY"));
        assert!(!supported("com.google.Chrome", "AXDateField", "YDM"));
        assert!(!supported("Navigator.firefox_firefox", "panel", "hPm"));
        assert!(!supported(
            "Navigator.firefox_firefox",
            "entry",
            "mm/dd/yyyy"
        ));
        assert!(!supported("google-chrome", "spin box", "YMD"));
        assert!(!supported("msedge.exe", "Pane", "MDY"));
    }
}
