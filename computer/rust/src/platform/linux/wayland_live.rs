//! Live Linux Wayland desktop capture & input via combined `xdg-desktop-portal`
//! `RemoteDesktop` + `ScreenCast` (`persist_mode = 2`), persistent D-Bus session,
//! `Request::Response` awaiting with cancellation/timeout, `Session::Closed` monitoring,
//! `ScreenCast.OpenPipeWireRemote` fd, `RemoteDesktop.ConnectToEIS` fd, and runtime
//! `dlopen` bindings to `libpipewire-0.3.so.0`, `libopus.so.0`, and `libei.so.1`.
//!
//! Security invariants:
//! - NEVER treat a portal `Request` path as a `Session` handle; extract `session_handle`
//!   exclusively from `CreateSession`'s `org.freedesktop.portal.Request::Response`.
//! - NEVER capture or inject without an explicit `response == 0` portal grant and valid
//!   authorized PipeWire stream node ID + file descriptors.
//! - Portal `restore_token` values are single-use: persist the rotated replacement token
//!   from `Start`'s `Response` immediately via `BackendEvent::PersistWaylandRestoreToken`,
//!   and clear (`""`) + retry interactively once if a stored token is rejected.

#[cfg(target_os = "linux")]
use std::collections::HashMap;
use std::collections::VecDeque;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
#[cfg(target_os = "linux")]
use std::sync::Arc;
use std::sync::Mutex;
use std::time::Duration;
#[cfg(target_os = "linux")]
use std::time::Instant;

use crate::backend::BackendEvent;
use crate::held_inputs::{HeldInput, HeldInputs};
use crate::platform::action::Button;
use crate::proto::leapmux::v1::{AudioCodec, ComputerDisplay, MediaAudioPacket, MediaCursorUpdate};
use crate::session::{CapturePermit, InputPermit, SoundPermit};

#[cfg(target_os = "linux")]
use super::keys::evdev_button;
#[cfg(target_os = "linux")]
use super::pipewire_video::{self, SpaBuffer, VideoFormat};

#[cfg(target_os = "linux")]
type StreamUpdateParams =
    unsafe extern "C" fn(*mut std::ffi::c_void, *const *const std::ffi::c_void, u32) -> libc::c_int;

/// `xdg-desktop-portal` `persist_mode` value for persistent revocable restore tokens.
pub const PORTAL_PERSIST_MODE_REVOCABLE: u32 = 2;

/// Default timeout awaiting a non-interactive/interactive `org.freedesktop.portal.Request::Response`.
pub const DEFAULT_PORTAL_RESPONSE_TIMEOUT: Duration = Duration::from_secs(60);

static PORTAL_TOKEN_SEQ: AtomicU64 = AtomicU64::new(1);

/// Builds the deterministic Freedesktop Portal `Request` object path from the D-Bus unique
/// connection name and a fresh `handle_token` BEFORE invoking the portal method (preventing
/// signal races).
#[must_use]
pub fn portal_request_object_path(unique_name: &str, handle_token: &str) -> String {
    let sender = unique_name.trim_start_matches(':').replace('.', "_");
    format!("/org/freedesktop/portal/desktop/request/{sender}/{handle_token}")
}

/// Generates a fresh unique portal `handle_token` or `session_handle_token`.
#[must_use]
pub fn next_portal_token(prefix: &str) -> String {
    let seq = PORTAL_TOKEN_SEQ.fetch_add(1, Ordering::Relaxed);
    format!("lmx_{prefix}_{}_{seq}", std::process::id())
}

/// Maps a logical key name to a Linux `evdev` scancode (`linux/input-event-codes.h`).
#[must_use]
pub fn key_name_to_evdev_code(key: &str) -> Option<u32> {
    let code = match key.to_ascii_lowercase().as_str() {
        "esc" | "escape" => 1,
        "1" => 2,
        "2" => 3,
        "3" => 4,
        "4" => 5,
        "5" => 6,
        "6" => 7,
        "7" => 8,
        "8" => 9,
        "9" => 10,
        "0" => 11,
        "-" | "minus" => 12,
        "=" | "equal" => 13,
        "backspace" => 14,
        "tab" => 15,
        "q" => 16,
        "w" => 17,
        "e" => 18,
        "r" => 19,
        "t" => 20,
        "y" => 21,
        "u" => 22,
        "i" => 23,
        "o" => 24,
        "p" => 25,
        "enter" | "return" => 28,
        "control" | "ctrl" | "leftctrl" => 29,
        "a" => 30,
        "s" => 31,
        "d" => 32,
        "f" => 33,
        "g" => 34,
        "h" => 35,
        "j" => 36,
        "k" => 37,
        "l" => 38,
        "shift" | "leftshift" => 42,
        "z" => 44,
        "x" => 45,
        "c" => 46,
        "v" => 47,
        "b" => 48,
        "n" => 49,
        "m" => 50,
        "," | "comma" => 51,
        "." | "period" => 52,
        "/" | "slash" => 53,
        "alt" | "option" | "leftalt" => 56,
        " " | "space" => 57,
        "up" | "arrowup" => 103,
        "left" | "arrowleft" => 105,
        "right" | "arrowright" => 106,
        "down" | "arrowdown" => 108,
        "delete" => 111,
        "meta" | "super" | "command" => 125,
        _ => return None,
    };
    Some(code)
}

/// Stream descriptor parsed from `RemoteDesktop.Start` `Response` `results["streams"]`.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct PortalStreamGrant {
    pub pipewire_node_id: u32,
    pub origin_x: i32,
    pub origin_y: i32,
    pub width: i32,
    pub height: i32,
}

impl PortalStreamGrant {
    #[must_use]
    pub fn to_computer_display(&self, index: usize) -> ComputerDisplay {
        ComputerDisplay {
            display_id: format!("pw-{}", self.pipewire_node_id),
            name: format!("Wayland Portal Display {}", index + 1),
            origin_x: self.origin_x,
            origin_y: self.origin_y,
            logical_width: f64::from(self.width.max(1)),
            logical_height: f64::from(self.height.max(1)),
            physical_width: self.width.max(1),
            physical_height: self.height.max(1),
            scale_factor: 1.0,
            primary: index == 0,
            ..Default::default()
        }
    }
}

/// Parsed outcome of a `RemoteDesktop.Start` `Request::Response` signal.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum PortalStartOutcome {
    /// Portal granted consent (`response == 0`) with at least one authorized PipeWire stream.
    Granted {
        streams: Vec<PortalStreamGrant>,
        rotated_restore_token: Option<String>,
        devices_bitmask: u32,
    },
    /// Portal cancelled by user (`response == 1`).
    UserCancelled,
    /// Portal rejected the request or stored token (`response == 2`).
    Rejected { response_code: u32 },
}

/// Validates and interprets raw `RemoteDesktop.Start` `Response(response_code, ...)` fields.
/// Never fabricates a `pipewire_node_id` when `streams` is empty or `response_code != 0`.
///
/// # Errors
/// Returns an error if `response_code == 0` yet `streams` is empty.
pub fn evaluate_start_response(
    response_code: u32,
    streams: Vec<PortalStreamGrant>,
    rotated_restore_token: Option<String>,
    devices_bitmask: u32,
) -> Result<PortalStartOutcome, String> {
    match response_code {
        0 => {
            if streams.is_empty() {
                return Err(
                    "xdg-desktop-portal Start succeeded but granted zero ScreenCast streams".into(),
                );
            }
            let cleaned_token = rotated_restore_token.filter(|t| !t.is_empty());
            Ok(PortalStartOutcome::Granted {
                streams,
                rotated_restore_token: cleaned_token,
                devices_bitmask,
            })
        }
        1 => Ok(PortalStartOutcome::UserCancelled),
        other => Ok(PortalStartOutcome::Rejected {
            response_code: other,
        }),
    }
}

/// One authorized video frame received from the portal-granted PipeWire stream.
#[derive(Clone, Debug)]
pub struct CapturedPipeWireFrame {
    pub rgba: Vec<u8>,
    pub width: u32,
    pub height: u32,
    pub captured_unix_us: i64,
}

/// Shared mailbox between the PipeWire thread loop and the companion poll loop.
/// Stores only the newest raw frame (strictly pre-encoder) and an audio queue of at most 64
/// packets, so that nobody drops an encoded P-frame downstream.
pub struct PipeWireSharedBuffers {
    pub latest_video: Mutex<Option<CapturedPipeWireFrame>>,
    #[cfg(target_os = "linux")]
    cursor_updates: Mutex<CursorUpdates>,
    pub audio_queue: Mutex<VecDeque<MediaAudioPacket>>,
    pub audio_enabled: AtomicBool,
    pub audio_seq: AtomicU64,
}

#[cfg(target_os = "linux")]
#[derive(Default)]
struct CursorUpdates {
    latest: Option<MediaCursorUpdate>,
    pending: bool,
}

impl Default for PipeWireSharedBuffers {
    fn default() -> Self {
        Self {
            latest_video: Mutex::new(None),
            #[cfg(target_os = "linux")]
            cursor_updates: Mutex::default(),
            audio_queue: Mutex::new(VecDeque::with_capacity(64)),
            audio_enabled: AtomicBool::new(false),
            audio_seq: AtomicU64::new(0),
        }
    }
}

impl PipeWireSharedBuffers {
    /// Replaces the latest raw pre-encoder RGBA frame (drops superseded raw frames strictly BEFORE encoding).
    pub fn store_video_frame(&self, frame: CapturedPipeWireFrame) {
        if let Ok(mut guard) = self.latest_video.lock() {
            *guard = Some(frame);
        }
    }

    /// Takes the latest authorized raw RGBA frame if one arrived since the previous poll.
    #[must_use]
    pub fn take_video_frame(&self) -> Option<CapturedPipeWireFrame> {
        self.latest_video.lock().ok().and_then(|mut g| g.take())
    }

    #[cfg(target_os = "linux")]
    fn store_cursor_update(&self, mut cursor: MediaCursorUpdate) {
        if let Ok(mut mailbox) = self.cursor_updates.lock() {
            if let Some(previous) = &mailbox.latest {
                if cursor.visible
                    && cursor.rgba.is_empty()
                    && cursor.cursor_id == previous.cursor_id
                {
                    cursor.rgba.clone_from(&previous.rgba);
                    cursor.width = previous.width;
                    cursor.height = previous.height;
                    cursor.hotspot_x = previous.hotspot_x;
                    cursor.hotspot_y = previous.hotspot_y;
                }
            }
            mailbox.latest = Some(cursor);
            mailbox.pending = true;
        }
    }

    #[cfg(target_os = "linux")]
    fn take_cursor_update(&self) -> Option<MediaCursorUpdate> {
        let mut mailbox = self.cursor_updates.lock().ok()?;
        if !std::mem::take(&mut mailbox.pending) {
            return None;
        }
        mailbox.latest.clone()
    }

    /// Enqueues an encoded Opus audio frame if `audio_enabled` is true.
    pub fn push_audio_frame(&self, mut frame: MediaAudioPacket) {
        if !self.audio_enabled.load(Ordering::Relaxed) {
            return;
        }
        frame.seq = self.audio_seq.fetch_add(1, Ordering::Relaxed) + 1;
        if let Ok(mut guard) = self.audio_queue.lock() {
            while guard.len() >= 64 {
                guard.pop_front();
            }
            guard.push_back(frame);
        }
    }

    /// Drains all queued Opus audio frames.
    #[must_use]
    pub fn drain_audio_frames(&self) -> Vec<MediaAudioPacket> {
        self.audio_queue
            .lock()
            .map_or_else(|_| Vec::new(), |mut g| g.drain(..).collect())
    }
}

/// Runtime-loaded `libopus.so.0` 48 kHz stereo encoder used by the PipeWire audio stream.
#[cfg(target_os = "linux")]
pub struct DynamicOpusEncoder {
    lib: libloading::Library,
    state: *mut std::ffi::c_void,
}

#[cfg(target_os = "linux")]
impl DynamicOpusEncoder {
    /// Opens `libopus.so.0` and creates a 48 kHz stereo audio encoder (`OPUS_APPLICATION_AUDIO = 2049`).
    ///
    /// # Errors
    /// Returns an error if `libopus.so.0` cannot be loaded or encoder creation fails.
    pub fn open(sample_rate: i32, channels: i32) -> Result<Self, String> {
        const OPUS_APPLICATION_AUDIO: libc::c_int = 2049;
        // SAFETY: Standard system library `libopus.so.0`.
        let lib = unsafe { libloading::Library::new("libopus.so.0") }
            .map_err(|e| format!("failed to dlopen libopus.so.0: {e}"))?;
        let mut err: libc::c_int = 0;
        // SAFETY: Standard `opus_encoder_create` C ABI call.
        let state = unsafe {
            let create: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    libc::c_int,
                    libc::c_int,
                    libc::c_int,
                    *mut libc::c_int,
                ) -> *mut std::ffi::c_void,
            > = lib
                .get(b"opus_encoder_create\0")
                .map_err(|e| format!("missing opus_encoder_create: {e}"))?;
            create(sample_rate, channels, OPUS_APPLICATION_AUDIO, &raw mut err)
        };
        if state.is_null() || err != 0 {
            return Err(format!("opus_encoder_create failed with code {err}"));
        }
        Ok(Self { lib, state })
    }

    /// Encodes interleaved float32 PCM (`frame_size` samples per channel, e.g. 960 for 20 ms at 48 kHz)
    /// into one Opus packet.
    ///
    /// # Errors
    /// Returns an error if `opus_encode_float` fails.
    pub fn encode_float(&mut self, pcm: &[f32], frame_size: i32) -> Result<Vec<u8>, String> {
        let mut out = vec![0_u8; 4000];
        // SAFETY: `self.state`, `pcm`, and `out` are valid for the call duration.
        let n = unsafe {
            let enc: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                    *const f32,
                    libc::c_int,
                    *mut u8,
                    libc::c_int,
                ) -> libc::c_int,
            > = self
                .lib
                .get(b"opus_encode_float\0")
                .map_err(|e| format!("missing opus_encode_float: {e}"))?;
            enc(
                self.state,
                pcm.as_ptr(),
                frame_size,
                out.as_mut_ptr(),
                out.len() as libc::c_int,
            )
        };
        if n < 0 {
            return Err(format!("opus_encode_float failed with code {n}"));
        }
        out.truncate(n as usize);
        Ok(out)
    }
}

#[cfg(target_os = "linux")]
impl Drop for DynamicOpusEncoder {
    fn drop(&mut self) {
        if !self.state.is_null() {
            // SAFETY: Destroys the Opus encoder state once.
            unsafe {
                if let Ok(destroy) = self
                    .lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void)>(b"opus_encoder_destroy\0")
                {
                    destroy(self.state);
                }
            }
            self.state = std::ptr::null_mut();
        }
    }
}

/// Runtime-loaded `libpipewire-0.3.so.0` receiver bound strictly to the portal-granted
/// `OpenPipeWireRemote` file descriptor and authorized `pipewire_node_id`.
#[cfg(target_os = "linux")]
pub struct NativePipeWireReceiver {
    lib: libloading::Library,
    thread_loop: *mut std::ffi::c_void,
    context: *mut std::ffi::c_void,
    core: *mut std::ffi::c_void,
    video_stream: *mut std::ffi::c_void,
    audio_stream: *mut std::ffi::c_void,
    pub buffers: Arc<PipeWireSharedBuffers>,
    _callback_state: Box<PipeWireCallbackState>,
}

#[cfg(target_os = "linux")]
struct PipeWireCallbackState {
    buffers: Arc<PipeWireSharedBuffers>,
    video_format: Option<VideoFormat>,
    update_params: StreamUpdateParams,
    dequeue_fn: unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut PwBuffer,
    queue_fn: unsafe extern "C" fn(*mut std::ffi::c_void, *mut PwBuffer) -> libc::c_int,
    video_stream: *mut std::ffi::c_void,
    audio_stream: *mut std::ffi::c_void,
    /// Matches `sizeof(struct spa_hook) == 48` verified against `/usr/include/spa-0.2/spa/utils/hook.h`.
    video_hook: [u64; 6],
    /// Matches `sizeof(struct spa_hook) == 48` verified against `/usr/include/spa-0.2/spa/utils/hook.h`.
    audio_hook: [u64; 6],
    opus: Option<DynamicOpusEncoder>,
}

#[cfg(target_os = "linux")]
static PW_VIDEO_EVENTS: PwStreamEvents = PwStreamEvents {
    version: 2,
    destroy: None,
    state_changed: None,
    control_info: None,
    io_changed: None,
    param_changed: Some(pw_video_format_changed),
    add_buffer: None,
    remove_buffer: None,
    process: Some(pw_video_on_process),
    drained: None,
    command: None,
    trigger_done: None,
};

#[cfg(target_os = "linux")]
static PW_AUDIO_EVENTS: PwStreamEvents = PwStreamEvents {
    version: 2,
    destroy: None,
    state_changed: None,
    control_info: None,
    io_changed: None,
    param_changed: None,
    add_buffer: None,
    remove_buffer: None,
    process: Some(pw_audio_on_process),
    drained: None,
    command: None,
    trigger_done: None,
};

#[cfg(target_os = "linux")]
#[repr(C)]
struct PwBuffer {
    buffer: *mut SpaBuffer,
    user_data: *mut std::ffi::c_void,
    size: u64,
    requested: u64,
    time: u64,
}

#[cfg(target_os = "linux")]
#[repr(C)]
struct PwStreamEvents {
    version: u32,
    destroy: Option<unsafe extern "C" fn(*mut std::ffi::c_void)>,
    state_changed: Option<
        unsafe extern "C" fn(*mut std::ffi::c_void, libc::c_int, libc::c_int, *const libc::c_char),
    >,
    control_info: Option<unsafe extern "C" fn(*mut std::ffi::c_void, u32, *const std::ffi::c_void)>,
    io_changed:
        Option<unsafe extern "C" fn(*mut std::ffi::c_void, u32, *mut std::ffi::c_void, u32)>,
    param_changed:
        Option<unsafe extern "C" fn(*mut std::ffi::c_void, u32, *const std::ffi::c_void)>,
    add_buffer: Option<unsafe extern "C" fn(*mut std::ffi::c_void, *mut PwBuffer)>,
    remove_buffer: Option<unsafe extern "C" fn(*mut std::ffi::c_void, *mut PwBuffer)>,
    process: Option<unsafe extern "C" fn(*mut std::ffi::c_void)>,
    drained: Option<unsafe extern "C" fn(*mut std::ffi::c_void)>,
    command: Option<unsafe extern "C" fn(*mut std::ffi::c_void, *const std::ffi::c_void)>,
    trigger_done: Option<unsafe extern "C" fn(*mut std::ffi::c_void)>,
}

#[cfg(target_os = "linux")]
unsafe extern "C" fn pw_video_format_changed(
    userdata: *mut std::ffi::c_void,
    id: u32,
    param: *const std::ffi::c_void,
) {
    if userdata.is_null() || id != pipewire_video::PARAM_FORMAT {
        return;
    }
    // SAFETY: PipeWire serializes callbacks on the thread loop and keeps the
    // state and format POD live for this callback.
    let state = unsafe { &mut *userdata.cast::<PipeWireCallbackState>() };
    // SAFETY: This is the format POD from the current PipeWire callback.
    state.video_format = unsafe { pipewire_video::format_pod(param) };
    let Some(format) = state.video_format else {
        return;
    };
    let parameters = format.buffer_parameters();
    let pointers = parameters.each_ref().map(|param| param.as_ptr().cast());
    // SAFETY: The stream and both parameter objects remain live through update_params.
    if unsafe {
        (state.update_params)(state.video_stream, pointers.as_ptr(), pointers.len() as u32)
    } < 0
    {
        state.video_format = None;
    }
}

#[cfg(target_os = "linux")]
unsafe extern "C" fn pw_video_on_process(userdata: *mut std::ffi::c_void) {
    if userdata.is_null() {
        return;
    }
    // SAFETY: `userdata` points to the pinned `PipeWireCallbackState` outliving `pw_thread_loop_stop`.
    let state = unsafe { &*(userdata.cast::<PipeWireCallbackState>()) };
    if state.video_stream.is_null() {
        return;
    }
    // SAFETY: Called on the PipeWire thread loop with a live stream.
    let buf = unsafe { (state.dequeue_fn)(state.video_stream) };
    if buf.is_null() {
        return;
    }
    // SAFETY: SPA owns the video plane and cursor metadata until the buffer is requeued.
    unsafe {
        if let Some(spa_buffer) = (*buf).buffer.as_ref() {
            if let Some(cursor) = spa_buffer.cursor_update() {
                state.buffers.store_cursor_update(cursor);
            }
            if let Some(format) = state.video_format {
                if let Some(rgba) = spa_buffer.copy_video(format) {
                    let captured_unix_us = crate::backend::unix_time_us();
                    state.buffers.store_video_frame(CapturedPipeWireFrame {
                        rgba,
                        width: format.width,
                        height: format.height,
                        captured_unix_us,
                    });
                }
            }
        }
        let _ = (state.queue_fn)(state.video_stream, buf);
    }
}

#[cfg(target_os = "linux")]
unsafe extern "C" fn pw_audio_on_process(userdata: *mut std::ffi::c_void) {
    if userdata.is_null() {
        return;
    }
    // SAFETY: `userdata` points to the pinned `PipeWireCallbackState` outliving `pw_thread_loop_stop`.
    let state = unsafe { &mut *(userdata.cast::<PipeWireCallbackState>()) };
    if state.audio_stream.is_null() {
        return;
    }
    // SAFETY: Called on the PipeWire thread loop with a live audio stream.
    let buf = unsafe { (state.dequeue_fn)(state.audio_stream) };
    if buf.is_null() {
        return;
    }
    // SAFETY: Inspects SPA float32 audio buffer when present.
    unsafe {
        if state.buffers.audio_enabled.load(Ordering::Relaxed) {
            if let Some(spabuf) = (*buf).buffer.as_ref() {
                if spabuf.n_datas > 0 && !spabuf.datas.is_null() {
                    let d0 = &*spabuf.datas;
                    if !d0.data.is_null() && !d0.chunk.is_null() {
                        let chunk = &*d0.chunk;
                        let bytes_len = chunk.size as usize;
                        let offset = chunk.offset as usize;
                        // Expect 48 kHz stereo float32 (960 samples * 2 channels * 4 bytes = 7680 bytes per 20 ms).
                        if bytes_len >= 7680 && offset + 7680 <= d0.maxsize as usize {
                            let raw = std::slice::from_raw_parts(d0.data.add(offset), 7680);
                            let mut pcm = Vec::with_capacity(1920);
                            for c in raw.as_chunks::<4>().0 {
                                pcm.push(f32::from_le_bytes(*c));
                            }
                            if let Some(ref mut opus) = state.opus {
                                if let Ok(encoded) = opus.encode_float(&pcm, 960) {
                                    let now_us = crate::backend::unix_time_us();
                                    state.buffers.push_audio_frame(MediaAudioPacket {
                                        seq: 0,
                                        pts_us: now_us,
                                        codec: AudioCodec::Opus as i32,
                                        sample_rate: 48_000,
                                        channels: 2,
                                        duration_us: 20_000,
                                        data: encoded,
                                        session_generation: 0,
                                    });
                                }
                            }
                        }
                    }
                }
            }
        }
        let _ = (state.queue_fn)(state.audio_stream, buf);
    }
}

#[cfg(target_os = "linux")]
impl NativePipeWireReceiver {
    /// Connects to PipeWire strictly through the portal-authorized `pipewire_fd` and binds to
    /// the granted `stream_grant.pipewire_node_id` (+ optional audio monitor stream).
    ///
    /// # Errors
    /// Returns an error if `libpipewire-0.3.so.0` cannot be loaded or connection fails.
    pub fn connect(
        pipewire_fd: std::os::fd::RawFd,
        stream_grant: &PortalStreamGrant,
        buffers: Arc<PipeWireSharedBuffers>,
    ) -> Result<Self, String> {
        use std::ffi::CString;
        const PW_DIRECTION_INPUT: libc::c_int = 0;
        const PW_STREAM_FLAG_AUTOCONNECT: u32 = 1 << 0;
        const PW_STREAM_FLAG_MAP_BUFFERS: u32 = 1 << 2;

        // SAFETY: Runtime `dlopen` of standard system `libpipewire-0.3.so.0`.
        let lib = unsafe { libloading::Library::new("libpipewire-0.3.so.0") }
            .map_err(|e| format!("failed to dlopen libpipewire-0.3.so.0: {e}"))?;

        // SAFETY: Duplicate the portal-authorized fd so `pw_context_connect_fd` takes ownership cleanly.
        let dup_fd = unsafe { libc::dup(pipewire_fd) };
        if dup_fd < 0 {
            return Err("dup(pipewire_fd) failed".into());
        }

        // SAFETY: Standard PipeWire C ABI initialization and stream setup.
        unsafe {
            let pw_init: libloading::Symbol<
                '_,
                unsafe extern "C" fn(*mut libc::c_int, *mut *mut *mut libc::c_char),
            > = lib
                .get(b"pw_init\0")
                .map_err(|e| format!("missing pw_init: {e}"))?;
            let loop_new: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    *const libc::c_char,
                    *const std::ffi::c_void,
                ) -> *mut std::ffi::c_void,
            > = lib
                .get(b"pw_thread_loop_new\0")
                .map_err(|e| format!("missing pw_thread_loop_new: {e}"))?;
            let loop_get: libloading::Symbol<
                '_,
                unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut std::ffi::c_void,
            > = lib
                .get(b"pw_thread_loop_get_loop\0")
                .map_err(|e| format!("missing pw_thread_loop_get_loop: {e}"))?;
            let loop_start: libloading::Symbol<
                '_,
                unsafe extern "C" fn(*mut std::ffi::c_void) -> libc::c_int,
            > = lib
                .get(b"pw_thread_loop_start\0")
                .map_err(|e| format!("missing pw_thread_loop_start: {e}"))?;
            let loop_lock: libloading::Symbol<'_, unsafe extern "C" fn(*mut std::ffi::c_void)> =
                lib.get(b"pw_thread_loop_lock\0")
                    .map_err(|e| format!("missing pw_thread_loop_lock: {e}"))?;
            let loop_unlock: libloading::Symbol<'_, unsafe extern "C" fn(*mut std::ffi::c_void)> =
                lib.get(b"pw_thread_loop_unlock\0")
                    .map_err(|e| format!("missing pw_thread_loop_unlock: {e}"))?;
            let ctx_new: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                    *mut std::ffi::c_void,
                    usize,
                ) -> *mut std::ffi::c_void,
            > = lib
                .get(b"pw_context_new\0")
                .map_err(|e| format!("missing pw_context_new: {e}"))?;
            let ctx_connect_fd: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                    libc::c_int,
                    *mut std::ffi::c_void,
                    usize,
                ) -> *mut std::ffi::c_void,
            > = lib
                .get(b"pw_context_connect_fd\0")
                .map_err(|e| format!("missing pw_context_connect_fd: {e}"))?;
            let stream_new: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                    *const libc::c_char,
                    *mut std::ffi::c_void,
                ) -> *mut std::ffi::c_void,
            > = lib
                .get(b"pw_stream_new\0")
                .map_err(|e| format!("missing pw_stream_new: {e}"))?;
            let stream_add_listener: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                    *mut [u64; 6],
                    *const PwStreamEvents,
                    *mut std::ffi::c_void,
                ),
            > = lib
                .get(b"pw_stream_add_listener\0")
                .map_err(|e| format!("missing pw_stream_add_listener: {e}"))?;
            let stream_connect: libloading::Symbol<
                '_,
                unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                    libc::c_int,
                    u32,
                    u32,
                    *const *const std::ffi::c_void,
                    u32,
                ) -> libc::c_int,
            > = lib
                .get(b"pw_stream_connect\0")
                .map_err(|e| format!("missing pw_stream_connect: {e}"))?;
            let update_params = *lib
                .get::<StreamUpdateParams>(b"pw_stream_update_params\0")
                .map_err(|err| format!("missing pw_stream_update_params: {err}"))?;
            let dequeue_fn: unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut PwBuffer = *lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut PwBuffer>(
                    b"pw_stream_dequeue_buffer\0",
                )
                .map_err(|e| format!("missing pw_stream_dequeue_buffer: {e}"))?;
            let queue_fn: unsafe extern "C" fn(
                *mut std::ffi::c_void,
                *mut PwBuffer,
            ) -> libc::c_int = *lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void, *mut PwBuffer) -> libc::c_int>(
                    b"pw_stream_queue_buffer\0",
                )
                .map_err(|e| format!("missing pw_stream_queue_buffer: {e}"))?;

            pw_init(std::ptr::null_mut(), std::ptr::null_mut());
            let loop_name = CString::new("leapmux-pw").map_err(|e| e.to_string())?;
            let thread_loop = loop_new(loop_name.as_ptr(), std::ptr::null());
            if thread_loop.is_null() {
                libc::close(dup_fd);
                return Err("pw_thread_loop_new returned NULL".into());
            }
            let context = ctx_new(loop_get(thread_loop), std::ptr::null_mut(), 0);
            if context.is_null() {
                libc::close(dup_fd);
                return Err("pw_context_new returned NULL".into());
            }
            let core = ctx_connect_fd(context, dup_fd, std::ptr::null_mut(), 0);
            if core.is_null() {
                return Err("pw_context_connect_fd failed on portal PipeWire fd".into());
            }

            let vname = CString::new("leapmux-screencast-video").map_err(|e| e.to_string())?;
            let video_stream = stream_new(core, vname.as_ptr(), std::ptr::null_mut());
            let aname = CString::new("leapmux-desktop-audio").map_err(|e| e.to_string())?;
            let audio_stream = stream_new(core, aname.as_ptr(), std::ptr::null_mut());

            let mut cb_state = Box::new(PipeWireCallbackState {
                buffers: Arc::clone(&buffers),
                video_format: None,
                update_params,
                dequeue_fn,
                queue_fn,
                video_stream,
                audio_stream,
                video_hook: [0; 6],
                audio_hook: [0; 6],
                opus: DynamicOpusEncoder::open(48_000, 2).ok(),
            });
            let cb_ptr = std::ptr::from_mut(cb_state.as_mut()).cast::<std::ffi::c_void>();
            let video_hook_ptr = &raw mut cb_state.video_hook;
            let audio_hook_ptr = &raw mut cb_state.audio_hook;

            let video_formats = pipewire_video::supported_formats();
            let params: Vec<*const std::ffi::c_void> = video_formats
                .iter()
                .map(|param| param.as_ptr().cast())
                .collect();
            loop_lock(thread_loop);
            let video_result = if video_stream.is_null() {
                -1
            } else {
                stream_add_listener(
                    video_stream,
                    video_hook_ptr,
                    &raw const PW_VIDEO_EVENTS,
                    cb_ptr,
                );
                stream_connect(
                    video_stream,
                    PW_DIRECTION_INPUT,
                    stream_grant.pipewire_node_id,
                    PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS,
                    params.as_ptr(),
                    params.len() as u32,
                )
            };
            if !audio_stream.is_null() {
                stream_add_listener(
                    audio_stream,
                    audio_hook_ptr,
                    &raw const PW_AUDIO_EVENTS,
                    cb_ptr,
                );
                let _ = stream_connect(
                    audio_stream,
                    PW_DIRECTION_INPUT,
                    u32::MAX, // PW_ID_ANY default monitor source
                    PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS,
                    std::ptr::null(),
                    0,
                );
            }
            loop_unlock(thread_loop);
            let _ = loop_start(thread_loop);

            let receiver = Self {
                lib,
                thread_loop,
                context,
                core,
                video_stream,
                audio_stream,
                buffers,
                _callback_state: cb_state,
            };
            if video_result < 0 {
                return Err(format!(
                    "failed to connect the portal PipeWire video stream ({video_result})"
                ));
            }
            Ok(receiver)
        }
    }
}

#[cfg(target_os = "linux")]
impl Drop for NativePipeWireReceiver {
    fn drop(&mut self) {
        // SAFETY: Stop the thread loop FIRST, so that no callback uses `_callback_state` during destruction.
        unsafe {
            if !self.thread_loop.is_null() {
                if let Ok(stop) = self
                    .lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void)>(b"pw_thread_loop_stop\0")
                {
                    stop(self.thread_loop);
                }
            }
            if let Ok(destroy_stream) = self
                .lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void)>(b"pw_stream_destroy\0")
            {
                if !self.video_stream.is_null() {
                    destroy_stream(self.video_stream);
                }
                if !self.audio_stream.is_null() {
                    destroy_stream(self.audio_stream);
                }
            }
            if !self.core.is_null() {
                if let Ok(disconnect) =
                    self.lib
                        .get::<unsafe extern "C" fn(*mut std::ffi::c_void) -> libc::c_int>(
                            b"pw_core_disconnect\0",
                        )
                {
                    let _ = disconnect(self.core);
                }
            }
            if !self.context.is_null() {
                if let Ok(destroy_ctx) = self
                    .lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void)>(b"pw_context_destroy\0")
                {
                    destroy_ctx(self.context);
                }
            }
            if !self.thread_loop.is_null() {
                if let Ok(destroy_loop) = self
                    .lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void)>(b"pw_thread_loop_destroy\0")
                {
                    destroy_loop(self.thread_loop);
                }
            }
        }
    }
}

/// Runtime-loaded `libei.so.1` sender bound exclusively to the portal-granted EIS file descriptor.
#[cfg(target_os = "linux")]
pub struct NativeEisClient {
    lib: libloading::Library,
    ctx: *mut std::ffi::c_void,
    pointer_dev: *mut std::ffi::c_void,
    keyboard_dev: *mut std::ffi::c_void,
    emulation_seq: u32,
}

#[cfg(target_os = "linux")]
impl NativeEisClient {
    /// Connects a `libei` sender onto the portal-authorized `ConnectToEIS` file descriptor,
    /// binds pointer/keyboard capabilities on the offered seat, and starts emulation.
    ///
    /// # Errors
    /// Returns an error if `libei.so.1` cannot be loaded or EIS backend setup fails.
    pub fn from_portal_fd(fd: std::os::fd::OwnedFd) -> Result<Self, String> {
        use std::os::fd::IntoRawFd;
        // SAFETY: Runtime `dlopen` of standard system `libei.so.1`.
        let lib = unsafe { libloading::Library::new("libei.so.1") }
            .map_err(|e| format!("failed to load libei.so.1: {e}"))?;
        // SAFETY: Exact libei C ABI symbol signatures.
        let ei_new_sender: libloading::Symbol<
            '_,
            unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut std::ffi::c_void,
        > = unsafe { lib.get(b"ei_new_sender\0") }
            .map_err(|e| format!("missing ei_new_sender in libei.so.1: {e}"))?;
        // SAFETY: Exact libei C ABI symbol signature.
        let ei_setup_backend_fd: libloading::Symbol<
            '_,
            unsafe extern "C" fn(*mut std::ffi::c_void, libc::c_int) -> libc::c_int,
        > = unsafe { lib.get(b"ei_setup_backend_fd\0") }
            .map_err(|e| format!("missing ei_setup_backend_fd in libei.so.1: {e}"))?;

        // SAFETY: Allocates a new `ei` sender context.
        let ctx = unsafe { ei_new_sender(std::ptr::null_mut()) };
        if ctx.is_null() {
            return Err("ei_new_sender returned NULL".into());
        }
        let raw_fd = fd.into_raw_fd();
        // SAFETY: `ctx` is valid and `raw_fd` is a valid portal-granted EIS socket descriptor.
        let rc = unsafe { ei_setup_backend_fd(ctx, raw_fd) };
        if rc != 0 {
            // SAFETY: Close descriptor and unref `ctx` on failure.
            unsafe {
                libc::close(raw_fd);
                if let Ok(unref) = lib.get::<unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                ) -> *mut std::ffi::c_void>(b"ei_unref\0")
                {
                    let _ = unref(ctx);
                }
            }
            return Err(format!("ei_setup_backend_fd failed with code {rc}"));
        }
        let mut client = Self {
            lib,
            ctx,
            pointer_dev: std::ptr::null_mut(),
            keyboard_dev: std::ptr::null_mut(),
            emulation_seq: 1,
        };
        client.dispatch_and_bind();
        Ok(client)
    }

    /// Dispatches incoming EIS events, binds pointer/keyboard seat capabilities, and records devices.
    pub fn dispatch_and_bind(&mut self) {
        const EI_EVENT_SEAT_ADDED: libc::c_int = 3;
        const EI_EVENT_DEVICE_ADDED: libc::c_int = 5;
        const EI_DEVICE_CAP_POINTER_ABSOLUTE: libc::c_int = 2;
        const EI_DEVICE_CAP_KEYBOARD: libc::c_int = 3;
        const EI_DEVICE_CAP_BUTTON: libc::c_int = 5;
        const EI_DEVICE_CAP_SCROLL: libc::c_int = 6;

        if self.ctx.is_null() {
            return;
        }
        // SAFETY: Standard libei C ABI dispatch and event consumption.
        unsafe {
            let Ok(dispatch) = self
                .lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void)>(b"ei_dispatch\0")
            else {
                return;
            };
            let Ok(get_event) =
                self.lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut std::ffi::c_void>(
                        b"ei_get_event\0",
                    )
            else {
                dispatch(self.ctx);
                return;
            };
            let Ok(event_type) = self
                .lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void) -> libc::c_int>(
                    b"ei_event_get_type\0",
                )
            else {
                return;
            };
            let Ok(event_unref) =
                self.lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut std::ffi::c_void>(
                        b"ei_event_unref\0",
                    )
            else {
                return;
            };

            dispatch(self.ctx);
            loop {
                let ev = get_event(self.ctx);
                if ev.is_null() {
                    break;
                }
                let kind = event_type(ev);
                if kind == EI_EVENT_SEAT_ADDED {
                    if let (Ok(get_seat), Ok(bind_cap)) = (
                        self.lib.get::<unsafe extern "C" fn(
                            *mut std::ffi::c_void,
                        )
                            -> *mut std::ffi::c_void>(
                            b"ei_event_get_seat\0"
                        ),
                        self.lib
                            .get::<unsafe extern "C" fn(*mut std::ffi::c_void, libc::c_int)>(
                                b"ei_seat_bind_capability\0",
                            ),
                    ) {
                        let seat = get_seat(ev);
                        if !seat.is_null() {
                            bind_cap(seat, EI_DEVICE_CAP_POINTER_ABSOLUTE);
                            bind_cap(seat, EI_DEVICE_CAP_BUTTON);
                            bind_cap(seat, EI_DEVICE_CAP_SCROLL);
                            bind_cap(seat, EI_DEVICE_CAP_KEYBOARD);
                        }
                    }
                } else if kind == EI_EVENT_DEVICE_ADDED {
                    if let (Ok(get_dev), Ok(has_cap), Ok(dev_ref), Ok(start_emul)) =
                        (
                            self.lib.get::<unsafe extern "C" fn(
                                *mut std::ffi::c_void,
                            )
                                -> *mut std::ffi::c_void>(
                                b"ei_event_get_device\0"
                            ),
                            self.lib.get::<unsafe extern "C" fn(
                                *mut std::ffi::c_void,
                                libc::c_int,
                            ) -> bool>(
                                b"ei_device_has_capability\0"
                            ),
                            self.lib.get::<unsafe extern "C" fn(
                                *mut std::ffi::c_void,
                            )
                                -> *mut std::ffi::c_void>(
                                b"ei_device_ref\0"
                            ),
                            self.lib
                                .get::<unsafe extern "C" fn(*mut std::ffi::c_void, u32)>(
                                    b"ei_device_start_emulating\0",
                                ),
                        )
                    {
                        let dev = get_dev(ev);
                        if !dev.is_null() {
                            if self.pointer_dev.is_null()
                                && (has_cap(dev, EI_DEVICE_CAP_POINTER_ABSOLUTE)
                                    || has_cap(dev, EI_DEVICE_CAP_BUTTON))
                            {
                                self.pointer_dev = dev_ref(dev);
                                start_emul(self.pointer_dev, self.emulation_seq);
                                self.emulation_seq = self.emulation_seq.wrapping_add(1);
                            }
                            if self.keyboard_dev.is_null() && has_cap(dev, EI_DEVICE_CAP_KEYBOARD) {
                                self.keyboard_dev = dev_ref(dev);
                                start_emul(self.keyboard_dev, self.emulation_seq);
                                self.emulation_seq = self.emulation_seq.wrapping_add(1);
                            }
                        }
                    }
                }
                let _ = event_unref(ev);
            }
        }
    }

    fn flush_device_frame(&self, dev: *mut std::ffi::c_void) {
        if dev.is_null() {
            return;
        }
        // SAFETY: Commits the queued EIS events with current monotonic timestamp.
        unsafe {
            if let (Ok(now_fn), Ok(frame_fn)) = (
                self.lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void) -> u64>(b"ei_now\0"),
                self.lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void, u64)>(b"ei_device_frame\0"),
            ) {
                let ts = now_fn(self.ctx);
                frame_fn(dev, ts);
            }
        }
    }

    /// Injects absolute pointer motion and optional button press/release over portal EIS.
    pub fn inject_pointer(&mut self, x: f64, y: f64, button: Button, down: Option<bool>) -> bool {
        self.dispatch_and_bind();
        if self.pointer_dev.is_null() {
            return false;
        }
        // SAFETY: `self.pointer_dev` is a ref-counted `ei_device` obtained from `EI_EVENT_DEVICE_ADDED`.
        unsafe {
            if let Ok(move_abs) = self
                .lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void, f64, f64)>(
                    b"ei_device_pointer_motion_absolute\0",
                )
            {
                move_abs(self.pointer_dev, x, y);
            }
            if let Some(is_down) = down {
                if let Ok(btn_fn) = self
                    .lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void, u32, bool)>(
                        b"ei_device_button_button\0",
                    )
                {
                    btn_fn(self.pointer_dev, evdev_button(button), is_down);
                }
            }
        }
        self.flush_device_frame(self.pointer_dev);
        true
    }

    /// Injects wheel scroll deltas over portal EIS.
    pub fn inject_scroll(&mut self, dx: f64, dy: f64) -> bool {
        self.dispatch_and_bind();
        if self.pointer_dev.is_null() {
            return false;
        }
        // SAFETY: `self.pointer_dev` is a ref-counted `ei_device`.
        unsafe {
            if let Ok(scroll_fn) = self
                .lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void, f64, f64)>(
                    b"ei_device_scroll_delta\0",
                )
            {
                scroll_fn(self.pointer_dev, dx, dy);
            }
        }
        self.flush_device_frame(self.pointer_dev);
        true
    }

    /// Injects a keyboard evdev key press/release over portal EIS.
    pub fn inject_key(&mut self, key: &str, down: Option<bool>) -> bool {
        self.dispatch_and_bind();
        let Some(code) = key_name_to_evdev_code(key) else {
            return false;
        };
        if self.keyboard_dev.is_null() {
            return false;
        }
        // SAFETY: `self.keyboard_dev` is a ref-counted `ei_device`.
        unsafe {
            if let Ok(key_fn) = self
                .lib
                .get::<unsafe extern "C" fn(*mut std::ffi::c_void, u32, bool)>(
                    b"ei_device_keyboard_key\0",
                )
            {
                if let Some(is_down) = down {
                    key_fn(self.keyboard_dev, code, is_down);
                } else {
                    key_fn(self.keyboard_dev, code, true);
                    key_fn(self.keyboard_dev, code, false);
                }
            }
        }
        self.flush_device_frame(self.keyboard_dev);
        true
    }
}

#[cfg(target_os = "linux")]
impl Drop for NativeEisClient {
    fn drop(&mut self) {
        // SAFETY: Stops emulation and unrefs each ref-counted `ei_device` and `ei` context once.
        unsafe {
            if let (Ok(stop_emul), Ok(dev_unref)) = (
                self.lib.get::<unsafe extern "C" fn(*mut std::ffi::c_void)>(
                    b"ei_device_stop_emulating\0",
                ),
                self.lib
                    .get::<unsafe extern "C" fn(*mut std::ffi::c_void) -> *mut std::ffi::c_void>(
                        b"ei_device_unref\0",
                    ),
            ) {
                if !self.pointer_dev.is_null() {
                    stop_emul(self.pointer_dev);
                    let _ = dev_unref(self.pointer_dev);
                }
                if !self.keyboard_dev.is_null() {
                    stop_emul(self.keyboard_dev);
                    let _ = dev_unref(self.keyboard_dev);
                }
            }
            if !self.ctx.is_null() {
                if let Ok(unref) = self.lib.get::<unsafe extern "C" fn(
                    *mut std::ffi::c_void,
                )
                    -> *mut std::ffi::c_void>(
                    b"ei_unref\0"
                ) {
                    let _ = unref(self.ctx);
                }
                self.ctx = std::ptr::null_mut();
            }
        }
    }
}

/// Persistent active `xdg-desktop-portal` session handle keeping the D-Bus connection,
/// `Session::Closed` flag, authorized PipeWire fd + receiver, and `libei` client alive until teardown.
#[cfg(target_os = "linux")]
pub struct ActivePortalHandle {
    pub connection: zbus::blocking::Connection,
    pub session_handle: String,
    pub pipewire_fd: std::os::fd::OwnedFd,
    pub pipewire_receiver: Option<NativePipeWireReceiver>,
    pub pipewire_buffers: Arc<PipeWireSharedBuffers>,
    pub eis_client: Option<NativeEisClient>,
    pub closed_flag: Arc<AtomicBool>,
    pub streams: Vec<PortalStreamGrant>,
}

/// Combined Wayland portal session state (ScreenCast + RemoteDesktop + PipeWire + libei).
#[derive(Default)]
pub struct WaylandPortalState {
    pub stored_restore_token: String,
    #[cfg(target_os = "linux")]
    token_events: Vec<BackendEvent>,
    pub session_handle_path: Option<String>,
    pub active_streams: Vec<PortalStreamGrant>,
    pub audio_enabled: bool,
    pub eis_connected: bool,
    /// The code of a key is its name.
    pub held: HeldInputs<String>,
    #[cfg(target_os = "linux")]
    active_handle: Option<ActivePortalHandle>,
}

impl WaylandPortalState {
    #[must_use]
    pub fn new(restore_token: String) -> Self {
        Self {
            stored_restore_token: restore_token,
            ..Self::default()
        }
    }

    /// Returns true if an authorized portal session is currently open.
    #[must_use]
    pub fn has_active_session(&self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.active_handle.is_some()
        }
        #[cfg(not(target_os = "linux"))]
        {
            self.session_handle_path.is_some()
        }
    }

    /// Returns true if the persistent portal session received `org.freedesktop.portal.Session::Closed`.
    #[must_use]
    pub fn is_session_closed(&self) -> bool {
        #[cfg(target_os = "linux")]
        if let Some(ref handle) = self.active_handle {
            return handle.closed_flag.load(Ordering::SeqCst);
        }
        false
    }

    /// Enables or disables PipeWire desktop audio delivery on the active portal session.
    pub fn set_audio_enabled(&mut self, enabled: bool) {
        self.audio_enabled = enabled;
        #[cfg(target_os = "linux")]
        if let Some(ref handle) = self.active_handle {
            handle
                .pipewire_buffers
                .audio_enabled
                .store(enabled, Ordering::Relaxed);
        }
    }

    /// Takes the latest authorized RGBA frame delivered by the portal PipeWire receiver.
    #[must_use]
    pub fn take_latest_video_frame(&self, _: &CapturePermit) -> Option<CapturedPipeWireFrame> {
        #[cfg(target_os = "linux")]
        if let Some(ref handle) = self.active_handle {
            return handle.pipewire_buffers.take_video_frame();
        }
        None
    }

    /// Takes the latest cursor update from the authorized PipeWire stream.
    #[must_use]
    pub fn take_latest_cursor_update(&self, _: &CapturePermit) -> Option<MediaCursorUpdate> {
        #[cfg(target_os = "linux")]
        if let Some(handle) = &self.active_handle {
            let mut cursor = handle.pipewire_buffers.take_cursor_update()?;
            if let Some(display) = handle.streams.first() {
                cursor.x += f64::from(display.origin_x);
                cursor.y += f64::from(display.origin_y);
            }
            return Some(cursor);
        }
        None
    }

    /// Drains Opus audio frames captured from the portal PipeWire audio stream.
    #[must_use]
    pub fn drain_audio_frames(&self, _: &SoundPermit) -> Vec<MediaAudioPacket> {
        #[cfg(target_os = "linux")]
        if let Some(ref handle) = self.active_handle {
            return handle.pipewire_buffers.drain_audio_frames();
        }
        Vec::new()
    }

    /// Injects absolute pointer motion/button via the authorized portal `libei` client.
    pub fn inject_pointer(
        &mut self,
        _: &InputPermit,
        (x, y): (f64, f64),
        button: Button,
        down: Option<bool>,
    ) -> bool {
        self.send_pointer((x, y), button, down)
    }

    /// Releases a button, which needs no permit.
    pub fn release_button(&mut self, button: Button) -> bool {
        self.send_pointer((0.0, 0.0), button, Some(false))
    }

    fn send_pointer(&mut self, (x, y): (f64, f64), button: Button, down: Option<bool>) -> bool {
        match down {
            Some(true) => self.held.button_down(button),
            Some(false) => self.held.button_up(button),
            None => {}
        }
        #[cfg(target_os = "linux")]
        if let Some(ref mut handle) = self.active_handle {
            if let Some(ref mut eis) = handle.eis_client {
                return eis.inject_pointer(x, y, button, down);
            }
        }
        let _ = (x, y);
        false
    }

    /// Injects scroll deltas via the authorized portal `libei` client.
    pub fn inject_scroll(&mut self, _: &InputPermit, dx: f64, dy: f64) -> bool {
        #[cfg(target_os = "linux")]
        if let Some(ref mut handle) = self.active_handle {
            if let Some(ref mut eis) = handle.eis_client {
                return eis.inject_scroll(dx, dy);
            }
        }
        let _ = (dx, dy);
        false
    }

    /// Injects key press/release via the authorized portal `libei` client.
    pub fn inject_key(&mut self, _: &InputPermit, key: &str, down: Option<bool>) -> bool {
        self.send_key(key, down)
    }

    /// Releases a key, which needs no permit.
    pub fn release_key(&mut self, key: &str) -> bool {
        self.send_key(key, Some(false))
    }

    fn send_key(&mut self, key: &str, down: Option<bool>) -> bool {
        match down {
            Some(true) => self.held.key_down(key, key.into()),
            Some(false) => {
                if let Some(code) = self.held.code_of(key).cloned() {
                    self.held.key_up(&code);
                }
            }
            None => {}
        }
        #[cfg(target_os = "linux")]
        if let Some(ref mut handle) = self.active_handle {
            if let Some(ref mut eis) = handle.eis_client {
                return eis.inject_key(key, down);
            }
        }
        false
    }

    /// Returns the authorized displays granted by the portal (`pw-<node_id>`).
    #[must_use]
    pub fn granted_displays(&self) -> Vec<ComputerDisplay> {
        self.active_streams
            .iter()
            .enumerate()
            .map(|(i, s)| s.to_computer_display(i))
            .collect()
    }

    /// Starts a combined `org.freedesktop.portal.RemoteDesktop` + `ScreenCast` session
    /// on Linux via `zbus`, subscribing to `Request::Response` BEFORE every call, awaiting
    /// each `Response` with timeout and cancellation, keeping the `Connection` + `session_handle`
    /// + PipeWire fd + receiver + EIS fd open, and rotating/clearing single-use `restore_token`.
    ///
    /// # Errors
    /// Returns an error if portal negotiation fails, times out, is cancelled, or yields zero streams.
    #[cfg(target_os = "linux")]
    pub fn start_combined_portal_session(
        &mut self,
        cancel: &AtomicBool,
        timeout: Duration,
    ) -> Result<(), String> {
        self.start_combined_portal_session_on(None, cancel, timeout)
    }

    /// Starts a portal session on an explicitly selected D-Bus instance.
    ///
    /// # Errors
    /// Returns an error if portal negotiation fails, times out, is cancelled, or yields zero streams.
    #[cfg(target_os = "linux")]
    pub fn start_combined_portal_session_on(
        &mut self,
        dbus_address: Option<&str>,
        cancel: &AtomicBool,
        timeout: Duration,
    ) -> Result<(), String> {
        let had_stored = !self.stored_restore_token.is_empty();
        let (mut handle, mut outcome) =
            self.attempt_portal_flow(dbus_address, had_stored, cancel, timeout)?;
        if had_stored && matches!(outcome, PortalStartOutcome::Rejected { .. }) {
            Self::close_portal_session_handle(&handle.connection, &handle.session_handle);
            if let Some(event) = self.clear_rejected_token() {
                self.token_events.push(event);
            }
            (handle, outcome) = self.attempt_portal_flow(dbus_address, false, cancel, timeout)?;
        }

        match outcome {
            PortalStartOutcome::Granted { streams, .. } => {
                self.session_handle_path = Some(handle.session_handle.clone());
                self.active_streams = streams;
                self.eis_connected = handle.eis_client.is_some();
                handle
                    .pipewire_buffers
                    .audio_enabled
                    .store(self.audio_enabled, Ordering::Relaxed);
                self.active_handle = Some(handle);
                Ok(())
            }
            PortalStartOutcome::UserCancelled => {
                Self::close_portal_session_handle(&handle.connection, &handle.session_handle);
                Err("Wayland portal consent was cancelled by the user".into())
            }
            PortalStartOutcome::Rejected { response_code } => {
                Self::close_portal_session_handle(&handle.connection, &handle.session_handle);
                Err(format!(
                    "Wayland portal rejected session request (response={response_code})"
                ))
            }
        }
    }

    /// Drains token rotations and clears, including operations from unsuccessful starts.
    #[cfg(target_os = "linux")]
    pub fn drain_token_events(&mut self) -> Vec<BackendEvent> {
        std::mem::take(&mut self.token_events)
    }

    #[cfg(target_os = "linux")]
    fn close_portal_session_handle(conn: &zbus::blocking::Connection, session_handle: &str) {
        if let Ok(proxy) = zbus::blocking::Proxy::new(
            conn,
            "org.freedesktop.portal.Desktop",
            session_handle,
            "org.freedesktop.portal.Session",
        ) {
            let _: Result<(), _> = proxy.call("Close", &());
        }
    }

    #[cfg(target_os = "linux")]
    fn await_portal_response(
        conn: &zbus::blocking::Connection,
        req_path: &str,
        cancel: &AtomicBool,
        timeout: Duration,
    ) -> Result<(u32, HashMap<String, zbus::zvariant::OwnedValue>), String> {
        let req_proxy = zbus::blocking::Proxy::new(
            conn,
            "org.freedesktop.portal.Desktop",
            req_path,
            "org.freedesktop.portal.Request",
        )
        .map_err(|e| format!("failed to create Request proxy at {req_path}: {e}"))?;
        let mut iter = req_proxy
            .receive_signal("Response")
            .map_err(|e| format!("failed to subscribe to Request::Response on {req_path}: {e}"))?;

        let deadline = Instant::now() + timeout;
        let (tx, rx) = std::sync::mpsc::channel();
        std::thread::spawn(move || {
            if let Some(msg) = iter.next() {
                let parsed = msg
                    .body()
                    .deserialize::<(u32, HashMap<String, zbus::zvariant::OwnedValue>)>()
                    .map_err(|e| format!("failed to decode Request::Response body: {e}"));
                let _ = tx.send(parsed);
            }
        });

        loop {
            if cancel.load(Ordering::SeqCst) {
                let _: Result<(), _> = req_proxy.call("Close", &());
                return Err("portal Request::Response cancelled".into());
            }
            if Instant::now() >= deadline {
                let _: Result<(), _> = req_proxy.call("Close", &());
                return Err(format!(
                    "timed out awaiting portal Request::Response at {req_path}"
                ));
            }
            match rx.recv_timeout(Duration::from_millis(25)) {
                Ok(res) => return res,
                Err(std::sync::mpsc::RecvTimeoutError::Timeout) => {}
                Err(std::sync::mpsc::RecvTimeoutError::Disconnected) => {
                    return Err(format!(
                        "D-Bus connection closed while awaiting Request::Response at {req_path}"
                    ));
                }
            }
        }
    }

    #[cfg(target_os = "linux")]
    #[expect(clippy::too_many_arguments, reason = "internal D-Bus portal helper")]
    fn call_and_await_portal(
        conn: &zbus::blocking::Connection,
        proxy: &zbus::blocking::Proxy<'_>,
        method: &str,
        unique_name: &str,
        handle_token: &str,
        body: &(impl serde::Serialize + zbus::zvariant::DynamicType),
        cancel: &AtomicBool,
        timeout: Duration,
    ) -> Result<(u32, HashMap<String, zbus::zvariant::OwnedValue>), String> {
        let expected_path = portal_request_object_path(unique_name, handle_token);
        let req_proxy = zbus::blocking::Proxy::new(
            conn,
            "org.freedesktop.portal.Desktop",
            expected_path.as_str(),
            "org.freedesktop.portal.Request",
        )
        .map_err(|e| format!("failed to build Request proxy for {method}: {e}"))?;
        // Subscribe BEFORE issuing the D-Bus call to avoid missing a fast Response signal!
        let mut sig_iter = req_proxy
            .receive_signal("Response")
            .map_err(|e| format!("failed to subscribe Request::Response for {method}: {e}"))?;

        let actual_path: zbus::zvariant::OwnedObjectPath = proxy
            .call(method, body)
            .map_err(|e| format!("portal {method} call failed: {e}"))?;

        if actual_path.as_str() != expected_path {
            return Self::await_portal_response(conn, actual_path.as_str(), cancel, timeout);
        }

        let deadline = Instant::now() + timeout;
        let (tx, rx) = std::sync::mpsc::channel();
        std::thread::spawn(move || {
            if let Some(msg) = sig_iter.next() {
                let parsed = msg
                    .body()
                    .deserialize::<(u32, HashMap<String, zbus::zvariant::OwnedValue>)>()
                    .map_err(|e| format!("failed to decode Request::Response body: {e}"));
                let _ = tx.send(parsed);
            }
        });

        loop {
            if cancel.load(Ordering::SeqCst) {
                let _: Result<(), _> = req_proxy.call("Close", &());
                return Err(format!("portal {method} cancelled"));
            }
            if Instant::now() >= deadline {
                let _: Result<(), _> = req_proxy.call("Close", &());
                return Err(format!("timed out awaiting portal {method} Response"));
            }
            match rx.recv_timeout(Duration::from_millis(25)) {
                Ok(res) => return res,
                Err(std::sync::mpsc::RecvTimeoutError::Timeout) => {}
                Err(std::sync::mpsc::RecvTimeoutError::Disconnected) => {
                    return Err(format!(
                        "D-Bus disconnected while awaiting {method} Response"
                    ));
                }
            }
        }
    }

    #[cfg(target_os = "linux")]
    fn attempt_portal_flow(
        &mut self,
        dbus_address: Option<&str>,
        use_stored_token: bool,
        cancel: &AtomicBool,
        timeout: Duration,
    ) -> Result<(ActivePortalHandle, PortalStartOutcome), String> {
        use std::os::fd::AsRawFd;
        use zbus::blocking::{connection::Builder, Connection, Proxy};
        use zbus::zvariant::{OwnedFd, OwnedObjectPath, Value};

        let conn = match dbus_address {
            Some(addr) if !addr.is_empty() => Builder::address(addr)
                .and_then(Builder::build)
                .map_err(|e| format!("D-Bus connect to {addr} failed: {e}"))?,
            _ => Connection::session().map_err(|e| format!("session D-Bus connect failed: {e}"))?,
        };
        let unique_name = conn
            .unique_name()
            .ok_or_else(|| "D-Bus connection has no unique name".to_string())?
            .to_string();

        let rd = Proxy::new(
            &conn,
            "org.freedesktop.portal.Desktop",
            "/org/freedesktop/portal/desktop",
            "org.freedesktop.portal.RemoteDesktop",
        )
        .map_err(|e| format!("RemoteDesktop proxy error: {e}"))?;

        // 1. CreateSession -> await Request::Response -> extract real `session_handle`!
        let create_token = next_portal_token("create");
        let sess_token = next_portal_token("sess");
        let mut create_opts: HashMap<&str, Value<'_>> = HashMap::new();
        create_opts.insert("handle_token", Value::from(create_token.as_str()));
        create_opts.insert("session_handle_token", Value::from(sess_token.as_str()));
        let (create_rc, create_res) = Self::call_and_await_portal(
            &conn,
            &rd,
            "CreateSession",
            &unique_name,
            &create_token,
            &(create_opts,),
            cancel,
            timeout,
        )?;
        if create_rc != 0 {
            return Err(format!(
                "RemoteDesktop.CreateSession rejected with response={create_rc}"
            ));
        }
        let session_handle: String = create_res
            .get("session_handle")
            .and_then(|v| {
                String::try_from(v.clone()).ok().or_else(|| {
                    OwnedObjectPath::try_from(v.clone())
                        .ok()
                        .map(|p| p.to_string())
                })
            })
            .filter(|s| !s.is_empty())
            .ok_or_else(|| {
                "RemoteDesktop.CreateSession Response omitted session_handle".to_string()
            })?;

        let sess_obj_path = OwnedObjectPath::try_from(session_handle.clone())
            .map_err(|e| format!("invalid portal session_handle {session_handle:?}: {e}"))?;

        // Subscribe to `org.freedesktop.portal.Session::Closed` immediately on the real session handle!
        let closed_flag = Arc::new(AtomicBool::new(false));
        if let Ok(sess_proxy) = Proxy::new(
            &conn,
            "org.freedesktop.portal.Desktop",
            session_handle.as_str(),
            "org.freedesktop.portal.Session",
        ) {
            if let Ok(mut closed_iter) = sess_proxy.receive_signal("Closed") {
                let flag = Arc::clone(&closed_flag);
                std::thread::spawn(move || {
                    if closed_iter.next().is_some() {
                        flag.store(true, Ordering::SeqCst);
                    }
                });
            }
        }

        let pw_buffers = Arc::new(PipeWireSharedBuffers::default());

        // 2. SelectDevices (keyboard | pointer, persist_mode=2, optional restore_token)
        let dev_token = next_portal_token("dev");
        let mut dev_opts: HashMap<&str, Value<'_>> = HashMap::new();
        dev_opts.insert("handle_token", Value::from(dev_token.as_str()));
        dev_opts.insert("types", Value::from(3_u32)); // keyboard(1) | pointer(2)
        dev_opts.insert("persist_mode", Value::from(PORTAL_PERSIST_MODE_REVOCABLE));
        if use_stored_token && !self.stored_restore_token.is_empty() {
            dev_opts.insert(
                "restore_token",
                Value::from(self.stored_restore_token.as_str()),
            );
        }
        let (dev_rc, _) = Self::call_and_await_portal(
            &conn,
            &rd,
            "SelectDevices",
            &unique_name,
            &dev_token,
            &(sess_obj_path.clone(), dev_opts),
            cancel,
            timeout,
        )?;
        if dev_rc != 0 {
            Self::close_portal_session_handle(&conn, &session_handle);
            let dummy_fd = std::fs::File::open("/dev/null")
                .map(std::os::fd::OwnedFd::from)
                .map_err(|e| e.to_string())?;
            return Ok((
                ActivePortalHandle {
                    connection: conn,
                    session_handle,
                    pipewire_fd: dummy_fd,
                    pipewire_receiver: None,
                    pipewire_buffers: pw_buffers,
                    eis_client: None,
                    closed_flag,
                    streams: Vec::new(),
                },
                PortalStartOutcome::Rejected {
                    response_code: dev_rc,
                },
            ));
        }

        // 3. SelectSources on ScreenCast (monitor and cursor metadata).
        // RemoteDesktop.SelectDevices owns persistence for the combined session.
        let sc = Proxy::new(
            &conn,
            "org.freedesktop.portal.Desktop",
            "/org/freedesktop/portal/desktop",
            "org.freedesktop.portal.ScreenCast",
        )
        .map_err(|e| format!("ScreenCast proxy error: {e}"))?;
        let src_token = next_portal_token("src");
        let mut sc_opts: HashMap<&str, Value<'_>> = HashMap::new();
        sc_opts.insert("handle_token", Value::from(src_token.as_str()));
        sc_opts.insert("types", Value::from(1_u32)); // monitor
        sc_opts.insert("cursor_mode", Value::from(4_u32)); // SPA_META_Cursor metadata
        let (src_rc, _) = Self::call_and_await_portal(
            &conn,
            &sc,
            "SelectSources",
            &unique_name,
            &src_token,
            &(sess_obj_path.clone(), sc_opts),
            cancel,
            timeout,
        )?;
        if src_rc != 0 {
            Self::close_portal_session_handle(&conn, &session_handle);
            let dummy_fd = std::fs::File::open("/dev/null")
                .map(std::os::fd::OwnedFd::from)
                .map_err(|e| e.to_string())?;
            return Ok((
                ActivePortalHandle {
                    connection: conn,
                    session_handle,
                    pipewire_fd: dummy_fd,
                    pipewire_receiver: None,
                    pipewire_buffers: pw_buffers,
                    eis_client: None,
                    closed_flag,
                    streams: Vec::new(),
                },
                PortalStartOutcome::Rejected {
                    response_code: src_rc,
                },
            ));
        }

        // 4. RemoteDesktop.Start -> await Request::Response -> extract real streams + rotated restore_token!
        let start_token = next_portal_token("start");
        let mut start_opts: HashMap<&str, Value<'_>> = HashMap::new();
        start_opts.insert("handle_token", Value::from(start_token.as_str()));
        let (start_rc, start_res) = Self::call_and_await_portal(
            &conn,
            &rd,
            "Start",
            &unique_name,
            &start_token,
            &(sess_obj_path.clone(), "", start_opts),
            cancel,
            timeout,
        )?;

        let rotated_token = start_res
            .get("restore_token")
            .and_then(|v| String::try_from(v.clone()).ok())
            .filter(|s| !s.is_empty());
        let devices_mask = start_res
            .get("devices")
            .and_then(|v| u32::try_from(v).ok())
            .unwrap_or(0);
        let parsed_streams = parse_portal_streams_value(start_res.get("streams"));
        let outcome = evaluate_start_response(
            start_rc,
            parsed_streams.clone(),
            rotated_token,
            devices_mask,
        )?;

        if !matches!(outcome, PortalStartOutcome::Granted { .. }) {
            let dummy_fd = std::fs::File::open("/dev/null")
                .map(std::os::fd::OwnedFd::from)
                .map_err(|e| e.to_string())?;
            return Ok((
                ActivePortalHandle {
                    connection: conn,
                    session_handle,
                    pipewire_fd: dummy_fd,
                    pipewire_receiver: None,
                    pipewire_buffers: pw_buffers,
                    eis_client: None,
                    closed_flag,
                    streams: Vec::new(),
                },
                outcome,
            ));
        }

        // The portal can spend a token before opening PipeWire or connecting libei.
        if let PortalStartOutcome::Granted {
            rotated_restore_token,
            ..
        } = &outcome
        {
            if let Some(event) = self.apply_granted_token(rotated_restore_token.clone()) {
                self.token_events.push(event);
            }
        }
        // 5. Open authorized PipeWire remote fd and authorized libei EIS fd.
        let empty_opts: HashMap<&str, Value<'_>> = HashMap::new();
        let pw_fd: OwnedFd = sc
            .call(
                "OpenPipeWireRemote",
                &(sess_obj_path.clone(), empty_opts.clone()),
            )
            .map_err(|e| format!("ScreenCast.OpenPipeWireRemote failed: {e}"))?;
        let std_pw_fd: std::os::fd::OwnedFd = pw_fd.into();

        // Bind PipeWire video + audio receiver onto the portal-granted fd & node_id (if libpipewire present).
        let pipewire_receiver = parsed_streams.first().and_then(|grant| {
            NativePipeWireReceiver::connect(std_pw_fd.as_raw_fd(), grant, Arc::clone(&pw_buffers))
                .ok()
        });

        let eis_client =
            match rd.call::<_, _, OwnedFd>("ConnectToEIS", &(sess_obj_path, empty_opts)) {
                Ok(eis_fd) => NativeEisClient::from_portal_fd(eis_fd.into()).ok(),
                Err(_) => None,
            };

        Ok((
            ActivePortalHandle {
                connection: conn,
                session_handle,
                pipewire_fd: std_pw_fd,
                pipewire_receiver,
                pipewire_buffers: pw_buffers,
                eis_client,
                closed_flag,
                streams: parsed_streams,
            },
            outcome,
        ))
    }

    /// Probes whether `libpipewire-0.3.so.0` and `libei.so.1` are dynamically loadable at runtime.
    #[must_use]
    pub fn probe_pipewire_and_libei() -> (bool, bool) {
        #[cfg(target_os = "linux")]
        {
            // SAFETY: Read-only `dlopen` check of standard system libraries.
            let has_pw = unsafe { libloading::Library::new("libpipewire-0.3.so.0") }.is_ok();
            // SAFETY: Read-only `dlopen` check of standard system library.
            let has_ei = unsafe { libloading::Library::new("libei.so.1") }.is_ok();
            (has_pw, has_ei)
        }
        #[cfg(not(target_os = "linux"))]
        {
            (false, false)
        }
    }

    /// Updates `stored_restore_token` from a freshly granted portal `Response` and emits
    /// `PersistWaylandRestoreToken` ONLY when the portal actually returned a new rotated token.
    pub fn apply_granted_token(&mut self, rotated_token: Option<String>) -> Option<BackendEvent> {
        let next = rotated_token?;
        if next.is_empty() || next == self.stored_restore_token {
            return None;
        }
        self.stored_restore_token.clone_from(&next);
        Some(BackendEvent::PersistWaylandRestoreToken(next))
    }

    /// Clears a rejected/spent `stored_restore_token` and emits `PersistWaylandRestoreToken("")`.
    pub fn clear_rejected_token(&mut self) -> Option<BackendEvent> {
        if self.stored_restore_token.is_empty() {
            return None;
        }
        self.stored_restore_token.clear();
        Some(BackendEvent::PersistWaylandRestoreToken(String::new()))
    }

    /// Releases all tracked `libei`/EIS held keys and buttons, closes the persistent portal
    /// session cleanly, and drops the PipeWire receiver + EIS descriptors.
    pub fn teardown(&mut self) -> (Vec<String>, Vec<Button>) {
        let (mut keys, mut buttons) = (Vec::<String>::new(), Vec::new());
        self.held.release_all(|input| {
            match input {
                HeldInput::Key(name, _) => keys.push(name.into()),
                HeldInput::Button(button, _) => buttons.push(button),
            }
            true
        });
        #[cfg(target_os = "linux")]
        if let Some(mut handle) = self.active_handle.take() {
            if let Some(ref mut eis) = handle.eis_client {
                for k in &keys {
                    let _ = eis.inject_key(k, Some(false));
                }
                for b in &buttons {
                    let _ = eis.inject_pointer(0.0, 0.0, *b, Some(false));
                }
            }
            Self::close_portal_session_handle(&handle.connection, &handle.session_handle);
        }
        self.session_handle_path = None;
        self.active_streams.clear();
        self.audio_enabled = false;
        self.eis_connected = false;
        (keys, buttons)
    }
}

#[cfg(target_os = "linux")]
fn parse_portal_streams_value(val: Option<&zbus::zvariant::OwnedValue>) -> Vec<PortalStreamGrant> {
    let Some(val) = val else {
        return Vec::new();
    };
    let Ok(entries) =
        Vec::<(u32, HashMap<String, zbus::zvariant::OwnedValue>)>::try_from(val.clone())
    else {
        return Vec::new();
    };
    let mut out = Vec::with_capacity(entries.len());
    for (node_id, props) in entries {
        let (origin_x, origin_y) = props
            .get("position")
            .and_then(|v| <(i32, i32)>::try_from(v.clone()).ok())
            .unwrap_or((0, 0));
        let (width, height) = props
            .get("size")
            .and_then(|v| <(i32, i32)>::try_from(v.clone()).ok())
            .unwrap_or((1920, 1080));
        out.push(PortalStreamGrant {
            pipewire_node_id: node_id,
            origin_x,
            origin_y,
            width,
            height,
        });
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[cfg(target_os = "linux")]
    #[test]
    fn pipewire_abi_layouts_match_system_headers() {
        use std::mem::{offset_of, size_of};
        assert_eq!(size_of::<PwBuffer>(), 40);
        assert_eq!(offset_of!(PwBuffer, buffer), 0);
        assert_eq!(offset_of!(PwBuffer, user_data), 8);
        assert_eq!(offset_of!(PwBuffer, size), 16);
        assert_eq!(offset_of!(PwBuffer, requested), 24);
        assert_eq!(offset_of!(PwBuffer, time), 32);

        assert_eq!(size_of::<PwStreamEvents>(), 96);
        assert_eq!(offset_of!(PwStreamEvents, process), 64);
        assert_eq!(size_of::<[u64; 6]>(), 48); // sizeof(struct spa_hook)
    }

    #[test]
    fn computes_predictable_portal_request_path_and_rejects_empty_streams() {
        let path = portal_request_object_path(":1.142", "lmx_create_1");
        assert_eq!(
            path,
            "/org/freedesktop/portal/desktop/request/1_142/lmx_create_1"
        );

        // Response 0 with zero streams MUST fail (never fabricate pipewire_node_id = 1).
        assert!(evaluate_start_response(0, Vec::new(), None, 3).is_err());

        // Response 1 is explicit user cancellation.
        assert_eq!(
            evaluate_start_response(1, Vec::new(), None, 0).unwrap(),
            PortalStartOutcome::UserCancelled
        );

        // Response 0 with real stream grants and rotated token succeeds.
        let granted = evaluate_start_response(
            0,
            vec![PortalStreamGrant {
                pipewire_node_id: 4242,
                origin_x: 0,
                origin_y: 0,
                width: 2560,
                height: 1440,
            }],
            Some("tok-v2".into()),
            3,
        )
        .unwrap();
        assert!(matches!(
            granted,
            PortalStartOutcome::Granted {
                ref streams,
                rotated_restore_token: Some(ref tok),
                devices_bitmask: 3
            } if streams[0].pipewire_node_id == 4242 && tok == "tok-v2"
        ));
    }

    #[test]
    fn token_rotation_only_persists_real_rotated_token_and_clears_on_rejection() {
        let mut portal = WaylandPortalState::new("tok-v1".into());
        // Same token does NOT emit a spurious persist event.
        assert!(portal.apply_granted_token(Some("tok-v1".into())).is_none());
        assert!(portal.apply_granted_token(None).is_none());
        // Genuine rotated token emits PersistWaylandRestoreToken immediately.
        let ev = portal.apply_granted_token(Some("tok-v2".into()));
        assert!(matches!(
            ev,
            Some(BackendEvent::PersistWaylandRestoreToken(ref t)) if t == "tok-v2"
        ));
        assert_eq!(portal.stored_restore_token, "tok-v2");

        let clear = portal.clear_rejected_token();
        assert!(matches!(
            clear,
            Some(BackendEvent::PersistWaylandRestoreToken(ref t)) if t.is_empty()
        ));
        assert_eq!(portal.stored_restore_token, "");
    }

    #[test]
    fn pipewire_shared_buffers_gate_audio_and_keep_latest_raw_frame() {
        let bufs = PipeWireSharedBuffers::default();
        bufs.store_video_frame(CapturedPipeWireFrame {
            rgba: vec![1, 2, 3, 255],
            width: 1,
            height: 1,
            captured_unix_us: 10,
        });
        bufs.store_video_frame(CapturedPipeWireFrame {
            rgba: vec![9, 8, 7, 255],
            width: 1,
            height: 1,
            captured_unix_us: 20,
        });
        let f = bufs.take_video_frame().unwrap();
        assert_eq!(f.captured_unix_us, 20);
        assert!(bufs.take_video_frame().is_none());

        // Audio dropped while disabled.
        bufs.push_audio_frame(MediaAudioPacket::default());
        assert_eq!(bufs.drain_audio_frames().len(), 0);

        bufs.audio_enabled.store(true, Ordering::Relaxed);
        bufs.push_audio_frame(MediaAudioPacket {
            codec: AudioCodec::Opus as i32,
            data: vec![0xAA, 0xBB],
            ..Default::default()
        });
        let drained = bufs.drain_audio_frames();
        assert_eq!(drained.len(), 1);
        assert_eq!(drained[0].seq, 1);
    }

    #[cfg(target_os = "linux")]
    struct MockPortal {
        conn: zbus::blocking::Connection,
        mode: Arc<AtomicU64>,
        last_session_handle: Arc<Mutex<String>>,
        saw_stored_token_rejection: AtomicBool,
    }

    #[cfg(target_os = "linux")]
    #[expect(clippy::unused_self, reason = "D-Bus calls a method of an object")]
    #[zbus::interface(name = "org.freedesktop.portal.RemoteDesktop")]
    impl MockPortal {
        fn create_session(
            &self,
            #[zbus(header)] hdr: zbus::message::Header<'_>,
            opts: HashMap<String, zbus::zvariant::OwnedValue>,
        ) -> zbus::zvariant::OwnedObjectPath {
            use zbus::zvariant::{OwnedObjectPath, Value};
            let sender = hdr.sender().map_or(":1.0", |s| s.as_str());
            let token = opts
                .get("handle_token")
                .and_then(|v| String::try_from(v.clone()).ok())
                .unwrap_or_else(|| "t".into());
            let sess_tok = opts
                .get("session_handle_token")
                .and_then(|v| String::try_from(v.clone()).ok())
                .unwrap_or_else(|| "s".into());
            let req_path = portal_request_object_path(sender, &token);
            let sess_handle = format!(
                "/org/freedesktop/portal/desktop/session/{}/{sess_tok}",
                sender.trim_start_matches(':').replace('.', "_")
            );
            if let Ok(mut g) = self.last_session_handle.lock() {
                g.clone_from(&sess_handle);
            }
            let conn = self.conn.clone();
            let rp = req_path.clone();
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_millis(10));
                let mut res: HashMap<&str, Value<'_>> = HashMap::new();
                res.insert("session_handle", Value::from(sess_handle.as_str()));
                let _ = conn.emit_signal(
                    None::<&str>,
                    rp.as_str(),
                    "org.freedesktop.portal.Request",
                    "Response",
                    &(0_u32, res),
                );
            });
            OwnedObjectPath::try_from(req_path).unwrap()
        }

        fn select_devices(
            &self,
            #[zbus(header)] hdr: zbus::message::Header<'_>,
            session: zbus::zvariant::OwnedObjectPath,
            opts: HashMap<String, zbus::zvariant::OwnedValue>,
        ) -> zbus::zvariant::OwnedObjectPath {
            use zbus::zvariant::{OwnedObjectPath, Value};
            let _ = session;
            let sender = hdr.sender().map_or(":1.0", |s| s.as_str());
            let token = opts
                .get("handle_token")
                .and_then(|v| String::try_from(v.clone()).ok())
                .unwrap_or_else(|| "t".into());
            let has_stored = opts.contains_key("restore_token");
            let persistence = opts
                .get("persist_mode")
                .and_then(|value| u32::try_from(value).ok());
            let req_path = portal_request_object_path(sender, &token);
            let rc: u32 = if persistence != Some(2) {
                2
            } else if matches!(self.mode.load(Ordering::SeqCst), 2 | 3) && has_stored {
                self.saw_stored_token_rejection
                    .store(true, Ordering::SeqCst);
                2
            } else {
                0
            };
            let conn = self.conn.clone();
            let rp = req_path.clone();
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_millis(10));
                let res: HashMap<&str, Value<'_>> = HashMap::new();
                let _ = conn.emit_signal(
                    None::<&str>,
                    rp.as_str(),
                    "org.freedesktop.portal.Request",
                    "Response",
                    &(rc, res),
                );
            });
            OwnedObjectPath::try_from(req_path).unwrap()
        }

        fn start(
            &self,
            #[zbus(header)] hdr: zbus::message::Header<'_>,
            session: zbus::zvariant::OwnedObjectPath,
            parent: &str,
            opts: HashMap<String, zbus::zvariant::OwnedValue>,
        ) -> zbus::zvariant::OwnedObjectPath {
            use zbus::zvariant::{OwnedObjectPath, Value};
            let _ = (session, parent);
            let sender = hdr.sender().map_or(":1.0", |s| s.as_str());
            let token = opts
                .get("handle_token")
                .and_then(|v| String::try_from(v.clone()).ok())
                .unwrap_or_else(|| "t".into());
            let req_path = portal_request_object_path(sender, &token);
            let m = self.mode.load(Ordering::SeqCst);
            let conn = self.conn.clone();
            let rp = req_path.clone();
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_millis(10));
                if matches!(m, 1 | 3) {
                    let res: HashMap<&str, Value<'_>> = HashMap::new();
                    let _ = conn.emit_signal(
                        None::<&str>,
                        rp.as_str(),
                        "org.freedesktop.portal.Request",
                        "Response",
                        &(1_u32, res),
                    );
                    return;
                }
                let mut stream_props: HashMap<&str, Value<'_>> = HashMap::new();
                stream_props.insert("size", Value::from((1920_i32, 1080_i32)));
                stream_props.insert("position", Value::from((0_i32, 0_i32)));
                let streams: Vec<(u32, HashMap<&str, Value<'_>>)> = vec![(4242_u32, stream_props)];
                let mut res: HashMap<&str, Value<'_>> = HashMap::new();
                res.insert("streams", Value::from(streams));
                res.insert("restore_token", Value::from("tok-rotated-v2"));
                res.insert("devices", Value::from(3_u32));
                let _ = conn.emit_signal(
                    None::<&str>,
                    rp.as_str(),
                    "org.freedesktop.portal.Request",
                    "Response",
                    &(0_u32, res),
                );
            });
            OwnedObjectPath::try_from(req_path).unwrap()
        }

        #[zbus(name = "ConnectToEIS")]
        fn connect_to_eis(
            &self,
            session: zbus::zvariant::OwnedObjectPath,
            opts: HashMap<String, zbus::zvariant::OwnedValue>,
        ) -> zbus::fdo::Result<zbus::zvariant::Fd<'static>> {
            let _ = (session, opts);
            Err(zbus::fdo::Error::NotSupported(
                "no real EIS socket in isolated unit test".into(),
            ))
        }
    }

    #[cfg(target_os = "linux")]
    struct MockScreenCast {
        conn: zbus::blocking::Connection,
    }

    #[cfg(target_os = "linux")]
    #[expect(clippy::unused_self, reason = "D-Bus calls a method of an object")]
    #[zbus::interface(name = "org.freedesktop.portal.ScreenCast")]
    impl MockScreenCast {
        fn select_sources(
            &self,
            #[zbus(header)] hdr: zbus::message::Header<'_>,
            session: zbus::zvariant::OwnedObjectPath,
            opts: HashMap<String, zbus::zvariant::OwnedValue>,
        ) -> zbus::zvariant::OwnedObjectPath {
            use zbus::zvariant::{OwnedObjectPath, Value};
            let _ = session;
            let sender = hdr.sender().map_or(":1.0", |s| s.as_str());
            let token = opts
                .get("handle_token")
                .and_then(|v| String::try_from(v.clone()).ok())
                .unwrap_or_else(|| "t".into());
            let req_path = portal_request_object_path(sender, &token);
            let response =
                if opts.contains_key("persist_mode") || opts.contains_key("restore_token") {
                    2_u32
                } else {
                    0_u32
                };
            let conn = self.conn.clone();
            let rp = req_path.clone();
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_millis(10));
                let res: HashMap<&str, Value<'_>> = HashMap::new();
                let _ = conn.emit_signal(
                    None::<&str>,
                    rp.as_str(),
                    "org.freedesktop.portal.Request",
                    "Response",
                    &(response, res),
                );
            });
            OwnedObjectPath::try_from(req_path).unwrap()
        }

        #[zbus(name = "OpenPipeWireRemote")]
        fn open_pipewire_remote(
            &self,
            session: zbus::zvariant::OwnedObjectPath,
            opts: HashMap<String, zbus::zvariant::OwnedValue>,
        ) -> zbus::zvariant::OwnedFd {
            use std::os::fd::AsRawFd;
            let _ = (session, opts);
            let file = std::fs::File::open("/dev/null").unwrap();
            let std_fd: std::os::fd::OwnedFd = file.into();
            let _ = std_fd.as_raw_fd();
            std_fd.into()
        }
    }

    /// Real isolated Linux D-Bus integration test running a private `dbus-daemon --session`
    /// and a mock `org.freedesktop.portal.Desktop` service to prove end-to-end:
    /// 1. `CreateSession` awaits `Request::Response` and returns a real `session_handle` != request path.
    /// 2. `SelectDevices` + `SelectSources` + `Start` return real `pipewire_node_id = 4242` and
    ///    rotated `restore_token = "tok-rotated-v2"`.
    /// 3. `OpenPipeWireRemote` delivers a real file descriptor and `Session::Closed` flips `is_session_closed()`.
    /// 4. Rejected stored token (`response = 2`) clears `""` and retries interactively once.
    /// 5. User cancellation (`response = 1`) fails cleanly with zero streams.
    #[cfg(target_os = "linux")]
    #[test]
    fn real_private_dbus_portal_flow_rotation_rejection_and_cancel() {
        use std::process::{Command, Stdio};
        use zbus::blocking::connection::Builder;
        use zbus::zvariant::{ObjectPath, Value};

        let Some(dbus_bin) = crate::platform::linux::isolated::find_in_path("dbus-daemon") else {
            return;
        };
        let sock_path = std::env::temp_dir().join(format!(
            "lmx-portal-test-{}-{}.sock",
            std::process::id(),
            PORTAL_TOKEN_SEQ.fetch_add(1, Ordering::Relaxed)
        ));
        let _ = std::fs::remove_file(&sock_path);
        let addr = format!("unix:path={}", sock_path.display());
        let mut daemon = Command::new(dbus_bin)
            .args(["--session", "--nofork", &format!("--address={addr}")])
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn private dbus-daemon");

        for _ in 0..40 {
            if sock_path.exists() {
                break;
            }
            std::thread::sleep(Duration::from_millis(20));
        }

        // Shared portal behavior selector: 0 = grant, 1 = user cancel, 2 = reject stored token once then grant.
        let mode = Arc::new(AtomicU64::new(0));
        let last_session_handle = Arc::new(Mutex::new(String::new()));

        let srv_conn = Builder::address(addr.as_str())
            .unwrap()
            .name("org.freedesktop.portal.Desktop")
            .unwrap()
            .build()
            .expect("connect mock portal server");
        srv_conn
            .object_server()
            .at(
                "/org/freedesktop/portal/desktop",
                MockPortal {
                    conn: srv_conn.clone(),
                    mode: Arc::clone(&mode),
                    last_session_handle: Arc::clone(&last_session_handle),
                    saw_stored_token_rejection: AtomicBool::new(false),
                },
            )
            .unwrap();
        srv_conn
            .object_server()
            .at(
                "/org/freedesktop/portal/desktop",
                MockScreenCast {
                    conn: srv_conn.clone(),
                },
            )
            .unwrap();

        let cancel = AtomicBool::new(false);

        // Case 1: Grant with real session_handle, real PipeWire node_id 4242, rotated token, Session::Closed.
        let mut portal = WaylandPortalState::new("tok-old-v1".into());
        portal
            .start_combined_portal_session_on(Some(&addr), &cancel, Duration::from_secs(5))
            .expect("portal grant should succeed");
        let events = portal.drain_token_events();
        let sh = portal.session_handle_path.clone().unwrap();
        assert!(
            sh.contains("/session/"),
            "session_handle must be session path, got {sh}"
        );
        assert_eq!(portal.active_streams.len(), 1);
        assert_eq!(portal.active_streams[0].pipewire_node_id, 4242);
        assert_eq!(portal.stored_restore_token, "tok-rotated-v2");
        assert!(events.iter().any(|e| matches!(
            e,
            BackendEvent::PersistWaylandRestoreToken(t) if t == "tok-rotated-v2"
        )));
        assert!(!portal.is_session_closed());

        // Emit `org.freedesktop.portal.Session::Closed` from server and confirm client detects it!
        let closed_details: HashMap<&str, Value<'_>> = HashMap::new();
        let _ = srv_conn.emit_signal(
            None::<&str>,
            ObjectPath::try_from(sh.as_str()).unwrap(),
            "org.freedesktop.portal.Session",
            "Closed",
            &(closed_details,),
        );
        for _ in 0..30 {
            if portal.is_session_closed() {
                break;
            }
            std::thread::sleep(Duration::from_millis(10));
        }
        assert!(portal.is_session_closed());
        let _ = portal.teardown();

        // Case 2: Rejected stored token (response=2) clears "" and retries interactively once -> succeeds!
        mode.store(2, Ordering::SeqCst);
        let mut portal2 = WaylandPortalState::new("tok-stale".into());
        portal2
            .start_combined_portal_session_on(Some(&addr), &cancel, Duration::from_secs(5))
            .expect("interactive retry after rejected token should succeed");
        let evs2 = portal2.drain_token_events();
        assert!(evs2.iter().any(|e| matches!(
            e,
            BackendEvent::PersistWaylandRestoreToken(t) if t.is_empty()
        )));
        assert!(evs2.iter().any(|e| matches!(
            e,
            BackendEvent::PersistWaylandRestoreToken(t) if t == "tok-rotated-v2"
        )));
        let _ = portal2.teardown();

        // Case 3: User cancellation (response=1) fails cleanly with zero active session.
        mode.store(3, Ordering::SeqCst);
        let mut portal3 = WaylandPortalState::new("tok-rejected-before-cancel".into());
        let err = portal3
            .start_combined_portal_session_on(Some(&addr), &cancel, Duration::from_secs(5))
            .unwrap_err();
        assert!(err.contains("cancelled"));
        assert!(!portal3.has_active_session());
        assert!(matches!(portal3.drain_token_events().as_slice(),
            [BackendEvent::PersistWaylandRestoreToken(token)] if token.is_empty()));
        assert!(portal3.drain_token_events().is_empty());

        let _ = daemon.kill();
        let _ = daemon.wait();
        let _ = std::fs::remove_file(&sock_path);
    }
}
