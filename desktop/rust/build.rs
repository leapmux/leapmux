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
    config.type_attribute(
        ".leapmux.desktop.v1.LauncherPermissions",
        "#[derive(serde::Serialize)]",
    );
    config.bytes([".leapmux.desktop.v1.ProxyHttpResponse.body"]);
    config
        .compile_protos(&schemas, &["../../proto"])
        .expect("compile the protobuf schemas of the sidecar");
    tauri_build::build();
}
