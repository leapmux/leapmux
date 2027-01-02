//! The updates of the host pointer for the viewers.

use crate::flow::FlowController;
use crate::proto::leapmux::v1::MediaCursorUpdate;

/// The last shape of the pointer, with its ID.
#[derive(Debug)]
struct Shape {
    size: (i32, i32),
    rgba: Vec<u8>,
    id: String,
}

/// Selects the updates of the pointer that a session sends.
#[derive(Debug, Default)]
pub struct CursorTracker {
    /// The last update, without its image.
    last: Option<MediaCursorUpdate>,
    shape: Option<Shape>,
}

impl CursorTracker {
    /// Returns the update for the pointer as the system shows it now, or `None` without a change.
    /// The update holds the image only for a shape that `flow` did not send before.
    ///
    /// A poll reads the pointer about 60 times in a second, and its shape seldom changes. So the
    /// ID, which is a hash, is calculated only for another image.
    pub fn update(
        &mut self,
        mut cursor: MediaCursorUpdate,
        flow: &mut FlowController,
    ) -> Option<MediaCursorUpdate> {
        let rgba = std::mem::take(&mut cursor.rgba);
        let mut is_new = false;
        if !rgba.is_empty() {
            let size = (cursor.width, cursor.height);
            let shape = match self.shape.take() {
                Some(shape) if shape.size == size && shape.rgba == rgba => shape,
                _ => {
                    let id;
                    (id, is_new) = flow.register_cursor_shape(size.0 as u32, size.1 as u32, &rgba);
                    Shape { size, rgba, id }
                }
            };
            cursor.cursor_id.clone_from(&shape.id);
            self.shape = Some(shape);
        }
        if self.last.as_ref() == Some(&cursor) {
            return None;
        }
        self.last = Some(cursor.clone());
        if let Some(shape) = self.shape.as_ref().filter(|_| is_new) {
            cursor.rgba.clone_from(&shape.rgba);
        }
        Some(cursor)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn cursor(x: f64, tone: u8) -> MediaCursorUpdate {
        MediaCursorUpdate {
            visible: true,
            x,
            width: 2,
            height: 1,
            rgba: vec![tone; 8],
            ..Default::default()
        }
    }

    #[test]
    fn a_pointer_sends_its_image_once_for_each_shape() {
        let mut flow = FlowController::new();
        let mut tracker = CursorTracker::default();
        let first = tracker.update(cursor(1.0, 10), &mut flow).unwrap();
        assert_eq!(first.rgba.len(), 8);
        assert_eq!(tracker.update(cursor(1.0, 10), &mut flow), None);

        let moved = tracker.update(cursor(2.0, 10), &mut flow).unwrap();
        assert_eq!(
            (moved.cursor_id.as_str(), moved.rgba.len()),
            (first.cursor_id.as_str(), 0)
        );
        let other = tracker.update(cursor(2.0, 20), &mut flow).unwrap();
        assert_ne!(other.cursor_id, first.cursor_id);
        assert_eq!(other.rgba.len(), 8);
        let back = tracker.update(cursor(2.0, 10), &mut flow).unwrap();
        assert_eq!((back.cursor_id, back.rgba.len()), (first.cursor_id, 0));
    }

    #[test]
    fn an_equal_image_is_not_hashed_again() {
        let mut flow = FlowController::new();
        let mut tracker = CursorTracker::default();
        tracker.update(cursor(1.0, 10), &mut flow).unwrap();
        // Only a hash of the image could give the real ID back.
        tracker.shape.as_mut().unwrap().id = "kept".into();
        let moved = tracker.update(cursor(2.0, 10), &mut flow).unwrap();
        assert_eq!(moved.cursor_id, "kept");
    }

    #[test]
    fn a_pointer_without_an_image_still_sends_its_position() {
        let mut flow = FlowController::new();
        let mut tracker = CursorTracker::default();
        let hidden = MediaCursorUpdate {
            x: 5.0,
            ..Default::default()
        };
        let update = tracker.update(hidden, &mut flow).unwrap();
        assert_eq!((update.x, update.cursor_id.as_str()), (5.0, ""));
    }
}
