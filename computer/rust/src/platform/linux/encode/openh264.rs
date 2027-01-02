//! Software H.264 sessions through Cisco's OpenH264 library, which the companion loads at run
//! time.
//!
//! The types in this file are those of the headers `codec_api.h`, `codec_app_def.h` and
//! `codec_def.h` of OpenH264 2.6, which `install.go` in the Worker pins. A minor version can
//! change the size of a structure, so [`OpenH264::load`] refuses every other one.

use std::ffi::{c_char, c_int, c_long, c_uchar, c_uint, c_void};
use std::path::Path;
use std::ptr::{null_mut, NonNull};
use std::sync::Arc;

use super::encoder::{EncoderBackend, EncoderConfig, EncoderSession};
use super::page::{DecodedPage, DecoderSession};
use super::yuv::{i420_to_rgba, rgba_to_i420};
use super::{CodecError, DecoderBackend, EncoderKind};

const SUPPORTED_VERSION: (c_uint, c_uint) = (2, 6);

const SCREEN_CONTENT_REAL_TIME: c_int = 1;
const RC_BITRATE_MODE: c_int = 1;
const CONSTANT_ID: c_int = 0;
const VF_UNDEF: c_uchar = 5;
/// The number of BT.709 for the color primaries, the transfer function and the matrix.
const BT709: c_uchar = 1;
const VIDEO_FORMAT_I420: c_int = 23;
const VIDEO_BITSTREAM_AVC: c_int = 0;
const ERROR_CON_DISABLE: c_int = 0;
const ENCODER_OPTION_BITRATE: c_int = 5;
const ENCODER_OPTION_TRACE_LEVEL: c_int = 25;
const DECODER_OPTION_TRACE_LEVEL: c_int = 9;
const WELS_LOG_ERROR: c_int = 1;
const SPATIAL_LAYER_ALL: c_int = 4;
const MAX_SPATIAL_LAYER_NUM: usize = 4;
const MAX_LAYER_NUM_OF_FRAME: usize = 128;
const MAX_SLICES_NUM_TMP: usize = 35;

/// The best and the worst quality of a picture. The limits of the library for screen content
/// (26 to 35) leave no way to keep the bitrate of a changing screen.
const MIN_QP: c_int = 12;
const MAX_QP: c_int = 51;

#[repr(C)]
#[derive(Default)]
struct OpenH264Version {
    major: c_uint,
    minor: c_uint,
    revision: c_uint,
    reserved: c_uint,
}

#[repr(C)]
struct SSliceArgument {
    ui_slice_mode: c_int,
    ui_slice_num: c_uint,
    ui_slice_mb_num: [c_uint; MAX_SLICES_NUM_TMP],
    ui_slice_size_constraint: c_uint,
}

#[repr(C)]
struct SSpatialLayerConfig {
    i_video_width: c_int,
    i_video_height: c_int,
    f_frame_rate: f32,
    i_spatial_bitrate: c_int,
    i_max_spatial_bitrate: c_int,
    ui_profile_idc: c_int,
    ui_level_idc: c_int,
    i_d_layer_qp: c_int,
    s_slice_argument: SSliceArgument,
    b_video_signal_type_present: bool,
    ui_video_format: c_uchar,
    b_full_range: bool,
    b_color_description_present: bool,
    ui_color_primaries: c_uchar,
    ui_transfer_characteristics: c_uchar,
    ui_color_matrix: c_uchar,
    b_aspect_ratio_present: bool,
    e_aspect_ratio: c_int,
    s_aspect_ratio_ext_width: u16,
    s_aspect_ratio_ext_height: u16,
}

#[repr(C)]
struct SEncParamExt {
    i_usage_type: c_int,
    i_pic_width: c_int,
    i_pic_height: c_int,
    i_target_bitrate: c_int,
    i_rc_mode: c_int,
    f_max_frame_rate: f32,
    i_temporal_layer_num: c_int,
    i_spatial_layer_num: c_int,
    s_spatial_layers: [SSpatialLayerConfig; MAX_SPATIAL_LAYER_NUM],
    i_complexity_mode: c_int,
    ui_intra_period: c_uint,
    i_num_ref_frame: c_int,
    e_sps_pps_id_strategy: c_int,
    b_prefix_nal_adding_ctrl: bool,
    b_enable_ssei: bool,
    b_simulcast_avc: bool,
    i_padding_flag: c_int,
    i_entropy_coding_mode_flag: c_int,
    b_enable_frame_skip: bool,
    i_max_bitrate: c_int,
    i_max_qp: c_int,
    i_min_qp: c_int,
    ui_max_nal_size: c_uint,
    b_enable_long_term_reference: bool,
    i_ltr_ref_num: c_int,
    i_ltr_mark_period: c_uint,
    i_multiple_thread_idc: u16,
    b_use_load_balancing: bool,
    i_loop_filter_disable_idc: c_int,
    i_loop_filter_alpha_c0_offset: c_int,
    i_loop_filter_beta_offset: c_int,
    b_enable_denoise: bool,
    b_enable_background_detection: bool,
    b_enable_adaptive_quant: bool,
    b_enable_frame_cropping_flag: bool,
    b_enable_scene_change_detect: bool,
    b_is_lossless_link: bool,
    b_fix_rc_over_shoot: bool,
    i_idr_bitrate_ratio: c_int,
    b_psnr_y: bool,
    b_psnr_u: bool,
    b_psnr_v: bool,
}

#[repr(C)]
struct SBitrateInfo {
    i_layer: c_int,
    i_bitrate: c_int,
}

#[repr(C)]
struct SSourcePicture {
    i_color_format: c_int,
    i_stride: [c_int; 4],
    p_data: [*mut c_uchar; 4],
    i_pic_width: c_int,
    i_pic_height: c_int,
    ui_time_stamp: i64,
    b_psnr_y: bool,
    b_psnr_u: bool,
    b_psnr_v: bool,
}

#[repr(C)]
struct SLayerBSInfo {
    ui_temporal_id: c_uchar,
    ui_spatial_id: c_uchar,
    ui_quality_id: c_uchar,
    e_frame_type: c_int,
    ui_layer_type: c_uchar,
    i_sub_seq_id: c_int,
    i_nal_count: c_int,
    p_nal_length_in_byte: *mut c_int,
    p_bs_buf: *mut c_uchar,
    r_psnr: [f32; 3],
}

#[repr(C)]
struct SFrameBSInfo {
    i_layer_num: c_int,
    s_layer_info: [SLayerBSInfo; MAX_LAYER_NUM_OF_FRAME],
    e_frame_type: c_int,
    i_frame_size_in_bytes: c_int,
    ui_time_stamp: i64,
}

type Encoder = *mut *const ISVCEncoderVtbl;

/// The methods of the C++ class. `force_intra_frame` has the layer number that the C declaration
/// in the header omits.
#[repr(C)]
struct ISVCEncoderVtbl {
    initialize: unsafe extern "C" fn(Encoder, *const c_void) -> c_int,
    initialize_ext: unsafe extern "C" fn(Encoder, *const SEncParamExt) -> c_int,
    get_default_params: unsafe extern "C" fn(Encoder, *mut SEncParamExt) -> c_int,
    uninitialize: unsafe extern "C" fn(Encoder) -> c_int,
    encode_frame: unsafe extern "C" fn(Encoder, *const SSourcePicture, *mut SFrameBSInfo) -> c_int,
    encode_parameter_sets: unsafe extern "C" fn(Encoder, *mut SFrameBSInfo) -> c_int,
    force_intra_frame: unsafe extern "C" fn(Encoder, bool, c_int) -> c_int,
    set_option: unsafe extern "C" fn(Encoder, c_int, *mut c_void) -> c_int,
    get_option: unsafe extern "C" fn(Encoder, c_int, *mut c_void) -> c_int,
}

#[repr(C)]
struct SVideoProperty {
    size: c_uint,
    e_video_bs_type: c_int,
}

#[repr(C)]
struct SDecodingParam {
    p_file_name_restructed: *mut c_char,
    ui_cpu_load: c_uint,
    ui_target_dq_layer: c_uchar,
    e_ec_active_idc: c_int,
    b_parse_only: bool,
    s_video_property: SVideoProperty,
}

#[repr(C)]
struct SSysMemBuffer {
    i_width: c_int,
    i_height: c_int,
    i_format: c_int,
    i_stride: [c_int; 2],
}

/// `system_buffer` is the only member of a union in the header.
#[repr(C)]
struct SBufferInfo {
    i_buffer_status: c_int,
    ui_in_bs_time_stamp: u64,
    ui_out_yuv_time_stamp: u64,
    system_buffer: SSysMemBuffer,
    p_dst: [*mut c_uchar; 3],
}

type Decoder = *mut *const ISVCDecoderVtbl;
type DecodeFrame = unsafe extern "C" fn(
    Decoder,
    *const c_uchar,
    c_int,
    *mut *mut c_uchar,
    *mut SBufferInfo,
) -> c_int;

#[repr(C)]
struct ISVCDecoderVtbl {
    initialize: unsafe extern "C" fn(Decoder, *const SDecodingParam) -> c_long,
    uninitialize: unsafe extern "C" fn(Decoder) -> c_long,
    decode_frame: unsafe extern "C" fn(
        Decoder,
        *const c_uchar,
        c_int,
        *mut *mut c_uchar,
        *mut c_int,
        *mut c_int,
        *mut c_int,
    ) -> c_int,
    decode_frame_no_delay: DecodeFrame,
    decode_frame2: DecodeFrame,
    flush_frame: unsafe extern "C" fn(Decoder, *mut *mut c_uchar, *mut SBufferInfo) -> c_int,
    decode_parser: unsafe extern "C" fn(Decoder, *const c_uchar, c_int, *mut c_void) -> c_int,
    decode_frame_ex: unsafe extern "C" fn(
        Decoder,
        *const c_uchar,
        c_int,
        *mut c_uchar,
        c_int,
        *mut c_int,
        *mut c_int,
        *mut c_int,
        *mut c_int,
    ) -> c_int,
    set_option: unsafe extern "C" fn(Decoder, c_int, *mut c_void) -> c_long,
    get_option: unsafe extern "C" fn(Decoder, c_int, *mut c_void) -> c_long,
}

/// The loaded library. The sessions keep it loaded.
pub struct OpenH264 {
    create_encoder: unsafe extern "C" fn(*mut Encoder) -> c_int,
    destroy_encoder: unsafe extern "C" fn(Encoder),
    create_decoder: unsafe extern "C" fn(*mut Decoder) -> c_long,
    destroy_decoder: unsafe extern "C" fn(Decoder),
    _library: libloading::Library,
}

impl OpenH264 {
    /// # Errors
    /// Returns an error when the file is no OpenH264 library of the supported version.
    pub fn load(path: &Path) -> Result<Arc<Self>, String> {
        let failed = |error: libloading::Error| {
            format!("OpenH264 cannot be loaded from {}: {error}", path.display())
        };
        // SAFETY: The Worker verified the hash of this library, or the user configured it.
        let library = unsafe { libloading::Library::new(path) }.map_err(failed)?;
        // SAFETY: Each type is the one of the function in `codec_api.h`. The version function
        // exists with this type in every version, and it fills the structure.
        let library = unsafe {
            let get_version = library
                .get::<unsafe extern "C" fn(*mut OpenH264Version)>(b"WelsGetCodecVersionEx\0")
                .map_err(failed)?;
            let mut version = OpenH264Version::default();
            get_version(&raw mut version);
            if (version.major, version.minor) != SUPPORTED_VERSION {
                return Err(format!(
                    "OpenH264 in {} has the version {}.{}.{}, but LeapMux supports only {}.{}",
                    path.display(),
                    version.major,
                    version.minor,
                    version.revision,
                    SUPPORTED_VERSION.0,
                    SUPPORTED_VERSION.1
                ));
            }
            Self {
                create_encoder: *library.get(b"WelsCreateSVCEncoder\0").map_err(failed)?,
                destroy_encoder: *library.get(b"WelsDestroySVCEncoder\0").map_err(failed)?,
                create_decoder: *library.get(b"WelsCreateDecoder\0").map_err(failed)?,
                destroy_decoder: *library.get(b"WelsDestroyDecoder\0").map_err(failed)?,
                _library: library,
            }
        };
        Ok(Arc::new(library))
    }
}

/// The software encoder and decoder of a loaded library.
pub struct OpenH264Backend(pub Arc<OpenH264>);

impl EncoderBackend for OpenH264Backend {
    fn kind(&self) -> EncoderKind {
        EncoderKind::OpenH264
    }

    fn open(&self, config: &EncoderConfig) -> Result<Box<dyn EncoderSession>, CodecError> {
        let session = OpenH264Encoder::open(Arc::clone(&self.0), config)?;
        Ok(Box::new(session))
    }
}

impl DecoderBackend for OpenH264Backend {
    fn open(&self) -> Result<Box<dyn DecoderSession>, CodecError> {
        let session = OpenH264Decoder::open(Arc::clone(&self.0))?;
        Ok(Box::new(session))
    }
}

fn check(function: &str, code: impl Into<i64>) -> Result<(), CodecError> {
    match code.into() {
        0 => Ok(()),
        code => Err(CodecError::Refused(format!(
            "OpenH264 {function} failed with code {code}"
        ))),
    }
}

/// `width` and `height` as the C type. An H.264 picture is far below its limit.
fn c_size(width: usize, height: usize) -> Result<(c_int, c_int), CodecError> {
    match (c_int::try_from(width), c_int::try_from(height)) {
        (Ok(width), Ok(height)) => Ok((width, height)),
        _ => Err(CodecError::Refused(format!(
            "a picture of {width}x{height} pixels is too large"
        ))),
    }
}

struct OpenH264Encoder {
    raw: NonNull<*const ISVCEncoderVtbl>,
    width: usize,
    height: usize,
    library: Arc<OpenH264>,
}

impl OpenH264Encoder {
    fn vtable(&self) -> Result<&ISVCEncoderVtbl, CodecError> {
        // SAFETY: `raw` is a live encoder created by `WelsCreateSVCEncoder`, and we check its
        // vtable pointer for null before dereferencing it.
        unsafe { (*self.raw.as_ptr()).as_ref() }
            .ok_or_else(|| CodecError::Refused("OpenH264 encoder returned a null vtable".into()))
    }

    fn open(library: Arc<OpenH264>, config: &EncoderConfig) -> Result<Self, CodecError> {
        let (width, height) = c_size(config.width, config.height)?;
        let mut raw = null_mut();
        // SAFETY: The function stores a new encoder in `raw`.
        check("WelsCreateSVCEncoder", unsafe {
            (library.create_encoder)(&raw mut raw)
        })?;
        let raw = NonNull::new(raw).ok_or_else(|| {
            CodecError::Refused("OpenH264 WelsCreateSVCEncoder returned a null encoder".into())
        })?;
        let session = Self {
            raw,
            width: config.width,
            height: config.height,
            library,
        };
        let raw_ptr = session.raw.as_ptr();
        let vtable = session.vtable()?;
        let mut level = WELS_LOG_ERROR;
        // SAFETY: `raw_ptr` is a live encoder with a verified vtable, and the option takes a
        // pointer to a C integer. All fields of the parameters accept zero, and the library fills
        // them in.
        let mut param: SEncParamExt = unsafe {
            (vtable.set_option)(raw_ptr, ENCODER_OPTION_TRACE_LEVEL, (&raw mut level).cast());
            std::mem::zeroed()
        };
        // SAFETY: `raw_ptr` is a live encoder, and `param` has the size that this version expects.
        check("GetDefaultParams", unsafe {
            (vtable.get_default_params)(raw_ptr, &raw mut param)
        })?;
        param.i_usage_type = SCREEN_CONTENT_REAL_TIME;
        param.i_pic_width = width;
        param.i_pic_height = height;
        param.i_target_bitrate = bits_per_second(config.bitrate_kbps);
        param.i_rc_mode = RC_BITRATE_MODE;
        param.f_max_frame_rate = f32::from(u8::try_from(config.fps).unwrap_or(u8::MAX));
        param.i_min_qp = MIN_QP;
        param.i_max_qp = MAX_QP;
        // A caller needs one output for each picture. The library would otherwise skip most
        // pictures for a second after a keyframe or a change of the window.
        param.b_enable_frame_skip = false;
        // Each keyframe repeats the same parameter sets, so the header of a recording is correct
        // for all of them.
        param.e_sps_pps_id_strategy = CONSTANT_ID;
        let layer = &mut param.s_spatial_layers[0];
        layer.i_video_width = width;
        layer.i_video_height = height;
        layer.f_frame_rate = param.f_max_frame_rate;
        layer.i_spatial_bitrate = param.i_target_bitrate;
        // `rgba_to_i420` uses BT.709 with the limited range.
        layer.b_video_signal_type_present = true;
        layer.ui_video_format = VF_UNDEF;
        layer.b_full_range = false;
        layer.b_color_description_present = true;
        layer.ui_color_primaries = BT709;
        layer.ui_transfer_characteristics = BT709;
        layer.ui_color_matrix = BT709;
        // SAFETY: `raw_ptr` is a live encoder, and `param` lives during the call.
        check("InitializeExt", unsafe {
            (vtable.initialize_ext)(raw_ptr, &raw const param)
        })?;
        Ok(session)
    }
}

fn bits_per_second(bitrate_kbps: u32) -> c_int {
    c_int::try_from(bitrate_kbps.max(250).saturating_mul(1_000)).unwrap_or(c_int::MAX)
}

impl EncoderSession for OpenH264Encoder {
    fn encode(&mut self, rgba: &[u8], force_keyframe: bool) -> Result<Vec<u8>, CodecError> {
        let (width, height) = c_size(self.width, self.height)?;
        let raw_ptr = self.raw.as_ptr();
        let vtable = self.vtable()?;
        if force_keyframe {
            // SAFETY: `raw_ptr` is a live and initialized encoder. -1 selects each layer.
            check("ForceIntraFrame", unsafe {
                (vtable.force_intra_frame)(raw_ptr, true, -1)
            })?;
        }
        let mut planes = rgba_to_i420(rgba, self.width, self.height);
        let picture = SSourcePicture {
            i_color_format: VIDEO_FORMAT_I420,
            i_stride: [width, width / 2, width / 2, 0],
            p_data: [
                planes.y.as_mut_ptr(),
                planes.u.as_mut_ptr(),
                planes.v.as_mut_ptr(),
                null_mut(),
            ],
            i_pic_width: width,
            i_pic_height: height,
            // The library counts the time itself. It needs the time only to skip pictures.
            ui_time_stamp: 0,
            b_psnr_y: false,
            b_psnr_u: false,
            b_psnr_v: false,
        };
        // SAFETY: Each field of this C structure accepts zero.
        let mut info: SFrameBSInfo = unsafe { std::mem::zeroed() };
        // SAFETY: `raw_ptr` is a live and initialized encoder. The planes have the size and the
        // strides of `picture`, and `info` has the size that this version writes.
        check("EncodeFrame", unsafe {
            (vtable.encode_frame)(raw_ptr, &raw const picture, &raw mut info)
        })?;
        let mut annex_b = Vec::with_capacity(info.i_frame_size_in_bytes.max(0) as usize);
        let layers = usize::try_from(info.i_layer_num).unwrap_or(0);
        for layer in info.s_layer_info.iter().take(layers) {
            let count = usize::try_from(layer.i_nal_count).unwrap_or(0);
            if count == 0 || layer.p_bs_buf.is_null() || layer.p_nal_length_in_byte.is_null() {
                continue;
            }
            // SAFETY: The encoder keeps the lengths of `count` NAL units, and the units one
            // after the other, until the next call.
            annex_b.extend_from_slice(unsafe {
                let lengths = std::slice::from_raw_parts(layer.p_nal_length_in_byte, count);
                let bytes = lengths.iter().map(|&length| length.max(0) as usize).sum();
                std::slice::from_raw_parts(layer.p_bs_buf, bytes)
            });
        }
        if annex_b.is_empty() {
            return Err(CodecError::Refused("OpenH264 skipped the picture".into()));
        }
        Ok(annex_b)
    }

    fn set_bitrate(&mut self, bitrate_kbps: u32) -> Result<(), CodecError> {
        let mut bitrate = SBitrateInfo {
            i_layer: SPATIAL_LAYER_ALL,
            i_bitrate: bits_per_second(bitrate_kbps),
        };
        let raw_ptr = self.raw.as_ptr();
        let vtable = self.vtable()?;
        // SAFETY: `raw_ptr` is a live and initialized encoder, and this option takes a pointer to
        // `SBitrateInfo`.
        check("SetOption", unsafe {
            (vtable.set_option)(raw_ptr, ENCODER_OPTION_BITRATE, (&raw mut bitrate).cast())
        })
    }
}

impl Drop for OpenH264Encoder {
    fn drop(&mut self) {
        let raw_ptr = self.raw.as_ptr();
        // SAFETY: This value is the only owner of the live encoder.
        unsafe {
            if let Some(vtable) = (*raw_ptr).as_ref() {
                (vtable.uninitialize)(raw_ptr);
            }
            (self.library.destroy_encoder)(raw_ptr);
        }
    }
}

struct OpenH264Decoder {
    raw: NonNull<*const ISVCDecoderVtbl>,
    library: Arc<OpenH264>,
}

impl OpenH264Decoder {
    fn vtable(&self) -> Result<&ISVCDecoderVtbl, CodecError> {
        // SAFETY: `raw` is a live decoder created by `WelsCreateDecoder`, and we check its vtable
        // pointer for null before dereferencing it.
        unsafe { (*self.raw.as_ptr()).as_ref() }
            .ok_or_else(|| CodecError::Refused("OpenH264 decoder returned a null vtable".into()))
    }

    fn open(library: Arc<OpenH264>) -> Result<Self, CodecError> {
        let mut raw = null_mut();
        // SAFETY: The function stores a new decoder in `raw`.
        check("WelsCreateDecoder", unsafe {
            (library.create_decoder)(&raw mut raw)
        })?;
        let raw = NonNull::new(raw).ok_or_else(|| {
            CodecError::Refused("OpenH264 WelsCreateDecoder returned a null decoder".into())
        })?;
        let session = Self { raw, library };
        let raw_ptr = session.raw.as_ptr();
        let vtable = session.vtable()?;
        let param = SDecodingParam {
            p_file_name_restructed: null_mut(),
            ui_cpu_load: 0,
            ui_target_dq_layer: c_uchar::MAX,
            e_ec_active_idc: ERROR_CON_DISABLE,
            b_parse_only: false,
            s_video_property: SVideoProperty {
                size: size_of::<SVideoProperty>() as c_uint,
                e_video_bs_type: VIDEO_BITSTREAM_AVC,
            },
        };
        let mut level = WELS_LOG_ERROR;
        // SAFETY: `raw_ptr` is a live decoder with a verified vtable, the option takes a pointer
        // to a C integer, and `param` lives during the call.
        check("Initialize", unsafe {
            (vtable.set_option)(raw_ptr, DECODER_OPTION_TRACE_LEVEL, (&raw mut level).cast());
            (vtable.initialize)(raw_ptr, &raw const param)
        })?;
        Ok(session)
    }

    /// Runs one decode function, and gives the picture that comes out to `page`. Returns false
    /// when no picture comes out.
    fn take_picture(
        &mut self,
        offset_ms: i64,
        page: &mut DecodedPage,
        decode: impl FnOnce(Decoder, &ISVCDecoderVtbl, *mut *mut c_uchar, *mut SBufferInfo) -> c_int,
    ) -> Result<bool, CodecError> {
        let raw_ptr = self.raw.as_ptr();
        let vtable = self.vtable()?;
        let mut planes: [*mut c_uchar; 3] = [null_mut(); 3];
        // SAFETY: Each field of this C structure accepts zero.
        let mut info: SBufferInfo = unsafe { std::mem::zeroed() };
        info.ui_in_bs_time_stamp = offset_ms as u64;
        let code = decode(raw_ptr, vtable, planes.as_mut_ptr(), &raw mut info);
        if info.i_buffer_status != 1 {
            return Ok(false);
        }
        // A picture with an error is damaged, so the page does not get it.
        let picture_ms = info.ui_out_yuv_time_stamp as i64;
        if code != 0 || !page.needs(picture_ms) || planes.iter().any(|plane| plane.is_null()) {
            return Ok(true);
        }
        let buffer = &info.system_buffer;
        let [width, height, y_stride, uv_stride] = [
            buffer.i_width,
            buffer.i_height,
            buffer.i_stride[0],
            buffer.i_stride[1],
        ]
        .map(|value| usize::try_from(value).unwrap_or(0));
        if width == 0 || height == 0 || y_stride < width || uv_stride < width.div_ceil(2) {
            return Err(CodecError::Refused(
                "OpenH264 gave a picture without a valid size".into(),
            ));
        }
        // SAFETY: The decoder keeps the planes until the next call. Each one has a row for each
        // stride, and the color planes have half of the rows.
        let rgba = unsafe {
            let color_length = uv_stride * height.div_ceil(2);
            i420_to_rgba(
                [
                    std::slice::from_raw_parts(planes[0], y_stride * height),
                    std::slice::from_raw_parts(planes[1], color_length),
                    std::slice::from_raw_parts(planes[2], color_length),
                ],
                y_stride,
                uv_stride,
                width,
                height,
            )
        };
        page.add(picture_ms, &rgba, width as u32, height as u32)?;
        Ok(true)
    }
}

impl DecoderSession for OpenH264Decoder {
    fn push(
        &mut self,
        offset_ms: i64,
        access_unit: &[u8],
        page: &mut DecodedPage,
    ) -> Result<(), CodecError> {
        let length = c_int::try_from(access_unit.len())
            .map_err(|_| CodecError::Refused("an access unit is too large".into()))?;
        // An empty input makes the decoder complete the picture of the access unit.
        // `DecodeFrameNoDelay` makes the same two calls, but it keeps only the second picture.
        for (data, length) in [(access_unit.as_ptr(), length), (std::ptr::null(), 0)] {
            self.take_picture(offset_ms, page, |raw, vtable, planes, info| {
                // SAFETY: `raw` is a live and initialized decoder with a verified vtable. The
                // access unit has `length` bytes, and `planes` and `info` have the types of the
                // header.
                unsafe { (vtable.decode_frame2)(raw, data, length, planes, info) }
            })?;
        }
        Ok(())
    }

    fn finish(&mut self, page: &mut DecodedPage) -> Result<(), CodecError> {
        // The decoder holds pictures back for every profile but Baseline.
        while !page.is_complete() {
            let has_picture = self.take_picture(0, page, |raw, vtable, planes, info| {
                // SAFETY: `raw` is a live and initialized decoder with a verified vtable, and
                // `planes` and `info` have the types of the header.
                unsafe { (vtable.flush_frame)(raw, planes, info) }
            })?;
            if !has_picture {
                break;
            }
        }
        Ok(())
    }
}

impl Drop for OpenH264Decoder {
    fn drop(&mut self) {
        let raw_ptr = self.raw.as_ptr();
        // SAFETY: This value is the only owner of the live decoder.
        unsafe {
            if let Some(vtable) = (*raw_ptr).as_ref() {
                (vtable.uninitialize)(raw_ptr);
            }
            (self.library.destroy_decoder)(raw_ptr);
        }
    }
}

#[cfg(test)]
pub(super) mod tests {
    use std::mem::{align_of, offset_of};

    use super::super::test_pictures::{number_of, numbered, scrolling_text};
    use super::*;
    use crate::platform::h264;
    use crate::platform::linux::test_requirements::openh264_library;
    use crate::platform::media::{annexb_nal_units, decode_jpeg_to_rgba};

    /// The pinned library, which only a container for these tests has.
    pub fn library() -> Option<Arc<OpenH264>> {
        let path = openh264_library()?;
        Some(OpenH264::load(&path).expect("LEAPMUX_OPENH264_PATH has the pinned library"))
    }

    fn config(width: usize, height: usize, bitrate_kbps: u32) -> EncoderConfig {
        EncoderConfig {
            width,
            height,
            fps: 30,
            bitrate_kbps,
        }
    }

    fn unit_types(access_unit: &[u8]) -> Vec<u8> {
        annexb_nal_units(access_unit)
            .map(|unit| unit[0] & 0x1F)
            .collect()
    }

    /// The numbers come from a C++ program that includes the headers of the tag v2.6.0.
    #[test]
    fn structures_have_the_layout_of_openh264_2_6() {
        assert_eq!(size_of::<OpenH264Version>(), 16);

        assert_eq!(size_of::<SSliceArgument>(), 152);
        assert_eq!(offset_of!(SSliceArgument, ui_slice_size_constraint), 148);

        assert_eq!(size_of::<SSpatialLayerConfig>(), 200);
        assert_eq!(offset_of!(SSpatialLayerConfig, i_d_layer_qp), 28);
        assert_eq!(offset_of!(SSpatialLayerConfig, s_slice_argument), 32);
        assert_eq!(
            offset_of!(SSpatialLayerConfig, b_video_signal_type_present),
            184
        );
        assert_eq!(offset_of!(SSpatialLayerConfig, ui_color_matrix), 190);
        assert_eq!(offset_of!(SSpatialLayerConfig, e_aspect_ratio), 192);
        assert_eq!(
            offset_of!(SSpatialLayerConfig, s_aspect_ratio_ext_width),
            196
        );

        assert_eq!(size_of::<SEncParamExt>(), 924);
        assert_eq!(offset_of!(SEncParamExt, i_temporal_layer_num), 24);
        assert_eq!(offset_of!(SEncParamExt, s_spatial_layers), 32);
        assert_eq!(offset_of!(SEncParamExt, i_complexity_mode), 832);
        assert_eq!(offset_of!(SEncParamExt, e_sps_pps_id_strategy), 844);
        assert_eq!(offset_of!(SEncParamExt, i_padding_flag), 852);
        assert_eq!(offset_of!(SEncParamExt, b_enable_frame_skip), 860);
        assert_eq!(offset_of!(SEncParamExt, i_max_qp), 868);
        assert_eq!(offset_of!(SEncParamExt, i_min_qp), 872);
        assert_eq!(offset_of!(SEncParamExt, b_enable_long_term_reference), 880);
        assert_eq!(offset_of!(SEncParamExt, i_multiple_thread_idc), 892);
        assert_eq!(offset_of!(SEncParamExt, b_use_load_balancing), 894);
        assert_eq!(offset_of!(SEncParamExt, i_loop_filter_disable_idc), 896);
        assert_eq!(offset_of!(SEncParamExt, b_enable_denoise), 908);
        assert_eq!(offset_of!(SEncParamExt, b_fix_rc_over_shoot), 914);
        assert_eq!(offset_of!(SEncParamExt, i_idr_bitrate_ratio), 916);
        assert_eq!(offset_of!(SEncParamExt, b_psnr_v), 922);

        assert_eq!(size_of::<SBitrateInfo>(), 8);

        assert_eq!(size_of::<SSourcePicture>(), 80);
        assert_eq!(offset_of!(SSourcePicture, i_stride), 4);
        assert_eq!(offset_of!(SSourcePicture, p_data), 24);
        assert_eq!(offset_of!(SSourcePicture, i_pic_width), 56);
        assert_eq!(offset_of!(SSourcePicture, ui_time_stamp), 64);
        assert_eq!(offset_of!(SSourcePicture, b_psnr_y), 72);

        assert_eq!(size_of::<SLayerBSInfo>(), 56);
        assert_eq!(offset_of!(SLayerBSInfo, e_frame_type), 4);
        assert_eq!(offset_of!(SLayerBSInfo, i_nal_count), 16);
        assert_eq!(offset_of!(SLayerBSInfo, p_nal_length_in_byte), 24);
        assert_eq!(offset_of!(SLayerBSInfo, p_bs_buf), 32);
        assert_eq!(offset_of!(SLayerBSInfo, r_psnr), 40);

        assert_eq!(size_of::<SFrameBSInfo>(), 7192);
        assert_eq!(align_of::<SFrameBSInfo>(), 8);
        assert_eq!(offset_of!(SFrameBSInfo, s_layer_info), 8);
        assert_eq!(offset_of!(SFrameBSInfo, e_frame_type), 7176);
        assert_eq!(offset_of!(SFrameBSInfo, i_frame_size_in_bytes), 7180);
        assert_eq!(offset_of!(SFrameBSInfo, ui_time_stamp), 7184);

        assert_eq!(size_of::<ISVCEncoderVtbl>(), 72);
        assert_eq!(offset_of!(ISVCEncoderVtbl, initialize_ext), 8);
        assert_eq!(offset_of!(ISVCEncoderVtbl, encode_frame), 32);
        assert_eq!(offset_of!(ISVCEncoderVtbl, force_intra_frame), 48);
        assert_eq!(offset_of!(ISVCEncoderVtbl, set_option), 56);

        assert_eq!(size_of::<SDecodingParam>(), 32);
        assert_eq!(offset_of!(SDecodingParam, ui_cpu_load), 8);
        assert_eq!(offset_of!(SDecodingParam, ui_target_dq_layer), 12);
        assert_eq!(offset_of!(SDecodingParam, e_ec_active_idc), 16);
        assert_eq!(offset_of!(SDecodingParam, b_parse_only), 20);
        assert_eq!(offset_of!(SDecodingParam, s_video_property), 24);

        assert_eq!(size_of::<SBufferInfo>(), 72);
        assert_eq!(offset_of!(SBufferInfo, ui_in_bs_time_stamp), 8);
        assert_eq!(offset_of!(SBufferInfo, ui_out_yuv_time_stamp), 16);
        assert_eq!(offset_of!(SBufferInfo, system_buffer), 24);
        assert_eq!(offset_of!(SBufferInfo, p_dst), 48);

        assert_eq!(size_of::<ISVCDecoderVtbl>(), 80);
        assert_eq!(offset_of!(ISVCDecoderVtbl, decode_frame2), 32);
        assert_eq!(offset_of!(ISVCDecoderVtbl, flush_frame), 40);
        assert_eq!(offset_of!(ISVCDecoderVtbl, set_option), 64);
    }

    #[test]
    fn a_library_without_the_supported_version_is_refused() {
        let error = OpenH264::load(Path::new("libc.so.6")).err().unwrap();
        assert!(
            error.contains("OpenH264 cannot be loaded from libc.so.6"),
            "{error}"
        );
        assert!(OpenH264::load(Path::new("/nonexistent/libopenh264.so")).is_err());
        // A distribution can have version 2.4 or older under this name.
        assert!(OpenH264::load(Path::new("libopenh264.so.7")).is_err());
    }

    #[test]
    fn each_picture_survives_encoding_and_decoding() {
        let Some(library) = library() else { return };
        let (width, height) = (640, 480);
        let mut encoder =
            OpenH264Encoder::open(Arc::clone(&library), &config(width, height, 3_000)).unwrap();
        let mut decoder = OpenH264Decoder::open(library).unwrap();
        let mut keyframes = Vec::new();
        for number in 0..60_u8 {
            let access_unit = encoder
                .encode(&numbered(number, width, height), number == 25)
                .unwrap();
            let types = unit_types(&access_unit);
            if types.contains(&5) {
                assert_eq!(
                    types[..2],
                    [7, 8],
                    "a keyframe starts with its parameter sets"
                );
                keyframes.push(extract_parameter_sets(&access_unit));
            }
            assert_eq!(
                types.contains(&5),
                number == 0 || number == 25,
                "picture {number}"
            );
            let mut page = DecodedPage::new(vec![1_000 + i64::from(number)]);
            decoder
                .push(1_000 + i64::from(number), &access_unit, &mut page)
                .unwrap();
            decoder.finish(&mut page).unwrap();
            let stills = page.into_stills();
            let (rgba, w, h) = decode_jpeg_to_rgba(&stills[0].image).unwrap();
            assert_eq!((w as usize, h as usize), (width, height));
            assert_eq!(number_of(&rgba, width, height), number);
        }
        assert_eq!(
            keyframes[0], keyframes[1],
            "each keyframe repeats the parameter sets"
        );
    }

    fn extract_parameter_sets(access_unit: &[u8]) -> Vec<u8> {
        crate::platform::media::extract_annexb_sps_pps(access_unit)
    }

    #[test]
    fn the_stream_describes_its_colors_and_keeps_them() {
        let Some(library) = library() else { return };
        let mut encoder =
            OpenH264Encoder::open(Arc::clone(&library), &config(320, 240, 3_000)).unwrap();
        let color = [220, 40, 30];
        let rgba = [color[0], color[1], color[2], 255].repeat(320 * 240);
        let access_unit = encoder.encode(&rgba, true).unwrap();
        let sps = annexb_nal_units(&access_unit)
            .find(|unit| unit[0] & 0x1F == 7)
            .unwrap();
        // The limited range, and the number of BT.709 for each of the three properties.
        assert_eq!(h264::color_description(sps), Some((false, [1, 1, 1])));

        let mut decoder = OpenH264Decoder::open(library).unwrap();
        let mut page = DecodedPage::new(vec![7]);
        decoder.push(7, &access_unit, &mut page).unwrap();
        let (shown, _, _) = decode_jpeg_to_rgba(&page.into_stills()[0].image).unwrap();
        let center = &shown[(120 * 320 + 160) * 4..][..3];
        assert!(
            center.iter().zip(&color).all(|(a, b)| a.abs_diff(*b) < 10),
            "{color:?} became {center:?}"
        );
    }

    #[test]
    fn a_changing_screen_loses_no_picture_and_keeps_the_bitrate() {
        let Some(library) = library() else { return };
        let (width, height) = (1_280, 720);
        let mut encoder = OpenH264Encoder::open(library, &config(width, height, 3_000)).unwrap();
        let mut bytes = 0;
        for number in 0..90_usize {
            // One second without a change, one with a new screen, and one that scrolls.
            let first_line = match number {
                0..30 => 0,
                30..60 => 5_000,
                _ => 5_000 + (number - 60) * 4,
            };
            let access_unit = encoder
                .encode(&scrolling_text(first_line, width, height), false)
                .unwrap_or_else(|error| panic!("picture {number}: {error}"));
            if number >= 60 {
                bytes += access_unit.len();
            }
        }
        assert!(bytes * 8 < 3_600_000, "{} bits in one second", bytes * 8);
    }

    #[test]
    fn a_new_bitrate_applies_without_a_keyframe() {
        let Some(library) = library() else { return };
        let (width, height) = (1_280, 720);
        let mut encoder = OpenH264Encoder::open(library, &config(width, height, 6_000)).unwrap();
        let second = |encoder: &mut OpenH264Encoder, start: usize| -> usize {
            (start..start + 30)
                .map(|number| {
                    let picture = scrolling_text(number * 4, width, height);
                    let access_unit = encoder.encode(&picture, false).unwrap();
                    assert_eq!(unit_types(&access_unit).contains(&5), number == 0);
                    access_unit.len()
                })
                .sum()
        };
        second(&mut encoder, 0);
        let before = second(&mut encoder, 30);
        encoder.set_bitrate(1_000).unwrap();
        second(&mut encoder, 60);
        let after = second(&mut encoder, 90);
        assert!(after * 2 < before, "{before} bytes, then {after}");
    }

    #[test]
    fn the_largest_picture_of_a_stream_is_accepted_and_the_one_of_a_5k_display_is_not() {
        let Some(library) = library() else { return };
        let encode = |width: u32, height: u32| {
            let config = config(width as usize, height as usize, 8_000);
            OpenH264Encoder::open(library.clone(), &config).and_then(|mut encoder| {
                encoder.encode(&vec![9; (width * height * 4) as usize], true)
            })
        };
        let (width, height) = crate::flow::encoded_dimensions(5120, 2880);
        assert_ne!(encode(width, height).unwrap(), Vec::<u8>::new());
        assert!(matches!(encode(5120, 2880), Err(CodecError::Refused(_))));
    }

    #[test]
    fn a_picture_that_is_too_small_is_refused() {
        let Some(library) = library() else { return };
        let result = OpenH264Encoder::open(library, &config(8, 8, 1_000))
            .and_then(|mut encoder| encoder.encode(&[0; 8 * 8 * 4], true));
        assert!(matches!(result, Err(CodecError::Refused(_))));
    }
}
