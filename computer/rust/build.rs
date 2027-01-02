use sha2::{Digest, Sha256};

fn main() {
    check_recognition_models();
    indicator_tokens();

    let schemas = [
        "../../proto/leapmux/computer_ipc/v1/ipc.proto",
        "../../proto/leapmux/v1/media.proto",
        "../../proto/leapmux/v1/computer.proto",
        "../../proto/leapmux/v1/channel.proto",
        "../../proto/leapmux/v1/storage.proto",
        "../../proto/leapmux/v1/scope.proto",
    ];
    for schema in schemas {
        println!("cargo:rerun-if-changed={schema}");
    }
    println!("cargo:rerun-if-changed=../../proto/leapmux/v1/access.proto");
    let mut config = prost_build::Config::new();
    config
        .compile_protos(&schemas, &["../../proto"])
        .expect("compile computer_ipc and computer protobuf schemas");

    match std::env::var("CARGO_CFG_TARGET_OS").as_deref() {
        Ok("macos") => compile_macos_bridge(),
        Ok("windows") => {
            println!("cargo:rerun-if-changed=native/computer.rc");
            println!("cargo:rerun-if-changed=../../desktop/rust/icons/computer.ico");
            embed_resource::compile("native/computer.rc", embed_resource::NONE)
                .manifest_required()
                .expect("compile the Windows icon resource. Run task generate-desktop-icons first");
        }
        _ => {}
    }
}

fn compile_macos_bridge() {
    println!("cargo:rerun-if-changed=native/macos_bridge.h");
    println!("cargo:rerun-if-changed=native/macos_bridge.m");

    cc::Build::new()
        .file("native/macos_bridge.m")
        .include("native")
        .flag("-fobjc-arc")
        .flag("-mmacosx-version-min=14.0")
        .flag("-Wall")
        .flag("-Wextra")
        .flag("-Wno-unused-parameter")
        .compile("leapmux_macos_bridge");

    for framework in [
        "AppKit",
        "ApplicationServices",
        "AudioToolbox",
        "AVFoundation",
        "Carbon",
        "CoreFoundation",
        "CoreGraphics",
        "CoreMedia",
        "CoreText",
        "CoreVideo",
        "Foundation",
        "ImageIO",
        "IOKit",
        "ScreenCaptureKit",
        "UniformTypeIdentifiers",
        "VideoToolbox",
    ] {
        println!("cargo:rustc-link-lib=framework={framework}");
    }
}

/// Stops the build when a model of the text recognition is absent or is not the pinned one, because
/// the crate includes the files. Git does not hold them.
fn check_recognition_models() {
    const PINS: &str = "models.sha256";
    println!("cargo:rerun-if-changed={PINS}");
    println!("cargo:rerun-if-changed=models");
    let pins = std::fs::read_to_string(PINS).expect("read the pins of the models");
    for pin in pins.lines().filter(|line| !line.starts_with('#')) {
        let mut fields = pin.split_whitespace();
        let (Some(digest), _size, Some(file)) = (fields.next(), fields.next(), fields.next())
        else {
            panic!("{PINS} has an invalid line: {pin}");
        };
        let path = format!("models/{file}");
        println!("cargo:rerun-if-changed={path}");
        let problem = match std::fs::read(&path) {
            Ok(model) if hex(&Sha256::digest(&model)) == digest => continue,
            Ok(_) => "is not the pinned file".to_owned(),
            Err(error) => format!("cannot be read: {error}"),
        };
        println!(
            "cargo::error=The model {path} of the text recognition {problem}. Run `task fetch-recognition-models` to get the models."
        );
    }
}

fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|byte| format!("{byte:02x}")).collect()
}

/// Resolve the CSS units and colors at build time so a change of contract cannot silently
/// leave one of the native indicators with an old value.
fn indicator_tokens() {
    fn contract(file: &str) -> serde_json::Value {
        let path = format!("../../contracts/{file}.json");
        println!("cargo:rerun-if-changed={path}");
        serde_json::from_slice(&std::fs::read(path).expect("read design contract"))
            .expect("parse design contract")
    }

    let palette = &contract("theme-default")["dark"];
    let tokens = contract("design-tokens");
    let mut code = String::new();
    for key in ["primary", "warning", "background", "foreground", "border"] {
        let color = palette[format!("--{key}")]
            .as_str()
            .and_then(|s| s.strip_prefix("rgb("))
            .and_then(|s| s.strip_suffix(')'))
            .expect("expected rgb() in the dark palette");
        let channels: [u8; 3] = color
            .split_whitespace()
            .map(|c| c.parse().expect("RGB component"))
            .collect::<Vec<_>>()
            .try_into()
            .expect("three RGB components");
        let name = key.replace('-', "_").to_ascii_uppercase();
        code.push_str(&format!("pub const {name}: [u8;3] = {channels:?};\n"));
    }
    for (name, value, unit, factor) in [
        (
            "FONT_SIZE",
            &tokens["typography"]["chromeSize"],
            "rem",
            16.0,
        ),
        (
            "TRACKING",
            &tokens["typography"]["tracking"]["chrome"],
            "em",
            1.0,
        ),
        ("RADIUS", &tokens["radii"]["full"], "px", 1.0),
    ] {
        let value = value
            .as_str()
            .and_then(|s| s.strip_suffix(unit))
            .and_then(|s| s.parse::<f64>().ok())
            .expect("design token with the expected CSS unit")
            * factor;
        code.push_str(&format!("pub const {name}: f64 = {value:?};\n"));
    }
    let out =
        std::path::PathBuf::from(std::env::var_os("OUT_DIR").expect("Cargo output directory"));
    std::fs::write(out.join("indicator.rs"), code).expect("write the indicator tokens");
}
