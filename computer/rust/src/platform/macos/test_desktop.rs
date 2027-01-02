//! A synthetic desktop for the unit tests of the backend, which must not read their host.

use std::collections::VecDeque;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

use super::accessibility::{AxHandle, AxSnapshot, ElementAction, MacAxElement, TreeSwitch};
use super::capture::{MacCaptureConfig, NativeCaptureStream, Picture, PictureSize};
use super::desktop_window::{DesktopApp, DesktopWindow};
use super::display_power::PowerCalls;
use super::input::{InputEvent, InputSender, NativeInputMonitor};
use super::permissions::SessionAuthoritySnapshot;
use super::{companion_pid, SelectMenu, SwitchTree};
use crate::backend::BackendError;
use crate::inspect::ElementSearch;
use crate::platform::menu::MenuMiss;
use crate::platform::target::NoState;
use crate::proto::leapmux::v1::{
    ComputerApp, ComputerDisplay, ComputerRect, ComputerWindow, MediaCursorUpdate,
};
use crate::session::CapturePermit;
use crate::stop::StopSignal;

/// The input that a backend sent, and which of it the system refuses.
pub(super) struct InputLog {
    pub sent: Vec<InputEvent>,
    pub refuses: fn(&InputEvent) -> bool,
}

/// The selection of a menu item: the process, and the path of the item.
type MenuSelection = (i32, Vec<String>);

/// A call that would change the power of the display, with the IDs of its assertions.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum PowerCall {
    KeepOn(u32),
    Activity { last: u32, id: u32 },
    Release(u32),
}

/// The power calls of a test, which reach no real display.
#[derive(Clone, Default)]
pub(super) struct PowerLog(Arc<Mutex<PowerState>>);

#[derive(Default)]
struct PowerState {
    calls: Vec<PowerCall>,
    last_id: u32,
    is_refused: bool,
}

impl PowerState {
    /// The ID of a new assertion, or 0 when the test refuses it.
    fn next_id(&mut self) -> u32 {
        if self.is_refused {
            return 0;
        }
        self.last_id += 1;
        self.last_id
    }
}

impl PowerLog {
    pub fn calls(&self) -> PowerCalls {
        let [keep_on, report_activity, release] = [(); 3].map(|()| self.clone());
        PowerCalls {
            keep_on: Box::new(move || {
                let mut state = keep_on.0.lock().unwrap();
                let id = state.next_id();
                state.calls.push(PowerCall::KeepOn(id));
                id
            }),
            report_activity: Box::new(move |last| {
                let mut state = report_activity.0.lock().unwrap();
                let id = if last == 0 { state.next_id() } else { last };
                state.calls.push(PowerCall::Activity { last, id });
                id
            }),
            release: Box::new(move |id| {
                let mut state = release.0.lock().unwrap();
                state.calls.push(PowerCall::Release(id));
            }),
        }
    }

    pub fn refuse(&self) {
        self.0.lock().unwrap().is_refused = true;
    }

    /// Returns the calls since the last time.
    pub fn take(&self) -> Vec<PowerCall> {
        std::mem::take(&mut self.0.lock().unwrap().calls)
    }
}

fn contains(outer: &ComputerRect, inner: &ComputerRect) -> bool {
    inner.x >= outer.x
        && inner.y >= outer.y
        && inner.x + inner.width <= outer.x + outer.width
        && inner.y + inner.height <= outer.y + outer.height
}

/// What an isolated backend reads in place of the host desktop.
pub(super) struct TestDesktop {
    pub displays: Vec<ComputerDisplay>,
    pub inactive_online_display: Option<String>,
    /// In front-to-back order.
    pub windows: Vec<DesktopWindow>,
    pub apps: Vec<DesktopApp>,
    pub keyboard_pid: Option<i32>,
    /// The elements of the frontmost application. At a point, a later one is the inner one.
    pub snapshot: AxSnapshot,
    /// An element that its application reports for each point, also outside of its area.
    pub elsewhere: Option<MacAxElement>,
    pub cursor: Option<MediaCursorUpdate>,
    pub input: Arc<Mutex<InputLog>>,
    /// Each change of an attribute: the process, the attribute, and its value.
    pub tree_switches: Arc<Mutex<Vec<(i32, String, bool)>>>,
    pub menu_selections: Arc<Mutex<Vec<MenuSelection>>>,
    /// Why the next path selects nothing.
    pub menu_miss: Arc<Mutex<Option<MenuMiss>>>,
    pub element_actions: Vec<ElementAction>,
    /// The elements that no application has any more, by their position.
    pub gone: Vec<usize>,
    /// The application of the elements does not answer.
    pub is_hung: bool,
    /// The process that draws the elements, as WebKit has one for a page.
    pub page_process: Option<i32>,
    /// The address of the page with the elements, and of the page that the application shows.
    pub page_addresses: [Option<&'static str>; 2],
    /// The stop shortcut that somebody presses while the application serves a call.
    pub stop_during: Option<(Call, StopSignal)>,
    /// The fields accept a value from an assistive application.
    pub accepts_values: bool,
    pub value_on_focus: Option<String>,
    pub selection_length: Option<usize>,
    /// The element that gets the focus with a click or through `set_focus`, by its position.
    pub focus: Option<usize>,
    /// What a field shows for a typed text.
    pub formats: fn(&str) -> String,
    pub typed: Vec<String>,
    pub power: PowerLog,
    /// The PNG or the JPEG that each capture shows. `None` stands for a failed capture.
    pub picture: Option<Vec<u8>>,
    /// The results of the next captures, before the ones of `picture`.
    pub next_pictures: Mutex<VecDeque<Option<Vec<u8>>>>,
    /// The state of the Mac after the next capture of a picture.
    pub authority_after_picture: Option<SessionAuthoritySnapshot>,
    has_captured: AtomicBool,
    /// The state of the Mac from the next poll during a request.
    pub authority_during_wait: Option<SessionAuthoritySnapshot>,
    /// The size that each capture of a picture asked for.
    pub picture_sizes: Mutex<Vec<PictureSize>>,
    /// The applications and the windows do what an action asks for.
    pub obeys: bool,
    /// ScreenCaptureKit knows the companion when a capture starts, so its filter hides the
    /// control indicator.
    pub knows_companion: bool,
    pub refuses_stream: fn(&MacCaptureConfig) -> bool,
    /// Gives the monitor of each new event tap. A session has none by default.
    pub event_tap: fn(StopSignal) -> Result<Option<NativeInputMonitor>, BackendError>,
    authority_reads: AtomicUsize,
    window_reads: AtomicUsize,
}

/// A call to the application of an element, which can wait for the answer.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Call {
    Read,
    Hit,
    SetValue,
}

impl TestDesktop {
    /// Two displays side by side, without a window.
    pub fn new() -> Self {
        let display = |number: i32| ComputerDisplay {
            display_id: format!("cg-{number}"),
            name: format!("Test Retina Display {number}"),
            origin_x: (number - 1) * 1512,
            logical_width: 1512.0,
            logical_height: 982.0,
            physical_width: 3024,
            physical_height: 1964,
            scale_factor: 2.0,
            primary: number == 1,
            ..Default::default()
        };
        Self {
            displays: vec![display(1), display(2)],
            inactive_online_display: None,
            windows: Vec::new(),
            apps: Vec::new(),
            keyboard_pid: None,
            snapshot: AxSnapshot::default(),
            elsewhere: None,
            cursor: None,
            input: Arc::new(Mutex::new(InputLog {
                sent: Vec::new(),
                refuses: |_| false,
            })),
            tree_switches: Arc::default(),
            menu_selections: Arc::default(),
            menu_miss: Arc::default(),
            element_actions: Vec::new(),
            gone: Vec::new(),
            is_hung: false,
            page_process: None,
            page_addresses: [None; 2],
            stop_during: None,
            accepts_values: true,
            value_on_focus: None,
            selection_length: None,
            focus: None,
            formats: str::to_owned,
            typed: Vec::new(),
            power: PowerLog::default(),
            picture: None,
            next_pictures: Mutex::default(),
            authority_after_picture: None,
            authority_during_wait: None,
            has_captured: AtomicBool::new(false),
            picture_sizes: Mutex::default(),
            obeys: false,
            knows_companion: true,
            refuses_stream: |_| false,
            event_tap: |_| Ok(None),
            authority_reads: AtomicUsize::new(0),
            window_reads: AtomicUsize::new(0),
        }
    }

    pub fn count_authority_read(&self) {
        self.authority_reads.fetch_add(1, Ordering::Relaxed);
    }

    /// Returns the state that replaces the one of the test since the first capture, or `None`.
    pub fn changed_authority(&self) -> Option<SessionAuthoritySnapshot> {
        let has_changed = self.has_captured.load(Ordering::Relaxed);
        self.authority_after_picture.clone().filter(|_| has_changed)
    }

    pub fn read_windows(&self) -> Vec<DesktopWindow> {
        self.window_reads.fetch_add(1, Ordering::Relaxed);
        self.windows.clone()
    }

    /// Returns how often the backend read the authority and the windows since the last call.
    pub fn take_reads(&self) -> (usize, usize) {
        let take = |reads: &AtomicUsize| reads.swap(0, Ordering::Relaxed);
        (take(&self.authority_reads), take(&self.window_reads))
    }

    pub fn capture_picture(&self, _: CapturePermit, size: PictureSize) -> Option<Picture> {
        self.picture_sizes.lock().unwrap().push(size);
        self.has_captured.store(true, Ordering::Relaxed);
        let next = self.next_pictures.lock().unwrap().pop_front();
        next.unwrap_or_else(|| self.picture.clone())
            .as_deref()
            .map(Picture::decode)
    }

    pub fn open_stream(&self, config: &MacCaptureConfig) -> Option<NativeCaptureStream> {
        (!(self.refuses_stream)(config))
            .then(|| NativeCaptureStream::synthetic(config, self.knows_companion))
    }

    /// Returns what a backend sends its input to. It records the input.
    pub fn input_recorder(&self) -> InputSender {
        let log = Arc::clone(&self.input);
        InputSender::new(move |event| {
            let mut log = log.lock().unwrap();
            let is_sent = !(log.refuses)(event);
            log.sent.push(*event);
            is_sent
        })
    }

    fn handle(&self, position: usize) -> AxHandle {
        let pid = self.snapshot.elements[position].pid;
        AxHandle::synthetic(position, pid, self.page_process.is_some())
    }

    /// The elements of the application that still exist, each one with its handle.
    fn elements(&self) -> impl DoubleEndedIterator<Item = MacAxElement> + '_ {
        let elements = self.snapshot.elements.iter().enumerate();
        elements
            .filter(|(position, _)| !self.gone.contains(position))
            .map(|(position, element)| MacAxElement {
                handle: Some(self.handle(position)),
                ..element.clone()
            })
    }

    fn press_stop_during(&self, call: Call) {
        if let Some((_, stop)) = self.stop_during.as_ref().filter(|(at, _)| *at == call) {
            stop.press();
        }
    }

    pub fn read(&self, handle: &AxHandle) -> Result<MacAxElement, NoState> {
        self.press_stop_during(Call::Read);
        if self.is_hung {
            return Err(NoState::Silent);
        }
        self.elements()
            .find(|element| element.handle.as_ref() == Some(handle))
            .map(|element| MacAxElement {
                pid: handle.app_pid(),
                ..element
            })
            .ok_or(NoState::Gone)
    }

    fn element_mut(&mut self, handle: &AxHandle) -> &mut MacAxElement {
        &mut self.snapshot.elements[handle.position().unwrap()]
    }

    pub fn set_value(&mut self, handle: &AxHandle, text: &str) -> bool {
        self.press_stop_during(Call::SetValue);
        if !self.accepts_values {
            return false;
        }
        let element = self.element_mut(handle);
        element.value = text.into();
        let title = element.title.clone();
        let action = ElementAction::SetValue(title, text.into());
        self.element_actions.push(action);
        true
    }

    pub fn set_focus(&mut self, handle: &AxHandle) -> bool {
        let title = self.element_mut(handle).title.clone();
        self.element_actions.push(ElementAction::SetFocus(title));
        if self.focus == handle.position() {
            if let Some(value) = self.value_on_focus.take() {
                self.element_mut(handle).value = value;
            }
            return true;
        }
        false
    }

    pub fn page(&self) -> Result<Option<String>, NoState> {
        if self.is_hung {
            return Err(NoState::Silent);
        }
        Ok(self.page_addresses[0].map(Into::into))
    }

    /// A later element is inside of an earlier one that covers it.
    pub fn has_focus(&self, handle: &AxHandle) -> bool {
        let elements = &self.snapshot.elements;
        let (Some(inner), Some(outer)) = (self.focus, handle.position()) else {
            return false;
        };
        inner == outer
            || inner > outer && contains(&elements[outer].bounds, &elements[inner].bounds)
    }

    pub fn type_text(&mut self, text: &str) {
        self.typed.push(text.into());
        if let Some(position) = self.focus {
            self.snapshot.elements[position].value = (self.formats)(text);
        }
    }

    /// Returns the elements that a search wants, as the bridge does.
    pub fn search(&self, pid: i32, search: &ElementSearch) -> AxSnapshot {
        let mut found = AxSnapshot {
            elements: self.elements().filter(|found| found.pid == pid).collect(),
            is_truncated: self.snapshot.is_truncated,
            is_unanswered: self.snapshot.is_unanswered,
        };
        found
            .elements
            .retain(|element| element.is_wanted_by(search));
        found.is_truncated |= found.elements.len() > search.max_elements;
        found.elements.truncate(search.max_elements);
        found
    }

    pub fn take_input(&self) -> Vec<InputEvent> {
        std::mem::take(&mut self.input.lock().unwrap().sent)
    }

    pub fn tree_recorder(&self) -> SwitchTree {
        let switches = Arc::clone(&self.tree_switches);
        Box::new(move |pid, attribute, is_enabled| {
            let switch = (pid, attribute.to_string(), is_enabled);
            switches.lock().unwrap().push(switch);
            TreeSwitch::Changed
        })
    }

    pub fn menu_recorder(&self) -> SelectMenu {
        let selections = Arc::clone(&self.menu_selections);
        let miss = Arc::clone(&self.menu_miss);
        Box::new(move |_, pid, path| {
            selections.lock().unwrap().push((pid, path.to_vec()));
            miss.lock().unwrap().take().map_or(Ok(()), Err)
        })
    }

    pub fn hit(&self, point: (f64, f64), pid: i32) -> Vec<MacAxElement> {
        self.press_stop_during(Call::Hit);
        let mut found: Vec<_> = self
            .elements()
            .rev()
            .filter(|element| element.covers(point))
            .chain(self.elsewhere.clone())
            .filter(|element| element.pid == pid)
            .collect();
        // The other ones are no parents of the innermost one.
        if let Some(top) = found.first().map(|element| element.bounds) {
            found.retain(|element| contains(&element.bounds, &top));
        }
        found
    }

    /// Opens a window on the left half of the first display, in front of the others.
    pub fn open_window(&mut self, pid: i32, app_name: &str, level: i32) {
        let window = DesktopWindow {
            info: ComputerWindow {
                window_id: format!("win-{pid}-{}", self.windows.len()),
                pid,
                app_name: app_name.into(),
                bounds: Some(ComputerRect {
                    width: 756.0,
                    height: 982.0,
                    ..Default::default()
                }),
                ..Default::default()
            },
            level,
        };
        self.windows.insert(0, window);
    }

    /// Shows the window of the control indicator, which covers the display.
    pub fn show_indicator(&mut self) {
        self.open_window(companion_pid(), "leapmux-computer-use", 1000);
    }

    pub fn run_app(&mut self, pid: i32, name: &str) {
        self.apps.push(DesktopApp {
            info: ComputerApp {
                pid,
                name: name.into(),
                ..Default::default()
            },
            regular: true,
        });
    }

    /// Runs an application and makes it the frontmost one.
    pub fn activate_app(&mut self, pid: i32, app_id: &str, name: &str) {
        for app in &mut self.apps {
            app.info.frontmost = false;
        }
        self.run_app(pid, name);
        if let Some(app) = self.apps.last_mut() {
            app.info.app_id = app_id.into();
            app.info.frontmost = true;
        }
    }
}
