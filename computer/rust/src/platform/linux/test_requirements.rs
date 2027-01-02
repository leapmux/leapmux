//! The programs and the codecs that the tests of this module need.
//!
//! A host without them skips the tests. `LEAPMUX_TEST_REQUIRE_LINUX_DESKTOP=1` and
//! `LEAPMUX_TEST_REQUIRE_LINUX_CODECS=1` make such a test fail, so that a host that must run it
//! cannot skip it unseen.

use std::path::PathBuf;

/// Finds a program of a private desktop, or returns `None` to skip the test.
pub(super) fn program(name: &str) -> Option<PathBuf> {
    let found = super::tool::find_in_path(name);
    check("LEAPMUX_TEST_REQUIRE_LINUX_DESKTOP", found.is_some(), name);
    found
}

/// Finds the Python program for a test window that needs `module`, or returns `None` to skip the
/// test.
pub(super) fn python_module(module: &str) -> Option<PathBuf> {
    let python = program("python3")?;
    let import = format!("import {module}");
    let is_present = std::process::Command::new(&python)
        .args(["-c", &import])
        .stderr(std::process::Stdio::null())
        .status()
        .is_ok_and(|status| status.success());
    check("LEAPMUX_TEST_REQUIRE_LINUX_DESKTOP", is_present, module);
    is_present.then_some(python)
}

/// Returns `is_present`, which states whether the host has a codec. A test skips without it.
pub(super) fn has_codec(name: &str, is_present: bool) -> bool {
    check("LEAPMUX_TEST_REQUIRE_LINUX_CODECS", is_present, name);
    is_present
}

/// Returns the path of the pinned OpenH264 library, which `LEAPMUX_OPENH264_PATH` gives.
pub(super) fn openh264_library() -> Option<PathBuf> {
    let path = std::env::var_os("LEAPMUX_OPENH264_PATH").filter(|path| !path.is_empty());
    has_codec("LEAPMUX_OPENH264_PATH", path.is_some());
    path.map(PathBuf::from)
}

fn check(variable: &str, is_present: bool, name: &str) {
    let is_required = std::env::var_os(variable).is_some_and(|value| value == "1");
    assert!(
        is_present || !is_required,
        "{variable} requires {name}, which this host does not have"
    );
}
