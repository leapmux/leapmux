//! The screenshots and the elements that an action can refer to.
//!
//! Every resolved point is in the desktop space, which `ComputerRect` in `computer.proto`
//! defines: a global space whose unit the operating system selects. Each generation of a session
//! has its own two lists, and a loss of authority clears them. No ID ever repeats, so an old ID
//! never resolves to a new picture or a new element.

use std::collections::VecDeque;
use std::ops::Range;
use std::sync::atomic::{AtomicU64, Ordering};

use crate::backend::BackendError;
use crate::proto::leapmux::v1::{ComputerDisplay, ComputerRect};
use crate::text_match::{self, NoPart};

/// Maximum screenshots retained in the ring buffer per session.
pub const MAX_SHOT_RING: usize = 16;

/// Maximum picked elements retained per session. Each hover of the picker reads one.
pub const MAX_PICK_REFS: usize = 256;

/// The number of the last screenshot ID or element ref of this process.
static LAST_ID: AtomicU64 = AtomicU64::new(0);

fn next_id() -> u64 {
    LAST_ID.fetch_add(1, Ordering::Relaxed) + 1
}

/// Metadata for a captured screenshot used to map pixel coordinates back to the OS display.
#[derive(Clone, Debug)]
struct ShotRecord {
    shot_id: String,
    origin_x: i32,
    origin_y: i32,
    logical_width: f64,
    logical_height: f64,
    image_width: u32,
    image_height: u32,
}

/// The read that produced a group of element refs.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum RefSource {
    Snapshot,
    Ocr,
    Pick,
}

/// The role of a line that the text recognition found.
pub const OCR_ROLE: &str = "ocr";

/// An element of the desktop, without the text that a caller must not see.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Element {
    pub app_id: String,
    pub app_name: String,
    pub role: String,
    pub name: String,
    /// The text of an input or a label that has no name of its own. Empty for a password field.
    pub value: String,
    pub value_available: bool,
    pub parent: String,
    pub offscreen: bool,
    /// The complete area of the element in the desktop space, also when it is hidden.
    pub bounds: ComputerRect,
    /// Where an action on the element clicks: see `click_point`.
    pub click_point: Option<(f64, f64)>,
    /// The element is a password field, whose value is hidden.
    pub redacted: bool,
    /// The key of the native element in `KnownElements`. Empty when LeapMux knows none.
    pub id: String,
    /// For a line of recognized text: the left edge of each character of `name`, and the right edge
    /// of the last one. Empty for every other element.
    pub edges: Vec<f64>,
}

impl Element {
    /// Marks a password field, and removes its value. The role and the label stay, so that a
    /// caller can find the field.
    pub fn hide_value(&mut self) {
        self.value.clear();
        self.value_available = false;
        self.redacted = true;
    }
}

/// Returns the center of the part of `bounds` that lies in every area of `clips`.
///
/// `clips` holds the areas that can hide the element, such as its window and its display.
/// `None` means that no part is visible, so a click would reach something else.
#[must_use]
pub fn click_point(bounds: &ComputerRect, clips: &[&ComputerRect]) -> Option<(f64, f64)> {
    let mut left = bounds.x;
    let mut top = bounds.y;
    let mut right = bounds.x + bounds.width;
    let mut bottom = bounds.y + bounds.height;
    for clip in clips {
        left = left.max(clip.x);
        top = top.max(clip.y);
        right = right.min(clip.x + clip.width);
        bottom = bottom.min(clip.y + clip.height);
    }
    let is_visible = [left, top, right, bottom]
        .iter()
        .all(|edge| edge.is_finite())
        && right > left
        && bottom > top;
    is_visible.then(|| (f64::midpoint(left, right), f64::midpoint(top, bottom)))
}

#[derive(Debug)]
struct RegisteredElement {
    ref_id: String,
    source: RefSource,
    element: Element,
}

/// A point in the desktop space.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct ResolvedPoint {
    pub x: f64,
    pub y: f64,
}

/// The screenshots and the element refs of one session.
#[derive(Debug, Default)]
pub struct ShotRing {
    shots: VecDeque<ShotRecord>,
    refs: Vec<RegisteredElement>,
}

impl ShotRing {
    /// Records a newly captured screenshot and evicts the oldest once capacity exceeds 16.
    ///
    /// The ID holds the generation, because the numbers start again when the companion
    /// restarts, and the generation does not.
    pub fn record_shot(
        &mut self,
        display: &ComputerDisplay,
        session_generation: u64,
        image_width: u32,
        image_height: u32,
    ) -> String {
        let shot_id = format!("s{session_generation}-{}", next_id());
        if self.shots.len() >= MAX_SHOT_RING {
            self.shots.pop_front();
        }
        self.shots.push_back(ShotRecord {
            shot_id: shot_id.clone(),
            origin_x: display.origin_x,
            origin_y: display.origin_y,
            logical_width: display.logical_width,
            logical_height: display.logical_height,
            image_width,
            image_height,
        });
        shot_id
    }

    /// Stores the elements of one read, and returns their refs in the same order.
    ///
    /// A snapshot and an OCR run replace the refs of the previous one, also when they find
    /// nothing. A picked element keeps its ref while its fields stay equal, because the
    /// picker reads the same element many times.
    pub fn register(&mut self, source: RefSource, elements: Vec<Element>) -> Vec<String> {
        if source != RefSource::Pick {
            self.refs.retain(|known| known.source != source);
        }
        let mut ids = Vec::with_capacity(elements.len());
        for element in elements {
            let known = self.refs.iter().find(|known| {
                source == RefSource::Pick && known.source == source && known.element == element
            });
            if let Some(known) = known {
                ids.push(known.ref_id.clone());
                continue;
            }
            let ref_id = format!("e{}", next_id());
            ids.push(ref_id.clone());
            self.refs.push(RegisteredElement {
                ref_id,
                source,
                element,
            });
        }
        self.drop_oldest_picks();
        ids
    }

    /// Returns each element that has a ref.
    pub fn elements(&self) -> impl Iterator<Item = &Element> {
        self.refs.iter().map(|known| &known.element)
    }

    fn drop_oldest_picks(&mut self) {
        let picks = self
            .refs
            .iter()
            .filter(|known| known.source == RefSource::Pick)
            .count();
        let mut excess = picks.saturating_sub(MAX_PICK_REFS);
        self.refs.retain(|known| {
            let drop = excess > 0 && known.source == RefSource::Pick;
            excess -= usize::from(drop);
            !drop
        });
    }

    /// Forgets each screenshot and each ref, such as when the session pauses.
    pub fn clear(&mut self) {
        self.shots.clear();
        self.refs.clear();
    }

    #[cfg(test)]
    #[must_use]
    pub fn is_empty(&self) -> bool {
        self.shots.is_empty() && self.refs.is_empty()
    }

    /// Resolves the pixel `(x, y)` of a screenshot into the desktop space.
    ///
    /// # Errors
    /// Returns an error string if the screenshot ID is unknown, or if the point is outside the
    /// image. Such a point could reach another display.
    pub fn resolve_shot_point(
        &self,
        shot_id: &str,
        x: f64,
        y: f64,
    ) -> Result<ResolvedPoint, String> {
        let shot = self
            .shots
            .iter()
            .find(|s| s.shot_id == shot_id)
            .ok_or_else(|| format!("unknown or expired screenshot id {shot_id}"))?;
        let (width, height) = (f64::from(shot.image_width), f64::from(shot.image_height));
        if !(0.0..width).contains(&x) || !(0.0..height).contains(&y) {
            return Err(format!(
                "the point ({x}, {y}) is outside screenshot {shot_id}, which has {width} x {height} pixels"
            ));
        }
        Ok(ResolvedPoint {
            x: f64::from(shot.origin_x) + x * shot.logical_width / width,
            y: f64::from(shot.origin_y) + y * shot.logical_height / height,
        })
    }

    /// Resolves normalized `0..1000` coordinates on `display` into the desktop space.
    ///
    /// # Errors
    /// Returns an error string if `(nx, ny)` are non-finite or outside `0..=1000`.
    pub fn resolve_normalized(
        display: &ComputerDisplay,
        nx: f64,
        ny: f64,
    ) -> Result<ResolvedPoint, String> {
        if !nx.is_finite()
            || !ny.is_finite()
            || !(0.0..=1000.0).contains(&nx)
            || !(0.0..=1000.0).contains(&ny)
        {
            return Err(format!(
                "normalized coordinates ({nx}, {ny}) must lie within 0..1000"
            ));
        }
        Ok(ResolvedPoint {
            x: f64::from(display.origin_x) + (nx / 1000.0) * display.logical_width,
            y: f64::from(display.origin_y) + (ny / 1000.0) * display.logical_height,
        })
    }

    /// Returns the element that the session keeps for `ref_id`.
    ///
    /// # Errors
    /// Returns an error string if `ref_id` is unknown.
    pub fn element(&self, ref_id: &str) -> Result<&Element, String> {
        self.refs
            .iter()
            .find(|known| known.ref_id == ref_id)
            .map(|known| &known.element)
            .ok_or_else(|| {
                format!("unknown element ref {ref_id}. Take a new snapshot to get new refs")
            })
    }

    /// Returns the middle of the part `text` of the recognized line with `ref_id`.
    ///
    /// # Errors
    /// Returns an error for an unknown ref, for the ref of another element, and for a text that
    /// the line does not hold exactly once. No error repeats the text or the line.
    pub fn resolve_line_part(
        &self,
        ref_id: &str,
        text: &str,
    ) -> Result<ResolvedPoint, BackendError> {
        let line = self.element(ref_id).map_err(BackendError::not_found)?;
        let (Some((_, y)), false) = (line.click_point, line.edges.is_empty()) else {
            return Err(BackendError::invalid_argument(format!(
                "only a line of recognized text has parts, and {ref_id} is none. Use the ref alone"
            )));
        };
        let middle =
            |part: &Range<usize>| f64::midpoint(line.edges[part.start], line.edges[part.end]);
        match text_match::part(&line.name, text) {
            Ok(part) => Ok(ResolvedPoint {
                x: middle(&part),
                y,
            }),
            Err(NoPart::Absent) => Err(BackendError::not_found(format!(
                "the line {ref_id} does not hold this text. The comparison ignores the case and the spaces"
            ))),
            Err(NoPart::Repeated(parts)) => {
                // A longer text would move the click to its own middle.
                let points: Vec<_> = parts
                    .iter()
                    .map(|part| format!("{:.0},{y:.0}", middle(part)))
                    .collect();
                Err(BackendError::invalid_argument(format!(
                    "the line {ref_id} holds this text {} times, at {}. Use the position of the one that you mean",
                    points.len(),
                    points.join(" and ")
                )))
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn retina_display() -> ComputerDisplay {
        ComputerDisplay {
            display_id: "d1".into(),
            name: "Main".into(),
            primary: true,
            origin_x: -1440,
            origin_y: 0,
            physical_width: 2880,
            physical_height: 1800,
            logical_width: 1440.0,
            logical_height: 900.0,
            scale_factor: 2.0,
            ..Default::default()
        }
    }

    #[test]
    fn ring_evicts_oldest_past_16_and_maps_negative_origin() {
        let mut ring = ShotRing::default();
        let display = retina_display();
        let ids: Vec<_> = (0..20)
            .map(|_| ring.record_shot(&display, 1, 2880, 1800))
            .collect();
        assert_eq!(ring.shots.len(), MAX_SHOT_RING);
        assert!(ring.resolve_shot_point(&ids[3], 100.0, 100.0).is_err());
        assert!(ring.resolve_shot_point(&ids[4], 100.0, 100.0).is_ok());
        let pt = ring.resolve_shot_point(&ids[19], 1440.0, 900.0).unwrap();
        assert!((pt.x - (-720.0)).abs() < 1e-6);
        assert!((pt.y - 450.0).abs() < 1e-6);
    }

    #[test]
    fn a_cleared_ring_forgets_each_shot_and_each_ref() {
        let mut ring = ShotRing::default();
        let display = retina_display();
        let id = ring.record_shot(&display, 2, 1440, 900);
        let refs = ring.register(RefSource::Snapshot, vec![button("Save", 0.0)]);
        assert!(ring.resolve_shot_point(&id, 10.0, 10.0).is_ok());
        assert!(ring.element(&refs[0]).is_ok());

        ring.clear();
        assert!(ring.is_empty());
        assert!(ring.resolve_shot_point(&id, 10.0, 10.0).is_err());
        assert!(ring.element(&refs[0]).is_err());
    }

    fn button(name: &str, x: f64) -> Element {
        let bounds = ComputerRect {
            x,
            y: 0.0,
            width: 20.0,
            height: 10.0,
        };
        Element {
            role: "button".into(),
            name: name.into(),
            click_point: click_point(&bounds, &[]),
            bounds,
            ..Default::default()
        }
    }

    fn is_cli_ref(ref_id: &str) -> bool {
        ref_id.strip_prefix('e').is_some_and(|number| {
            !number.is_empty() && number.bytes().all(|byte| byte.is_ascii_digit())
        })
    }

    #[test]
    fn a_picked_element_keeps_its_own_ref_across_snapshots() {
        let mut ring = ShotRing::default();
        let first = ring.register(
            RefSource::Snapshot,
            vec![
                button("Delete", 0.0),
                button("Open", 40.0),
                button("Save", 80.0),
            ],
        );
        let cancel = button("Cancel", 200.0);
        let pick = ring.register(RefSource::Pick, vec![cancel.clone()]);
        let second = ring.register(
            RefSource::Snapshot,
            (0..5_u8)
                .map(|i| button("New", 40.0 * f64::from(i)))
                .collect(),
        );
        assert!(first
            .iter()
            .chain(&pick)
            .chain(&second)
            .all(|id| is_cli_ref(id)));
        assert_eq!(ring.element(&pick[0]).unwrap(), &cancel);
        assert!(!first.contains(&pick[0]) && !second.contains(&pick[0]));
        assert_eq!(ring.element(&second[4]).unwrap().bounds.x, 160.0);
        for old in &first {
            assert!(ring.element(old).is_err(), "{old} is of the first snapshot");
        }
    }

    #[test]
    fn repeated_picks_of_one_element_share_a_ref_and_old_picks_go() {
        let mut ring = ShotRing::default();
        let snapshot = ring.register(RefSource::Snapshot, vec![button("Save", 0.0)]);
        let mut pick = |x| {
            ring.register(RefSource::Pick, vec![button("Save", x)])
                .remove(0)
        };
        let first = pick(0.0);
        assert_eq!(pick(0.0), first);
        let moved = pick(1.0);
        assert_ne!(moved, first);
        for x in 2..=MAX_PICK_REFS as u32 {
            pick(f64::from(x));
        }
        assert!(ring.element(&first).is_err());
        assert!(ring.element(&moved).is_ok());
        assert!(
            ring.element(&snapshot[0]).is_ok(),
            "only picks have the limit"
        );
    }

    #[test]
    fn a_new_ocr_run_replaces_the_refs_of_the_previous_one() {
        let mut ring = ShotRing::default();
        let snapshot = ring.register(RefSource::Snapshot, vec![button("Save", 0.0)]);
        let texts = |count: u8| {
            (0..count)
                .map(|i| button("word", f64::from(i)))
                .collect::<Vec<_>>()
        };
        let long = ring.register(RefSource::Ocr, texts(20));
        let short = ring.register(RefSource::Ocr, texts(5));
        assert!(long.iter().all(|old| ring.element(old).is_err()));
        assert!(short.iter().all(|new| ring.element(new).is_ok()));
        assert_eq!(
            ring.register(RefSource::Ocr, Vec::new()),
            Vec::<String>::new()
        );
        assert!(short.iter().all(|old| ring.element(old).is_err()));
        assert!(ring.element(&snapshot[0]).is_ok());
    }

    #[test]
    fn a_click_uses_the_center_of_the_visible_part() {
        let rect = |x, y, width, height| ComputerRect {
            x,
            y,
            width,
            height,
        };
        let window = rect(100.0, 100.0, 200.0, 100.0);
        let row = |y| rect(100.0, y, 200.0, 40.0);
        assert_eq!(click_point(&row(120.0), &[&window]), Some((200.0, 140.0)));
        assert_eq!(click_point(&row(80.0), &[&window]), Some((200.0, 110.0)));
        assert_eq!(click_point(&row(300.0), &[&window]), None);
        assert_eq!(click_point(&row(60.0), &[&window]), None, "it only touches");
        assert_eq!(click_point(&rect(0.0, 0.0, 0.0, 0.0), &[]), None);
        assert_eq!(click_point(&rect(f64::NAN, 0.0, 5.0, 5.0), &[]), None);
        let display = rect(0.0, 0.0, 150.0, 500.0);
        assert_eq!(
            click_point(&row(120.0), &[&window, &display]),
            Some((125.0, 140.0))
        );
    }

    #[test]
    fn a_screenshot_id_of_an_earlier_generation_never_resolves() {
        let display = retina_display();
        let mut before = ShotRing::default();
        before.record_shot(&display, 1, 2880, 1800);
        let old = before.record_shot(&display, 1, 2880, 1800);
        let mut after = ShotRing::default();
        after.record_shot(&display, 2, 1440, 900);
        after.record_shot(&display, 2, 1440, 900);
        assert!(after.resolve_shot_point(&old, 10.0, 10.0).is_err());
    }

    #[test]
    fn a_point_outside_the_screenshot_is_refused() {
        let mut ring = ShotRing::default();
        let id = ring.record_shot(&retina_display(), 1, 2880, 1800);
        assert!(ring.resolve_shot_point(&id, 2879.0, 1799.0).is_ok());
        assert!(ring.resolve_shot_point(&id, 0.0, 0.0).is_ok());
        for (x, y) in [
            (4000.0, 100.0),
            (-50.0, 100.0),
            (100.0, 1800.0),
            (100.0, -0.5),
            (f64::NAN, 1.0),
        ] {
            assert!(ring.resolve_shot_point(&id, x, y).is_err(), "({x}, {y})");
        }
    }

    #[test]
    fn normalized_coordinates_validate_range() {
        let display = retina_display();
        let pt = ShotRing::resolve_normalized(&display, 500.0, 250.0).unwrap();
        assert!((pt.x - (-720.0)).abs() < 1e-6);
        assert!((pt.y - 225.0).abs() < 1e-6);
        assert!(ShotRing::resolve_normalized(&display, -1.0, 0.0).is_err());
        assert!(ShotRing::resolve_normalized(&display, 1001.0, 0.0).is_err());
    }

    #[test]
    fn a_part_of_a_recognized_line_has_its_own_point() {
        let mut ring = ShotRing::default();
        let text = "Run 运行 Run";
        let line = Element {
            role: OCR_ROLE.into(),
            name: text.into(),
            click_point: Some((-45.0, 30.0)),
            // Each character is 10 wide, from -100.
            edges: (0..=text.chars().count() as u32)
                .map(|index| f64::from(index) * 10.0 - 100.0)
                .collect(),
            ..Default::default()
        };
        let button = Element {
            name: "Run".into(),
            click_point: Some((5.0, 5.0)),
            ..Default::default()
        };
        let line = ring.register(RefSource::Ocr, vec![line]).remove(0);
        let button = ring.register(RefSource::Snapshot, vec![button]).remove(0);
        let part = |ref_id: &str, text: &str| {
            let result = ring.resolve_line_part(ref_id, text);
            result
                .map(|point| (point.x, point.y))
                .map_err(|error| error.message)
        };
        assert_eq!(part(&line, "运行"), Ok((-50.0, 30.0)));
        assert_eq!(part(&line, "行 run"), Ok((-25.0, 30.0)));
        let repeated = part(&line, "run").unwrap_err();
        assert!(
            repeated.contains("2 times, at -85,30 and -15,30"),
            "{repeated}"
        );
        for (ref_id, text, expected) in [
            (line.as_str(), "stop", "does not hold this text"),
            (button.as_str(), "Run", "only a line of recognized text"),
            ("e0", "Run", "unknown element ref e0"),
        ] {
            let error = part(ref_id, text).unwrap_err();
            assert!(error.contains(expected), "{error}");
            assert!(!error.contains("stop"), "{error}");
        }
    }
}
