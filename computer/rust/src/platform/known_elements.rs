//! The native elements behind the refs of a session.
//!
//! A ref finds its element again through it, also after the element moved.

use std::collections::BTreeMap;

use crate::proto::leapmux::v1::ComputerRect;
use crate::shots::{Element, RefSource, ShotRing};

/// The native elements of the refs of one session. `H` is a handle of the system, and two handles are
/// equal for the same element.
#[derive(Debug)]
pub(crate) struct KnownElements<H> {
    /// The key is `Element::id`.
    handles: BTreeMap<String, H>,
    last_id: u64,
}

impl<H> Default for KnownElements<H> {
    fn default() -> Self {
        Self {
            handles: BTreeMap::new(),
            last_id: 0,
        }
    }
}

impl<H: PartialEq> KnownElements<H> {
    /// Filter before registration so that each returned ref keeps the handle of its element.
    pub(crate) fn selected(
        &self,
        shots: &ShotRing,
        search: &crate::inspect::ElementSearch,
        candidates: impl Iterator<Item = (Element, H)>,
        inside: impl Fn(&H, &H) -> bool,
    ) -> Result<(Vec<Element>, Vec<H>), crate::backend::BackendError> {
        let root = self.subtree(shots, &search.within)?;
        Ok(candidates
            .filter(|(el, handle)| {
                search.visible_match(el)
                    && root.is_none_or(|root| handle == root || inside(handle, root))
            })
            .map(|(mut element, handle)| {
                element.offscreen = search.offscreen && element.click_point.is_none();
                (element, handle)
            })
            .unzip())
    }

    pub(crate) fn subtree<'a>(
        &'a self,
        shots: &ShotRing,
        within: &str,
    ) -> Result<Option<&'a H>, crate::backend::BackendError> {
        if within.is_empty() {
            return Ok(None);
        }
        let element = shots
            .element(within)
            .map_err(crate::backend::BackendError::not_found)?;
        self.get(element).map(Some).ok_or_else(|| {
            crate::backend::BackendError::not_found("Choose an accessibility ref for --within.")
        })
    }

    /// Returns the handle of an element that has a ref.
    pub(crate) fn get(&self, element: &Element) -> Option<&H> {
        self.handles.get(&element.id)
    }

    /// Gives a ref to each element of one read, in the same order, and keeps its handle as long as it
    /// has the ref.
    pub(crate) fn register(
        &mut self,
        shots: &mut ShotRing,
        source: RefSource,
        found: Vec<(Element, H)>,
    ) -> Vec<String> {
        let mut elements = Vec::with_capacity(found.len());
        for (mut element, handle) in found {
            // The picker reads the same element many times, and it keeps its ref while its fields stay
            // equal.
            let is_known = source == RefSource::Pick
                && shots.elements().any(|known| {
                    element.id.clone_from(&known.id);
                    *known == element && self.handles.get(&known.id) == Some(&handle)
                });
            if !is_known {
                self.last_id += 1;
                element.id = self.last_id.to_string();
            }
            self.handles.insert(element.id.clone(), handle);
            elements.push(element);
        }
        let refs = shots.register(source, elements);
        let used: std::collections::BTreeSet<_> = shots
            .elements()
            .map(|element| element.id.as_str())
            .collect();
        self.handles.retain(|id, _| used.contains(id.as_str()));
        refs
    }
}

/// Finds the element that an application put in the place of the one of a ref, with the same role and
/// the same name: the only one, or of several ones the one at the same place.
///
/// `candidates` holds the role, the name and the area of each element.
pub(crate) fn position_of_equal<'a>(
    expected: &Element,
    candidates: impl Iterator<Item = (&'a str, &'a str, ComputerRect)>,
) -> Option<usize> {
    let edges = |area: &ComputerRect| [area.x, area.y, area.width, area.height];
    let is_there = |area: &ComputerRect| {
        let mut pairs = edges(area).into_iter().zip(edges(&expected.bounds));
        pairs.all(|(a, b)| (a - b).abs() <= 2.0)
    };
    let mut equal: Vec<_> = candidates
        .enumerate()
        .filter(|(_, (role, name, _))| *role == expected.role && *name == expected.name)
        .map(|(position, (.., area))| (position, area))
        .collect();
    if equal.len() != 1 || expected.name.is_empty() {
        equal.retain(|(_, area)| is_there(area));
    }
    equal.first().map(|(position, _)| *position)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn element(name: &str, y: f64) -> Element {
        Element {
            role: "button".into(),
            name: name.into(),
            bounds: ComputerRect {
                x: 10.0,
                y,
                width: 80.0,
                height: 20.0,
            },
            ..Default::default()
        }
    }

    #[test]
    fn a_handle_stays_as_long_as_its_ref() {
        let mut shots = ShotRing::default();
        let mut known = KnownElements::default();
        let mut register = |shots: &mut ShotRing, source, handles: &[&str]| {
            let found = handles
                .iter()
                .map(|name| (element(name, 0.0), name.to_string()));
            let refs = known.register(shots, source, found.collect());
            let handle = |known: &KnownElements<String>, ref_id: &String| {
                known.get(shots.element(ref_id).unwrap()).cloned().unwrap()
            };
            let found: Vec<_> = refs.iter().map(|ref_id| handle(&known, ref_id)).collect();
            assert_eq!(found, handles);
            (refs, known.handles.len())
        };
        let (first, count) = register(&mut shots, RefSource::Snapshot, &["Send", "Cancel"]);
        assert_eq!(count, 2);
        let (pick, count) = register(&mut shots, RefSource::Pick, &["Send"]);
        assert_eq!(count, 2, "the pick is an element of the snapshot");
        assert_eq!(register(&mut shots, RefSource::Pick, &["Send"]).0, pick);
        // The next snapshot takes the refs of the last one, and the pick stays.
        assert_eq!(register(&mut shots, RefSource::Snapshot, &["Close"]).1, 2);
        assert!(shots.element(&first[1]).is_err());
        assert!(shots.element(&pick[0]).is_ok());
    }

    #[test]
    fn an_element_that_came_back_is_the_only_equal_one_or_the_one_at_the_same_place() {
        let position = |expected: &Element, candidates: &[Element]| {
            let candidates = candidates.iter();
            position_of_equal(
                expected,
                candidates.map(|found| (&*found.role, &*found.name, found.bounds)),
            )
        };
        let (send, cancel) = (element("Send", 40.0), element("Cancel", 40.0));
        let moved = element("Send", 300.0);
        assert_eq!(position(&send, &[cancel.clone(), moved.clone()]), Some(1));
        // Each row has such a button.
        let rows = [moved, element("Send", 500.0), send.clone()];
        assert_eq!(position(&send, &rows), Some(2));
        assert_eq!(position(&send, &rows[..2]), None);
        assert_eq!(position(&send, &[cancel]), None);
        // Without a name, only the place tells.
        let nameless = element("", 40.0);
        assert_eq!(position(&nameless, &[element("", 41.0)]), Some(0));
        assert_eq!(position(&nameless, &[element("", 60.0)]), None);
    }
}
