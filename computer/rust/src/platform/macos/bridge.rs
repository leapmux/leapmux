//! Safe Rust FFI bindings to `native/macos_bridge.m` (Objective-C / macOS system frameworks).
//!
//! Every `unsafe` call validates pointers, copies owned buffers into Rust `Vec`/`String`,
//! and immediately releases C-allocated memory through `lmx_free_*`.

use std::ffi::{CStr, CString};
use std::os::raw::{c_char, c_void};

#[repr(C)]
#[derive(Clone, Copy, Debug, Default)]
pub struct LmxByteBuf {
    pub data: *mut u8,
    pub len: usize,
}

#[repr(C)]
#[derive(Default)]
pub struct LmxCursorImage {
    pub x: f64,
    pub y: f64,
    pub width: i32,
    pub height: i32,
    pub hotspot_x: i32,
    pub hotspot_y: i32,
    pub image_scale: f64,
    pub rgba: LmxByteBuf,
}

#[repr(C)]
#[derive(Debug)]
pub struct LmxEncodedVideoFrame {
    pub codec: i32,
    pub keyframe: bool,
    pub encoded_width: i32,
    pub encoded_height: i32,
    pub pts_us: i64,
    pub captured_unix_us: i64,
    pub data: LmxByteBuf,
    pub codec_config: LmxByteBuf,
    pub still_jpeg: LmxByteBuf,
}

impl Default for LmxEncodedVideoFrame {
    fn default() -> Self {
        Self {
            codec: 0,
            keyframe: false,
            encoded_width: 0,
            encoded_height: 0,
            pts_us: 0,
            captured_unix_us: 0,
            data: LmxByteBuf {
                data: std::ptr::null_mut(),
                len: 0,
            },
            codec_config: LmxByteBuf {
                data: std::ptr::null_mut(),
                len: 0,
            },
            still_jpeg: LmxByteBuf {
                data: std::ptr::null_mut(),
                len: 0,
            },
        }
    }
}

#[repr(C)]
#[derive(Debug)]
pub struct LmxEncodedAudioFrame {
    pub pts_us: i64,
    pub sample_rate: i32,
    pub channels: i32,
    pub opus_data: LmxByteBuf,
}

impl Default for LmxEncodedAudioFrame {
    fn default() -> Self {
        Self {
            pts_us: 0,
            sample_rate: 0,
            channels: 0,
            opus_data: LmxByteBuf {
                data: std::ptr::null_mut(),
                len: 0,
            },
        }
    }
}

#[repr(C)]
pub struct LmxDecodedStillFrame {
    pub offset_ms: i64,
    pub jpeg_data: LmxByteBuf,
}

#[repr(C)]
pub struct LmxDecodedStillList {
    pub frames: *mut LmxDecodedStillFrame,
    pub count: usize,
    pub failed: bool,
}

#[repr(C)]
pub struct LmxAuthorityInfo {
    pub screen_locked: bool,
    pub on_console: bool,
    pub display_asleep: bool,
    pub screen_recording_granted: bool,
    pub accessibility_granted: bool,
    pub accessibility_granted_for_some: bool,
    pub frontmost_pid: i32,
    pub frontmost_bundle_id: *mut c_char,
    pub frontmost_app_name: *mut c_char,
}

#[repr(C)]
pub struct LmxClipboardText {
    pub text: *mut c_char,
    pub concealed: bool,
}

#[repr(C)]
pub struct LmxWindowInfo {
    pub window_id: u32,
    pub pid: i32,
    pub layer: i32,
    pub app_id: *mut c_char,
    pub app_name: *mut c_char,
    pub title: *mut c_char,
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
}

#[repr(C)]
pub struct LmxWindowList {
    pub items: *mut LmxWindowInfo,
    pub count: usize,
}

#[repr(C)]
pub struct LmxAppInfo {
    pub pid: i32,
    pub app_id: *mut c_char,
    pub app_name: *mut c_char,
    pub regular: bool,
}

#[repr(C)]
pub struct LmxAppList {
    pub items: *mut LmxAppInfo,
    pub count: usize,
}

#[repr(C)]
pub struct LmxInstalledApp {
    pub path: *mut c_char,
    pub app_id: *mut c_char,
    pub app_name: *mut c_char,
}

/// Asks whether the session permits no further input.
#[repr(C)]
#[derive(Clone, Copy)]
pub struct LmxInputPermit {
    pub is_ended: unsafe extern "C" fn(context: *const c_void) -> bool,
    pub context: *const c_void,
}

/// What became of a menu path.
#[repr(C)]
pub struct LmxMenuResult {
    /// A value of `LmxMenuOutcome`.
    pub outcome: i32,
    pub level: usize,
    /// The titles that the level has, one in each line. Can be null.
    pub entries: *mut c_char,
}

#[repr(C)]
pub struct LmxAxNode {
    pub role: *mut c_char,
    pub subrole: *mut c_char,
    pub title: *mut c_char,
    pub value: *mut c_char,
    pub has_value: bool,
    pub app_id: *mut c_char,
    pub app_name: *mut c_char,
    pub pid: i32,
    pub is_remote: bool,
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
    pub clip_x: f64,
    pub clip_y: f64,
    pub clip_width: f64,
    pub clip_height: f64,
    pub in_web_area: bool,
    pub in_row: bool,
    pub window_title: *mut c_char,
    pub window_x: f64,
    pub window_y: f64,
    pub window_width: f64,
    pub window_height: f64,
    pub element: *const c_void,
}

impl Default for LmxAxNode {
    fn default() -> Self {
        Self {
            role: std::ptr::null_mut(),
            subrole: std::ptr::null_mut(),
            title: std::ptr::null_mut(),
            value: std::ptr::null_mut(),
            has_value: false,
            app_id: std::ptr::null_mut(),
            app_name: std::ptr::null_mut(),
            pid: 0,
            is_remote: false,
            x: 0.0,
            y: 0.0,
            width: 0.0,
            height: 0.0,
            clip_x: 0.0,
            clip_y: 0.0,
            clip_width: 0.0,
            clip_height: 0.0,
            in_web_area: false,
            in_row: false,
            window_title: std::ptr::null_mut(),
            window_x: 0.0,
            window_y: 0.0,
            window_width: 0.0,
            window_height: 0.0,
            element: std::ptr::null(),
        }
    }
}

#[repr(C)]
pub struct LmxAxNodeList {
    pub items: *mut LmxAxNode,
    pub count: usize,
    pub truncated: bool,
    pub unanswered: bool,
}

/// Which elements a walk of a tree puts into its list.
#[repr(C)]
pub struct LmxAxSearch {
    pub max_nodes: usize,
    pub max_read: usize,
    pub keeps: unsafe extern "C" fn(node: *const LmxAxNode, context: *const c_void) -> bool,
    pub context: *const c_void,
}

/// Gets each press of the stop shortcut, on the thread of the event tap.
pub type LmxStopCallback = unsafe extern "C" fn(context: *const c_void);

#[repr(C)]
pub struct LmxInputMonitor {
    _private: [u8; 0],
}

#[cfg(test)]
#[repr(C)]
#[derive(Clone, Copy, Default)]
pub struct LmxInputEvent {
    pub event_type: u32,
    pub tag: i64,
    pub keycode: i64,
    pub flags: u64,
}

#[repr(C)]
pub struct LmxVtEncoder {
    _private: [u8; 0],
}

#[repr(C)]
pub struct LmxCaptureStream {
    _private: [u8; 0],
}

#[repr(C)]
pub struct LmxPictureSource {
    _private: [u8; 0],
}

#[repr(C)]
pub struct LmxPicture {
    _private: [u8; 0],
}

#[repr(C)]
pub struct LmxHudWindow {
    _private: [u8; 0],
}

#[cfg(test)]
#[repr(C)]
#[derive(Clone, Copy)]
pub struct LmxTestSound {
    pub channels: i32,
    pub frames: i32,
    pub is_float: bool,
    pub is_planar: bool,
}

#[repr(C)]
pub struct LmxHudPicture {
    pub scale: f64,
    pub border: i32,
    pub accent: [u8; 3],
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    pub pixels: *const u32,
}

#[cfg(test)]
#[repr(C)]
pub struct LmxTestHudState {
    pub visible: bool,
    pub private_entry: bool,
    pub can_hide: bool,
    pub takes_mouse_events: bool,
    pub is_shared: bool,
    pub is_accessible: bool,
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
    pub text: *mut c_char,
}

extern "C" {
    pub fn lmx_free_bytes(buf: LmxByteBuf);
    pub fn lmx_free_string(s: *mut c_char);
    pub fn lmx_free_encoded_video_frame(frame: *mut LmxEncodedVideoFrame);
    pub fn lmx_free_encoded_audio_frame(frame: *mut LmxEncodedAudioFrame);
    pub fn lmx_free_decoded_still_list(list: *mut LmxDecodedStillList);
    pub fn lmx_free_authority_info(info: *mut LmxAuthorityInfo);
    pub fn lmx_free_clipboard_text(content: *mut LmxClipboardText);
    pub fn lmx_free_window_list(list: *mut LmxWindowList);
    pub fn lmx_free_app_list(list: *mut LmxAppList);
    pub fn lmx_free_ax_node(node: *mut LmxAxNode);
    pub fn lmx_free_ax_node_list(list: *mut LmxAxNodeList);
    pub fn lmx_free_installed_app(app: *mut LmxInstalledApp);

    pub fn lmx_macos_probe_hw_encoders() -> u32;

    pub fn lmx_macos_request_screen_recording();
    pub fn lmx_macos_query_authority() -> LmxAuthorityInfo;
    pub fn lmx_macos_screen_recording_granted() -> bool;
    pub fn lmx_macos_ax_is_trusted() -> bool;
    pub fn lmx_macos_version(major: *mut i32, minor: *mut i32);

    pub fn lmx_macos_display_keep_on() -> u32;
    pub fn lmx_macos_display_report_activity(last: u32) -> u32;
    pub fn lmx_macos_assertion_release(assertion: u32);

    pub fn lmx_macos_input_monitor_start(
        synthetic_tag: i64,
        on_stop: LmxStopCallback,
        context: *const c_void,
    ) -> *mut LmxInputMonitor;
    pub fn lmx_macos_input_monitor_set_hotkey(mon: *mut LmxInputMonitor, chord: u32);
    pub fn lmx_macos_input_monitor_is_off(mon: *mut LmxInputMonitor) -> bool;
    pub fn lmx_macos_input_monitor_stop(mon: *mut LmxInputMonitor);

    pub fn lmx_macos_copy_keyboard_layout(keyboard_type: *mut u32) -> LmxByteBuf;
    pub fn lmx_macos_layout_character(
        layout: *const u8,
        keyboard_type: u32,
        keycode: u16,
        modifier_state: u32,
    ) -> u16;

    pub fn lmx_macos_clipboard_read() -> LmxClipboardText;
    pub fn lmx_macos_clipboard_write(utf8_text: *const c_char) -> bool;
    pub fn lmx_macos_paste_text_preserving_clipboard(
        utf8_text: *const c_char,
        paste_keycode: u16,
        synthetic_tag: i64,
    ) -> bool;

    pub fn lmx_macos_list_windows() -> LmxWindowList;
    pub fn lmx_macos_keyboard_pid() -> i32;
    pub fn lmx_macos_list_apps(keyboard_pid: i32) -> LmxAppList;
    pub fn lmx_macos_focus_app(pid: i32) -> bool;
    pub fn lmx_macos_quit_app(pid: i32) -> bool;
    pub fn lmx_macos_find_installed_app(
        app_id_or_name: *const c_char,
        directories: *const *const c_char,
        directory_count: usize,
    ) -> LmxInstalledApp;
    pub fn lmx_macos_application_directories() -> *mut c_char;
    pub fn lmx_macos_open_app(path: *const c_char) -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_window_match(
        title: *const c_char,
        names: *const *const c_char,
        count: usize,
    ) -> isize;
    pub fn lmx_macos_window_action(
        cg_window_id: u32,
        pid: i32,
        action: i32,
        x: f64,
        y: f64,
        permit: LmxInputPermit,
    ) -> bool;
    pub fn lmx_macos_select_menu_item(
        pid: i32,
        path: *const *const c_char,
        count: usize,
        permit: LmxInputPermit,
    ) -> LmxMenuResult;
    #[cfg(test)]
    pub fn lmx_macos_test_changes_ask(permit: LmxInputPermit) -> bool;

    pub fn lmx_macos_ax_snapshot(pid: i32, search: LmxAxSearch) -> LmxAxNodeList;
    pub fn lmx_macos_ax_set_app_attribute(pid: i32, attribute: *const c_char, enabled: bool)
        -> i32;
    pub fn lmx_macos_ax_hit(x: f64, y: f64, pid: i32, max_nodes: usize) -> LmxAxNodeList;
    pub fn lmx_macos_ax_retain(element: *const c_void) -> *const c_void;
    pub fn lmx_macos_ax_release(element: *const c_void);
    pub fn lmx_macos_ax_is_same(one: *const c_void, other: *const c_void) -> bool;
    /// Returns a value of `LmxAxState`.
    pub fn lmx_macos_ax_read(element: *const c_void, app_pid: i32, out: *mut LmxAxNode) -> i32;
    pub fn lmx_macos_ax_set_value(element: *const c_void, value: *const c_char) -> bool;
    pub fn lmx_macos_ax_set_focus(element: *const c_void) -> bool;
    pub fn lmx_macos_ax_has_focus(element: *const c_void) -> bool;
    pub fn lmx_macos_ax_date_parts(
        element: *const c_void,
        pid: i32,
        pattern: *mut *mut c_char,
    ) -> LmxAxNodeList;
    pub fn lmx_macos_ax_range(element: *const c_void, low: *mut u32, high: *mut u32) -> bool;

    pub fn lmx_macos_ax_inside(element: *const c_void, root: *const c_void) -> bool;
    pub fn lmx_macos_ax_reveal(element: *const c_void, permit: LmxInputPermit) -> bool;
    pub fn lmx_macos_ax_parent_label(element: *const c_void) -> *mut c_char;
    pub fn lmx_macos_ax_select_all(element: *const c_void, length: usize) -> bool;
    pub fn lmx_macos_ax_all_selected(
        element: *const c_void,
        length: usize,
        selected: *mut bool,
    ) -> bool;
    pub fn lmx_macos_ax_page_at(app_pid: i32, x: f64, y: f64) -> *mut c_char;
    /// Returns a value of `LmxAxState`.
    pub fn lmx_macos_ax_page_of(element: *const c_void, address: *mut *mut c_char) -> i32;
    #[cfg(test)]
    pub fn lmx_macos_test_outermost_page(
        roles: *const *const c_char,
        addresses: *const *const c_char,
        count: usize,
    ) -> *mut c_char;

    #[cfg(test)]
    pub fn lmx_macos_render_synthetic_text_png(
        text: *const c_char,
        width: i32,
        height: i32,
    ) -> LmxByteBuf;

    pub fn lmx_macos_vt_encoder_create(
        width: i32,
        height: i32,
        codec: i32,
        target_fps: i32,
        bitrate_kbps: i32,
    ) -> *mut LmxVtEncoder;
    pub fn lmx_macos_vt_encoder_transcode_jpeg(
        enc: *mut LmxVtEncoder,
        jpeg: *const u8,
        jpeg_len: usize,
        pts_us: i64,
        force_keyframe: bool,
        fit_width: i32,
        fit_height: i32,
        out_frame: *mut LmxEncodedVideoFrame,
    ) -> bool;
    pub fn lmx_macos_vt_encoder_destroy(enc: *mut LmxVtEncoder);

    #[cfg(test)]
    pub fn lmx_macos_cmtime_to_us(value: i64, timescale: i32) -> i64;
    #[cfg(test)]
    pub fn lmx_macos_test_stream_stop_drains_recording_and_clears_owner() -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_count_due_pictures(times_us: *const i64, count: usize, fps: i32)
        -> usize;
    #[cfg(test)]
    pub fn lmx_macos_test_annexb_of_segments(
        first: *const u8,
        first_len: usize,
        second: *const u8,
        second_len: usize,
    ) -> LmxByteBuf;
    #[cfg(test)]
    pub fn lmx_macos_test_vt_encoder_break_session(enc: *mut LmxVtEncoder);
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_break_encoders(stream: *mut LmxCaptureStream);
    #[cfg(test)]
    pub fn lmx_macos_test_session_dictionary(
        present: bool,
        on_console: i32,
        locked: i32,
    ) -> LmxAuthorityInfo;
    #[cfg(test)]
    pub fn lmx_macos_is_stop_key(keycode: i64, flags: u64, chord: u32) -> bool;
    #[cfg(test)]
    pub fn lmx_macos_is_local_stop(event: LmxInputEvent, synthetic_tag: i64, chord: u32) -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_input_monitor_create(
        synthetic_tag: i64,
        is_off: bool,
        on_stop: LmxStopCallback,
        context: *const c_void,
    ) -> *mut LmxInputMonitor;
    #[cfg(test)]
    pub fn lmx_macos_test_input_monitor_receive(mon: *mut LmxInputMonitor, event: LmxInputEvent);
    #[cfg(test)]
    pub fn lmx_macos_test_trust_options_are_the_ones_of_the_sdk() -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_watched_events() -> u64;
    #[cfg(test)]
    pub fn lmx_macos_test_input_monitor_stop_waits_for_the_callback() -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_clipboard_text(text: *const c_char, concealed: bool) -> LmxClipboardText;
    #[cfg(test)]
    pub fn lmx_macos_test_clipboard_copy_keeps_every_type() -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_ax_walk_with_errors(
        element_error: i32,
        children_error: i32,
        search: LmxAxSearch,
    ) -> LmxAxNodeList;
    #[cfg(test)]
    pub fn lmx_macos_test_ax_walk(
        depth: i32,
        children: i32,
        search: LmxAxSearch,
        read_us: i32,
        limit_ms: i32,
    ) -> LmxAxNodeList;
    #[cfg(test)]
    pub fn lmx_macos_test_ax_node(
        role: *const c_char,
        title: *const c_char,
        value: f64,
        is_boolean: bool,
        out: *mut LmxAxNode,
    );
    #[cfg(test)]
    pub fn lmx_macos_test_child_clip(parent: *const LmxAxNode, child: *mut LmxAxNode);
    #[cfg(test)]
    pub fn lmx_macos_test_ax_place(parents: *const LmxAxNode, count: usize, node: *mut LmxAxNode);
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_create() -> *mut LmxCaptureStream;
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_push_picture(
        stream: *mut LmxCaptureStream,
        width: i32,
        height: i32,
    );
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_report_stop(stream: *mut LmxCaptureStream, code: i64);
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_report_status(
        stream: *mut LmxCaptureStream,
        status: i32,
    ) -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_push_lines(
        stream: *mut LmxCaptureStream,
        width: i32,
        height: i32,
    );
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_push_display_p3(
        stream: *mut LmxCaptureStream,
        width: i32,
        height: i32,
        red: u8,
        green: u8,
        blue: u8,
    );
    #[cfg(test)]
    pub fn lmx_macos_test_decode_pixel(
        keyframe: *const u8,
        len: usize,
        column: i32,
        row: i32,
        out_ycbcr: *mut u8,
    ) -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stream_push_audio(
        stream: *mut LmxCaptureStream,
        sound: LmxTestSound,
        pts_us: i64,
    );
    #[cfg(test)]
    pub fn lmx_macos_test_stereo_pcm(sound: LmxTestSound) -> LmxByteBuf;
    #[cfg(test)]
    pub fn lmx_macos_test_capture_hides_the_pointer() -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_capture_gives_srgb() -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_picture_source_takes_a_size() -> bool;
    #[cfg(test)]
    pub fn lmx_macos_test_capture_stop_frees_its_queues() -> bool;

    pub fn lmx_macos_decode_mp4_frames(
        mp4_path: *const c_char,
        start_offset_ms: i64,
        max_frames: i32,
        target_fps: i32,
        limit_ms: i64,
    ) -> LmxDecodedStillList;
    #[cfg(test)]
    pub fn lmx_macos_write_synthetic_mp4(
        mp4_path: *const c_char,
        width: i32,
        height: i32,
        frame_count: i32,
        fps: i32,
    ) -> bool;
    #[cfg(test)]
    pub fn lmx_macos_encode_rgba_to_jpeg(
        rgba: *const u8,
        width: i32,
        height: i32,
        quality: f32,
    ) -> LmxByteBuf;

    pub fn lmx_macos_capture_start(
        cg_display_id: u32,
        codec: i32,
        target_fps: i32,
        bitrate_kbps: i32,
        capture_audio: bool,
        width: i32,
        height: i32,
        out_hides_companion: *mut bool,
    ) -> *mut LmxCaptureStream;
    pub fn lmx_macos_capture_update_filter(
        stream: *mut LmxCaptureStream,
        out_hides_companion: *mut bool,
    ) -> bool;
    pub fn lmx_macos_capture_update_config(
        stream: *mut LmxCaptureStream,
        capture_audio: bool,
        max_fps: i32,
        width: i32,
        height: i32,
    ) -> bool;
    pub fn lmx_macos_capture_discard_audio(stream: *mut LmxCaptureStream);
    pub fn lmx_macos_capture_stop_code(stream: *mut LmxCaptureStream) -> i64;
    pub fn lmx_macos_capture_picture_state(stream: *mut LmxCaptureStream) -> i32;
    pub fn lmx_macos_capture_start_recording(
        stream: *mut LmxCaptureStream,
        keyframe_interval_ms: i32,
        width: i32,
        height: i32,
    ) -> bool;
    pub fn lmx_macos_capture_stop_recording(stream: *mut LmxCaptureStream);
    pub fn lmx_macos_capture_pop_video(
        stream: *mut LmxCaptureStream,
        out_frame: *mut LmxEncodedVideoFrame,
    ) -> bool;
    pub fn lmx_macos_capture_pop_recording_video(
        stream: *mut LmxCaptureStream,
        out_frame: *mut LmxEncodedVideoFrame,
    ) -> bool;
    pub fn lmx_macos_capture_pop_audio(
        stream: *mut LmxCaptureStream,
        out_frame: *mut LmxEncodedAudioFrame,
    ) -> bool;
    pub fn lmx_macos_read_cursor_image(out: *mut LmxCursorImage) -> bool;
    pub fn lmx_macos_capture_settled_picture(stream: *mut LmxCaptureStream) -> *mut LmxPicture;
    pub fn lmx_macos_capture_last_picture_size(
        stream: *mut LmxCaptureStream,
        width: *mut i32,
        height: *mut i32,
    ) -> bool;
    pub fn lmx_macos_capture_take_damage(stream: *mut LmxCaptureStream) -> bool;
    pub fn lmx_macos_capture_set_live_codec(stream: *mut LmxCaptureStream, codec: i32);
    pub fn lmx_macos_capture_set_live_rate(
        stream: *mut LmxCaptureStream,
        fps: i32,
        bitrate_kbps: i32,
        jpeg_quality: f32,
    );
    pub fn lmx_macos_capture_set_flow_budget(
        stream: *mut LmxCaptureStream,
        allow_encode: bool,
        force_keyframe: bool,
    );
    pub fn lmx_macos_capture_stop(stream: *mut LmxCaptureStream);

    pub fn lmx_macos_check_direct_access() -> bool;
    pub fn lmx_macos_picture_source_open(
        cg_display_id: u32,
        all_pixels: bool,
    ) -> *mut LmxPictureSource;
    pub fn lmx_macos_picture_source_set_size(
        source: *mut LmxPictureSource,
        width: i32,
        height: i32,
    );
    pub fn lmx_macos_picture_source_capture(source: *mut LmxPictureSource) -> *mut LmxPicture;
    pub fn lmx_macos_picture_source_close(source: *mut LmxPictureSource);
    pub fn lmx_macos_picture_pixels(
        picture: *const LmxPicture,
        out_width: *mut i32,
        out_height: *mut i32,
    ) -> LmxByteBuf;
    pub fn lmx_macos_picture_free(picture: *mut LmxPicture);
    #[cfg(test)]
    pub fn lmx_macos_test_picture_size(
        points_wide: f64,
        points_high: f64,
        pixels_per_point: f32,
        all_pixels: bool,
        width: *mut usize,
        height: *mut usize,
    );
    #[cfg(test)]
    pub fn lmx_macos_test_picture(image: *const u8, len: usize) -> *mut LmxPicture;

    pub fn lmx_macos_appkit_run_main_loop();
    pub fn lmx_macos_appkit_stop_main_loop();
    pub fn lmx_macos_hud_create() -> *mut LmxHudWindow;
    pub fn lmx_macos_hud_letters(
        text: *const c_char,
        semibold: bool,
        size: f64,
        tracking: f64,
        height: i32,
        pixels: *mut u32,
        count: usize,
    ) -> i32;
    pub fn lmx_macos_hud_show(
        hud: *mut LmxHudWindow,
        x: f64,
        y: f64,
        width: f64,
        height: f64,
        private_entry: bool,
        text: *const c_char,
        picture: *const LmxHudPicture,
    );
    pub fn lmx_macos_hud_hide(hud: *mut LmxHudWindow);
    pub fn lmx_macos_hud_is_shown(hud: *mut LmxHudWindow) -> bool;
    pub fn lmx_macos_hud_destroy(hud: *mut LmxHudWindow);
    #[cfg(test)]
    pub fn lmx_macos_test_hud_create() -> *mut LmxHudWindow;
    #[cfg(test)]
    pub fn lmx_macos_test_hud_state(hud: *mut LmxHudWindow) -> LmxTestHudState;
    #[cfg(test)]
    pub fn lmx_macos_test_hud_outlives_its_queued_updates() -> bool;
}

/// Copies a nullable C string into a Rust `String`.
#[must_use]
pub(crate) fn cstr_to_string(ptr: *const c_char) -> String {
    if ptr.is_null() {
        return String::new();
    }
    // SAFETY: Caller passes a valid NUL-terminated C string returned by `macos_bridge.m`.
    unsafe { CStr::from_ptr(ptr) }
        .to_string_lossy()
        .into_owned()
}

/// Copies a list of the bridge, which can be null when it is empty.
///
/// # Safety
/// `items` must be null or point to `count` initialized items.
pub(crate) unsafe fn copy_items<T, U>(
    items: *const T,
    count: usize,
    copy: impl FnMut(&T) -> U,
) -> Vec<U> {
    if items.is_null() {
        return Vec::new();
    }
    // SAFETY: The caller guarantees the number of the items.
    unsafe { std::slice::from_raw_parts(items, count) }
        .iter()
        .map(copy)
        .collect()
}

/// Copies a `LmxByteBuf` into an owned `Vec<u8>` without freeing `buf`.
#[must_use]
pub fn byte_buf_to_vec(buf: LmxByteBuf) -> Vec<u8> {
    if buf.data.is_null() || buf.len == 0 {
        return Vec::new();
    }
    // SAFETY: `buf.data` is valid for `buf.len` bytes as returned by `macos_bridge.m`.
    unsafe { std::slice::from_raw_parts(buf.data, buf.len) }.to_vec()
}

/// Copies a `LmxByteBuf` into a `Vec<u8>` and frees the C allocation.
#[must_use]
pub fn take_byte_buf(buf: LmxByteBuf) -> Vec<u8> {
    let out = byte_buf_to_vec(buf);
    // SAFETY: `buf` was allocated by `macos_bridge.m` and is freed once here.
    unsafe { lmx_free_bytes(buf) };
    out
}

/// Converts a Rust `&str` to a `CString`, removing interior NUL bytes.
#[must_use]
pub fn to_cstring_lossy(s: &str) -> CString {
    CString::new(s.replace('\0', "")).unwrap_or_default()
}
