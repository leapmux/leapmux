// frame.proto imports leapmux/v1/build_info.proto, which stands alone so this
// build compiles no other leapmux.v1 message.
const PROTOS: [&str; 2] = [
    "../../proto/leapmux/desktop/v1/frame.proto",
    "../../proto/leapmux/v1/build_info.proto",
];

fn main() {
    // tauri_build prints its own rerun-if-changed lines, and any such line turns
    // off Cargo's default rescan of the package. The protos also sit outside the
    // package. Without these lines, a proto edit leaves the generated Rust stale.
    for proto in PROTOS {
        println!("cargo:rerun-if-changed={proto}");
    }
    let mut config = prost_build::Config::new();
    config.bytes([".leapmux.desktop.v1.ProxyHttpResponse.body"]);
    config.compile_protos(&PROTOS, &["../../proto"]).unwrap();
    tauri_build::build();
}
