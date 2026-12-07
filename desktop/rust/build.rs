fn main() {
    let schemas = [
        "../../proto/leapmux/desktop/v1/frame.proto",
        "../../proto/leapmux/v1/build_info.proto",
        "../../proto/leapmux/v1/setup.proto",
    ];
    // tauri-build tracks its own inputs. Cargo needs these paths as well to
    // rebuild prost's bindings after an edit outside the crate.
    for schema in schemas {
        println!("cargo:rerun-if-changed={schema}");
    }
    let mut config = prost_build::Config::new();
    config.bytes([".leapmux.desktop.v1.ProxyHttpResponse.body"]);
    config.enum_attribute(
        ".leapmux.desktop.v1.Frame.message",
        "#[allow(clippy::large_enum_variant)]",
    );
    config.compile_protos(&schemas, &["../../proto"]).unwrap();
    tauri_build::build();
}
