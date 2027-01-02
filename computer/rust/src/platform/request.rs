//! The parameters of a request. Nothing here depends on the operating system.

#[cfg(any(target_os = "linux", target_os = "windows", test))]
use super::media::decode_jpeg_to_rgba;
#[cfg(any(target_os = "linux", target_os = "windows", test))]
use super::pictures::fitted;
use crate::backend::BackendError;
#[cfg(any(target_os = "linux", target_os = "windows", test))]
use crate::diff::RgbaFrame;
use crate::proto::leapmux::computer_ipc::v1::{TranscodeFrameRequest, TranscodeFrameResponse};
use crate::proto::leapmux::v1::{MediaCodec, MediaVideoFrame};

/// A picture that a transcode stream must encode.
#[derive(Debug, PartialEq)]
pub struct TranscodeJob {
    pub stream_id: String,
    /// Linux encodes each stream as H.264 and does not read it.
    pub target: MediaCodec,
    pub jpeg: Vec<u8>,
    pub bitrate_kbps: u32,
    pub force_keyframe: bool,
    /// The size of the encoded picture, or `None` for its own size. Black bars fill the rest.
    pub fit: Option<(u32, u32)>,
}

#[cfg(any(target_os = "linux", target_os = "windows", test))]
impl TranscodeJob {
    /// Decodes the picture, in the size that the encoder gets. macOS does this in its bridge.
    ///
    /// # Errors
    /// Returns an error for a picture that is no JPEG.
    pub fn pixels(&self) -> Result<RgbaFrame, BackendError> {
        let (rgba, width, height) =
            decode_jpeg_to_rgba(&self.jpeg).map_err(BackendError::invalid_argument)?;
        let size = self.fit.unwrap_or((width, height));
        Ok(RgbaFrame {
            width: size.0,
            height: size.1,
            rgba: fitted(&rgba, (width, height), size).into_owned(),
        })
    }
}

/// What a request for a transcoded picture needs.
#[derive(Debug, PartialEq)]
pub enum Transcode {
    /// The viewer takes the JPEG picture as it is.
    Done(TranscodeFrameResponse),
    Encode(TranscodeJob),
}

impl Transcode {
    /// # Errors
    /// Returns an error for a request without a picture.
    pub fn parse(req: TranscodeFrameRequest) -> Result<Self, BackendError> {
        const DEFAULT_KBPS: u32 = 3_000;
        if req.jpeg.is_empty() {
            return Err(BackendError::invalid_argument("jpeg payload is empty"));
        }
        if req.target_codec == MediaCodec::Jpeg as i32 {
            return Ok(Self::Done(TranscodeFrameResponse {
                frame: Some(MediaVideoFrame {
                    codec: MediaCodec::Jpeg as i32,
                    keyframe: true,
                    data: req.jpeg,
                    ..Default::default()
                }),
            }));
        }
        Ok(Self::Encode(TranscodeJob {
            stream_id: if req.stream_id.is_empty() {
                "default".into()
            } else {
                req.stream_id
            },
            target: MediaCodec::try_from(req.target_codec).unwrap_or(MediaCodec::H264),
            jpeg: req.jpeg,
            bitrate_kbps: u32::try_from(req.target_bitrate_kbps)
                .ok()
                .filter(|kbps| *kbps > 0)
                .unwrap_or(DEFAULT_KBPS),
            force_keyframe: req.force_keyframe,
            fit: u32::try_from(req.fit_width)
                .ok()
                .zip(u32::try_from(req.fit_height).ok())
                .filter(|(width, height)| *width > 0 && *height > 0),
        }))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_picture_of_a_recording_gets_the_size_of_the_first_one() {
        let white = [255; 4].repeat(64 * 32);
        let jpeg = crate::platform::media::encode_rgba_to_jpeg(&white, 64, 32, 90).unwrap();
        let pixels = |fit_width, fit_height| {
            let request = TranscodeFrameRequest {
                jpeg: jpeg.clone(),
                fit_width,
                fit_height,
                ..Default::default()
            };
            let Transcode::Encode(job) = Transcode::parse(request).unwrap() else {
                panic!("the default codec needs an encoder")
            };
            let frame = job.pixels().unwrap();
            assert_eq!(frame.rgba.len() as u32, frame.width * frame.height * 4);
            // The corner, and the center.
            let center = (frame.height / 2 * frame.width + frame.width / 2) * 4;
            let tones = [0, center as usize].map(|index| frame.rgba[index]);
            ((frame.width, frame.height), tones)
        };
        assert_eq!(pixels(0, 0), ((64, 32), [255, 255]));
        assert_eq!(pixels(40, 40), ((40, 40), [0, 255]));
    }

    #[test]
    fn a_transcode_request_has_defaults_and_passes_a_jpeg_through() {
        let request = |target_codec, bitrate| TranscodeFrameRequest {
            jpeg: vec![1],
            target_codec: target_codec as i32,
            target_bitrate_kbps: bitrate,
            ..Default::default()
        };
        assert!(Transcode::parse(TranscodeFrameRequest::default()).is_err());
        let Transcode::Done(reply) = Transcode::parse(request(MediaCodec::Jpeg, 0)).unwrap() else {
            panic!("a JPEG needs no encoder")
        };
        assert_eq!(reply.frame.unwrap().data, [1]);
        for (target, bitrate, expected) in [
            (MediaCodec::H264, 0, 3_000),
            (MediaCodec::H264, -1, 3_000),
            (MediaCodec::Hevc444, 900, 900),
        ] {
            let Transcode::Encode(job) = Transcode::parse(request(target, bitrate)).unwrap() else {
                panic!("{target:?} needs an encoder")
            };
            assert_eq!(
                (job.stream_id.as_str(), job.target, job.bitrate_kbps),
                ("default", target, expected)
            );
        }
        for (fit_width, fit_height, expected) in [
            (640, 360, Some((640, 360))),
            (0, 0, None),
            // One side alone gives no size.
            (640, 0, None),
            (0, 360, None),
            (-640, 360, None),
        ] {
            let request = TranscodeFrameRequest {
                fit_width,
                fit_height,
                ..request(MediaCodec::H264, 0)
            };
            let Transcode::Encode(job) = Transcode::parse(request).unwrap() else {
                panic!("H.264 needs an encoder")
            };
            assert_eq!(job.fit, expected);
        }
        // A codec of a later version falls back to the one that each viewer decodes.
        let Transcode::Encode(job) = Transcode::parse(TranscodeFrameRequest {
            target_codec: 9_999,
            ..request(MediaCodec::H264, 0)
        })
        .unwrap() else {
            panic!("an unknown codec needs an encoder")
        };
        assert_eq!(job.target, MediaCodec::H264);
    }
}
