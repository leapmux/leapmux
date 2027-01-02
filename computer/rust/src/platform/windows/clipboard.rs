//! The clipboard of the user: the query, the write action, and the paste of a long text.
//!
//! A paste must not cost the user what the clipboard held. The companion therefore saves each
//! format, offers its text, and puts the formats back after the target read the text. Windows
//! reports that read, because the companion offers the text without data (delayed rendering),
//! and Windows then asks the owner of the clipboard for it. A paste waits for that read, because
//! the next text would otherwise replace the one that the application still has to read.
//!
//! The companion never saves a copied password. A copy of it would escape the cleanup of the
//! password manager.
//!
//! The clipboard has its own thread. An application that does not answer can delay the read
//! of a format, and the backend thread serves each session.
//!
//! Never logs clipboard contents.

use std::sync::mpsc;
use std::time::Duration;

use crate::platform::clipboard::ClipboardText;
use crate::session::InputPermit;

const CF_BITMAP: u32 = 2;
const CF_DIB: u32 = 8;
const CF_PALETTE: u32 = 9;
const CF_UNICODETEXT: u32 = 13;
const CF_DIBV5: u32 = 17;

/// The formats that an application puts on the clipboard to keep the content out of the
/// clipboard history and of other devices. A password manager marks a copied password so.
/// The Windows documentation "Clipboard Formats" defines all three.
const EXCLUDE_FROM_MONITORS_FORMAT: &str = "ExcludeClipboardContentFromMonitorProcessing";
const INCLUDE_IN_HISTORY_FORMAT: &str = "CanIncludeInClipboardHistory";
const UPLOAD_TO_CLOUD_FORMAT: &str = "CanUploadToCloudClipboard";

/// Reports whether the clipboard holds content that its application wants to keep on this
/// device. `format_data` returns the bytes of a registered format, and `None` when the
/// clipboard does not hold that format.
fn holds_private_content(mut format_data: impl FnMut(&str) -> Option<Vec<u8>>) -> bool {
    // The data is a DWORD that is 1 for a permission. Data of another size gives none.
    let mut refuses = |format| {
        format_data(format).is_some_and(|data| {
            data.first_chunk::<4>()
                .is_none_or(|value| u32::from_le_bytes(*value) == 0)
        })
    };
    refuses(INCLUDE_IN_HISTORY_FORMAT)
        || refuses(UPLOAD_TO_CLOUD_FORMAT)
        // The presence of this format is the marker, whatever its data is.
        || format_data(EXCLUDE_FROM_MONITORS_FORMAT).is_some()
}

/// Decodes the memory of `CF_UNICODETEXT`. It can be larger than the text, which a NUL ends.
fn decode_text(bytes: &[u8]) -> String {
    let units = bytes.as_chunks::<2>().0.iter();
    let units: Vec<_> = units
        .map(|unit| u16::from_le_bytes(*unit))
        .take_while(|unit| *unit != 0)
        .collect();
    String::from_utf16_lossy(&units)
}

/// Encodes a text for `CF_UNICODETEXT`. Each line of that format ends with CR and LF. A text field
/// of Windows shows a text with LF alone as one line.
fn encode_text(text: &str) -> Vec<u8> {
    let text = text.replace("\r\n", "\n").replace(['\r', '\n'], "\r\n");
    let units = text.encode_utf16().chain(std::iter::once(0));
    units.flat_map(u16::to_le_bytes).collect()
}

/// What happens to a format of the user while the clipboard holds a text of the companion.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum FormatRule {
    /// Copy the memory of the format, and put it back later.
    Save,
    /// Windows makes the format again from another one, or it is useless later.
    Leave,
    /// The format cannot be put back, so the clipboard must stay as it is.
    Refuse,
}

/// `name` is empty for a format that Windows defines. `has_dib` states that the clipboard also
/// holds a device-independent bitmap.
fn format_rule(format: u32, name: &str, has_dib: bool) -> FormatRule {
    match format {
        // These two are handles of GDI objects and no memory.
        CF_BITMAP | CF_PALETTE if has_dib => FormatRule::Leave,
        // The metafiles are GDI objects also. The owner of the clipboard draws or frees the
        // others: CF_OWNERDISPLAY, the CF_DSP formats, and the ranges from CF_PRIVATEFIRST and
        // from CF_GDIOBJFIRST.
        CF_BITMAP | CF_PALETTE | 3 | 14 | 0x80..=0x8E | 0x200..=0x3FF => FormatRule::Refuse,
        // OLE identifies the program that copied with these. They are wrong after a restore,
        // and OLE offers the other formats without them.
        _ if ["DataObject", "Ole Private Data"].contains(&name) => FormatRule::Leave,
        _ => FormatRule::Save,
    }
}

/// How long an application can take to read the offered text.
const READ_LIMIT_MS: u32 = 5_000;

/// How long the text stays after its first read. A clipboard manager can read it before the
/// target does.
const AFTER_READ_MS: u32 = 500;

/// The delay before another attempt to open a clipboard that another program holds open.
const OPEN_RETRY_MS: u32 = 20;

/// How long a paste waits for the application to read the text. The wait blocks the
/// backend thread.
const PASTE_READ_LIMIT: Duration = Duration::from_secs(1);

/// The application gets the text only after the companion answered the request for it.
const PASTE_DELIVERY: Duration = Duration::from_millis(50);

/// The functions of the system clipboard. Only the thread that owns the window calls them.
trait SystemClipboard {
    /// Opens the clipboard, so that no other program can change the content until `close`.
    fn open(&self) -> bool;
    fn close(&self);

    /// Reports whether no other program replaced the content of the companion.
    fn is_owner(&self) -> bool;

    /// Lists the formats of the open clipboard. Returns `None` when Windows does not list them.
    fn formats(&self) -> Option<Vec<u32>>;

    /// Returns the ID of a format that has a name.
    fn format_id(&self, name: &str) -> u32;

    /// Returns the name of a registered format, and an empty text for one of Windows.
    fn format_name(&self, format: u32) -> String;

    /// Copies the data of a format. Returns `None` when the open clipboard does not hold the
    /// format, or when nobody can read its data.
    ///
    /// A privacy marker without readable data is still a marker, so it gives no bytes.
    fn data(&self, format: u32) -> Option<Vec<u8>>;

    /// Removes the complete content, and makes the companion the owner.
    fn clear(&self) -> bool;

    /// Gives `data` to the open clipboard, or to the program that waits for `WM_RENDERFORMAT`.
    fn put(&self, format: u32, data: &[u8]) -> bool;

    /// Announces a format whose data Windows requests with `WM_RENDERFORMAT`.
    fn announce(&self, format: u32) -> bool;

    /// Starts the timer that calls `ClipboardOwner::restore`. It replaces a timer that runs.
    fn start_timer(&self, delay_ms: u32) -> bool;
    fn stop_timer(&self);
}

struct SavedFormat {
    format: u32,
    data: Vec<u8>,
}

/// The open clipboard. No application can change the content until the drop closes it.
struct OpenedClipboard<'a, C: SystemClipboard>(&'a C);

impl<'a, C: SystemClipboard> OpenedClipboard<'a, C> {
    fn open(system: &'a C) -> Option<Self> {
        // `then_some` would also create the value for a refusal, and its drop would close the
        // clipboard.
        system.open().then(|| Self(system))
    }

    /// Copies the formats that must come back. Returns `None` when one of them cannot, and for a
    /// copied password.
    fn save(&self) -> Option<Vec<SavedFormat>> {
        let Self(system) = self;
        if holds_private_content(|name| system.data(system.format_id(name))) {
            return None;
        }
        let formats = system.formats()?;
        let has_dib = formats
            .iter()
            .any(|format| matches!(*format, CF_DIB | CF_DIBV5));
        let mut saved = Vec::new();
        for format in formats {
            match format_rule(format, &system.format_name(format), has_dib) {
                FormatRule::Save => saved.push(SavedFormat {
                    format,
                    data: system.data(format)?,
                }),
                FormatRule::Leave => {}
                FormatRule::Refuse => return None,
            }
        }
        Some(saved)
    }

    /// Replaces the complete content.
    fn replace(&self, formats: &[SavedFormat]) -> bool {
        let mut is_complete = self.0.clear();
        for saved in formats {
            // One lost format must not cost the user the other ones.
            is_complete &= self.0.put(saved.format, &saved.data);
        }
        is_complete
    }
}

impl<C: SystemClipboard> Drop for OpenedClipboard<'_, C> {
    fn drop(&mut self) {
        self.0.close();
    }
}

/// A text that waits for the target of a paste, and what the clipboard held before it.
struct Offer {
    text: String,
    saved: Vec<SavedFormat>,
    /// Gets a message for the first read. `None` after that read.
    reader: Option<mpsc::SyncSender<()>>,
}

enum Request {
    /// The reply holds the end that gets a message when an application read the text. It is
    /// `None` when the clipboard stays as it is.
    Offer(String, mpsc::SyncSender<Option<mpsc::Receiver<()>>>),
    Write(String, mpsc::SyncSender<bool>),
    Read(mpsc::SyncSender<ClipboardText>),
}

/// Serves the requests, and knows what the clipboard of the user held.
struct ClipboardOwner<C> {
    system: C,
    requests: mpsc::Receiver<Request>,
    offer: Option<Offer>,
}

impl<C: SystemClipboard> ClipboardOwner<C> {
    fn serve(&mut self) {
        while let Ok(request) = self.requests.try_recv() {
            match request {
                Request::Offer(text, reply) => {
                    let was_read = self.offer(text);
                    let is_offered = was_read.is_some();
                    // Without a receiver, nobody presses the paste shortcut.
                    if reply.send(was_read).is_err() && is_offered {
                        self.restore();
                    }
                }
                Request::Write(text, reply) => {
                    let _ = reply.send(self.write(&text));
                }
                Request::Read(reply) => {
                    let _ = reply.send(self.read());
                }
            }
        }
    }

    /// The offer whose text the clipboard still holds.
    fn present_offer(&self) -> Option<&Offer> {
        self.offer.as_ref().filter(|_| self.system.is_owner())
    }

    /// Replaces the content with `text` until an application read it. Returns `None` when the
    /// clipboard stays as it is.
    fn offer(&mut self, text: String) -> Option<mpsc::Receiver<()>> {
        // An application still has to read the previous text, so nothing may replace it. It could
        // not open a clipboard that this thread holds open.
        if self
            .present_offer()
            .is_some_and(|offer| offer.reader.is_some())
        {
            return None;
        }
        let clipboard = OpenedClipboard::open(&self.system)?;
        // A second paste can come before the end of the first one.
        let is_continued = self.present_offer().is_some();
        let saved = match self.offer.take() {
            Some(offer) if is_continued => offer.saved,
            _ => clipboard.save()?,
        };
        // The marker comes first, so that the clipboard history never reads the text.
        let is_offered = clipboard.replace(&[SavedFormat {
            format: self.system.format_id(EXCLUDE_FROM_MONITORS_FORMAT),
            data: vec![0],
        }]) && self.system.announce(CF_UNICODETEXT)
            && self.system.start_timer(READ_LIMIT_MS);
        if !is_offered {
            clipboard.replace(&saved);
            return None;
        }
        let (reader, was_read) = mpsc::sync_channel(1);
        self.offer = Some(Offer {
            text,
            saved,
            reader: Some(reader),
        });
        Some(was_read)
    }

    /// Answers a program that reads the offered text.
    fn render(&mut self, format: u32) {
        let Some(offer) = self.offer.as_mut().filter(|_| format == CF_UNICODETEXT) else {
            return;
        };
        // The program that reads the text holds the clipboard open.
        if self.system.put(CF_UNICODETEXT, &encode_text(&offer.text)) {
            if let Some(reader) = offer.reader.take() {
                let _ = reader.send(());
            }
        }
        self.system.start_timer(AFTER_READ_MS);
    }

    /// Puts the formats of the user back. Returns false when another program holds the
    /// clipboard open. The timer then tries again.
    fn restore(&mut self) -> bool {
        if self.present_offer().is_some() {
            let Some(clipboard) = OpenedClipboard::open(&self.system) else {
                self.system.start_timer(OPEN_RETRY_MS);
                return false;
            };
            // The owner cannot change while the clipboard is open.
            if let Some(offer) = self.present_offer() {
                clipboard.replace(&offer.saved);
            }
        }
        self.offer = None;
        self.system.stop_timer();
        true
    }

    fn write(&mut self, text: &str) -> bool {
        OpenedClipboard::open(&self.system).is_some_and(|clipboard| {
            // The new text replaces the content of the user, so nothing must come back.
            self.offer = None;
            clipboard.replace(&[SavedFormat {
                format: CF_UNICODETEXT,
                data: encode_text(text),
            }])
        })
    }

    /// The check and the read use one open clipboard, so the content cannot change between
    /// them.
    fn read(&self) -> ClipboardText {
        if let Some(offer) = self.present_offer() {
            return self.read_text(|format| {
                let saved = offer.saved.iter().find(|saved| saved.format == format)?;
                Some(saved.data.clone())
            });
        }
        OpenedClipboard::open(&self.system).map_or_else(ClipboardText::default, |_clipboard| {
            self.read_text(|format| self.system.data(format))
        })
    }

    /// `data` returns the data of a format, and `None` when the clipboard does not hold it.
    fn read_text(&self, data: impl Fn(u32) -> Option<Vec<u8>>) -> ClipboardText {
        if holds_private_content(|name| data(self.system.format_id(name))) {
            return ClipboardText::confidential();
        }
        // Windows does not report which application wrote the content.
        ClipboardText {
            text: data(CF_UNICODETEXT).map_or_else(String::new, |bytes| decode_text(&bytes)),
            ..Default::default()
        }
    }
}

/// Presses the paste shortcut with `press`, and waits until an application read the offered text.
/// Returns the result of `press`.
///
/// An application that is slow or that takes no text ends the wait after `PASTE_READ_LIMIT`. Its
/// text stays on the clipboard then, and `ClipboardOwner::offer` refuses to replace it.
fn finish_paste(was_read: &mpsc::Receiver<()>, press: impl FnOnce() -> bool) -> bool {
    let is_pressed = press();
    if is_pressed && was_read.recv_timeout(PASTE_READ_LIMIT).is_ok() {
        std::thread::sleep(PASTE_DELIVERY);
    }
    is_pressed
}

/// The access to the clipboard. Its thread starts with the first use.
#[derive(Default)]
pub struct UserClipboard {
    #[cfg(target_os = "windows")]
    thread: Option<native::ClipboardThread>,
}

impl UserClipboard {
    #[cfg(target_os = "windows")]
    fn request<T>(&mut self, request: impl FnOnce(mpsc::SyncSender<T>) -> Request) -> Option<T> {
        use super::diagnostics;

        if self.thread.is_none() {
            match native::ClipboardThread::start() {
                Ok(thread) => self.thread = Some(thread),
                Err(reason) => {
                    diagnostics::record(diagnostics::CLIPBOARD, reason);
                    return None;
                }
            }
        }
        self.thread.as_ref()?.request(request)
    }

    #[cfg(not(target_os = "windows"))]
    #[expect(clippy::unused_self, reason = "only Windows has the clipboard")]
    fn request<T>(&mut self, _request: impl FnOnce(mpsc::SyncSender<T>) -> Request) -> Option<T> {
        None
    }

    /// Pastes `text` with the shortcut that `press` sends, and restores the clipboard later.
    /// Returns the result of `press`.
    ///
    /// Returns `None` without a call of `press` when the clipboard stays as it is, such as with a
    /// copied password. Then type the text instead. An application handles typed characters
    /// after a paste that it still has to do, so the order of the text stays correct.
    pub fn paste(
        &mut self,
        _: &InputPermit,
        text: &str,
        press: impl FnOnce() -> bool,
    ) -> Option<bool> {
        let was_read = self
            .request(|reply| Request::Offer(text.into(), reply))
            .flatten()?;
        Some(finish_paste(&was_read, press))
    }

    /// Replaces the content of the clipboard with `text`.
    pub fn write(&mut self, _: &InputPermit, text: &str) -> bool {
        self.request(|reply| Request::Write(text.into(), reply))
            .unwrap_or(false)
    }

    /// Reads the text of the user for an agent or a viewer. The text is empty for a clipboard
    /// without one.
    pub fn read(&mut self) -> ClipboardText {
        self.request(Request::Read).unwrap_or_default()
    }

    /// Restores a clipboard that still holds an offered text, and ends the thread.
    pub fn close(&mut self) {
        *self = Self::default();
    }
}

#[cfg(target_os = "windows")]
mod native {
    use std::cell::RefCell;
    use std::sync::mpsc;
    use std::time::Duration;

    use windows_sys::Win32::Foundation::{
        GetLastError, GlobalFree, SetLastError, ERROR_SUCCESS, HWND, LPARAM, LRESULT, WPARAM,
    };
    use windows_sys::Win32::System::DataExchange::{
        CloseClipboard, EmptyClipboard, EnumClipboardFormats, GetClipboardData,
        GetClipboardFormatNameW, GetClipboardOwner, IsClipboardFormatAvailable, OpenClipboard,
        RegisterClipboardFormatW, SetClipboardData,
    };
    use windows_sys::Win32::System::Memory::{
        GlobalAlloc, GlobalLock, GlobalSize, GlobalUnlock, GMEM_MOVEABLE,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        DefWindowProcW, KillTimer, PostMessageW, SetTimer, WM_APP, WM_RENDERFORMAT, WM_TIMER,
    };

    use super::super::message_thread::{wide, MessageThread, OwnedWindow};
    use super::{
        ClipboardOwner, Request, SystemClipboard, EXCLUDE_FROM_MONITORS_FORMAT,
        INCLUDE_IN_HISTORY_FORMAT, OPEN_RETRY_MS, UPLOAD_TO_CLOUD_FORMAT,
    };

    /// How long the thread that serves the Worker waits for the clipboard.
    const ANSWER_LIMIT: Duration = Duration::from_secs(1);

    const OPEN_ATTEMPTS: u32 = 10;

    /// The attempts to restore the clipboard at the end of the thread. Each one opens the
    /// clipboard up to `OPEN_ATTEMPTS` times, so they end before `MessageThread` stops waiting.
    const LAST_RESTORE_ATTEMPTS: u32 = 5;

    const RESTORE_TIMER_ID: usize = 1;

    /// The thread with the window that owns the clipboard.
    pub struct ClipboardThread {
        requests: mpsc::Sender<Request>,
        window: isize,
        _thread: MessageThread,
    }

    impl ClipboardThread {
        pub fn start() -> Result<Self, String> {
            let (requests, received) = mpsc::channel();
            let (thread, window) = MessageThread::start("lmx-win-clipboard", move || {
                let window = OwnedWindow::for_messages("LeapMuxClipboardClass", Some(procedure))?;
                let handle = window.0;
                OWNER.set(Some(ClipboardOwner {
                    system: NativeClipboard { window: handle },
                    requests: received,
                    offer: None,
                }));
                Ok((InstalledOwner { _window: window }, handle as isize))
            })?;
            Ok(Self {
                requests,
                window,
                _thread: thread,
            })
        }

        pub fn request<T>(
            &self,
            request: impl FnOnce(mpsc::SyncSender<T>) -> Request,
        ) -> Option<T> {
            let (reply, answer) = mpsc::sync_channel(1);
            self.requests.send(request(reply)).ok()?;
            // SAFETY: The window lives as long as the thread, which `self` owns.
            unsafe { PostMessageW(self.window as HWND, WM_APP, 0, 0) };
            answer.recv_timeout(ANSWER_LIMIT).ok()
        }
    }

    thread_local! {
        /// The state of the clipboard thread, for its window procedure.
        static OWNER: RefCell<Option<ClipboardOwner<NativeClipboard>>> =
            const { RefCell::new(None) };
    }

    /// Ends the offer and removes the state before the drop of the window.
    struct InstalledOwner {
        _window: OwnedWindow,
    }

    impl Drop for InstalledOwner {
        fn drop(&mut self) {
            let Some(mut owner) = OWNER.take() else {
                return;
            };
            for _ in 0..LAST_RESTORE_ATTEMPTS {
                if owner.restore() {
                    return;
                }
            }
        }
    }

    unsafe extern "system" fn procedure(
        window: HWND,
        message: u32,
        wparam: WPARAM,
        lparam: LPARAM,
    ) -> LRESULT {
        let act: fn(&mut ClipboardOwner<NativeClipboard>, u32) = match message {
            WM_APP => |owner, _| owner.serve(),
            WM_RENDERFORMAT => ClipboardOwner::render,
            WM_TIMER => |owner, _| {
                owner.restore();
            },
            // SAFETY: The default procedure gets the arguments of this call.
            _ => return unsafe { DefWindowProcW(window, message, wparam, lparam) },
        };
        OWNER.with(|owner| {
            // A clipboard function can send a message to this window. Its caller then already
            // holds the state, and no such message needs an answer.
            if let Ok(mut owner) = owner.try_borrow_mut() {
                if let Some(owner) = owner.as_mut() {
                    act(owner, wparam as u32);
                }
            }
        });
        0
    }

    /// The clipboard of Windows. `window` belongs to the thread that calls the functions.
    struct NativeClipboard {
        window: HWND,
    }

    impl SystemClipboard for NativeClipboard {
        /// The window becomes the owner when it changes the content. Another program can hold
        /// the clipboard open for a moment.
        fn open(&self) -> bool {
            (0..OPEN_ATTEMPTS).any(|attempt| {
                if attempt > 0 {
                    std::thread::sleep(Duration::from_millis(OPEN_RETRY_MS.into()));
                }
                // SAFETY: The window belongs to this thread.
                unsafe { OpenClipboard(self.window) != 0 }
            })
        }

        fn close(&self) {
            // SAFETY: `open` opened the clipboard on this thread.
            unsafe { CloseClipboard() };
        }

        fn is_owner(&self) -> bool {
            // SAFETY: The call takes no arguments.
            unsafe { GetClipboardOwner() == self.window }
        }

        fn formats(&self) -> Option<Vec<u32>> {
            let mut formats = Vec::new();
            let mut format = 0;
            loop {
                // SAFETY: The calls take no pointer. A result of 0 is the end or an error, and
                // only the last error distinguishes the two.
                format = unsafe {
                    SetLastError(ERROR_SUCCESS);
                    EnumClipboardFormats(format)
                };
                if format == 0 {
                    // SAFETY: As above.
                    return (unsafe { GetLastError() } == ERROR_SUCCESS).then_some(formats);
                }
                formats.push(format);
            }
        }

        fn format_id(&self, name: &str) -> u32 {
            // SAFETY: The name ends with a NUL. The call only looks up the format.
            unsafe { RegisterClipboardFormatW(wide(name).as_ptr()) }
        }

        fn format_name(&self, format: u32) -> String {
            let mut name = [0_u16; 128];
            // SAFETY: `name` holds the stated number of writable units.
            let length =
                unsafe { GetClipboardFormatNameW(format, name.as_mut_ptr(), name.len() as i32) };
            String::from_utf16_lossy(&name[..length.max(0) as usize])
        }

        fn data(&self, format: u32) -> Option<Vec<u8>> {
            // SAFETY: The clipboard is open, so its handle stays valid until `close`. The slice
            // ends before the unlock.
            unsafe {
                let handle = GetClipboardData(format);
                let address = if handle.is_null() {
                    std::ptr::null()
                } else {
                    GlobalLock(handle).cast::<u8>().cast_const()
                };
                if address.is_null() {
                    let is_marker = IsClipboardFormatAvailable(format) != 0
                        && [
                            EXCLUDE_FROM_MONITORS_FORMAT,
                            INCLUDE_IN_HISTORY_FORMAT,
                            UPLOAD_TO_CLOUD_FORMAT,
                        ]
                        .contains(&self.format_name(format).as_str());
                    return is_marker.then(Vec::new);
                }
                let data = std::slice::from_raw_parts(address, GlobalSize(handle)).to_vec();
                GlobalUnlock(handle);
                Some(data)
            }
        }

        fn clear(&self) -> bool {
            // SAFETY: The clipboard is open.
            unsafe { EmptyClipboard() != 0 }
        }

        fn put(&self, format: u32, data: &[u8]) -> bool {
            // SAFETY: The new memory holds at least `data.len()` bytes. Windows owns it after
            // `SetClipboardData` returned a handle, and this function frees it otherwise.
            unsafe {
                let memory = GlobalAlloc(GMEM_MOVEABLE, data.len().max(1));
                if memory.is_null() {
                    return false;
                }
                let address = GlobalLock(memory).cast::<u8>();
                if !address.is_null() {
                    std::ptr::copy_nonoverlapping(data.as_ptr(), address, data.len());
                    GlobalUnlock(memory);
                    if !SetClipboardData(format, memory).is_null() {
                        return true;
                    }
                }
                GlobalFree(memory);
                false
            }
        }

        fn announce(&self, format: u32) -> bool {
            // SAFETY: A missing handle announces the format. The call returns that handle, so
            // only the second call tells whether it succeeded.
            unsafe {
                SetClipboardData(format, std::ptr::null_mut());
                IsClipboardFormatAvailable(format) != 0
            }
        }

        fn start_timer(&self, delay_ms: u32) -> bool {
            // SAFETY: The window belongs to this thread. Without a procedure, the timer sends
            // WM_TIMER to the window. The same ID replaces a timer that runs.
            unsafe { SetTimer(self.window, RESTORE_TIMER_ID, delay_ms, None) != 0 }
        }

        fn stop_timer(&self) {
            // SAFETY: The window belongs to this thread.
            unsafe { KillTimer(self.window, RESTORE_TIMER_ID) };
        }
    }
}

#[cfg(test)]
mod tests {
    use std::sync::{Arc, Mutex, MutexGuard};
    use std::time::Instant;

    use super::*;

    #[test]
    fn a_clipboard_text_ends_at_its_nul_whatever_its_length() {
        let bytes = |units: &[u16]| -> Vec<u8> {
            units.iter().copied().flat_map(u16::to_le_bytes).collect()
        };
        assert_eq!(decode_text(&bytes(&[72, 105, 0, 9, 9])), "Hi");
        assert_eq!(decode_text(&bytes(&[72, 105])), "Hi");
        assert_eq!(decode_text(&[]), "");
        assert_eq!(decode_text(&[72, 0, 105]), "H", "half of a unit");
        let long = "é".repeat(3 << 20);
        assert_eq!(decode_text(&encode_text(&long)), long);
        assert_eq!(encode_text("H😀"), bytes(&[72, 0xD83D, 0xDE00, 0]));
    }

    #[test]
    fn each_line_of_a_clipboard_text_ends_as_windows_requires() {
        let text = |text: &str| decode_text(&encode_text(text));
        assert_eq!(text("a\nb\r\nc\rd\n"), "a\r\nb\r\nc\r\nd\r\n");
        assert_eq!(text("\r\n\n"), "\r\n\r\n");
    }

    #[test]
    fn a_paste_saves_each_format_of_the_user_or_leaves_the_clipboard() {
        use FormatRule::{Leave, Refuse, Save};
        // A copied picture has a bitmap, and Windows adds the device-independent one.
        assert_eq!(format_rule(CF_DIB, "", true), Save);
        assert_eq!(format_rule(CF_BITMAP, "", true), Leave);
        assert_eq!(format_rule(CF_PALETTE, "", true), Leave);
        assert_eq!(format_rule(CF_BITMAP, "", false), Refuse);
        for memory in [1, 7, CF_UNICODETEXT, 15, 16, CF_DIBV5] {
            assert_eq!(format_rule(memory, "", false), Save, "{memory}");
        }
        assert_eq!(format_rule(0xC123, "HTML Format", false), Save);
        for name in ["DataObject", "Ole Private Data"] {
            assert_eq!(format_rule(0xC125, name, false), Leave);
        }
        for foreign in [3, 14, 0x80, 0x82, 0x83, 0x8E, 0x200, 0x2FF, 0x300, 0x3FF] {
            assert_eq!(format_rule(foreign, "", true), Refuse, "{foreign:#x}");
        }
    }

    #[test]
    fn a_copied_password_is_private() {
        let clipboard = |formats: &'static [(&str, &[u8])]| {
            holds_private_content(|name| {
                formats
                    .iter()
                    .find(|(format, _)| *format == name)
                    .map(|(_, data)| data.to_vec())
            })
        };
        assert!(!clipboard(&[]));
        assert!(!clipboard(&[("HTML Format", &[0; 4])]));
        let allowed: &[u8] = &[1, 0, 0, 0];
        assert!(!holds_private_content(|name| {
            (name != EXCLUDE_FROM_MONITORS_FORMAT).then(|| allowed.to_vec())
        }));

        // The exclusion marker needs no data.
        for data in [&[] as &[u8], &[0; 4], &[1, 0, 0, 0]] {
            assert!(holds_private_content(|name| {
                (name == EXCLUDE_FROM_MONITORS_FORMAT).then(|| data.to_vec())
            }));
        }
        for format in [INCLUDE_IN_HISTORY_FORMAT, UPLOAD_TO_CLOUD_FORMAT] {
            for data in [&[] as &[u8], &[0; 4], &[1]] {
                assert!(
                    holds_private_content(|name| (name == format).then(|| data.to_vec())),
                    "{format} {data:?}"
                );
            }
        }
    }

    /// A clipboard without Windows.
    #[derive(Default)]
    struct FakeState {
        /// Each format with its data, or with `None` after `announce`.
        formats: Vec<(u32, Option<Vec<u8>>)>,
        is_owner: bool,
        is_open: bool,
        /// Another program holds the clipboard open.
        is_busy: bool,
        opens: usize,
        refuses_timer: bool,
        timer_ms: Option<u32>,
        /// The formats whose data the companion read.
        reads: Vec<u32>,
    }

    #[derive(Clone, Default)]
    struct FakeClipboard(Arc<Mutex<FakeState>>);

    impl FakeClipboard {
        fn state(&self) -> MutexGuard<'_, FakeState> {
            self.0.lock().unwrap()
        }

        /// The user copies something in an application.
        fn copy(&self, formats: &[(u32, &[u8])]) {
            let mut state = self.state();
            assert!(!state.is_open);
            state.is_owner = false;
            state.formats = formats
                .iter()
                .map(|(format, data)| (*format, Some(data.to_vec())))
                .collect();
        }

        fn content(&self) -> Vec<(u32, Option<Vec<u8>>)> {
            self.state().formats.clone()
        }
    }

    const NAMES: [&str; 4] = [
        EXCLUDE_FROM_MONITORS_FORMAT,
        INCLUDE_IN_HISTORY_FORMAT,
        UPLOAD_TO_CLOUD_FORMAT,
        "HTML Format",
    ];
    const FIRST_REGISTERED: u32 = 0xC000;
    const HTML: u32 = FIRST_REGISTERED + 3;

    impl SystemClipboard for FakeClipboard {
        fn open(&self) -> bool {
            let mut state = self.state();
            assert!(!state.is_open, "the clipboard is open already");
            state.is_open = !state.is_busy;
            state.opens += 1;
            state.is_open
        }

        fn close(&self) {
            assert!(std::mem::take(&mut self.state().is_open));
        }

        fn is_owner(&self) -> bool {
            self.state().is_owner
        }

        fn formats(&self) -> Option<Vec<u32>> {
            let state = self.state();
            assert!(state.is_open);
            Some(state.formats.iter().map(|(format, _)| *format).collect())
        }

        fn format_id(&self, name: &str) -> u32 {
            let index = NAMES.iter().position(|known| *known == name).unwrap();
            FIRST_REGISTERED + index as u32
        }

        fn format_name(&self, format: u32) -> String {
            let index = format.checked_sub(FIRST_REGISTERED);
            index.map_or_else(String::new, |index| NAMES[index as usize].into())
        }

        fn data(&self, format: u32) -> Option<Vec<u8>> {
            let mut state = self.state();
            assert!(state.is_open);
            let found = state.formats.iter().find(|(known, _)| *known == format);
            let data = found?
                .1
                .clone()
                .expect("the companion never reads its own text");
            state.reads.push(format);
            Some(data)
        }

        fn clear(&self) -> bool {
            let mut state = self.state();
            assert!(state.is_open);
            state.formats.clear();
            state.is_owner = true;
            true
        }

        fn put(&self, format: u32, data: &[u8]) -> bool {
            let mut state = self.state();
            state.formats.retain(|(known, _)| *known != format);
            state.formats.push((format, Some(data.to_vec())));
            true
        }

        fn announce(&self, format: u32) -> bool {
            let mut state = self.state();
            assert!(state.is_open);
            state.formats.push((format, None));
            true
        }

        fn start_timer(&self, delay_ms: u32) -> bool {
            let mut state = self.state();
            state.timer_ms = (!state.refuses_timer).then_some(delay_ms);
            state.timer_ms.is_some()
        }

        fn stop_timer(&self) {
            self.state().timer_ms = None;
        }
    }

    type FakeOwner = ClipboardOwner<FakeClipboard>;

    fn owner() -> (FakeOwner, FakeClipboard, mpsc::Sender<Request>) {
        let system = FakeClipboard::default();
        let (requests, received) = mpsc::channel();
        let owner = ClipboardOwner {
            system: system.clone(),
            requests: received,
            offer: None,
        };
        (owner, system, requests)
    }

    /// An application pastes. Windows asks the owner for a text that was only announced.
    fn paste_in_application(owner: &mut FakeOwner) -> Option<String> {
        let text = |owner: &FakeOwner| {
            let formats = owner.system.content();
            let text = formats
                .into_iter()
                .find(|(format, _)| *format == CF_UNICODETEXT);
            text.map(|(_, data)| data)
        };
        if text(owner)?.is_none() {
            owner.render(CF_UNICODETEXT);
        }
        Some(decode_text(&text(owner)??))
    }

    #[test]
    fn each_part_of_a_long_text_stays_until_the_application_read_it() {
        let (owner, system, _requests) = owner();
        system.copy(&[(CF_UNICODETEXT, &encode_text("of the user"))]);
        let owner = Arc::new(Mutex::new(owner));
        let pasted = Arc::new(Mutex::new(Vec::new()));
        let parts = ["a".repeat(300), "b".repeat(300), "c".repeat(300)];
        let mut applications = Vec::new();
        for part in &parts {
            let was_read = owner.lock().unwrap().offer(part.clone()).unwrap();
            let press = || {
                let (owner, pasted) = (Arc::clone(&owner), Arc::clone(&pasted));
                // The application handles the shortcut later than the companion sends it.
                applications.push(std::thread::spawn(move || {
                    std::thread::sleep(Duration::from_millis(30));
                    let text = paste_in_application(&mut owner.lock().unwrap());
                    pasted.lock().unwrap().extend(text);
                }));
                true
            };
            assert!(finish_paste(&was_read, press));
        }
        for application in applications {
            application.join().unwrap();
        }
        assert_eq!(*pasted.lock().unwrap(), parts);
    }

    #[test]
    fn a_paste_that_nobody_reads_ends_and_reports_the_result_of_the_shortcut() {
        let (sender, was_read) = mpsc::sync_channel(1);
        let start = Instant::now();
        assert!(finish_paste(&was_read, || true));
        assert!(start.elapsed() >= PASTE_READ_LIMIT);

        // Without the shortcut, no application reads the text.
        let start = Instant::now();
        assert!(!finish_paste(&was_read, || false));
        assert!(start.elapsed() < PASTE_READ_LIMIT);
        drop(sender);
    }

    #[test]
    fn a_text_that_nobody_read_yet_is_never_replaced() {
        let (mut owner, system, _requests) = owner();
        owner.offer("first".into()).unwrap();
        let opens = system.state().opens;
        // The caller types this part. The application pastes the first one before that.
        assert!(owner.offer("second".into()).is_none());
        assert_eq!(system.state().opens, opens, "the application can open it");
        assert_eq!(paste_in_application(&mut owner).unwrap(), "first");
        owner.offer("third".into()).unwrap();
        assert_eq!(paste_in_application(&mut owner).unwrap(), "third");

        // The user copies something else, so the old text cannot be read any more.
        owner.offer("fourth".into()).unwrap();
        system.copy(&[(CF_UNICODETEXT, &encode_text("of the user"))]);
        assert!(owner.offer("fifth".into()).is_some());
    }

    #[test]
    fn the_clipboard_of_the_user_returns_after_the_last_paste() {
        let (mut owner, system, _requests) = owner();
        let text = encode_text("of the user");
        let copied: [(u32, &[u8]); 2] = [(CF_UNICODETEXT, &text), (HTML, b"<b>of the user</b>")];
        system.copy(&copied);
        let original = system.content();
        for part in ["first", "second"] {
            owner.offer(part.into()).unwrap();
            assert_eq!(system.state().timer_ms, Some(READ_LIMIT_MS));
            // The clipboard history must not show the text.
            assert_eq!(system.content()[0].0, FIRST_REGISTERED);
            assert_eq!(paste_in_application(&mut owner).unwrap(), part);
            assert_eq!(system.state().timer_ms, Some(AFTER_READ_MS));
            assert_eq!(owner.read().text, "of the user");
        }
        system.state().is_busy = true;
        assert!(!owner.restore());
        assert_eq!(system.state().timer_ms, Some(OPEN_RETRY_MS));
        system.state().is_busy = false;
        assert!(owner.restore());
        assert_eq!(system.content(), original);
        assert_eq!(system.state().timer_ms, None);
    }

    #[test]
    fn what_the_user_or_the_agent_copies_during_a_paste_stays() {
        let (mut owner, system, _requests) = owner();
        owner.offer("pasted".into()).unwrap();
        system.copy(&[(CF_UNICODETEXT, &encode_text("new"))]);
        let copied = system.content();
        assert!(owner.restore());
        assert_eq!(system.content(), copied);

        owner.offer("pasted".into()).unwrap();
        assert!(owner.write("written"));
        assert!(owner.restore());
        assert_eq!(owner.read().text, "written");
    }

    #[test]
    fn a_clipboard_that_cannot_come_back_stays_as_it_is() {
        const METAFILE: u32 = 3;
        let (mut owner, system, _requests) = owner();
        system.copy(&[(CF_UNICODETEXT, &encode_text("cell")), (METAFILE, &[1])]);
        let original = system.content();
        assert!(owner.offer("pasted".into()).is_none());
        assert_eq!(system.content(), original);

        // Without the timer, nothing would restore the clipboard.
        system.copy(&[(CF_UNICODETEXT, &encode_text("of the user"))]);
        let original = system.content();
        system.state().refuses_timer = true;
        assert!(owner.offer("pasted".into()).is_none());
        assert_eq!(system.content(), original);

        system.state().is_busy = true;
        assert!(owner.offer("pasted".into()).is_none());
    }

    #[test]
    fn a_paste_never_reads_a_copied_password() {
        for marker in &NAMES[..3] {
            let (mut owner, system, _requests) = owner();
            let marker = system.format_id(marker);
            system.copy(&[(CF_UNICODETEXT, &encode_text("hunter2")), (marker, &[0; 4])]);
            let original = system.content();
            assert!(owner.offer("pasted".into()).is_none());
            assert_eq!(system.content(), original);
            assert!(!system.state().reads.contains(&CF_UNICODETEXT));
            assert!(owner.read().is_confidential);
        }
    }

    #[test]
    fn a_late_offer_without_a_receiver_restores_the_clipboard() {
        let (mut owner, system, requests) = owner();
        system.copy(&[(CF_UNICODETEXT, &encode_text("of the user"))]);
        let original = system.content();
        let (reply, answer) = mpsc::sync_channel(1);
        requests.send(Request::Offer("late".into(), reply)).unwrap();
        drop(answer);
        owner.serve();
        assert_eq!(system.content(), original);
    }
}
