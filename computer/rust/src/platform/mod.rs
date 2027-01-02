//! Platform-specific OS backend dispatch (`macos`, `linux`, `windows`).

#[cfg(not(any(target_os = "macos", target_os = "linux", target_os = "windows")))]
compile_error!("leapmux-computer-use supports macOS, Linux and Windows");

#[cfg(target_os = "macos")]
pub(crate) mod macos;

// The tests of every system compile the parts of these two modules that need no system API, and
// the native callers of these parts are then absent.
#[cfg(any(target_os = "linux", test))]
#[cfg_attr(
    not(target_os = "linux"),
    expect(dead_code, reason = "only Linux has the native callers")
)]
mod linux;

#[cfg(any(target_os = "windows", test))]
#[cfg_attr(
    not(target_os = "windows"),
    expect(dead_code, reason = "only Windows has the native callers")
)]
mod windows;

pub(crate) mod action;
mod calendar;
mod clipboard;
mod h264;
mod indicator;
mod known_elements;
#[cfg(any(target_os = "linux", target_os = "windows", test))]
pub(crate) mod media;
mod menu;
pub(crate) mod pictures;
pub(crate) mod recording;
pub(crate) mod request;
mod target;
mod text;
pub(crate) mod tracked_input;

use crate::backend::PlatformBackend;
use crate::stop::StopSignal;

/// Runtime configuration passed from the Worker into the native platform backend.
#[derive(Debug, Default, Clone)]
pub struct BackendLaunchConfig {
    /// Optional SHA-256-verified Cisco OpenH264 shared library path (Linux software fallback).
    #[cfg_attr(
        not(target_os = "linux"),
        expect(dead_code, reason = "only Linux needs the library")
    )]
    pub openh264_path: Option<std::path::PathBuf>,
}

/// Creates the native OS `PlatformBackend` for the current host platform.
#[must_use]
pub fn create_native_backend_with_config(
    config: BackendLaunchConfig,
    stop: StopSignal,
) -> Box<dyn PlatformBackend> {
    #[cfg(target_os = "macos")]
    {
        let _ = config;
        Box::new(macos::MacosBackend::new(stop))
    }
    #[cfg(target_os = "linux")]
    {
        Box::new(linux::LinuxBackend::with_openh264_path(
            config.openh264_path,
            stop,
        ))
    }
    #[cfg(target_os = "windows")]
    {
        let _ = config;
        Box::new(windows::WindowsBackend::new(stop))
    }
}
