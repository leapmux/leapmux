//! Audio from the ordinary user's local desktop output monitor, never the microphone.

use std::io::{self, Read};
use std::os::fd::AsRawFd;
use std::process::{ChildStdout, Command, Stdio};

use crate::proto::leapmux::v1::{AudioCodec, MediaAudioPacket};
use crate::session::SoundPermit;

const SAMPLE_RATE: u32 = 48_000;
const CHANNELS: usize = 2;
const FRAME_US: i64 = 20_000;
const FRAME_SAMPLES: usize = 960 * CHANNELS;
const FRAME_BYTES: usize = FRAME_SAMPLES * 2;
const MAX_PACKETS_PER_POLL: usize = 8;

pub struct DesktopAudio {
    child: std::process::Child,
    stdout: ChildStdout,
    encoder: rusty_opus::OpusEncoder,
    pending: Vec<u8>,
    next_pts_us: i64,
    next_seq: u64,
}

impl DesktopAudio {
    pub fn start() -> io::Result<Self> {
        use std::os::unix::fs::FileTypeExt;

        let socket = std::env::var_os("XDG_RUNTIME_DIR")
            .map(std::path::PathBuf::from)
            .map(|dir| dir.join("pulse/native"))
            .filter(|path| {
                path.metadata()
                    .is_ok_and(|meta| meta.file_type().is_socket())
            })
            .ok_or_else(|| {
                io::Error::new(
                    io::ErrorKind::NotFound,
                    "Local desktop audio socket is unavailable",
                )
            })?;
        let mut server = std::ffi::OsString::from("unix:");
        server.push(socket);
        Self::read_from(Command::new("parec").arg("--server").arg(server).args([
            "--device=@DEFAULT_MONITOR@",
            "--raw",
            "--format=s16le",
            "--rate=48000",
            "--channels=2",
            "--latency-msec=20",
        ]))
    }

    /// Reads the samples that a program writes.
    pub(super) fn read_from(command: &mut Command) -> io::Result<Self> {
        let mut encoder = rusty_opus::OpusEncoder::new(
            SAMPLE_RATE as i32,
            CHANNELS,
            rusty_opus::Application::Audio,
        )
        .map_err(|error| io::Error::other(error.to_string()))?;
        encoder.bitrate_bps = 64_000;
        let mut child = command
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()?;
        let stdout = child
            .stdout
            .take()
            .expect("Requested a pipe for desktop audio");
        let fd = stdout.as_raw_fd();
        // SAFETY: The companion owns this pipe, and only its read end changes to nonblocking mode.
        if unsafe { libc::fcntl(fd, libc::F_SETFL, libc::O_NONBLOCK) } == -1 {
            let error = io::Error::last_os_error();
            let _ = child.kill();
            let _ = child.wait();
            return Err(error);
        }
        Ok(Self {
            child,
            stdout,
            encoder,
            pending: Vec::with_capacity(FRAME_BYTES),
            next_pts_us: 0,
            next_seq: 1,
        })
    }

    #[cfg(test)]
    pub(super) fn process_id(&self) -> u32 {
        self.child.id()
    }

    /// Reads the next complete frame into `pending`. Returns false when none is ready.
    fn read_frame(&mut self) -> io::Result<bool> {
        let mut buf = [0_u8; FRAME_BYTES];
        while self.pending.len() < FRAME_BYTES {
            let remaining = FRAME_BYTES - self.pending.len();
            match self.stdout.read(&mut buf[..remaining]) {
                Ok(0) => {
                    return Err(io::Error::new(
                        io::ErrorKind::UnexpectedEof,
                        "Desktop audio output monitor closed",
                    ))
                }
                Ok(n) => self.pending.extend_from_slice(&buf[..n]),
                Err(e) if e.kind() == io::ErrorKind::WouldBlock => return Ok(false),
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(e) => return Err(e),
            }
        }
        Ok(true)
    }

    pub fn drain(&mut self, _: &SoundPermit) -> io::Result<Vec<MediaAudioPacket>> {
        let mut frames = Vec::new();
        while frames.len() < MAX_PACKETS_PER_POLL && self.read_frame()? {
            let data = encode_frame(&mut self.encoder, &self.pending)?;
            self.pending.clear();
            frames.push(MediaAudioPacket {
                seq: self.next_seq,
                pts_us: self.next_pts_us,
                duration_us: FRAME_US as u32,
                codec: AudioCodec::Opus as i32,
                sample_rate: SAMPLE_RATE,
                channels: CHANNELS as u32,
                data,
                ..Default::default()
            });
            self.next_pts_us += FRAME_US;
            self.next_seq += 1;
        }
        Ok(frames)
    }

    /// Reads the waiting samples and forgets them, so that nobody hears old sound later. The
    /// time of the next packet includes them.
    pub fn discard(&mut self) -> io::Result<()> {
        /// More frames than the pipe holds, for a program that never stops writing.
        const MAX_FRAMES: usize = 64;
        for _ in 0..MAX_FRAMES {
            if !self.read_frame()? {
                break;
            }
            self.pending.clear();
            self.next_pts_us += FRAME_US;
        }
        Ok(())
    }
}

impl Drop for DesktopAudio {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
    }
}

fn encode_frame(encoder: &mut rusty_opus::OpusEncoder, frame: &[u8]) -> io::Result<Vec<u8>> {
    let mut pcm = [0.0_f32; FRAME_SAMPLES];
    for (sample, bytes) in pcm.iter_mut().zip(frame.as_chunks::<2>().0) {
        *sample = f32::from(i16::from_le_bytes(*bytes)) / 32_768.0;
    }
    let mut data = vec![0_u8; 4_000];
    let length = encoder
        .encode(&pcm, 960, &mut data)
        .map_err(|error| io::Error::other(error.to_string()))?;
    data.truncate(length);
    Ok(data)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn discarded_sound_moves_the_time_of_the_next_packet() {
        // Two frames, and later a third one.
        let script = format!(
            "head -c {} /dev/zero; sleep 0.5; head -c {FRAME_BYTES} /dev/zero; exec sleep 30",
            2 * FRAME_BYTES
        );
        let mut audio =
            DesktopAudio::read_from(Command::new("/bin/sh").args(["-c", &script])).unwrap();
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while audio.next_pts_us < 2 * FRAME_US {
            audio.discard().unwrap();
            assert!(std::time::Instant::now() < deadline);
        }
        let packet = loop {
            if let Some(packet) = audio.drain(&SoundPermit::for_test()).unwrap().pop() {
                break packet;
            }
            assert!(std::time::Instant::now() < deadline);
        };
        assert_eq!((packet.seq, packet.pts_us), (1, 2 * FRAME_US));
    }

    #[test]
    fn output_monitor_pcm_encodes_one_stereo_opus_packet() {
        let mut encoder = rusty_opus::OpusEncoder::new(
            SAMPLE_RATE as i32,
            CHANNELS,
            rusty_opus::Application::Audio,
        )
        .unwrap();
        let packet = encode_frame(&mut encoder, &[0; FRAME_BYTES]).unwrap();
        let mut decoder = rusty_opus::OpusDecoder::new(SAMPLE_RATE as i32, CHANNELS).unwrap();
        let mut pcm = [0.0_f32; FRAME_SAMPLES];
        assert_eq!(decoder.decode(&packet, 960, &mut pcm).unwrap(), 960);
    }
}
