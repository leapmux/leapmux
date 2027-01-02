//! Hardware H.264 sessions through GStreamer, which the companion loads at run time.

use std::ffi::{c_char, c_int, c_uint, c_void, CStr, CString};
use std::ptr::null_mut;
use std::sync::OnceLock;
use std::time::Duration;

use super::encoder::{EncoderBackend, EncoderConfig, EncoderSession};
use super::page::{DecodedPage, DecoderSession};
use super::{CodecError, DecoderBackend, EncoderKind};

const GST_STATE_NULL: c_int = 1;
const GST_STATE_PLAYING: c_int = 4;
const GST_STATE_CHANGE_FAILURE: c_int = 0;
const GST_FLOW_OK: c_int = 0;
const GST_FORMAT_TIME: c_int = 3;
const GST_MAP_READ: c_int = 1;
const GST_MESSAGE_ERROR: c_int = 1 << 1;
const GST_CLOCK_TIME_NONE: u64 = u64::MAX;

const NANOS_PER_MS: u64 = 1_000_000;

/// The driver opens its device for the first picture of a session.
const FIRST_PICTURE_LIMIT: Duration = Duration::from_secs(1);
const PICTURE_LIMIT: Duration = Duration::from_millis(250);
/// The longest time between two pictures at the end of a page of decoded frames.
const DECODED_PICTURE_LIMIT: Duration = Duration::from_secs(2);

/// The end of an encoder pipeline. The parser adds the parameter sets to each keyframe, because
/// NVENC writes them only into the first one.
const H264_OUTPUT: &str = "h264parse config-interval=-1 \
                           ! video/x-h264,stream-format=byte-stream,alignment=au \
                           ! appsink name=sink sync=false";

/// Declares the functions of the GStreamer libraries, and loads each one by its own name.
macro_rules! gst_api {
    ($($library:literal { $($name:ident: fn($($argument:ty),*) $(-> $result:ty)?;)* })*) => {
        struct GstApi {
            $($($name: unsafe extern "C" fn($($argument),*) $(-> $result)?,)*)*
            /// GStreamer cannot start twice in one process, so its libraries stay loaded.
            _libraries: Vec<libloading::Library>,
        }

        impl GstApi {
            fn load() -> Result<Self, String> {
                let mut libraries = Vec::new();
                $(
                    // SAFETY: The initializers of the GStreamer libraries only register types.
                    let library = unsafe { libloading::Library::new($library) }
                        .map_err(|error| format!("{} cannot be loaded: {error}", $library))?;
                    $(
                        // SAFETY: The type in the declaration is the one in the GStreamer header.
                        let $name = *unsafe {
                            library.get::<unsafe extern "C" fn($($argument),*) $(-> $result)?>(
                                concat!(stringify!($name), "\0").as_bytes(),
                            )
                        }
                        .map_err(|error| format!("{} has no {}: {error}", $library, stringify!($name)))?;
                    )*
                    libraries.push(library);
                )*
                Ok(Self { $($($name,)*)* _libraries: libraries })
            }
        }
    };
}

gst_api! {
    // The functions with the prefix `g_` come from GLib and GObject, which GStreamer links.
    "libgstreamer-1.0.so.0" {
        g_error_free: fn(*mut GError);
        g_object_class_find_property: fn(*mut c_void, *const c_char) -> *mut c_void;
        gst_bin_get_by_name: fn(*mut c_void, *const c_char) -> *mut c_void;
        gst_buffer_fill: fn(*mut GstBuffer, usize, *const c_void, usize) -> usize;
        gst_buffer_map: fn(*mut GstBuffer, *mut GstMapInfo, c_int) -> c_int;
        gst_buffer_new_allocate: fn(*mut c_void, usize, *mut c_void) -> *mut GstBuffer;
        gst_buffer_unmap: fn(*mut GstBuffer, *mut GstMapInfo);
        gst_bus_pop_filtered: fn(*mut c_void, c_int) -> *mut c_void;
        gst_caps_get_structure: fn(*mut c_void, c_uint) -> *mut c_void;
        gst_element_factory_find: fn(*const c_char) -> *mut c_void;
        gst_element_get_bus: fn(*mut c_void) -> *mut c_void;
        gst_element_send_event: fn(*mut c_void, *mut c_void) -> c_int;
        gst_element_set_state: fn(*mut c_void, c_int) -> c_int;
        gst_init_check: fn(*mut c_int, *mut *mut *mut c_char, *mut *mut GError) -> c_int;
        gst_message_parse_error: fn(*mut c_void, *mut *mut GError, *mut *mut c_char);
        gst_mini_object_unref: fn(*mut c_void);
        gst_object_unref: fn(*mut c_void);
        gst_parse_launch: fn(*const c_char, *mut *mut GError) -> *mut c_void;
        gst_sample_get_buffer: fn(*mut c_void) -> *mut GstBuffer;
        gst_sample_get_caps: fn(*mut c_void) -> *mut c_void;
        gst_sample_get_segment: fn(*mut c_void) -> *mut c_void;
        gst_segment_to_running_time: fn(*const c_void, c_int, u64) -> u64;
        gst_structure_get_int: fn(*const c_void, *const c_char, *mut c_int) -> c_int;
        gst_util_set_object_arg: fn(*mut c_void, *const c_char, *const c_char);
    }
    "libgstapp-1.0.so.0" {
        gst_app_sink_is_eos: fn(*mut c_void) -> c_int;
        gst_app_sink_try_pull_sample: fn(*mut c_void, u64) -> *mut c_void;
        gst_app_src_end_of_stream: fn(*mut c_void) -> c_int;
        gst_app_src_push_buffer: fn(*mut c_void, *mut GstBuffer) -> c_int;
    }
    "libgstvideo-1.0.so.0" {
        gst_video_event_new_downstream_force_key_unit: fn(u64, u64, u64, c_int, c_uint) -> *mut c_void;
    }
}

#[repr(C)]
struct GError {
    domain: u32,
    code: c_int,
    message: *mut c_char,
}

#[repr(C)]
struct GstMapInfo {
    memory: *mut c_void,
    flags: c_int,
    data: *mut u8,
    size: usize,
    maxsize: usize,
    user_data: [*mut c_void; 4],
    _gst_reserved: [*mut c_void; 4],
}

/// The start of `GstBuffer`, up to its presentation time. GStreamer allocates each buffer.
#[repr(C)]
struct GstBuffer {
    /// `GstMiniObject`, and then the pointer to the pool.
    _header: [u64; 9],
    pts: u64,
}

/// Loads and starts GStreamer once for the process.
fn api() -> Result<&'static GstApi, String> {
    static API: OnceLock<Result<GstApi, String>> = OnceLock::new();
    API.get_or_init(|| {
        let api = GstApi::load()?;
        let mut error = null_mut();
        // SAFETY: GStreamer accepts null for the arguments of the program, and `error` receives
        // an error that this function owns.
        if unsafe { (api.gst_init_check)(null_mut(), null_mut(), &raw mut error) } == 0 {
            return Err(format!(
                "GStreamer does not start: {}",
                api.take_error(error)
            ));
        }
        Ok(api)
    })
    .as_ref()
    .map_err(Clone::clone)
}

impl GstApi {
    /// Returns the text of `error` and releases it.
    fn take_error(&self, error: *mut GError) -> String {
        if error.is_null() {
            return "no reason given".into();
        }
        // SAFETY: The caller owns this error, and its message is a string of GLib or null.
        unsafe {
            let message = (*error).message;
            let text = if message.is_null() {
                "no reason given".into()
            } else {
                CStr::from_ptr(message).to_string_lossy().into_owned()
            };
            (self.g_error_free)(error);
            text
        }
    }
}

/// Reports whether GStreamer has the element `name`.
pub fn has_element(name: &str) -> bool {
    let (Ok(api), Ok(name)) = (api(), CString::new(name)) else {
        return false;
    };
    // SAFETY: GStreamer runs, and `name` lives during the call. The caller owns the factory.
    unsafe {
        let factory = (api.gst_element_factory_find)(name.as_ptr());
        if factory.is_null() {
            return false;
        }
        (api.gst_object_unref)(factory);
    }
    true
}

/// One owned reference to a `GstObject`.
struct GstObject {
    api: &'static GstApi,
    raw: *mut c_void,
}

impl GstObject {
    fn new(api: &'static GstApi, raw: *mut c_void) -> Option<Self> {
        (!raw.is_null()).then_some(Self { api, raw })
    }

    /// Sets a property. Returns false when the object does not have it, because the elements of
    /// different GStreamer versions have different properties.
    fn set(&self, property: &str, value: &str) -> bool {
        let (Ok(property), Ok(value)) = (CString::new(property), CString::new(value)) else {
            return false;
        };
        // SAFETY: `raw` is a live GObject, and the first field of each GObject points at its
        // class. Both strings live during the calls.
        unsafe {
            let class = *self.raw.cast::<*mut c_void>();
            if (self.api.g_object_class_find_property)(class, property.as_ptr()).is_null() {
                return false;
            }
            (self.api.gst_util_set_object_arg)(self.raw, property.as_ptr(), value.as_ptr());
        }
        true
    }
}

impl Drop for GstObject {
    fn drop(&mut self) {
        // SAFETY: This value owns one reference to the live object.
        unsafe { (self.api.gst_object_unref)(self.raw) };
    }
}

/// A pipeline that starts with the `appsrc` element `source` and ends with the `appsink`
/// element `sink`.
struct GstPipeline {
    api: &'static GstApi,
    source: GstObject,
    sink: GstObject,
    pipeline: GstObject,
}

/// What a pipeline has at its end.
enum Output {
    Sample(GstSample),
    /// No sample came in time.
    Nothing,
    /// No sample follows.
    End,
}

impl GstPipeline {
    /// Builds the pipeline, and does not start it.
    fn build(description: &str) -> Result<Self, String> {
        let api = api()?;
        let description = CString::new(description).map_err(|error| error.to_string())?;
        let mut error = null_mut();
        // SAFETY: GStreamer runs, `description` lives during the call, and `error` receives an
        // error that this function owns.
        let raw = unsafe { (api.gst_parse_launch)(description.as_ptr(), &raw mut error) };
        let pipeline = GstObject::new(api, raw);
        // GStreamer also returns a pipeline for a description that it understood only in part.
        // Such a pipeline has no connection between its elements.
        if !error.is_null() {
            return Err(api.take_error(error));
        }
        let pipeline = pipeline.ok_or("GStreamer built no pipeline")?;
        let source = find(&pipeline, c"source")?;
        let sink = find(&pipeline, c"sink")?;
        Ok(Self {
            api,
            source,
            sink,
            pipeline,
        })
    }

    fn start(&self) -> Result<(), String> {
        // SAFETY: `pipeline` is a live element.
        let result =
            unsafe { (self.api.gst_element_set_state)(self.pipeline.raw, GST_STATE_PLAYING) };
        if result == GST_STATE_CHANGE_FAILURE {
            return Err(format!("the pipeline does not start: {}", self.error()));
        }
        Ok(())
    }

    /// Sends one buffer with its presentation time.
    fn push(&self, data: &[u8], time_ns: u64) -> Result<(), String> {
        // SAFETY: The new buffer has room for `data`, nobody else has it before the push, and
        // the push takes it.
        let result = unsafe {
            let buffer = (self.api.gst_buffer_new_allocate)(null_mut(), data.len(), null_mut());
            if buffer.is_null() {
                return Err("GStreamer has no memory for a picture".into());
            }
            (self.api.gst_buffer_fill)(buffer, 0, data.as_ptr().cast(), data.len());
            (*buffer).pts = time_ns;
            (self.api.gst_app_src_push_buffer)(self.source.raw, buffer)
        };
        if result != GST_FLOW_OK {
            return Err(format!(
                "the pipeline takes no more input: {}",
                self.error()
            ));
        }
        Ok(())
    }

    /// Makes the encoder produce a keyframe with its parameter sets for the next buffer.
    fn request_keyframe(&self) -> Result<(), String> {
        // SAFETY: The pipeline takes the new event, and `source` is a live element.
        let accepted = unsafe {
            let event = (self.api.gst_video_event_new_downstream_force_key_unit)(
                GST_CLOCK_TIME_NONE,
                GST_CLOCK_TIME_NONE,
                GST_CLOCK_TIME_NONE,
                1,
                0,
            );
            (self.api.gst_element_send_event)(self.source.raw, event)
        };
        if accepted == 0 {
            return Err("the pipeline refused the request for a keyframe".into());
        }
        Ok(())
    }

    fn end_of_stream(&self) {
        // SAFETY: `source` is a live appsrc element.
        unsafe { (self.api.gst_app_src_end_of_stream)(self.source.raw) };
    }

    fn pull(&self, limit: Duration) -> Output {
        // SAFETY: `sink` is a live appsink element, and the caller owns the returned sample.
        unsafe {
            let raw =
                (self.api.gst_app_sink_try_pull_sample)(self.sink.raw, limit.as_nanos() as u64);
            if !raw.is_null() {
                Output::Sample(GstSample { api: self.api, raw })
            } else if (self.api.gst_app_sink_is_eos)(self.sink.raw) != 0 {
                Output::End
            } else {
                Output::Nothing
            }
        }
    }

    /// The oldest error that an element reported.
    fn error(&self) -> String {
        self.take_error()
            .unwrap_or_else(|| "no element gave a reason".into())
    }

    fn take_error(&self) -> Option<String> {
        // SAFETY: `pipeline` is a live element. The caller owns the bus, the message and the
        // error.
        unsafe {
            let bus = GstObject::new(self.api, (self.api.gst_element_get_bus)(self.pipeline.raw))?;
            let message = (self.api.gst_bus_pop_filtered)(bus.raw, GST_MESSAGE_ERROR);
            if message.is_null() {
                return None;
            }
            let mut error = null_mut();
            (self.api.gst_message_parse_error)(message, &raw mut error, null_mut());
            (self.api.gst_mini_object_unref)(message);
            Some(self.api.take_error(error))
        }
    }
}

impl Drop for GstPipeline {
    /// Stops the pipeline. An element that is not in the state NULL keeps its device, also when
    /// the start failed.
    fn drop(&mut self) {
        // SAFETY: `pipeline` is a live element.
        unsafe { (self.api.gst_element_set_state)(self.pipeline.raw, GST_STATE_NULL) };
    }
}

fn find(pipeline: &GstObject, name: &CStr) -> Result<GstObject, String> {
    // SAFETY: `pipeline` is a live bin, and the caller owns the returned element.
    let raw = unsafe { (pipeline.api.gst_bin_get_by_name)(pipeline.raw, name.as_ptr()) };
    GstObject::new(pipeline.api, raw)
        .ok_or_else(|| format!("the pipeline has no element {}", name.to_string_lossy()))
}

/// One owned output of a pipeline.
struct GstSample {
    api: &'static GstApi,
    raw: *mut c_void,
}

impl GstSample {
    /// The presentation time that the buffer had at the start of the pipeline. An encoder can
    /// add an offset to it, and describes that offset in the segment.
    fn time_ns(&self) -> Option<u64> {
        // SAFETY: The sample is live, and it owns its buffer and its segment.
        unsafe {
            let buffer = (self.api.gst_sample_get_buffer)(self.raw);
            let segment = (self.api.gst_sample_get_segment)(self.raw);
            if buffer.is_null() || segment.is_null() {
                return None;
            }
            let time =
                (self.api.gst_segment_to_running_time)(segment, GST_FORMAT_TIME, (*buffer).pts);
            (time != GST_CLOCK_TIME_NONE).then_some(time)
        }
    }

    /// The width and the height of a raw picture.
    fn size(&self) -> Option<(usize, usize)> {
        // SAFETY: The sample is live, and it owns its caps and their structure.
        unsafe {
            let caps = (self.api.gst_sample_get_caps)(self.raw);
            if caps.is_null() {
                return None;
            }
            let structure = (self.api.gst_caps_get_structure)(caps, 0);
            let field = |name: &CStr| {
                let mut value = 0;
                let found =
                    (self.api.gst_structure_get_int)(structure, name.as_ptr(), &raw mut value);
                usize::try_from(value).ok().filter(|_| found != 0)
            };
            Some((field(c"width")?, field(c"height")?))
        }
    }

    /// Calls `read` with the bytes of the buffer.
    fn read<T>(&self, read: impl FnOnce(&[u8]) -> T) -> Option<T> {
        // SAFETY: The sample owns the buffer. `map` is a plain C structure, and `gst_buffer_map`
        // fills it. The bytes stay valid until `gst_buffer_unmap`.
        unsafe {
            let buffer = (self.api.gst_sample_get_buffer)(self.raw);
            let mut map: GstMapInfo = std::mem::zeroed();
            if buffer.is_null()
                || (self.api.gst_buffer_map)(buffer, &raw mut map, GST_MAP_READ) == 0
            {
                return None;
            }
            let bytes = if map.data.is_null() {
                &[]
            } else {
                std::slice::from_raw_parts(map.data, map.size)
            };
            let result = read(bytes);
            (self.api.gst_buffer_unmap)(buffer, &raw mut map);
            Some(result)
        }
    }
}

impl Drop for GstSample {
    fn drop(&mut self) {
        // SAFETY: This value owns one reference to the live sample.
        unsafe { (self.api.gst_mini_object_unref)(self.raw) };
    }
}

/// A hardware encoder, by the name of its GStreamer element.
pub struct GstEncoderBackend {
    pub kind: EncoderKind,
    pub element: String,
}

impl EncoderBackend for GstEncoderBackend {
    fn kind(&self) -> EncoderKind {
        self.kind
    }

    fn open(&self, config: &EncoderConfig) -> Result<Box<dyn EncoderSession>, CodecError> {
        // One output for each input, without a picture that the encoder holds back. Each element
        // has only some of these properties.
        let settings = [
            ("bitrate", config.bitrate_kbps.to_string()),
            ("b-frames", "0".into()),    // vah264enc
            ("max-bframes", "0".into()), // vaapih264enc
            ("bframes", "0".into()),     // nvh264enc
            ("zerolatency", "true".into()),
            ("rc-mode", "cbr".into()),
        ];
        let session = GstEncoderSession::open(&self.element, &settings, config)
            .map_err(CodecError::Refused)?;
        Ok(Box::new(session))
    }
}

struct GstEncoderSession {
    encoder: GstObject,
    pipeline: GstPipeline,
    pictures: u64,
    picture_duration_ns: u64,
}

impl GstEncoderSession {
    /// `encoder` is a part of a pipeline that starts with raw video and ends with H.264.
    /// `settings` applies to its last element.
    fn open(
        encoder: &str,
        settings: &[(&str, String)],
        config: &EncoderConfig,
    ) -> Result<Self, String> {
        let EncoderConfig {
            width, height, fps, ..
        } = config;
        // An encoder holds pictures back when its source is not live.
        let pipeline = GstPipeline::build(&format!(
            "appsrc name=source is-live=true format=time \
             caps=video/x-raw,format=RGBA,width={width},height={height},framerate={fps}/1 \
             ! videoconvert ! {encoder} name=encoder ! {H264_OUTPUT}"
        ))?;
        let encoder = find(&pipeline.pipeline, c"encoder")?;
        for (property, value) in settings {
            encoder.set(property, value);
        }
        pipeline.start()?;
        Ok(Self {
            encoder,
            pipeline,
            pictures: 0,
            picture_duration_ns: 1_000_000_000 / u64::from(*fps),
        })
    }
}

impl EncoderSession for GstEncoderSession {
    fn encode(&mut self, rgba: &[u8], force_keyframe: bool) -> Result<Vec<u8>, CodecError> {
        let is_first = self.pictures == 0;
        let time_ns = self.pictures * self.picture_duration_ns;
        self.pictures += 1;
        if force_keyframe && !is_first {
            self.pipeline
                .request_keyframe()
                .map_err(CodecError::Refused)?;
        }
        self.pipeline
            .push(rgba, time_ns)
            .map_err(CodecError::Refused)?;
        let limit = if is_first {
            FIRST_PICTURE_LIMIT
        } else {
            PICTURE_LIMIT
        };
        match self.pipeline.pull(limit) {
            Output::Sample(sample) if sample.time_ns() == Some(time_ns) => {
                sample.read(<[u8]>::to_vec).ok_or_else(|| {
                    CodecError::Refused("the encoder gave a picture without data".into())
                })
            }
            Output::Sample(_) => Err(CodecError::Refused(
                "the encoder gave the data of another picture".into(),
            )),
            Output::End => Err(CodecError::Refused(format!(
                "the encoder stopped: {}",
                self.pipeline.error()
            ))),
            Output::Nothing => Err(match self.pipeline.take_error() {
                Some(error) => CodecError::Refused(format!("the encoder failed: {error}")),
                None => CodecError::Stalled(format!(
                    "the encoder gave nothing within {} ms",
                    limit.as_millis()
                )),
            }),
        }
    }

    fn set_bitrate(&mut self, bitrate_kbps: u32) -> Result<(), CodecError> {
        if self.encoder.set("bitrate", &bitrate_kbps.to_string()) {
            Ok(())
        } else {
            Err(CodecError::Refused(
                "the encoder has no property for the bitrate".into(),
            ))
        }
    }
}

/// A hardware decoder, by the name of its GStreamer element.
pub struct GstDecoderBackend {
    pub element: String,
}

impl DecoderBackend for GstDecoderBackend {
    fn open(&self) -> Result<Box<dyn DecoderSession>, CodecError> {
        // The sink holds few pictures, because a raw picture is large. The decoder waits then.
        let pipeline = GstPipeline::build(&format!(
            "appsrc name=source format=time \
             caps=video/x-h264,stream-format=byte-stream,alignment=au \
             ! h264parse ! {} ! videoconvert ! video/x-raw,format=RGBA \
             ! appsink name=sink sync=false max-buffers=2",
            self.element
        ))
        .and_then(|pipeline| pipeline.start().map(|()| pipeline))
        .map_err(|error| CodecError::Refused(format!("{}: {error}", self.element)))?;
        Ok(Box::new(GstDecoderSession { pipeline }))
    }
}

struct GstDecoderSession {
    pipeline: GstPipeline,
}

impl GstDecoderSession {
    /// Gives the pictures that arrive to `page`, until one takes longer than `limit`. Returns
    /// true when no picture follows.
    fn take_pictures(&self, limit: Duration, page: &mut DecodedPage) -> Result<bool, CodecError> {
        while !page.is_complete() {
            let sample = match self.pipeline.pull(limit) {
                Output::Sample(sample) => sample,
                Output::Nothing => return Ok(false),
                Output::End => return Ok(true),
            };
            let Some(offset_ms) = sample
                .time_ns()
                .and_then(|time| i64::try_from(time / NANOS_PER_MS).ok())
                .filter(|&offset_ms| page.needs(offset_ms))
            else {
                continue;
            };
            let Some((width, height)) = sample.size() else {
                continue;
            };
            let length = width * height * 4;
            sample
                .read(|bytes| match bytes.get(..length) {
                    Some(rgba) => page.add(offset_ms, rgba, width as u32, height as u32),
                    None => Err(CodecError::Refused(
                        "the decoder gave a picture that is too short".into(),
                    )),
                })
                .unwrap_or_else(|| {
                    Err(CodecError::Refused(
                        "the decoder gave a picture without data".into(),
                    ))
                })?;
        }
        Ok(true)
    }
}

impl DecoderSession for GstDecoderSession {
    fn push(
        &mut self,
        offset_ms: i64,
        access_unit: &[u8],
        page: &mut DecodedPage,
    ) -> Result<(), CodecError> {
        self.pipeline
            .push(access_unit, offset_ms as u64 * NANOS_PER_MS)
            .map_err(CodecError::Refused)?;
        self.take_pictures(Duration::ZERO, page).map(|_| ())
    }

    fn finish(&mut self, page: &mut DecodedPage) -> Result<(), CodecError> {
        self.pipeline.end_of_stream();
        let ended = self.take_pictures(DECODED_PICTURE_LIMIT, page)?;
        if page.is_complete() {
            return Ok(());
        }
        // A decoder that failed also ends its stream.
        if let Some(error) = self.pipeline.take_error() {
            return Err(CodecError::Refused(format!("the decoder failed: {error}")));
        }
        if !ended {
            return Err(CodecError::Stalled(format!(
                "the decoder gave nothing within {} ms",
                DECODED_PICTURE_LIMIT.as_millis()
            )));
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use std::mem::offset_of;

    use super::super::fmp4::fixture::{recording, Picture};
    use super::super::fmp4::Fmp4Index;
    use super::super::page::{decode_page, PagePlan};
    use super::super::test_pictures::{number_of, numbered};
    use super::*;
    use crate::platform::linux::test_requirements::has_codec;
    use crate::platform::media::{annexb_nal_units, decode_jpeg_to_rgba, extract_annexb_nal_types};

    const WIDTH: usize = 640;
    const HEIGHT: usize = 480;
    /// A software encoder in the place of the hardware encoder.
    const X264: &str = "video/x-raw,format=I420 \
                        ! x264enc tune=zerolatency speed-preset=ultrafast key-int-max=600";

    /// Reports whether this host has the elements. The packages of the GStreamer plugins are
    /// absent from most hosts.
    fn has(elements: &[&str]) -> bool {
        elements
            .iter()
            .all(|element| has_codec(element, has_element(element)))
    }

    fn config(fps: u32) -> EncoderConfig {
        EncoderConfig {
            width: WIDTH,
            height: HEIGHT,
            fps,
            bitrate_kbps: 3_000,
        }
    }

    fn is_idr(access_unit: &[u8]) -> bool {
        annexb_nal_units(access_unit).any(|unit| unit[0] & 0x1F == 5)
    }

    fn unit_types(access_unit: &[u8]) -> Vec<u8> {
        annexb_nal_units(access_unit)
            .map(|unit| unit[0] & 0x1F)
            .collect()
    }

    /// Encodes `count` numbered pictures at 30 fps, with a keyframe every 25.
    fn encoded(count: u8, encoder: &str) -> Vec<Picture> {
        let mut session = GstEncoderSession::open(encoder, &[], &config(30)).unwrap();
        (0..count)
            .map(|number| {
                let annex_b = session
                    .encode(&numbered(number, WIDTH, HEIGHT), number % 25 == 0)
                    .unwrap_or_else(|error| panic!("picture {number}: {error}"));
                Picture {
                    offset_ms: i64::from(number) * 33,
                    keyframe: is_idr(&annex_b),
                    annex_b,
                }
            })
            .collect()
    }

    /// The number that each picture has by its time, and the one that it shows.
    fn decoded(
        pictures: &[Picture],
        backend: &dyn DecoderBackend,
        start: i64,
    ) -> Result<Vec<(i64, i64)>, CodecError> {
        let mut file = std::io::Cursor::new(recording(pictures));
        let index = Fmp4Index::read(&mut file).unwrap();
        let plan = PagePlan::new(&index.samples, start * 33, 10, 30);
        let mut session = backend.open()?;
        let stills = decode_page(
            &mut file,
            &index,
            &plan,
            session.as_mut(),
            std::time::Instant::now() + Duration::from_secs(600),
        )?;
        Ok(stills
            .iter()
            .map(|still| {
                let (rgba, width, height) = decode_jpeg_to_rgba(&still.image).unwrap();
                let shown = number_of(&rgba, width as usize, height as usize);
                (still.offset_ms / 33, i64::from(shown))
            })
            .collect())
    }

    #[test]
    fn structures_have_the_layout_of_gstreamer_1() {
        assert_eq!(offset_of!(GstBuffer, pts), 72);
        assert_eq!(size_of::<GstMapInfo>(), 104);
        assert_eq!(offset_of!(GstMapInfo, data), 16);
        assert_eq!(offset_of!(GstMapInfo, size), 24);
        assert_eq!(offset_of!(GError, message), 8);
    }

    #[test]
    fn repeated_searches_for_an_element_give_the_same_answer() {
        if !has(&["videoconvert"]) {
            return;
        }
        assert!(has_element("videoconvert"));
        assert!(!has_element("no-such-element"));
        assert!(has_element("videoconvert"));
    }

    #[test]
    fn a_keyframe_comes_only_on_request_and_holds_its_parameter_sets() {
        if !has(&["x264enc", "h264parse"]) {
            return;
        }
        let mut session = GstEncoderSession::open(X264, &[], &config(60)).unwrap();
        for number in 0..40_u8 {
            let forced = number % 10 == 7;
            let access_unit = session
                .encode(&numbered(number, WIDTH, HEIGHT), forced)
                .unwrap();
            let types = unit_types(&access_unit);
            assert_eq!(
                types.contains(&5),
                forced || number == 0,
                "picture {number}"
            );
            if types.contains(&5) {
                assert!(types.contains(&7) && types.contains(&8), "{types:?}");
            }
        }
    }

    #[test]
    fn a_keyframe_gets_the_parameter_sets_that_its_encoder_omits() {
        if !has(&["x264enc", "h264parse"]) {
            return;
        }
        // NVENC writes the parameter sets only into the first keyframe.
        let mut pictures = encoded(60, X264);
        for picture in &mut pictures[1..] {
            picture.annex_b = extract_annexb_nal_types(&picture.annex_b, |header| {
                !matches!(header & 0x1F, 7 | 8)
            });
        }
        let pipeline = GstPipeline::build(&format!(
            "appsrc name=source is-live=true format=time \
             caps=video/x-h264,stream-format=byte-stream,alignment=au ! {H264_OUTPUT}"
        ))
        .unwrap();
        pipeline.start().unwrap();
        for picture in &pictures {
            let time_ns = picture.offset_ms as u64 * NANOS_PER_MS;
            pipeline.push(&picture.annex_b, time_ns).unwrap();
            let Output::Sample(sample) = pipeline.pull(PICTURE_LIMIT) else {
                panic!("the parser holds the picture at {} ms", picture.offset_ms);
            };
            assert_eq!(sample.time_ns(), Some(time_ns));
            let types = sample.read(unit_types).unwrap();
            assert_eq!(types.contains(&7) && types.contains(&8), picture.keyframe);
        }
    }

    #[test]
    fn a_new_bitrate_reaches_the_running_encoder() {
        if !has(&["x264enc", "h264parse"]) {
            return;
        }
        let settings = [
            ("bitrate", "2500".to_string()),
            ("no-such-property", "1".into()),
        ];
        let mut session = GstEncoderSession::open(X264, &settings, &config(30)).unwrap();
        session.encode(&numbered(1, WIDTH, HEIGHT), true).unwrap();
        session.set_bitrate(700).unwrap();
        let access_unit = session.encode(&numbered(2, WIDTH, HEIGHT), false).unwrap();
        assert!(!is_idr(&access_unit));
    }

    #[test]
    fn a_late_first_picture_is_an_error_and_never_the_next_output() {
        if !has(&["x264enc", "h264parse", "identity"]) {
            return;
        }
        // Each picture needs 400 ms, and only the first one has that time.
        let slow = format!("identity sleep-time=400000 ! {X264}");
        let mut session = GstEncoderSession::open(&slow, &[], &config(30)).unwrap();
        assert!(session.encode(&numbered(0, WIDTH, HEIGHT), true).is_ok());
        let late = session.encode(&numbered(1, WIDTH, HEIGHT), false);
        assert!(matches!(late, Err(CodecError::Stalled(_))), "{late:?}");
        // The output of picture 1 arrives now.
        std::thread::sleep(Duration::from_millis(300));
        let next = session.encode(&numbered(2, WIDTH, HEIGHT), false);
        assert!(matches!(next, Err(CodecError::Refused(_))), "{next:?}");
    }

    #[test]
    fn a_failed_encoder_gives_the_reason_of_its_element() {
        if !has(&["x264enc", "h264parse", "identity"]) {
            return;
        }
        let failing = format!("identity error-after=3 ! {X264}");
        let mut session = GstEncoderSession::open(&failing, &[], &config(30)).unwrap();
        let picture = numbered(0, WIDTH, HEIGHT);
        let started = std::time::Instant::now();
        let error = (0..5)
            .find_map(|_| session.encode(&picture, false).err())
            .expect("the element fails");
        assert!(started.elapsed() < Duration::from_secs(1));
        let CodecError::Refused(message) = error else {
            panic!("{error:?}");
        };
        assert!(message.contains("Failed after iterations"), "{message}");
    }

    #[test]
    fn an_unknown_element_or_property_is_an_error() {
        if !has(&["x264enc", "h264parse"]) {
            return;
        }
        for encoder in ["no-such-element", "x264enc no-such-property=1"] {
            let error = GstEncoderSession::open(encoder, &[], &config(30))
                .err()
                .unwrap();
            assert!(error.contains("no-such"), "{error}");
        }
    }

    #[test]
    fn a_pipeline_that_does_not_start_releases_its_file() {
        if !has(&["x264enc", "h264parse", "fakesink", "filesink", "tee"]) {
            return;
        }
        let output = tempfile::NamedTempFile::new().unwrap().into_temp_path();
        let failing = format!(
            "tee name=t ! queue ! filesink async=false location={} \
             t. ! queue ! fakesink async=false state-error=paused-to-playing t. ! queue ! {X264}",
            output.display()
        );
        assert!(GstEncoderSession::open(&failing, &[], &config(30)).is_err());
        let holders = std::fs::read_dir("/proc/self/fd")
            .unwrap()
            .filter_map(|entry| std::fs::read_link(entry.ok()?.path()).ok())
            .filter(|path| *path == *output)
            .count();
        assert_eq!(holders, 0);
    }

    #[test]
    fn a_late_decoder_gives_each_picture_at_its_own_time() {
        if !has(&["x264enc", "h264parse", "avdec_h264"]) {
            return;
        }
        let pictures = encoded(60, X264);
        // This decoder holds one picture for each of its threads.
        let backend = GstDecoderBackend {
            element: "avdec_h264 max-threads=4 thread-type=frame".into(),
        };
        for start in [0, 12, 30, 55] {
            let expected: Vec<_> = (start..(start + 10).min(60)).map(|n| (n, n)).collect();
            assert_eq!(decoded(&pictures, &backend, start).unwrap(), expected);
        }
    }

    #[test]
    fn openh264_gives_each_picture_of_a_hardware_recording_at_its_own_time() {
        if !has(&["x264enc", "h264parse"]) {
            return;
        }
        let Some(library) = super::super::openh264::tests::library() else {
            return;
        };
        // A Main or High stream makes the library hold one picture back.
        let encoder = "video/x-raw,format=I420 \
                       ! x264enc tune=zerolatency speed-preset=veryfast key-int-max=600";
        let pictures = encoded(60, encoder);
        let sps = annexb_nal_units(&pictures[0].annex_b)
            .find(|unit| unit[0] & 0x1F == 7)
            .unwrap();
        assert_ne!(sps[1], 66, "the stream does not have the Baseline profile");
        let backend = super::super::openh264::OpenH264Backend(library);
        for start in [0, 12, 30, 55] {
            let expected: Vec<_> = (start..(start + 10).min(60)).map(|n| (n, n)).collect();
            assert_eq!(decoded(&pictures, &backend, start).unwrap(), expected);
        }
    }

    #[test]
    fn a_silent_decoder_stalls_once_for_a_page() {
        if !has(&["x264enc", "h264parse", "identity"]) {
            return;
        }
        let pictures = encoded(30, X264);
        // The element drops each access unit without an error, and never ends the stream.
        let backend = GstDecoderBackend {
            element: "identity drop-probability=1 eos-after=-1 ! fakesink async=false \
                      videotestsrc is-live=true num-buffers=-1 ! valve drop=true"
                .into(),
        };
        let started = std::time::Instant::now();
        let error = decoded(&pictures, &backend, 0).unwrap_err();
        assert!(matches!(error, CodecError::Stalled(_)), "{error:?}");
        assert!(started.elapsed() < DECODED_PICTURE_LIMIT + Duration::from_secs(1));
    }
}
