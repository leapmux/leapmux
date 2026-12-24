//! Tests that pin what `tauri.conf.json` says about the `main` window: the shell
//! -- not Tauri -- creates it, and it is transparent.
//!
//! `tauri.conf.json` sets `"create": false` on it, so `setup` builds it with
//! `WebviewWindowBuilder::from_config`, which is where `on_new_window` is
//! refused. A Tauri-created window would skip that refusal, and nothing at
//! compile time would notice.

use tauri::utils::{
    acl::capability::Capability,
    config::{Config, WindowConfig},
};

const BASE_CONFIG: &str = include_str!("../tauri.conf.json");

/// The platform files that Tauri merges over `tauri.conf.json`.
const PLATFORM_CONFIGS: [(&str, &str); 2] = [
    (
        "tauri.linux.conf.json",
        include_str!("../tauri.linux.conf.json"),
    ),
    (
        "tauri.windows.conf.json",
        include_str!("../tauri.windows.conf.json"),
    ),
];

fn main_window_config() -> WindowConfig {
    let config: Config =
        serde_json::from_str(BASE_CONFIG).expect("tauri.conf.json must parse as a Tauri config");
    config
        .app
        .windows
        .into_iter()
        .find(|window| window.label == crate::MAIN_WINDOW_LABEL)
        .unwrap_or_else(|| {
            panic!(
                "tauri.conf.json must declare the {} window",
                crate::MAIN_WINDOW_LABEL
            )
        })
}

// A window takes its transparency when the operating system creates it, so no
// later call can repair a lost `transparent`. See-through terminals would then
// show the color of an empty window.
#[test]
fn the_main_window_is_transparent() {
    assert!(main_window_config().transparent);
}

#[test]
fn the_main_window_sets_create_false() {
    assert!(
        !main_window_config().create,
        "the main window must set \"create\": false: setup builds it through \
         WebviewWindowBuilder::from_config, where new windows are refused. A \
         window Tauri creates from the config skips that refusal."
    );
    // Tauri merges a platform file over the base config by JSON Merge Patch,
    // which replaces an array wholesale: an `app.windows` list here would
    // drop the base window entry and its `create` field with it.
    for (name, text) in PLATFORM_CONFIGS {
        let value: serde_json::Value = serde_json::from_str(text)
            .unwrap_or_else(|err| panic!("{name} must parse as JSON: {err}"));
        assert!(
            value.pointer("/app/windows").is_none(),
            "{name} must not set app.windows; a replaced list must repeat \
             \"create\": false to keep the shell building the window"
        );
    }
}

#[test]
fn the_main_webview_cannot_create_native_webviews() {
    let capability: Capability = serde_json::from_str(include_str!("../capabilities/default.json"))
        .expect("the default capability must parse as JSON");
    assert_eq!(capability.windows, [crate::MAIN_WINDOW_LABEL]);
    assert_eq!(capability.webviews, [] as [std::string::String; 0]);
    assert!(capability.remote.is_none());
    for permission in [
        "core:webview:allow-create-webview",
        "core:webview:allow-create-webview-window",
        "core:window:allow-create",
    ] {
        assert!(
            !capability
                .permissions
                .iter()
                .any(|entry| entry.identifier().as_ref() == permission),
            "the default capability must not grant {permission}"
        );
    }
}

#[test]
fn the_main_webview_can_set_its_window_title() {
    let capability: Capability = serde_json::from_str(include_str!("../capabilities/default.json"))
        .expect("the default capability must parse as JSON");
    assert!(
        capability
            .permissions
            .iter()
            .any(|entry| entry.identifier().as_ref() == "core:window:allow-set-title"),
        "the default capability must grant core:window:allow-set-title so the native window frame title stays in sync with pageTitle"
    );
}

#[test]
fn the_notice_window_loads_only_the_bundled_notice() {
    match crate::notice_window_url() {
        tauri::WebviewUrl::App(path) => assert_eq!(path, std::path::Path::new("NOTICE.html")),
        _ => panic!("the licenses window must start on a bundled asset"),
    }
}
