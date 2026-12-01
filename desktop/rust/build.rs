fn main() {
    // frame.proto imports leapmux/v1/build_info.proto and leapmux/v1/ssh_types.proto,
    // which stand alone so this build compiles no other leapmux.v1 message.
    let mut config = prost_build::Config::new();
    config.bytes([".leapmux.desktop.v1.ProxyHttpResponse.body"]);
    // Box the large nested SSH messages so `frame::Message::Response` stays
    // compact on the hot sidecar IPC path and satisfies clippy::large_enum_variant.
    config.boxed(".leapmux.v1.SshHost.config");
    config.boxed(".leapmux.v1.SshHost.status");
    config
        .compile_protos(
            &[
                "../../proto/leapmux/desktop/v1/frame.proto",
                "../../proto/leapmux/v1/build_info.proto",
                "../../proto/leapmux/v1/ssh_types.proto",
            ],
            &["../../proto"],
        )
        .unwrap();
    tauri_build::build();
}
