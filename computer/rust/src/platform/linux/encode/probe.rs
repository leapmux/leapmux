//! Search for the H.264 codecs of the host.

use std::ffi::{c_int, c_uint, c_void};
use std::os::fd::AsRawFd;
use std::path::Path;
use std::sync::Arc;

use super::encoder::EncoderBackend;
use super::gstreamer::{has_element, GstDecoderBackend, GstEncoderBackend};
use super::openh264::{OpenH264, OpenH264Backend};
use super::{DecoderBackend, EncoderKind, H264Codecs};

const VA_STATUS_SUCCESS: c_int = 0;
const VA_PROFILE_H264_MAIN: c_int = 6;
const VA_PROFILE_H264_CONSTRAINED_BASELINE: c_int = 13;
const VA_ENTRYPOINT_VLD: c_int = 1;
const VA_ENTRYPOINT_ENC_SLICE: c_int = 6;
const VA_ENTRYPOINT_ENC_SLICE_LP: c_int = 8;

const VA_LIBRARY: &str = "libva.so.2";
const NVENC_LIBRARY: &str = "libnvidia-encode.so.1";

pub fn probe(openh264_path: Option<&Path>) -> H264Codecs {
    let mut encoders: Vec<Box<dyn EncoderBackend>> = Vec::new();
    let mut decoders: Vec<Box<dyn DecoderBackend>> = Vec::new();
    let hardware = |kind| {
        move |element| -> Box<dyn EncoderBackend> { Box::new(GstEncoderBackend { kind, element }) }
    };
    encoders.extend(
        vaapi_encoder_elements()
            .into_iter()
            .map(hardware(EncoderKind::VaApi)),
    );
    encoders.extend(nvenc_encoder_element().map(hardware(EncoderKind::Nvenc)));
    for element in vaapi_decoder_elements()
        .into_iter()
        .chain(nvdec_decoder_element())
    {
        decoders.push(Box::new(GstDecoderBackend { element }));
    }

    let mut openh264_error = None;
    if let Some(path) = openh264_path {
        match OpenH264::load(path) {
            Ok(library) => {
                encoders.push(Box::new(OpenH264Backend(Arc::clone(&library))));
                decoders.push(Box::new(OpenH264Backend(library)));
            }
            Err(error) => openh264_error = Some(error),
        }
    }
    H264Codecs {
        detected_libraries: [VA_LIBRARY, NVENC_LIBRARY]
            .into_iter()
            .filter(|library| load(library).is_some())
            .map(Into::into)
            .collect(),
        openh264_error,
        ..H264Codecs::new(encoders, decoders)
    }
}

/// Loads a driver library of the host.
fn load(library: &str) -> Option<libloading::Library> {
    // SAFETY: The initializers of the VA-API and NVIDIA libraries start no work.
    unsafe { libloading::Library::new(library) }.ok()
}

/// The GStreamer elements that use `entrypoint` of the GPU with the render node `node`. The
/// plugin `va` puts the name of the node into the names of the elements of a second GPU.
fn vaapi_element_names(node: &str, entrypoint: c_int) -> [String; 3] {
    let (operation, legacy) = match entrypoint {
        VA_ENTRYPOINT_ENC_SLICE => ("h264enc", "vaapih264enc"),
        VA_ENTRYPOINT_ENC_SLICE_LP => ("h264lpenc", "vaapih264enc"),
        _ => ("h264dec", "vaapih264dec"),
    };
    [
        format!("va{node}{operation}"),
        format!("va{operation}"),
        legacy.into(),
    ]
}

/// The first installed element for each pair of a GPU and an entry point that `wanted` lists.
fn vaapi_elements(
    gpus: &[(String, Vec<c_int>)],
    wanted: &[c_int],
    has_element: impl Fn(&str) -> bool,
) -> Vec<String> {
    let mut elements = Vec::new();
    for (node, entrypoints) in gpus {
        for entrypoint in wanted.iter().filter(|wanted| entrypoints.contains(wanted)) {
            let element = vaapi_element_names(node, *entrypoint)
                .into_iter()
                .find(|name| has_element(name));
            elements.extend(element.filter(|element| !elements.contains(element)));
        }
    }
    elements
}

fn vaapi_encoder_elements() -> Vec<String> {
    let wanted = [VA_ENTRYPOINT_ENC_SLICE, VA_ENTRYPOINT_ENC_SLICE_LP];
    vaapi_elements(&vaapi_h264_entrypoints(), &wanted, has_element)
}

pub fn vaapi_decoder_elements() -> Vec<String> {
    vaapi_elements(&vaapi_h264_entrypoints(), &[VA_ENTRYPOINT_VLD], has_element)
}

/// The name of the render node of each GPU with VA-API, and its entry points for H.264.
fn vaapi_h264_entrypoints() -> Vec<(String, Vec<c_int>)> {
    let (Some(va), Some(va_drm)) = (load(VA_LIBRARY), load("libva-drm.so.2")) else {
        return Vec::new();
    };
    (128..136)
        .filter_map(|number| {
            let node = format!("renderD{number}");
            let device = std::fs::File::options()
                .read(true)
                .write(true)
                .open(Path::new("/dev/dri").join(&node))
                .ok()?;
            let entrypoints = device_h264_entrypoints(&va, &va_drm, &device)?;
            Some((node, entrypoints))
        })
        .collect()
}

fn device_h264_entrypoints(
    va: &libloading::Library,
    va_drm: &libloading::Library,
    device: &std::fs::File,
) -> Option<Vec<c_int>> {
    type Display = *mut c_void;
    // SAFETY: Each type is the one of the function in `va.h` or `va_drm.h`. The display ends
    // before `device` closes. `entrypoints` has the size that the library asks for, and the
    // library writes at most that many values and their number.
    unsafe {
        let get_display = va_drm
            .get::<unsafe extern "C" fn(c_int) -> Display>(b"vaGetDisplayDRM\0")
            .ok()?;
        let initialize = va
            .get::<unsafe extern "C" fn(Display, *mut c_int, *mut c_int) -> c_int>(
                b"vaInitialize\0",
            )
            .ok()?;
        let terminate = va
            .get::<unsafe extern "C" fn(Display) -> c_int>(b"vaTerminate\0")
            .ok()?;
        let max_entrypoints = va
            .get::<unsafe extern "C" fn(Display) -> c_int>(b"vaMaxNumEntrypoints\0")
            .ok()?;
        let query = va
            .get::<unsafe extern "C" fn(Display, c_int, *mut c_int, *mut c_int) -> c_int>(
                b"vaQueryConfigEntrypoints\0",
            )
            .ok()?;

        let display = get_display(device.as_raw_fd());
        if display.is_null() {
            return None;
        }
        let (mut major, mut minor) = (0, 0);
        let mut found = Vec::new();
        if initialize(display, &raw mut major, &raw mut minor) == VA_STATUS_SUCCESS {
            for profile in [VA_PROFILE_H264_CONSTRAINED_BASELINE, VA_PROFILE_H264_MAIN] {
                let mut entrypoints = vec![0; max_entrypoints(display).max(0) as usize];
                let mut count = 0;
                if query(display, profile, entrypoints.as_mut_ptr(), &raw mut count)
                    == VA_STATUS_SUCCESS
                {
                    entrypoints.truncate(count.max(0) as usize);
                    found.append(&mut entrypoints);
                }
            }
        }
        terminate(display);
        Some(found)
    }
}

fn nvenc_encoder_element() -> Option<String> {
    first_nvidia_element(&["nvh264enc", "nvh264device1enc"])
}

pub fn nvdec_decoder_element() -> Option<String> {
    first_nvidia_element(&["nvh264dec", "nvh264sldec"])
}

fn first_nvidia_element(names: &[&str]) -> Option<String> {
    if !has_nvidia_gpu() {
        return None;
    }
    names
        .iter()
        .find(|name| has_element(name))
        .map(ToString::to_string)
}

/// Reports whether the NVIDIA driver has its video library and at least one GPU.
fn has_nvidia_gpu() -> bool {
    let (Some(nvenc), Some(cuda)) = (load(NVENC_LIBRARY), load("libcuda.so.1")) else {
        return false;
    };
    // SAFETY: Each type is the one of the function in `cuda.h`. The first lookup only tests
    // whether the symbol exists.
    unsafe {
        if nvenc
            .get::<*const ()>(b"NvEncodeAPICreateInstance\0")
            .is_err()
        {
            return false;
        }
        let (Ok(initialize), Ok(count_devices)) = (
            cuda.get::<unsafe extern "C" fn(c_uint) -> c_int>(b"cuInit\0"),
            cuda.get::<unsafe extern "C" fn(*mut c_int) -> c_int>(b"cuDeviceGetCount\0"),
        ) else {
            return false;
        };
        let mut count = 0;
        initialize(0) == 0 && count_devices(&raw mut count) == 0 && count > 0
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn elements(gpus: &[(&str, &[c_int])], wanted: &[c_int], installed: &[&str]) -> Vec<String> {
        let gpus: Vec<_> = gpus
            .iter()
            .map(|(node, entrypoints)| ((*node).to_string(), entrypoints.to_vec()))
            .collect();
        vaapi_elements(&gpus, wanted, |name| installed.contains(&name))
    }

    #[test]
    fn a_gpu_uses_the_encoder_element_of_its_own_entrypoint() {
        const ENCODE: &[c_int] = &[VA_ENTRYPOINT_ENC_SLICE, VA_ENTRYPOINT_ENC_SLICE_LP];
        let both = ["vah264enc", "vah264lpenc", "vaapih264enc"];
        let gpu = |entrypoints: &'static [c_int]| [("renderD128", entrypoints)];
        assert_eq!(elements(&gpu(&[1, 6]), ENCODE, &both), ["vah264enc"]);
        assert_eq!(elements(&gpu(&[1, 8]), ENCODE, &both), ["vah264lpenc"]);
        assert_eq!(
            elements(&gpu(&[8, 6]), ENCODE, &both),
            ["vah264enc", "vah264lpenc"]
        );
        assert_eq!(elements(&gpu(&[1]), ENCODE, &both), [""; 0]);
        // The legacy element selects the entry point itself.
        assert_eq!(
            elements(&gpu(&[6, 8]), ENCODE, &["vaapih264enc"]),
            ["vaapih264enc"]
        );
        assert_eq!(elements(&gpu(&[8]), ENCODE, &["vah264enc"]), [""; 0]);
    }

    #[test]
    fn a_second_gpu_uses_the_element_with_its_render_node() {
        let gpus: &[(&str, &[c_int])] = &[("renderD128", &[1]), ("renderD129", &[1, 6])];
        let installed = ["vah264dec", "varenderD129h264dec", "varenderD129h264enc"];
        assert_eq!(
            elements(gpus, &[VA_ENTRYPOINT_ENC_SLICE], &installed),
            ["varenderD129h264enc"]
        );
        assert_eq!(
            elements(gpus, &[VA_ENTRYPOINT_VLD], &installed),
            ["vah264dec", "varenderD129h264dec"]
        );
    }

    #[test]
    fn a_host_without_a_gpu_has_no_hardware_encoder() {
        if (128..136).any(|number| Path::new(&format!("/dev/dri/renderD{number}")).exists()) {
            return;
        }
        let codecs = H264Codecs::probe(None);
        assert_eq!(codecs.hardware_encoders(), [""; 0]);
        assert!(!codecs.decode_available());
        assert!(!codecs.openh264_available());
        assert_eq!(codecs.openh264_error(), None);
    }
}
