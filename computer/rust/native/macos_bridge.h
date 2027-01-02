#ifndef LEAPMUX_MACOS_BRIDGE_H
#define LEAPMUX_MACOS_BRIDGE_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    uint8_t *data;
    size_t len;
} LmxByteBuf;

typedef struct {
    double x;
    double y;
    int32_t width;
    int32_t height;
    int32_t hotspot_x;
    int32_t hotspot_y;
    double image_scale; // Pixels of rgba in one point of the desktop. 0 without an image.
    LmxByteBuf rgba;
} LmxCursorImage;

typedef struct {
    int32_t codec; // 1=H264, 3=HEVC_444, 5=JPEG
    bool keyframe;
    int32_t encoded_width;
    int32_t encoded_height;
    int64_t pts_us;
    int64_t captured_unix_us;
    LmxByteBuf data;
    LmxByteBuf codec_config;
    LmxByteBuf still_jpeg; // Only for a keyframe of a recording.
} LmxEncodedVideoFrame;

typedef struct {
    int64_t pts_us;
    int32_t sample_rate;
    int32_t channels;
    LmxByteBuf opus_data;
} LmxEncodedAudioFrame;

typedef struct {
    int64_t offset_ms;
    LmxByteBuf jpeg_data;
} LmxDecodedStillFrame;

typedef struct {
    LmxDecodedStillFrame *frames;
    size_t count;
    bool failed; // The reader could not read the file, or stopped at a damaged part of it.
} LmxDecodedStillList;

typedef struct {
    bool screen_locked;
    bool on_console;
    bool display_asleep;
    bool screen_recording_granted;
    bool accessibility_granted; // For all applications.
    bool accessibility_granted_for_some; // For all applications, or for single ones.
    int32_t frontmost_pid; // 0 without an active application.
    char *frontmost_bundle_id;
    char *frontmost_app_name;
} LmxAuthorityInfo;

typedef struct {
    char *text;     // Empty when the content is confidential.
    bool concealed; // The writer marked the content as confidential.
} LmxClipboardText;

typedef struct {
    uint32_t window_id;
    int32_t pid;
    int32_t layer; // CGWindowLevel. 0 is an ordinary window.
    char *app_id;
    char *app_name;
    char *title;
    double x;
    double y;
    double width;
    double height;
} LmxWindowInfo;

typedef struct {
    LmxWindowInfo *items;
    size_t count;
} LmxWindowList;

typedef struct {
    int32_t pid;
    char *app_id;
    char *app_name;
    bool regular; // The application has a Dock icon. Agents and helpers do not have one.
} LmxAppInfo;

typedef struct {
    LmxAppInfo *items;
    size_t count;
} LmxAppList;

typedef struct {
    char *path; // NULL when no application was found.
    char *app_id;
    char *app_name;
} LmxInstalledApp;

typedef struct {
    char *role;
    char *subrole;
    char *title;
    char *value;
    bool has_value; // The element gives a value that is no secret, also an empty one.
    char *app_id;
    char *app_name;
    int32_t pid;    // The application that shows the element.
    bool is_remote; // Another process draws the element, as the one of a page in Safari.
    double x;
    double y;
    double width;
    double height;
    // The area that can show the element: its window, without the parts that a scroll area hides.
    double clip_x;
    double clip_y;
    double clip_width;
    double clip_height;
    bool in_web_area; // A parent has the role AXWebArea.
    // Only `lmx_macos_ax_read` gives the rest. Whether the element is a row of a list, or a part of one.
    bool in_row;
    // The window, sheet, popover or menu that shows the element.
    char *window_title;
    double window_x;
    double window_y;
    double window_width;
    double window_height;
    // The element for the functions below. The node owns it.
    const void *element;
} LmxAxNode;

typedef struct {
    LmxAxNode *items;
    size_t count;
    bool truncated;  // The application has more elements: a limit ended the walk, or no element answered.
    bool unanswered; // A question got no answer, so elements can be missing. `truncated` is true then.
} LmxAxNodeList;

// Memory release helpers
void lmx_free_bytes(LmxByteBuf buf);
void lmx_free_string(char *s);
void lmx_free_encoded_video_frame(LmxEncodedVideoFrame *frame);
void lmx_free_encoded_audio_frame(LmxEncodedAudioFrame *frame);
void lmx_free_decoded_still_list(LmxDecodedStillList *list);
void lmx_free_authority_info(LmxAuthorityInfo *info);
void lmx_free_clipboard_text(LmxClipboardText *content);
void lmx_free_window_list(LmxWindowList *list);
void lmx_free_app_list(LmxAppList *list);
void lmx_free_ax_node(LmxAxNode *node);
void lmx_free_ax_node_list(LmxAxNodeList *list);
void lmx_free_installed_app(LmxInstalledApp *app);

// Hardware encoder probe (queries real VTCopyVideoEncoderList)
// Bitmask: bit 0 = H264 HW, bit 1 = HEVC HW, bit 2 = HEVC 4:4:4
uint32_t lmx_macos_probe_hw_encoders(void);

// Authority & permissions
void lmx_macos_request_screen_recording(void);
LmxAuthorityInfo lmx_macos_query_authority(void);
// Whether this process has the Screen Recording permission.
bool lmx_macos_screen_recording_granted(void);
// Whether this process has the Accessibility permission for all applications.
bool lmx_macos_ax_is_trusted(void);
void lmx_macos_version(int32_t *major, int32_t *minor);

// The display. Each function takes and returns the ID of a power assertion, and 0 stands for none. macOS
// ends the assertions of a process with the process.
//
// Keeps the display on until `lmx_macos_assertion_release`. It turns on no display that sleeps.
uint32_t lmx_macos_display_keep_on(void);
// Reports an activity of a remote user, which turns the display on. `last` is the result of the last call.
// Only a new assertion turns it on, so release the last one first when the display sleeps.
uint32_t lmx_macos_display_report_activity(uint32_t last);
void lmx_macos_assertion_release(uint32_t assertion);

// A passive CGEventTap that reports the stop shortcut
typedef struct LmxInputMonitor LmxInputMonitor;
// Gets each press of the stop shortcut by the local user, on the thread of the event tap. macOS turns
// off a tap that answers late, so the function must not wait.
typedef void (*LmxStopCallback)(const void *context);
// Returns NULL when macOS does not turn the event tap on. `context` must live until the stop of the
// monitor returns.
LmxInputMonitor *lmx_macos_input_monitor_start(int64_t synthetic_tag, LmxStopCallback on_stop, const void *context);
void lmx_macos_input_monitor_set_hotkey(LmxInputMonitor *mon, uint32_t chord);
// Whether a pressed key is a stop shortcut: Escape with its modifiers. `flags` holds the
// CGEventFlags, and `chord` the number of the configured shortcut.
bool lmx_macos_is_stop_key(int64_t keycode, uint64_t flags, uint32_t chord);
typedef struct {
    uint32_t type; // CGEventType
    int64_t tag;   // kCGEventSourceUserData
    int64_t keycode;
    uint64_t flags; // CGEventFlags
} LmxInputEvent;
// Whether an event is a press of the stop shortcut by the local user. The input of LeapMux has the tag
// `synthetic_tag`.
bool lmx_macos_is_local_stop(LmxInputEvent event, int64_t synthetic_tag, uint32_t chord);
// Whether the event tap is off and macOS does not turn it on again. Nothing then watches for the stop
// shortcut.
bool lmx_macos_input_monitor_is_off(LmxInputMonitor *mon);
// Returns after the thread of the event tap ended, so no callback uses the monitor any more.
void lmx_macos_input_monitor_stop(LmxInputMonitor *mon);

// The 'uchr' data of the active keyboard layout, or no bytes for a layout without them.
LmxByteBuf lmx_macos_copy_keyboard_layout(uint32_t *keyboard_type);
// The UTF-16 unit that a key gives in `layout`, or 0. `modifier_state` holds the Carbon modifiers
// shifted right by 8 bits, as UCKeyTranslate takes them. Reads only the arguments.
uint16_t lmx_macos_layout_character(
    const uint8_t *layout,
    uint32_t keyboard_type,
    uint16_t keycode,
    uint32_t modifier_state
);

// Clipboard read/write + save/paste/restore fallback
LmxClipboardText lmx_macos_clipboard_read(void);
bool lmx_macos_clipboard_write(const char *utf8_text);
// Pastes through the clipboard and restores each item of it. Returns false, and changes nothing,
// when the clipboard holds confidential content or refuses the text.
bool lmx_macos_paste_text_preserving_clipboard(
    const char *utf8_text,
    uint16_t paste_keycode,
    int64_t synthetic_tag
);

// Window & App enumeration
// Every window on the screen at every level, front to back.
LmxWindowList lmx_macos_list_windows(void);
// Every running application, also agents and helpers.
int32_t lmx_macos_keyboard_pid(void);
LmxAppList lmx_macos_list_apps(int32_t keyboard_pid);
bool lmx_macos_focus_app(int32_t pid);
bool lmx_macos_quit_app(int32_t pid);
// Finds an ordinary application by its bundle ID, or as `<name>.app` in one of `directories`.
// Starts nothing.
LmxInstalledApp lmx_macos_find_installed_app(
    const char *app_id_or_name,
    const char *const *directories,
    size_t directory_count
);
// The directories in which macOS keeps applications, one in each line.
char *lmx_macos_application_directories(void);
// Starts the application with this path, or activates it when it runs.
bool lmx_macos_open_app(const char *path);
typedef enum {
    LmxWindowFocus = 0,
    LmxWindowMove = 1,   // The point is the new top left corner.
    LmxWindowResize = 2, // The point holds the new width and height.
    LmxWindowClose = 3,
} LmxWindowAction;
// Asks whether the session permits no further input. A function that reads before it changes something
// asks it directly before the change.
typedef struct {
    bool (*is_ended)(const void *context);
    const void *context;
} LmxInputPermit;
ptrdiff_t lmx_macos_test_window_match(const char *title, const char *const *names, size_t count);
bool lmx_macos_window_action(
    uint32_t cg_window_id,
    int32_t pid,
    LmxWindowAction action,
    double x,
    double y,
    LmxInputPermit permit
);
typedef enum {
    LmxMenuSelected = 0,
    LmxMenuNoBar = 1,
    LmxMenuNoEntry = 2,
    LmxMenuSeveralEntries = 3,
    LmxMenuNoAnswer = 4,
    LmxMenuNotRun = 5,
} LmxMenuOutcome;
typedef struct {
    LmxMenuOutcome outcome;
    size_t level;  // The position in the path of a missing entry, or of one that is there several times.
    char *entries; // For LmxMenuNoEntry: the titles that the level has, one in each line.
} LmxMenuResult;
// Selects a menu item of the active application. Changes nothing when `pid` is not active any more.
LmxMenuResult lmx_macos_select_menu_item(int32_t pid, const char *const *path, size_t count, LmxInputPermit permit);
// Whether both kinds of a change through Accessibility ask `permit`, which must have ended. Changes nothing.
bool lmx_macos_test_changes_ask(LmxInputPermit permit);

// Accessibility. Each function ends within about 2 seconds, also when the application does not answer.
//
// Which elements a walk of a tree puts into its list.
typedef struct {
    size_t max_nodes; // The list holds at most this number of elements.
    size_t max_read;  // The walk reads at most this number of elements.
    bool (*keeps)(const LmxAxNode *node, const void *context);
    const void *context;
} LmxAxSearch;
// Reads the focused window of an application, or the application when it has none.
LmxAxNodeList lmx_macos_ax_snapshot(int32_t pid, LmxAxSearch search);
// Switches an attribute that makes an application build its accessibility tree. Returns 0 when the
// application refused it, 1 when the value changed, and 2 when the attribute had the value already,
// for example because a screen reader runs.
int32_t lmx_macos_ax_set_app_attribute(int32_t pid, const char *attribute, bool enabled);
// Reads the element that an application shows at a point, and then its parents. The list is empty when
// it shows none.
LmxAxNodeList lmx_macos_ax_hit(double x, double y, int32_t pid, size_t max_nodes);

// An element stays the same one while it moves or changes. A caller can keep it, and releases it then.
const void *lmx_macos_ax_retain(const void *element);
void lmx_macos_ax_release(const void *element);
bool lmx_macos_ax_is_same(const void *one, const void *other);
typedef enum {
    LmxAxSilent = 0, // The application does not answer.
    LmxAxPresent = 1,
    LmxAxGone = 2,
} LmxAxState;
// Reads an element of the application `app_pid` again. Only for `LmxAxPresent`, `out` describes it, and
// `lmx_free_ax_node` frees it.
LmxAxState lmx_macos_ax_read(const void *element, int32_t app_pid, LmxAxNode *out);
bool lmx_macos_ax_set_value(const void *element, const char *value);
bool lmx_macos_ax_set_focus(const void *element);
// The address of the web page that an application shows at a point, or NULL. `lmx_free_string` frees it.
char *lmx_macos_ax_page_at(int32_t app_pid, double x, double y);
// The address of the web page with an element, in the same form. `LmxAxSilent` states that the page does not
// answer.
LmxAxState lmx_macos_ax_page_of(const void *element, char **address);
// The address of the outermost page in a list of parents, the nearest one first, or NULL. Reads no element.
char *lmx_macos_test_outermost_page(const char *const *roles, const char *const *addresses, size_t count);
// Whether the element, or one inside of it, receives the keyboard.
bool lmx_macos_ax_has_focus(const void *element);
LmxAxNodeList lmx_macos_ax_date_parts(const void *element, int32_t pid, char **pattern);
bool lmx_macos_ax_range(const void *element, uint32_t *low, uint32_t *high);
bool lmx_macos_ax_inside(const void *element, const void *root);
bool lmx_macos_ax_reveal(const void *element, LmxInputPermit permit);
char *lmx_macos_ax_parent_label(const void *element);
// Accessibility counts UTF-16 units in a text range.
bool lmx_macos_ax_select_all(const void *element, size_t length);
bool lmx_macos_ax_all_selected(const void *element, size_t length, bool *selected);


// Draws a text into a PNG for a test, off screen
LmxByteBuf lmx_macos_render_synthetic_text_png(const char *text, int32_t width, int32_t height);

// VideoToolbox encoder (used for live SCStream, separate recording encoder, and Browser JPEG transcode)
typedef struct LmxVtEncoder LmxVtEncoder;
LmxVtEncoder *lmx_macos_vt_encoder_create(
    int32_t width,
    int32_t height,
    int32_t codec, // 1=H264, 3=HEVC_444
    int32_t target_fps,
    int32_t bitrate_kbps
);
// The encoded picture has the size `fit_width` x `fit_height`, with black bars when the JPEG has another
// shape. 0 stands for the size of the JPEG.
bool lmx_macos_vt_encoder_transcode_jpeg(
    LmxVtEncoder *enc,
    const uint8_t *jpeg,
    size_t jpeg_len,
    int64_t pts_us,
    bool force_keyframe,
    int32_t fit_width,
    int32_t fit_height,
    LmxEncodedVideoFrame *out_frame
);
void lmx_macos_vt_encoder_destroy(LmxVtEncoder *enc);

// Overflow-safe CMTime -> microseconds conversion using CMTimeConvertScale
int64_t lmx_macos_cmtime_to_us(int64_t value, int32_t timescale);
// Synthetic deterministic bridge tests (never access host desktop or user data)
//
// Fills a recording queue, takes its oldest frame, and stops the stream.
bool lmx_macos_test_stream_stop_drains_recording_and_clears_owner(void);
// Counts how many of the pictures that arrive at `times_us` a live encoder with `fps` takes.
size_t lmx_macos_test_count_due_pictures(const int64_t *times_us, size_t count, int32_t fps);
// The Annex B form of a picture whose data lies in two segments.
LmxByteBuf lmx_macos_test_annexb_of_segments(const uint8_t *first, size_t first_len, const uint8_t *second, size_t second_len);
// Makes the session of an encoder fail with the next picture, as after a crash of the encoder
// service of macOS.
void lmx_macos_test_vt_encoder_break_session(LmxVtEncoder *enc);
// Reads a session dictionary that the test describes: absent, or with a key that is 0, 1 or
// absent (-1). Fills only screen_locked and on_console.
LmxAuthorityInfo lmx_macos_test_session_dictionary(bool present, int32_t on_console, int32_t locked);
// Whether the options for the permission are the ones of the SDK. True also when the SDK or this macOS
// does not know them. Asks for no permission.
bool lmx_macos_test_trust_options_are_the_ones_of_the_sdk(void);
// The bits of the CGEventType values that the event tap receives.
uint64_t lmx_macos_test_watched_events(void);
// A monitor without an event tap, which reports that its tap is off when `is_off` is set.
LmxInputMonitor *lmx_macos_test_input_monitor_create(int64_t synthetic_tag, bool is_off, LmxStopCallback on_stop, const void *context);
// Gives an event to a monitor, as its event tap does.
void lmx_macos_test_input_monitor_receive(LmxInputMonitor *mon, LmxInputEvent event);
// Stops a monitor whose callback runs. True when the callback ended before the stop returned.
bool lmx_macos_test_input_monitor_stop_waits_for_the_callback(void);
// Reads items that belong to no pasteboard.
LmxClipboardText lmx_macos_test_clipboard_text(const char *text, bool concealed);
bool lmx_macos_test_clipboard_copy_keeps_every_type(void);
// Walks a synthetic tree with `depth` levels below its root and `children` elements on each level,
// the last of which has the next level. The title of a node is its level. Each read takes `read_us`.
LmxAxNodeList lmx_macos_test_ax_walk(int32_t depth, int32_t children, LmxAxSearch search, int32_t read_us, int32_t limit_ms);
// Walks a window with a list. The list fails with `element_error`, or its children with `children_error`.
// Both are an AXError.
LmxAxNodeList lmx_macos_test_ax_walk_with_errors(int32_t element_error, int32_t children_error, LmxAxSearch search);
// Reads the attributes of an element whose value is a number or a boolean.
void lmx_macos_test_ax_node(const char *role, const char *title, double value, bool is_boolean, LmxAxNode *out);
// Sets the clip area that a child of `parent` gets from its role, its frame and its own clip area.
void lmx_macos_test_child_clip(const LmxAxNode *parent, LmxAxNode *child);
// Finds the area and the window of `node` from its parents, the nearest one first.
void lmx_macos_test_ax_place(const LmxAxNode *parents, size_t count, LmxAxNode *node);

// AVAssetReader fMP4/MP4 recording frame decoder + synthetic MP4 writer for isolated testing. A paced
// sequence ends after `limit_ms` with the frames until then.
LmxDecodedStillList lmx_macos_decode_mp4_frames(
    const char *mp4_path,
    int64_t start_offset_ms,
    int32_t max_frames,
    int32_t target_fps,
    int64_t limit_ms
);
bool lmx_macos_write_synthetic_mp4(
    const char *mp4_path,
    int32_t width,
    int32_t height,
    int32_t frame_count,
    int32_t fps
);
LmxByteBuf lmx_macos_encode_rgba_to_jpeg(const uint8_t *rgba, int32_t width, int32_t height, float quality);

// ScreenCaptureKit live capture stream (with separate recording encoder + Opus audio + cursor exclusion)
//
// The filter of a capture leaves out each window of the companion itself, also one that it opens
// later: its only window is the control indicator. ScreenCaptureKit does not know the companion before
// that window exists, so `out_hides_companion` states whether the filter has this effect.
//
// ScreenCaptureKit scales each picture to `width` x `height`, which must be even.
typedef struct LmxCaptureStream LmxCaptureStream;
LmxCaptureStream *lmx_macos_capture_start(
    uint32_t cg_display_id,
    int32_t codec,
    int32_t target_fps,
    int32_t bitrate_kbps,
    bool capture_audio,
    int32_t width,
    int32_t height,
    bool *out_hides_companion
);
// Replaces the filter. Blocks while ScreenCaptureKit lists the content of the desktop.
bool lmx_macos_capture_update_filter(LmxCaptureStream *stream, bool *out_hides_companion);
bool lmx_macos_capture_update_config(
    LmxCaptureStream *stream,
    bool capture_audio,
    int32_t max_fps,
    int32_t width,
    int32_t height
);
// Drops the sound that no packet holds yet, and the packets that nobody took.
void lmx_macos_capture_discard_audio(LmxCaptureStream *stream);
// The SCStreamError code of a stream that ScreenCaptureKit ended, or 0 while it runs.
int64_t lmx_macos_capture_stop_code(LmxCaptureStream *stream);
typedef enum {
    LmxPictureAwaited = 0, // The stream started, and no picture came yet.
    LmxPictureShown = 1,
    LmxPictureBlank = 2, // ScreenCaptureKit reports that it has no picture, such as of a blank display.
} LmxPictureState;
LmxPictureState lmx_macos_capture_picture_state(LmxCaptureStream *stream);
// Each picture of the recording gets the size `width` x `height`, with black bars when it has another
// shape. 0 stands for the size of the capture.
bool lmx_macos_capture_start_recording(
    LmxCaptureStream *stream,
    int32_t keyframe_interval_ms,
    int32_t width,
    int32_t height
);
// The pictures that nobody took stay for `lmx_macos_capture_pop_recording_video`.
void lmx_macos_capture_stop_recording(LmxCaptureStream *stream);
bool lmx_macos_capture_pop_video(LmxCaptureStream *stream, LmxEncodedVideoFrame *out_frame);
bool lmx_macos_capture_pop_recording_video(LmxCaptureStream *stream, LmxEncodedVideoFrame *out_frame);
bool lmx_macos_capture_pop_audio(LmxCaptureStream *stream, LmxEncodedAudioFrame *out_frame);
bool lmx_macos_capture_take_damage(LmxCaptureStream *stream);
// The size of the last picture of the stream. Returns false before the first picture.
bool lmx_macos_capture_last_picture_size(LmxCaptureStream *stream, int32_t *width, int32_t *height);
bool lmx_macos_read_cursor_image(LmxCursorImage *out);
void lmx_macos_capture_set_live_codec(LmxCaptureStream *stream, int32_t codec);
void lmx_macos_capture_set_live_rate(LmxCaptureStream *stream, int32_t fps, int32_t bitrate_kbps, float jpeg_quality);
void lmx_macos_capture_set_flow_budget(LmxCaptureStream *stream, bool allow_encode, bool force_keyframe);
void lmx_macos_capture_stop(LmxCaptureStream *stream);

// A stream without ScreenCaptureKit, for tests. It shows only the pictures that the test pushes.
LmxCaptureStream *lmx_macos_test_capture_stream_create(void);
// Breaks the session of the live encoder and the one of the recording encoder.
void lmx_macos_test_capture_stream_break_encoders(LmxCaptureStream *stream);
void lmx_macos_test_capture_stream_push_picture(LmxCaptureStream *stream, int32_t width, int32_t height);
void lmx_macos_test_capture_stream_report_stop(LmxCaptureStream *stream, int64_t code);
// Reports the state of a frame as ScreenCaptureKit does. `status` is an SCFrameStatus. Returns whether
// such a frame has a picture.
bool lmx_macos_test_capture_stream_report_status(LmxCaptureStream *stream, int32_t status);
// Shows a white picture with black lines of one pixel. The lines have a distance of 16 pixels.
void lmx_macos_test_capture_stream_push_lines(LmxCaptureStream *stream, int32_t width, int32_t height);
// Shows a picture of one color, with the values and the attachments that a Display P3 screen gives it.
void lmx_macos_test_capture_stream_push_display_p3(LmxCaptureStream *stream, int32_t width, int32_t height, uint8_t red, uint8_t green, uint8_t blue);
// Decodes an H.264 keyframe with its parameter sets, and reads Y, Cb and Cr of one pixel.
bool lmx_macos_test_decode_pixel(const uint8_t *keyframe, size_t len, int32_t column, int32_t row, uint8_t out_ycbcr[3]);
// An audio buffer with a ramp on the left channel and its negative on the right one. A planar buffer
// has one memory block for each channel.
typedef struct {
    int32_t channels;
    int32_t frames;
    bool is_float;
    bool is_planar;
} LmxTestSound;
void lmx_macos_test_capture_stream_push_audio(LmxCaptureStream *stream, LmxTestSound sound, int64_t pts_us);
// The float32 stereo samples that the encoder gets from an audio buffer.
LmxByteBuf lmx_macos_test_stereo_pcm(LmxTestSound sound);
// Whether the configuration of a stream leaves the pointer out of the picture. Starts no capture.
bool lmx_macos_test_capture_hides_the_pointer(void);
// Whether the configuration of a stream asks for sRGB, and not for the colors of the display.
bool lmx_macos_test_capture_gives_srgb(void);
// Stops a stream, and reports whether each of its queues is free.
bool lmx_macos_test_capture_stop_frees_its_queues(void);

// One picture of a display, without the control indicator. It stays in this process.
typedef struct LmxPicture LmxPicture;
// A display whose pictures can be captured one after the other. The list of the content of the desktop
// takes longer than a picture, and a source reads it once.
typedef struct LmxPictureSource LmxPictureSource;
// Local setup checks one image. No caller receives pixels.
bool lmx_macos_check_direct_access(void);
// Returns NULL when macOS permits no capture. A picture has one pixel for each point of the display, or
// each pixel of it when `all_pixels` is set.
LmxPictureSource *lmx_macos_picture_source_open(uint32_t cg_display_id, bool all_pixels);
// Gives the next pictures of a source another size.
void lmx_macos_picture_source_set_size(LmxPictureSource *source, int32_t width, int32_t height);
// Whether a source takes another size. Captures nothing.
bool lmx_macos_test_picture_source_takes_a_size(void);
// Returns NULL when the capture failed. `lmx_macos_picture_free` frees the picture.
LmxPicture *lmx_macos_picture_source_capture(LmxPictureSource *source);
// The last picture of a stream that rests, or NULL while a newer picture waits for its encoder or its viewer.
LmxPicture *lmx_macos_capture_settled_picture(LmxCaptureStream *stream);
void lmx_macos_picture_source_close(LmxPictureSource *source);
// The pixels of a picture as RGBA, without a gap between two rows.
LmxByteBuf lmx_macos_picture_pixels(const LmxPicture *picture, int32_t *out_width, int32_t *out_height);
void lmx_macos_picture_free(LmxPicture *picture);
// The size of the pictures of a source for a display with these points.
void lmx_macos_test_picture_size(double points_wide, double points_high, float pixels_per_point, bool all_pixels, size_t *width, size_t *height);
// Decodes a PNG or a JPEG into a picture.
LmxPicture *lmx_macos_test_picture(const uint8_t *image, size_t len);

// AppKit main loop
void lmx_macos_appkit_start_accessory(void);
void lmx_macos_appkit_run_main_loop(void);
// Ends the main loop, also when the request comes before the loop runs.
void lmx_macos_appkit_stop_main_loop(void);

// The control indicator: a click-through window that only the host shows. Each function returns at
// once. The main thread applies the changes in the order of the calls, also after `destroy`.
typedef struct LmxHudWindow LmxHudWindow;
LmxHudWindow *lmx_macos_hud_create(void);
typedef struct {
    double scale;
    int32_t border;
    uint8_t accent[3];
    int32_t x, y, width, height;
    const uint32_t *pixels;
} LmxHudPicture;
int32_t lmx_macos_hud_letters(const char *text, bool semibold, double size, double tracking,
                             int32_t height, uint32_t *pixels, size_t count);
// Shows the indicator in an area of the AppKit coordinate space: points with y upward, from the
// bottom left corner of the primary display.
void lmx_macos_hud_show(
    LmxHudWindow *hud,
    double x,
    double y,
    double width,
    double height,
    bool private_entry,
    const char *text,
    const LmxHudPicture *picture
);
void lmx_macos_hud_hide(LmxHudWindow *hud);
// Whether the main thread put the window on the screen.
bool lmx_macos_hud_is_shown(LmxHudWindow *hud);
void lmx_macos_hud_destroy(LmxHudWindow *hud);

// An indicator with a queue of its own and a stand-in for its window, for tests.
typedef struct {
    bool visible;
    bool private_entry;
    bool can_hide;
    bool takes_mouse_events;
    bool is_shared; // Another process can read the pixels of the window.
    bool is_accessible;
    double x;
    double y;
    double width;
    double height;
    char *text;
} LmxTestHudState;
LmxHudWindow *lmx_macos_test_hud_create(void);
// The state after each earlier call. `lmx_free_string` frees the text.
LmxTestHudState lmx_macos_test_hud_state(LmxHudWindow *hud);
// Destroys an indicator while its updates wait. True when the object lived until they ran, and
// its window was closed once.
bool lmx_macos_test_hud_outlives_its_queued_updates(void);

#ifdef __cplusplus
}
#endif

#endif // LEAPMUX_MACOS_BRIDGE_H
