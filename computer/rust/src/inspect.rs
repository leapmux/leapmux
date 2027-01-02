//! The inspection replies that every backend gives, and the rule of a search for elements.

use crate::backend::{BackendError, RecognitionRequest};
use crate::proto::leapmux::computer_ipc::v1::InspectResponse;
use crate::proto::leapmux::v1::{
    inspect_computer_request::Query, inspect_computer_response, ComputerElement, ComputerFindQuery,
    ComputerRecognizedText, ComputerRect, ComputerSnapshot, ComputerTextBlock,
    InspectComputerRequest, InspectComputerResponse,
};
use crate::recognition::{Recognition, RecognizedLine};
use crate::session::SessionCore;
use crate::shots::{click_point, Element, RefSource, ShotRing, OCR_ROLE};
use crate::text_match;

impl From<&RecognizedLine> for Element {
    fn from(line: &RecognizedLine) -> Self {
        Self {
            role: OCR_ROLE.into(),
            name: line.text.clone(),
            click_point: click_point(&line.bounds, &[]),
            bounds: line.bounds,
            edges: line.edges.clone(),
            ..Self::default()
        }
    }
}

/// The elements that a search found.
#[derive(Debug, Default)]
pub struct FoundElements {
    pub elements: Vec<Element>,
    /// The last line of a reply that can miss an element.
    pub incomplete: Option<&'static str>,
    /// Why elements are missing, and what helps.
    pub notice: Option<String>,
}

/// The `FoundElements::notice` for an application that left a question about its elements without an
/// answer. The element of the question is missing then, with everything inside of it.
#[must_use]
pub fn unanswered(app_name: &str) -> String {
    format!(
        "{app_name} did not answer each question in time, so elements are missing here. Try again \
         when it is less busy, or use `leapmux computer screenshot`"
    )
}

/// Which elements of a window a reply holds.
#[derive(Debug)]
pub struct ElementSearch {
    /// The reply holds at most this number of elements.
    pub max_elements: usize,
    /// The walk of the tree reads at most this number of elements.
    #[cfg_attr(
        not(any(target_os = "macos", target_os = "windows")),
        allow(dead_code, reason = "the walk on Linux has only a time limit")
    )]
    pub max_read: usize,
    /// In lower case. An empty text accepts each element.
    text: String,
    /// In the form of `common_role`. An empty role accepts each element.
    role: String,
    by_name: bool,
    #[cfg(any(target_os = "windows", test))]
    pub waiting: bool,
    pub context: bool,
    pub offscreen: bool,
    pub interactive: bool,
    pub within: String,
}

impl ElementSearch {
    /// The elements of the query `snapshot`.
    #[must_use]
    pub const fn snapshot() -> Self {
        const MAX_ELEMENTS: usize = 200;
        Self {
            max_elements: MAX_ELEMENTS,
            max_read: MAX_ELEMENTS,
            text: String::new(),
            role: String::new(),
            by_name: false,
            #[cfg(any(target_os = "windows", test))]
            waiting: false,
            context: false,
            offscreen: false,
            interactive: false,
            within: String::new(),
        }
    }

    pub fn filtered(query: &crate::proto::leapmux::v1::ComputerRefsQuery) -> Self {
        let mut search = Self::snapshot();
        search.interactive = query.interactive;
        search.within.clone_from(&query.within);
        if search.interactive || !search.within.is_empty() {
            search.max_read = 100_000;
        }
        search
    }

    /// The elements of the query `find`. Its limit counts only the ones that match.
    ///
    /// # Errors
    /// Returns an error for a query without a text and without a role.
    pub fn find(query: &ComputerFindQuery) -> Result<Self, BackendError> {
        const DEFAULT_LIMIT: usize = 20;
        const MAX_LIMIT: usize = 200;
        /// No walk reaches this number within its time limit.
        const MAX_READ: usize = 100_000;

        let role = common_role(&query.role);
        if query.text.is_empty() && role.is_empty() {
            return Err(BackendError::invalid_argument(
                "a search needs a text or a role",
            ));
        }
        Ok(Self {
            max_elements: match query.limit as usize {
                0 => DEFAULT_LIMIT,
                limit => limit.min(MAX_LIMIT),
            },
            max_read: MAX_READ,
            text: query.text.to_lowercase(),
            by_name: query.by_name,
            #[cfg(any(target_os = "windows", test))]
            waiting: query.waiting,
            context: query.context,
            offscreen: query.offscreen,
            interactive: false,
            within: String::new(),
            role,
        })
    }

    /// A lookup for an action keeps the previous snapshot and any other drag target.
    pub const fn source(&self) -> RefSource {
        if self.by_name {
            RefSource::Pick
        } else {
            RefSource::Snapshot
        }
    }

    pub const fn visible_match(&self, element: &Element) -> bool {
        !(self.by_name || self.interactive) || element.click_point.is_some()
    }

    const fn is_find(&self) -> bool {
        !self.text.is_empty() || !self.role.is_empty()
    }

    /// Reports whether the reply holds an element. Each backend gives this rule to the walk of its
    /// tree. `value` is `None` for a password field, whose value no reply may reveal.
    #[must_use]
    pub fn accepts(&self, role: &str, name: &str, value: Option<&str>) -> bool {
        (!self.interactive
            || matches!(
                common_role(role).as_str(),
                "button"
                    | "togglebutton"
                    | "link"
                    | "hyperlink"
                    | "edit"
                    | "entry"
                    | "textfield"
                    | "textarea"
                    | "textbox"
                    | "searchfield"
                    | "passwordtext"
                    | "securetextfield"
                    | "combobox"
                    | "checkbox"
                    | "radiobutton"
                    | "menuitem"
                    | "listitem"
                    | "treeitem"
                    | "tab"
                    | "tabitem"
                    | "pagetab"
                    | "slider"
                    | "spinbutton"
                    | "incrementor"
                    | "datefield"
                    | "dateeditor"
                    | "timefield"
                    | "datetimearea"
                    | "popupbutton"
                    | "switch"
            ))
            && (self.role.is_empty() || common_role(role) == self.role)
            && (self.text.is_empty()
                || [Some(name), value.filter(|_| !self.by_name)]
                    .into_iter()
                    .flatten()
                    .any(|text| text.to_lowercase().contains(&self.text)))
    }

    /// As `accepts`, for an element whose password `Element::hide_value` already removed.
    #[must_use]
    pub fn accepts_element(&self, element: &Element) -> bool {
        let value = (!element.redacted).then_some(element.value.as_str());
        self.accepts(&element.role, &element.name, value)
    }

    /// The last line of a reply that can miss an element.
    #[must_use]
    pub const fn incomplete(&self) -> &'static str {
        if self.is_find() {
            "This search is incomplete. More elements can match."
        } else {
            "This snapshot is incomplete. The window holds more elements."
        }
    }

    /// As `incomplete`, for an application that only starts to show its web content to LeapMux.
    #[cfg(any(target_os = "macos", test))]
    #[must_use]
    pub const fn starts_now(&self) -> &'static str {
        if self.is_find() {
            "This search is incomplete. The application prepares its web content now. Search again in 3 seconds."
        } else {
            "This snapshot is incomplete. The application prepares its web content now. Take a new snapshot in 3 seconds."
        }
    }
}

/// Returns the form of an accessibility role that is equal on each system: `button` for `AXButton`,
/// `Button` and `push button`.
fn common_role(role: &str) -> String {
    let role = role.trim();
    let role: String = role
        .strip_prefix("AX")
        .unwrap_or(role)
        .chars()
        .filter(|character| !matches!(character, ' ' | '-' | '_'))
        .flat_map(char::to_lowercase)
        .collect();
    if role == "pushbutton" {
        "button".into()
    } else {
        role
    }
}

/// Returns the query of an inspection.
///
/// # Errors
/// Returns an error for a request without a query.
pub fn query(request: Option<InspectComputerRequest>) -> Result<Query, BackendError> {
    request
        .and_then(|request| request.query)
        .ok_or_else(|| BackendError::invalid_argument("inspect request is empty"))
}

/// Returns the display that a query asks for. An empty ID selects the active one.
#[must_use]
pub fn requested_display(query: &Query) -> &str {
    match query {
        Query::Snapshot(query) => &query.display_id,
        Query::Ocr(query) => &query.display_id,
        Query::Find(query) => &query.display_id,
        Query::Screenshot(query) => &query.display_id,
        Query::Displays(())
        | Query::Windows(())
        | Query::Apps(())
        | Query::Element(_)
        | Query::Clipboard(()) => "",
    }
}

#[must_use]
pub fn reply(
    session_generation: u64,
    result: inspect_computer_response::Result,
) -> InspectResponse {
    InspectResponse {
        resp: Some(InspectComputerResponse {
            session_generation,
            result: Some(result),
        }),
    }
}

/// Describes an element for a reply. `hide_value` already removed the value of a password field.
#[must_use]
pub fn element(ref_id: &str, element: &Element) -> ComputerElement {
    ComputerElement {
        ref_id: ref_id.into(),
        app_id: element.app_id.clone(),
        app_name: element.app_name.clone(),
        role: element.role.clone(),
        name: element.name.clone(),
        value: if element.redacted {
            String::new()
        } else {
            element.value.clone()
        },
        value_available: !element.redacted
            && (element.value_available || !element.value.is_empty()),
        parent: element.parent.clone(),
        offscreen: element.offscreen,
        bounds: Some(element.bounds),
        redacted: element.redacted,
    }
}

/// Gives the elements of a reply to `keep`, and returns their refs in the same order. With
/// `preserve_refs`, the session keeps its present refs, and the reply has an empty ref for each element.
///
/// # Errors
/// The session could change during the search or the recognition, so it must permit the read again. A
/// pause, a new generation, an interruption and Private Entry each refuse it.
fn register(
    core: &mut SessionCore,
    session_generation: u64,
    elements: &[Element],
    preserve_refs: bool,
    keep: impl FnOnce(&mut ShotRing, Vec<Element>) -> Vec<String>,
) -> Result<Vec<String>, BackendError> {
    let _ = core.authorize_read(session_generation)?;
    Ok(if preserve_refs {
        vec![String::new(); elements.len()]
    } else {
        keep(&mut core.shots, elements.to_vec())
    })
}

/// The result of the queries `snapshot` and `find`.
/// `keep` gives a ref to each element, in the same order.
///
/// # Errors
/// As `register`.
pub fn search_result(
    core: &mut SessionCore,
    session_generation: u64,
    found: FoundElements,
    preserve_refs: bool,
    keep: impl FnOnce(&mut ShotRing, Vec<Element>) -> Vec<String>,
) -> Result<ComputerSnapshot, BackendError> {
    let found_elements = &found.elements;
    let refs = register(
        core,
        session_generation,
        found_elements,
        preserve_refs,
        keep,
    )?;
    Ok(ComputerSnapshot {
        notice: found.notice.unwrap_or_default(),
        ..elements(&refs, found_elements, found.incomplete)
    })
}

/// The reply of the query `ocr`: the lines that the request asks for.
///
/// # Errors
/// - As `register`
/// - The error of the recognition, when the session still permits its reply
pub fn recognition_reply(
    core: &mut SessionCore,
    request: &RecognitionRequest,
    recognition: Result<Recognition, BackendError>,
) -> Result<InspectResponse, BackendError> {
    let generation = request.session_generation;
    // The recognition also fails because its session ended, and the session knows that reason better.
    let _ = core.authorize_read(generation)?;
    let recognition = recognition?;
    let lines: Vec<_> = if request.text.is_empty() {
        recognition.lines.iter().collect()
    } else {
        text_match::lines_with(&recognition.lines, &request.text)
            .into_iter()
            .map(|index| &recognition.lines[index])
            .collect()
    };
    let elements: Vec<_> = lines.iter().map(|line| Element::from(*line)).collect();
    let refs = register(
        core,
        generation,
        &elements,
        request.preserve_refs,
        |shots, elements| shots.register(RefSource::Ocr, elements),
    )?;
    let text = recognized_text(&refs, &lines, recognition.truncated);
    Ok(reply(
        generation,
        inspect_computer_response::Result::Ocr(text),
    ))
}

/// The result of the queries `snapshot` and `find`. `incomplete` is the last line of a reply that
/// can miss an element.
#[must_use]
fn elements(refs: &[String], elements: &[Element], incomplete: Option<&str>) -> ComputerSnapshot {
    let mut lines: Vec<_> = refs
        .iter()
        .zip(elements)
        .map(|(ref_id, element)| format_element(ref_id, element))
        .collect();
    lines.extend(incomplete.map(Into::into));
    ComputerSnapshot {
        elements: refs
            .iter()
            .zip(elements)
            .map(|(ref_id, item)| element(ref_id, item))
            .collect(),
        truncated: incomplete.is_some(),
        text: lines.join("\n"),
        notice: String::new(),
    }
}

/// One line for an element: its ref, role, name or value, area and application. An element with
/// a name also shows its value, such as the state of a checkbox.
fn format_element(ref_id: &str, element: &Element) -> String {
    let text = match (element.name.as_str(), element.value.as_str()) {
        ("", value) => format!("{value:?}"),
        (name, "") => format!("{name:?}"),
        (name, value) if element.redacted || value == name => format!("{name:?}"),
        (name, value) => format!("{name:?} value={value:?}"),
    };
    format!(
        "[{ref_id}] {} {text} {} app={}",
        element.role,
        format_area(&element.bounds),
        element.app_name
    )
}

/// The result of the query `ocr`. `truncated` states that the recognition ended before the last line.
#[must_use]
fn recognized_text(
    refs: &[String],
    lines: &[&RecognizedLine],
    truncated: bool,
) -> ComputerRecognizedText {
    let mut text: Vec<_> = refs
        .iter()
        .zip(lines)
        .map(|(ref_id, line)| format_line(ref_id, line))
        .collect();
    if truncated {
        text.push("This text is incomplete. The recognition ended before the last line.".into());
    }
    ComputerRecognizedText {
        blocks: refs
            .iter()
            .zip(lines)
            .map(|(ref_id, line)| ComputerTextBlock {
                ref_id: ref_id.clone(),
                text: line.text.clone(),
                confidence: Some(line.confidence),
                bounds: Some(line.bounds),
            })
            .collect(),
        text: text.join("\n"),
        truncated,
    }
}

/// The ref, the text, the area and the confidence of a recognized line.
fn format_line(ref_id: &str, line: &RecognizedLine) -> String {
    format!(
        "[{ref_id}] {:?} {} conf={:.2}",
        line.text,
        format_area(&line.bounds),
        line.confidence
    )
}

fn format_area(bounds: &ComputerRect) -> String {
    format!(
        "({},{},{}x{})",
        bounds.x.round() as i32,
        bounds.y.round() as i32,
        bounds.width.round() as i32,
        bounds.height.round() as i32,
    )
}

/// The queries and the replies of the tests of each backend.
#[cfg(test)]
pub(crate) mod samples {
    use super::{inspect_computer_response::Result as InspectResult, InspectResponse, Query};
    use crate::proto::leapmux::v1::{
        ComputerFindQuery, ComputerRefsQuery, ComputerScreenshotQuery, ComputerSnapshot,
        ComputerTextQuery, InspectComputerRequest,
    };

    /// A query of the active display. Only `element` uses `ref_id`.
    pub(crate) fn query(kind: &str, ref_id: &str, preserve_refs: bool) -> Query {
        let refs = ComputerRefsQuery {
            preserve_refs,
            ..Default::default()
        };
        match kind {
            "displays" => Query::Displays(()),
            "windows" => Query::Windows(()),
            "apps" => Query::Apps(()),
            "snapshot" => Query::Snapshot(refs),
            // A search for the buttons.
            "find" => Query::Find(ComputerFindQuery {
                role: "button".into(),
                ..Default::default()
            }),
            "element" => Query::Element(ref_id.into()),
            "screenshot" => Query::Screenshot(ComputerScreenshotQuery::default()),
            "ocr" => Query::Ocr(ComputerTextQuery {
                preserve_refs,
                ..Default::default()
            }),
            "clipboard" => Query::Clipboard(()),
            other => panic!("{other} is no query"),
        }
    }

    pub(crate) fn request(query: Query) -> InspectComputerRequest {
        InspectComputerRequest {
            query: Some(query),
            ..Default::default()
        }
    }

    pub(crate) fn result(reply: InspectResponse) -> InspectResult {
        let result = reply.resp.and_then(|reply| reply.result);
        result.expect("the reply has a result")
    }

    pub(crate) fn snapshot(result: &InspectResult) -> &ComputerSnapshot {
        match result {
            InspectResult::Snapshot(snapshot) | InspectResult::Find(snapshot) => snapshot,
            other => panic!("{other:?} has no elements"),
        }
    }

    /// The ref of each element or of each text block.
    pub(crate) fn refs(result: &InspectResult) -> Vec<String> {
        match result {
            InspectResult::Ocr(text) => text.blocks.iter().map(|b| b.ref_id.clone()).collect(),
            other => {
                let elements = snapshot(other).elements.iter();
                elements.map(|element| element.ref_id.clone()).collect()
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const AREA: ComputerRect = ComputerRect {
        x: 1920.0,
        y: 40.5,
        width: 80.0,
        height: 20.0,
    };

    fn refs(ids: &[&str]) -> Vec<String> {
        ids.iter().map(|&id| id.into()).collect()
    }

    /// The line of one element in the text of a complete reply.
    fn line(element: &Element) -> String {
        let reply = elements(&refs(&["e1"]), std::slice::from_ref(element), None);
        assert!(!reply.truncated);
        reply.text
    }

    #[test]
    fn interactive_roles_match_across_desktops() {
        let query = crate::proto::leapmux::v1::ComputerRefsQuery {
            interactive: true,
            ..Default::default()
        };
        let search = ElementSearch::filtered(&query);
        for role in ["AXButton", "Edit", "push button", "AXTextField", "entry"] {
            assert!(search.accepts(role, "", None));
        }
        assert!(!search.accepts("AXGroup", "Title", None));
        assert!(!search.visible_match(&Element::default()));
    }

    #[test]
    fn action_labels_exclude_values_and_hidden_controls() {
        let query = ComputerFindQuery {
            text: "save".into(),
            by_name: true,
            ..Default::default()
        };
        let search = ElementSearch::find(&query).unwrap();
        assert!(!search.accepts("button", "Open", Some("Save")));
        assert!(search.accepts("button", "Save as", None));
        assert!(!search.visible_match(&Element::default()));
        assert_eq!(search.source(), RefSource::Pick);
    }

    #[test]
    fn a_reply_that_preserves_the_refs_adds_none() {
        let mut core = SessionCore::new("tab", 1, None);
        let button = |name: &str| Element {
            role: "button".into(),
            name: name.into(),
            ..Default::default()
        };
        let found = |elements| FoundElements {
            elements,
            ..Default::default()
        };
        let keep = |shots: &mut ShotRing, found| shots.register(RefSource::Snapshot, found);
        let both = found(vec![button("Save"), button("Open")]);
        let kept = search_result(&mut core, 1, both, false, keep).unwrap();
        let one = found(vec![button("Save")]);
        let reply = search_result(&mut core, 1, one, true, keep).unwrap();
        assert_eq!(reply.elements.len(), 1);
        assert_eq!(reply.elements[0].ref_id, "");
        assert!(core.shots.element("").is_err());
        for element in kept.elements {
            assert!(core.shots.element(&element.ref_id).is_ok());
        }
    }

    #[test]
    fn an_element_reply_holds_its_application_and_its_value() {
        let mut item = Element {
            app_id: "com.apple.TextEdit".into(),
            app_name: "TextEdit".into(),
            role: "AXStaticText".into(),
            value: "Total: 42".into(),
            bounds: AREA,
            ..Default::default()
        };
        assert_eq!(
            element("e7", &item),
            ComputerElement {
                ref_id: "e7".into(),
                app_id: "com.apple.TextEdit".into(),
                app_name: "TextEdit".into(),
                role: "AXStaticText".into(),
                name: String::new(),
                value: "Total: 42".into(),
                bounds: Some(AREA),
                redacted: false,
                value_available: true,
                parent: String::new(),
                offscreen: false,
            }
        );
        let reply = elements(&refs(&["e7"]), &[item.clone()], Some("incomplete"));
        assert_eq!(reply.elements, [element("e7", &item)]);
        assert!(reply.truncated);
        assert_eq!(
            line(&item),
            r#"[e1] AXStaticText "Total: 42" (1920,41,80x20) app=TextEdit"#
        );

        // A password field keeps its label, and its value is in no reply.
        item.name = "API token".into();
        item.hide_value();
        let hidden = element("e7", &item);
        assert_eq!(hidden.name, "API token");
        assert!(hidden.value.is_empty() && hidden.redacted);
        let text = line(&item);
        assert!(text.contains("API token") && !text.contains("42"), "{text}");
    }

    #[test]
    fn the_text_of_an_element_with_a_name_also_shows_its_value() {
        let text = |name: &str, value: &str, redacted| {
            let line = line(&Element {
                app_name: "Settings".into(),
                role: "checkbox".into(),
                name: name.into(),
                value: value.into(),
                bounds: AREA,
                redacted,
                ..Default::default()
            });
            let text = line
                .strip_prefix("[e1] checkbox ")
                .and_then(|line| line.strip_suffix(" (1920,41,80x20) app=Settings"));
            text.expect("the other parts of the line").to_string()
        };
        assert_eq!(
            text("Remember me", "1", false),
            r#""Remember me" value="1""#
        );
        assert_eq!(text("Remember me", "", false), r#""Remember me""#);
        assert_eq!(text("Total", "Total", false), r#""Total""#);
        assert_eq!(text("PIN", "1234", true), r#""PIN""#);
    }

    fn find(text: &str, role: &str, limit: u32) -> Result<ElementSearch, BackendError> {
        ElementSearch::find(&ComputerFindQuery {
            text: text.into(),
            role: role.into(),
            limit,
            ..Default::default()
        })
    }

    #[test]
    fn the_text_states_that_a_reply_is_incomplete() {
        let button = Element {
            role: "button".into(),
            name: "Save".into(),
            ..Default::default()
        };
        let save = find("Save", "", 0).unwrap();
        for (search, kind) in [(ElementSearch::snapshot(), "snapshot"), (save, "search")] {
            for incomplete in [search.incomplete(), search.starts_now()] {
                let reply = elements(
                    &refs(&["e1"]),
                    std::slice::from_ref(&button),
                    Some(incomplete),
                );
                let lines: Vec<_> = reply.text.lines().collect();
                assert_eq!(lines, [line(&button).as_str(), incomplete]);
                let start = format!("This {kind} is incomplete.");
                assert!(incomplete.starts_with(&start), "{incomplete}");
                assert_eq!(elements(&[], &[], Some(incomplete)).text, incomplete);
            }
        }
        assert_eq!(elements(&[], &[], None), ComputerSnapshot::default());
    }

    /// A line whose characters are all 10 wide.
    fn recognized(text: &str, confidence: f32) -> RecognizedLine {
        let count = text.chars().count() as u32;
        RecognizedLine {
            text: text.into(),
            confidence,
            bounds: ComputerRect {
                width: f64::from(count) * 10.0,
                ..AREA
            },
            edges: (0..=count)
                .map(|index| AREA.x + f64::from(index) * 10.0)
                .collect(),
        }
    }

    #[test]
    fn a_recognized_text_holds_the_area_and_the_confidence_of_each_line() {
        let lines = [recognized("Save", 0.5), recognized("保存", 1.0)];
        let block = |ref_id: &str, line: &RecognizedLine| ComputerTextBlock {
            ref_id: ref_id.into(),
            text: line.text.clone(),
            confidence: Some(line.confidence),
            bounds: Some(line.bounds),
        };
        let text =
            "[e1] \"Save\" (1920,41,40x20) conf=0.50\n[e2] \"保存\" (1920,41,20x20) conf=1.00";
        let lines = [&lines[0], &lines[1]];
        let expected = ComputerRecognizedText {
            blocks: vec![block("e1", lines[0]), block("e2", lines[1])],
            text: text.into(),
            truncated: false,
        };
        assert_eq!(
            recognized_text(&refs(&["e1", "e2"]), &lines, false),
            expected
        );
        let incomplete = recognized_text(&refs(&["e1", "e2"]), &lines, true);
        assert!(incomplete.truncated);
        assert_eq!(
            incomplete.text.strip_prefix(text),
            Some("\nThis text is incomplete. The recognition ended before the last line.")
        );
        assert_eq!(
            recognized_text(&[], &[], false),
            ComputerRecognizedText::default()
        );
    }

    #[test]
    fn a_recognized_line_is_an_element_that_an_action_can_click() {
        let element = Element::from(&recognized("Save", 1.0));
        assert_eq!(element.click_point, Some((1940.0, 50.5)));
        assert_eq!(element.edges, [1920.0, 1930.0, 1940.0, 1950.0, 1960.0]);
        assert_eq!(
            (element.role.as_str(), element.name.as_str()),
            ("ocr", "Save")
        );
    }

    #[test]
    fn a_search_compares_the_text_with_the_name_and_the_value() {
        let search = find("Élan", "", 0).unwrap();
        assert!(search.accepts("label", "Le grand élan", None));
        assert!(search.accepts("entry", "", Some("ÉLAN VITAL")));
        assert!(!search.accepts("label", "Elan", Some("")));
        // Neither the role nor the application is a text of the element.
        assert!(!find("button", "", 0)
            .unwrap()
            .accepts("button", "Save", Some("")));
        // A caller could guess a password one character after another.
        let secret = find("hunter2", "", 0).unwrap();
        assert!(!secret.accepts("password text", "PIN", None));

        let snapshot = ElementSearch::snapshot();
        assert!(snapshot.accepts("panel", "", None));
        assert_eq!((snapshot.max_elements, snapshot.max_read), (200, 200));
    }

    #[test]
    fn a_role_matches_in_the_form_of_each_system() {
        for role in [
            "button",
            "AXButton",
            "Button",
            "Push Button",
            " push-button ",
            "AXpush_button",
        ] {
            let search = find("save", role, 0).unwrap();
            for present in ["AXButton", "Button", "push button"] {
                assert!(search.accepts(present, "Save", None), "{role} {present}");
                assert!(!search.accepts(present, "Open", None), "{role} {present}");
            }
            for other in ["AXMenuButton", "menu", ""] {
                assert!(!search.accepts(other, "Save", None), "{role} {other}");
            }
        }
        let secure = find("", "AXSecureTextField", 0).unwrap();
        assert!(secure.accepts("secure_text_field", "", None));
    }

    #[test]
    fn a_search_has_a_limit_and_needs_a_text_or_a_role() {
        for (limit, expected) in [(0, 20), (1, 1), (200, 200), (201, 200), (u32::MAX, 200)] {
            let search = find("", "link", limit).unwrap();
            assert_eq!(search.max_elements, expected, "{limit}");
            assert!(search.max_read > 10_000);
        }
        for role in ["", " ", "AX"] {
            assert_eq!(find("", role, 1).unwrap_err().code, 3, "{role:?}");
        }
    }
}
