//! The invented desktop that `--fake-scene <folder>` gives to the fake backend. The generator of the
//! site pictures draws it, so a picture of the documentation never shows a real desktop.
//!
//! The folder holds `scene.json`, and a JPEG picture and an H.264 key frame for each of two states of
//! the desktop: `before` the first click, and `after` it.

use std::path::Path;

use serde_json::Value;

use crate::platform::pictures::jpeg_frame;
use crate::proto::leapmux::v1::{ComputerRect, MediaCodec, MediaVideoFrame};

/// An element that the accessibility tree of the scene holds.
#[derive(Clone, Debug)]
pub struct SceneElement {
    pub role: String,
    pub name: String,
    pub bounds: ComputerRect,
}

/// One state of the desktop.
#[derive(Debug)]
pub struct SceneState {
    /// The picture of the live stream.
    pub live: MediaVideoFrame,
    /// The picture of a recording, a key frame with its parameter sets.
    pub recorded: MediaVideoFrame,
}

#[derive(Debug)]
pub struct Scene {
    pub app_id: String,
    pub app_name: String,
    pub title: String,
    pub window: ComputerRect,
    pub elements: Vec<SceneElement>,
    /// The part of the desktop that differs between the two states.
    pub change: ComputerRect,
    /// False for a Mac on which the user did not permit the control of applications yet.
    pub accessibility_granted: bool,
    pub before: SceneState,
    pub after: SceneState,
}

impl Scene {
    /// Reads the folder of a scene. The error says which file is wrong.
    pub fn load(folder: &Path) -> Result<Self, String> {
        let read = |name: &str| {
            let path = folder.join(name);
            std::fs::read(&path).map_err(|error| format!("{}: {error}", path.display()))
        };
        let file: Value = serde_json::from_slice(&read("scene.json")?)
            .map_err(|error| format!("scene.json: {error}"))?;
        let (picture, video) = (size(&file["picture"])?, size(&file["video"])?);
        let state = |name: &str| -> Result<SceneState, String> {
            let (codec_config, data) = split_key_frame(read(&format!("{name}.h264"))?)
                .ok_or_else(|| format!("{name}.h264 has no key frame"))?;
            Ok(SceneState {
                live: jpeg_frame(read(&format!("{name}.jpg"))?, picture.0, picture.1),
                recorded: MediaVideoFrame {
                    codec: MediaCodec::H264 as i32,
                    codec_config,
                    ..jpeg_frame(data, video.0, video.1)
                },
            })
        };
        let elements = file["elements"].as_array().into_iter().flatten();
        Ok(Self {
            app_id: text(&file, "app_id")?,
            app_name: text(&file, "app_name")?,
            title: text(&file, "title")?,
            window: area(&file["window"])?,
            elements: elements
                .map(|element| {
                    Ok(SceneElement {
                        role: text(element, "role")?,
                        name: text(element, "name")?,
                        bounds: area(&element["bounds"])?,
                    })
                })
                .collect::<Result<_, String>>()?,
            change: area(&file["change"])?,
            accessibility_granted: file["accessibility_granted"] != false,
            before: state("before")?,
            after: state("after")?,
        })
    }
}

fn text(value: &Value, key: &str) -> Result<String, String> {
    let text = value[key].as_str();
    text.map(Into::into)
        .ok_or_else(|| format!("scene.json has no text \"{key}\""))
}

fn number(value: &Value, key: &str) -> Result<f64, String> {
    value[key]
        .as_f64()
        .ok_or_else(|| format!("scene.json has no number \"{key}\""))
}

fn size(value: &Value) -> Result<(u32, u32), String> {
    Ok((
        number(value, "width")? as u32,
        number(value, "height")? as u32,
    ))
}

fn area(value: &Value) -> Result<ComputerRect, String> {
    Ok(ComputerRect {
        x: number(value, "x")?,
        y: number(value, "y")?,
        width: number(value, "width")?,
        height: number(value, "height")?,
    })
}

/// Splits an Annex B stream before its first key frame: the parameter sets, and the picture.
fn split_key_frame(mut stream: Vec<u8>) -> Option<(Vec<u8>, Vec<u8>)> {
    const IDR_SLICE: u8 = 5;
    let start = stream
        .windows(4)
        .position(|bytes| bytes[..3] == [0, 0, 1] && bytes[3] & 0x1f == IDR_SLICE)?;
    // A start code can have one more zero.
    let has_long_start = start > 0 && stream[start - 1] == 0;
    let picture = stream.split_off(start - usize::from(has_long_start));
    Some((stream, picture))
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;

    /// The bytes of a stream with both parameter sets, and then a key frame.
    const KEY_FRAME: &[u8] = &[
        0, 0, 0, 1, 0x67, 1, 0, 0, 0, 1, 0x68, 2, 0, 0, 0, 1, 0x65, 3,
    ];

    const SCENE: &str = r#"{
        "app_id": "com.example.billing", "app_name": "Billing", "title": "Invoices",
        "window": {"x": 40, "y": 57.5, "width": 1200, "height": 700},
        "elements": [{"role": "button", "name": "Export", "bounds": {"x": 1, "y": 2, "width": 3, "height": 4}}],
        "change": {"x": 800, "y": 600, "width": 320, "height": 80},
        "picture": {"width": 2048, "height": 1280}, "video": {"width": 1280, "height": 800}
    }"#;

    fn folder(scene: &str) -> tempfile::TempDir {
        let folder = tempfile::tempdir().unwrap();
        for name in ["before", "after"] {
            std::fs::write(folder.path().join(format!("{name}.jpg")), name).unwrap();
            std::fs::write(folder.path().join(format!("{name}.h264")), KEY_FRAME).unwrap();
        }
        std::fs::write(folder.path().join("scene.json"), scene).unwrap();
        folder
    }

    pub(crate) fn scene() -> Scene {
        Scene::load(folder(SCENE).path()).unwrap()
    }

    #[test]
    fn a_scene_holds_the_desktop_of_its_folder() {
        let scene = scene();
        assert_eq!(scene.app_name, "Billing");
        assert_eq!(scene.window.y, 57.5);
        assert_eq!(scene.elements[0].name, "Export");
        assert_eq!(scene.elements[0].bounds.height, 4.0);
        assert!(scene.accessibility_granted);
        assert_eq!(scene.before.live.data, b"before");
        assert_eq!(scene.after.live.data, b"after");
        assert_eq!(scene.after.live.encoded_width, 2048);
        assert_eq!(scene.before.recorded.codec, MediaCodec::H264 as i32);
        assert_eq!(scene.before.recorded.codec_config, KEY_FRAME[..12]);
        assert_eq!(scene.before.recorded.data, KEY_FRAME[12..]);
        assert_eq!(scene.before.recorded.encoded_height, 800);

        let refused = SCENE.replacen('{', r#"{"accessibility_granted": false,"#, 1);
        let scene = Scene::load(folder(&refused).path()).unwrap();
        assert!(!scene.accessibility_granted);
    }

    #[test]
    fn a_wrong_scene_states_its_problem() {
        let error = |folder: &Path| Scene::load(folder).unwrap_err();
        for (wrong, problem) in [
            ("{", "scene.json: "),
            ("{}", "no number \"width\""),
            (&SCENE.replace("\"title\"", "\"t\""), "no text \"title\""),
            (&SCENE.replace("\"bounds\"", "\"b\""), "no number \"x\""),
        ] {
            let message = error(folder(wrong).path());
            assert!(message.contains(problem), "{message}");
        }
        let folder = folder(SCENE);
        std::fs::write(folder.path().join("after.h264"), [0, 0, 1, 0x67]).unwrap();
        assert_eq!(error(folder.path()), "after.h264 has no key frame");
        std::fs::remove_file(folder.path().join("before.jpg")).unwrap();
        assert!(error(folder.path()).contains("before.jpg: "));
    }

    #[test]
    fn a_short_start_code_belongs_to_the_picture() {
        let split = split_key_frame(vec![0, 0, 1, 0x67, 9, 0, 0, 1, 0x65, 7]).unwrap();
        assert_eq!(split, (vec![0, 0, 1, 0x67, 9], vec![0, 0, 1, 0x65, 7]));
        assert!(split_key_frame(vec![]).is_none());
    }
}
