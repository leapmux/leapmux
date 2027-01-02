//! SPA video format negotiation and copies from portal-authorized buffers.

use std::ffi::c_void;
use std::io;
use std::os::fd::RawFd;

use crate::proto::leapmux::v1::MediaCursorUpdate;

// SPA public ABI values from spa/{buffer,param,pod}.
const TYPE_ID: u32 = 3;
const TYPE_INT: u32 = 4;
const TYPE_LONG: u32 = 5;
const TYPE_RECTANGLE: u32 = 10;
const TYPE_OBJECT: u32 = 15;
const OBJECT_FORMAT: u32 = 0x40003;
const OBJECT_BUFFERS: u32 = 0x40004;
const OBJECT_META: u32 = 0x40005;
const PARAM_ENUM_FORMAT: u32 = 3;
pub(super) const PARAM_FORMAT: u32 = 4;
const PARAM_BUFFERS: u32 = 5;
const PARAM_META: u32 = 6;
const FORMAT_MEDIA_TYPE: u32 = 1;
const FORMAT_MEDIA_SUBTYPE: u32 = 2;
const FORMAT_VIDEO_FORMAT: u32 = 0x20001;
const FORMAT_VIDEO_MODIFIER: u32 = 0x20002;
const FORMAT_VIDEO_SIZE: u32 = 0x20003;
const MEDIA_VIDEO: u32 = 2;
const SUBTYPE_RAW: u32 = 1;
const PROP_MANDATORY: u32 = 8;
const BUFFERS_BLOCKS: u32 = 2;
const BUFFERS_DATA_TYPE: u32 = 6;
const META_TYPE: u32 = 1;
const META_SIZE: u32 = 2;
const SPA_META_CURSOR: u32 = 5;
const SPA_DATA_MEM_PTR: u32 = 1;
const SPA_DATA_MEM_FD: u32 = 2;
const SPA_DATA_DMA_BUF: u32 = 3;
const SPA_DATA_FLAG_MAPPABLE: u32 = 1 << 3;
const SPA_CHUNK_INVALID: i32 = 3;
const CURSOR_HEADER_SIZE: usize = 28;
const BITMAP_HEADER_SIZE: usize = 20;
const MAX_CURSOR_SIDE: usize = 512;
const MAX_CURSOR_BYTES: usize =
    CURSOR_HEADER_SIZE + BITMAP_HEADER_SIZE + MAX_CURSOR_SIDE * MAX_CURSOR_SIDE * 4;
const MAX_FRAME_SIDE: usize = 16_384;
const MAX_FRAME_BYTES: usize = 256 * 1024 * 1024;
const DMA_BUF_SYNC_READ: u64 = 1;
const DMA_BUF_SYNC_END: u64 = 4;
const DMA_BUF_IOCTL_SYNC: libc::Ioctl = libc::_IOW::<u64>(b'b' as u32, 0);

#[repr(C)]
pub(super) struct SpaChunk {
    pub(super) offset: u32,
    pub(super) size: u32,
    pub(super) stride: i32,
    pub(super) flags: i32,
}

#[repr(C)]
pub(super) struct SpaData {
    pub(super) kind: u32,
    flags: u32,
    fd: i64,
    mapoffset: u32,
    pub(super) maxsize: u32,
    pub(super) data: *mut u8,
    pub(super) chunk: *mut SpaChunk,
}

#[repr(C)]
struct SpaMeta {
    kind: u32,
    size: u32,
    data: *const u8,
}

#[repr(C)]
pub(super) struct SpaBuffer {
    n_metas: u32,
    pub(super) n_datas: u32,
    metas: *const SpaMeta,
    pub(super) datas: *mut SpaData,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum PixelFormat {
    Rgbx = 7,
    Bgrx = 8,
    Rgba = 11,
    Bgra = 12,
}

impl PixelFormat {
    fn from_spa(id: u32) -> Option<Self> {
        match id {
            7 => Some(Self::Rgbx),
            8 => Some(Self::Bgrx),
            11 => Some(Self::Rgba),
            12 => Some(Self::Bgra),
            _ => None,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct VideoFormat {
    pub(super) width: u32,
    pub(super) height: u32,
    pixel_format: PixelFormat,
    linear_dma_buf: bool,
}

impl VideoFormat {
    pub(super) fn parse(pod: &[u8]) -> Option<Self> {
        if u32_at(pod, 4)? != TYPE_OBJECT || u32_at(pod, 8)? != OBJECT_FORMAT {
            return None;
        }
        let mut properties = pod.get(16..(u32_at(pod, 0)? as usize).checked_add(8)?)?;
        let mut format = None;
        let mut geometry = None;
        let mut linear_dma_buf = false;
        while !properties.is_empty() {
            let key = u32_at(properties, 0)?;
            let size = u32_at(properties, 8)? as usize;
            let value_type = u32_at(properties, 12)?;
            let value = properties.get(16..16_usize.checked_add(size)?)?;
            match key {
                FORMAT_VIDEO_FORMAT if value_type == TYPE_ID && size == 4 => {
                    format = PixelFormat::from_spa(u32_at(value, 0)?);
                }
                FORMAT_VIDEO_SIZE if value_type == TYPE_RECTANGLE && size == 8 => {
                    geometry = Some((u32_at(value, 0)?, u32_at(value, 4)?));
                }
                FORMAT_VIDEO_MODIFIER => {
                    if value_type != TYPE_LONG || value != [0; 8] {
                        return None;
                    }
                    linear_dma_buf = true;
                }
                _ => {}
            }
            let padded_size = size.checked_add(7)? & !7;
            properties = properties.get(16_usize.checked_add(padded_size)?..)?;
        }
        let (width, height) = geometry?;
        checked_frame_len(width as usize, height as usize)?;
        Some(Self {
            width,
            height,
            pixel_format: format?,
            linear_dma_buf,
        })
    }

    pub(super) fn buffer_parameters(self) -> [Vec<u64>; 2] {
        let memory_types = if self.linear_dma_buf {
            1 << SPA_DATA_DMA_BUF
        } else {
            1 << SPA_DATA_MEM_PTR | 1 << SPA_DATA_MEM_FD
        };
        [
            object(
                OBJECT_BUFFERS,
                PARAM_BUFFERS,
                &[
                    (BUFFERS_BLOCKS, 0, TYPE_INT, 1),
                    (BUFFERS_DATA_TYPE, 0, TYPE_INT, memory_types),
                ],
            ),
            object(
                OBJECT_META,
                PARAM_META,
                &[
                    (META_TYPE, 0, TYPE_ID, u64::from(SPA_META_CURSOR)),
                    (META_SIZE, 0, TYPE_INT, MAX_CURSOR_BYTES as u64),
                ],
            ),
        ]
    }
}

pub(super) fn supported_formats() -> Vec<Vec<u64>> {
    let mut result = Vec::new();
    for linear_dma in [true, false] {
        for format in [
            PixelFormat::Bgrx,
            PixelFormat::Bgra,
            PixelFormat::Rgbx,
            PixelFormat::Rgba,
        ] {
            let mut properties = vec![
                (FORMAT_MEDIA_TYPE, 0, TYPE_ID, u64::from(MEDIA_VIDEO)),
                (FORMAT_MEDIA_SUBTYPE, 0, TYPE_ID, u64::from(SUBTYPE_RAW)),
                (FORMAT_VIDEO_FORMAT, 0, TYPE_ID, format as u64),
            ];
            if linear_dma {
                properties.push((FORMAT_VIDEO_MODIFIER, PROP_MANDATORY, TYPE_LONG, 0));
            }
            result.push(object(OBJECT_FORMAT, PARAM_ENUM_FORMAT, &properties));
        }
    }
    result
}

fn word(low_address: u32, high_address: u32) -> u64 {
    if cfg!(target_endian = "little") {
        u64::from(low_address) | (u64::from(high_address) << 32)
    } else {
        (u64::from(low_address) << 32) | u64::from(high_address)
    }
}

fn object(class: u32, id: u32, properties: &[(u32, u32, u32, u64)]) -> Vec<u64> {
    let mut pod = Vec::with_capacity(2 + properties.len() * 3);
    pod.push(word((8 + 24 * properties.len()) as u32, TYPE_OBJECT));
    pod.push(word(class, id));
    for &(key, flags, value_type, value) in properties {
        pod.push(word(key, flags));
        let size = if matches!(value_type, TYPE_LONG | TYPE_RECTANGLE) {
            8
        } else {
            4
        };
        pod.push(word(size, value_type));
        pod.push(if size == 4 {
            word(value as u32, 0)
        } else {
            value
        });
    }
    pod
}

pub(super) unsafe fn format_pod(param: *const c_void) -> Option<VideoFormat> {
    if param.is_null() {
        return None;
    }
    // SAFETY: PipeWire supplies a native SPA POD for the format callback, valid
    // until the callback returns. The size excludes the eight-byte header.
    let size = unsafe { param.cast::<u32>().read_unaligned() } as usize;
    if !(8..=4096).contains(&size) {
        return None;
    }
    // SAFETY: The POD header size describes PipeWire's callback allocation.
    VideoFormat::parse(unsafe { std::slice::from_raw_parts(param.cast::<u8>(), size + 8) })
}

impl SpaBuffer {
    /// Copies the portal's mapped packed RGB video plane. Linear DMA buffers
    /// require CPU mapping and Linux DMA-buf cache synchronization.
    pub(super) unsafe fn copy_video(&self, format: VideoFormat) -> Option<Vec<u8>> {
        if self.n_datas != 1 || self.datas.is_null() {
            return None;
        }
        // SAFETY: PipeWire owns the data element and chunk until the buffer is requeued.
        let data = unsafe { &*self.datas };
        // SAFETY: The dequeued buffer also owns its optional chunk descriptor.
        let chunk = unsafe { data.chunk.as_ref() }?;
        if chunk.flags & SPA_CHUNK_INVALID != 0 {
            return None;
        }
        let max_size = data.maxsize as usize;
        if max_size == 0 || max_size > MAX_FRAME_BYTES {
            return None;
        }
        let offset = chunk.offset as usize % max_size;
        let size = (chunk.size as usize).min(max_size);
        let end = offset.checked_add(size)?;
        if end > max_size {
            return None;
        }
        let width = format.width as usize;
        let height = format.height as usize;
        let stride = usize::try_from(chunk.stride).ok()?;
        let convert =
            |bytes: &[u8]| packed_rgba(bytes, width, height, stride, format.pixel_format, false);
        match data.kind {
            SPA_DATA_MEM_PTR | SPA_DATA_MEM_FD if !data.data.is_null() => {
                // SAFETY: The mapped payload is held by the dequeued PipeWire buffer.
                let bytes = unsafe { std::slice::from_raw_parts(data.data.add(offset), size) };
                convert(bytes)
            }
            SPA_DATA_DMA_BUF
                if format.linear_dma_buf && data.flags & SPA_DATA_FLAG_MAPPABLE != 0 =>
            {
                let fd = i32::try_from(data.fd).ok().filter(|fd| *fd >= 0)?;
                read_dma_buf(
                    fd,
                    u64::from(data.mapoffset) + offset as u64,
                    size,
                    sync_dma_buf,
                    convert,
                )
            }
            _ => None,
        }
    }

    pub(super) unsafe fn cursor_update(&self) -> Option<MediaCursorUpdate> {
        if self.n_metas == 0 || self.n_metas > 64 || self.metas.is_null() {
            return None;
        }
        // SAFETY: The dequeued PipeWire buffer owns the declared metadata array and payload.
        let metas = unsafe { std::slice::from_raw_parts(self.metas, self.n_metas as usize) };
        let meta = metas.iter().find(|meta| meta.kind == SPA_META_CURSOR)?;
        let size = meta.size as usize;
        if meta.data.is_null() || !(CURSOR_HEADER_SIZE..=MAX_CURSOR_BYTES).contains(&size) {
            return None;
        }
        // SAFETY: SPA owns the selected cursor payload until the buffer is requeued.
        parse_cursor(unsafe { std::slice::from_raw_parts(meta.data, size) })
    }
}

fn u32_at(bytes: &[u8], offset: usize) -> Option<u32> {
    Some(u32::from_ne_bytes(
        bytes.get(offset..offset.checked_add(4)?)?.try_into().ok()?,
    ))
}

fn parse_cursor(bytes: &[u8]) -> Option<MediaCursorUpdate> {
    let id = u32_at(bytes, 0)?;
    if id == 0 {
        return None;
    }
    let x = u32_at(bytes, 8)? as i32;
    let y = u32_at(bytes, 12)? as i32;
    let mut cursor = MediaCursorUpdate {
        cursor_id: id.to_string(),
        visible: x >= 0 && y >= 0,
        x: f64::from(x),
        y: f64::from(y),
        hotspot_x: u32_at(bytes, 16)? as i32,
        hotspot_y: u32_at(bytes, 20)? as i32,
        ..Default::default()
    };
    let bitmap_offset = u32_at(bytes, 24)? as usize;
    if bitmap_offset == 0 {
        return Some(cursor);
    }
    if bitmap_offset < CURSOR_HEADER_SIZE {
        return None;
    }
    let bitmap = bytes.get(bitmap_offset..)?;
    let format = u32_at(bitmap, 0)?;
    if format == 0 {
        return Some(cursor);
    }
    let pixels_offset = u32_at(bitmap, 16)? as usize;
    if pixels_offset == 0 {
        cursor.visible = false;
        return Some(cursor);
    }
    if pixels_offset < BITMAP_HEADER_SIZE {
        return None;
    }
    let width = u32_at(bitmap, 4)? as usize;
    let height = u32_at(bitmap, 8)? as usize;
    if width > MAX_CURSOR_SIDE || height > MAX_CURSOR_SIDE {
        return None;
    }
    let stride = usize::try_from(u32_at(bitmap, 12)? as i32).ok()?;
    cursor.rgba = packed_rgba(
        bitmap.get(pixels_offset..)?,
        width,
        height,
        stride,
        PixelFormat::from_spa(format)?,
        true,
    )?;
    cursor.width = width as i32;
    cursor.height = height as i32;
    Some(cursor)
}

fn checked_frame_len(width: usize, height: usize) -> Option<usize> {
    if width == 0 || height == 0 || width > MAX_FRAME_SIDE || height > MAX_FRAME_SIDE {
        return None;
    }
    let bytes = width.checked_mul(height)?.checked_mul(4)?;
    (bytes <= MAX_FRAME_BYTES).then_some(bytes)
}

fn packed_rgba(
    bytes: &[u8],
    width: usize,
    height: usize,
    stride: usize,
    format: PixelFormat,
    preserve_alpha: bool,
) -> Option<Vec<u8>> {
    let len = checked_frame_len(width, height)?;
    let row_len = width * 4;
    if stride < row_len || stride.checked_mul(height - 1)?.checked_add(row_len)? > bytes.len() {
        return None;
    }
    let mut output = Vec::with_capacity(len);
    for y in 0..height {
        let start = y * stride;
        for &[first, green, third, alpha] in bytes[start..start + row_len].as_chunks::<4>().0 {
            let (red, blue) = match format {
                PixelFormat::Bgra | PixelFormat::Bgrx => (third, first),
                PixelFormat::Rgba | PixelFormat::Rgbx => (first, third),
            };
            let alpha = if preserve_alpha && matches!(format, PixelFormat::Rgba | PixelFormat::Bgra)
            {
                alpha
            } else {
                255
            };
            output.extend_from_slice(&[red, green, blue, alpha]);
        }
    }
    Some(output)
}

fn read_dma_buf<T>(
    fd: RawFd,
    offset: u64,
    len: usize,
    sync: impl Fn(RawFd, u64) -> io::Result<()>,
    read: impl FnOnce(&[u8]) -> Option<T>,
) -> Option<T> {
    if len == 0 {
        return None;
    }
    // SAFETY: The borrowed DMA-buf descriptor remains valid during this buffer callback.
    let stat = unsafe {
        let mut stat = std::mem::MaybeUninit::<libc::stat>::uninit();
        if libc::fstat(fd, stat.as_mut_ptr()) != 0 {
            return None;
        }
        stat.assume_init()
    };
    if offset.checked_add(len as u64)? > u64::try_from(stat.st_size).ok()? {
        return None;
    }
    // SAFETY: sysconf takes a valid constant and no memory arguments.
    let page = u64::try_from(unsafe { libc::sysconf(libc::_SC_PAGESIZE) }).ok()?;
    if page == 0 {
        return None;
    }
    let displacement = offset % page;
    let length = (displacement as usize).checked_add(len)?;
    // SAFETY: The offset is page-aligned and within the exporter size reported above.
    let address = unsafe {
        libc::mmap(
            std::ptr::null_mut(),
            length,
            libc::PROT_READ,
            libc::MAP_SHARED,
            fd,
            (offset - displacement) as libc::off_t,
        )
    };
    if address == libc::MAP_FAILED {
        return None;
    }
    let result = if sync(fd, DMA_BUF_SYNC_READ).is_ok() {
        // SAFETY: The mapping is live and synchronized for CPU access inside this call.
        let bytes = unsafe {
            std::slice::from_raw_parts(address.cast::<u8>().add(displacement as usize), len)
        };
        let result = read(bytes);
        sync(fd, DMA_BUF_SYNC_READ | DMA_BUF_SYNC_END)
            .ok()
            .and(result)
    } else {
        None
    };
    // SAFETY: This is the same mapping and length returned by mmap above.
    unsafe { libc::munmap(address, length) };
    result
}

fn sync_dma_buf(fd: RawFd, flags: u64) -> io::Result<()> {
    // SAFETY: DMA_BUF_IOCTL_SYNC reads one u64 flags value from the supplied pointer.
    if unsafe { libc::ioctl(fd, DMA_BUF_IOCTL_SYNC, &raw const flags) } == 0 {
        Ok(())
    } else {
        Err(io::Error::last_os_error())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn spa_video_abi_layouts_match_system_headers() {
        use std::mem::{offset_of, size_of};

        assert_eq!(size_of::<SpaChunk>(), 16);
        assert_eq!(offset_of!(SpaChunk, offset), 0);
        assert_eq!(offset_of!(SpaChunk, size), 4);
        assert_eq!(offset_of!(SpaChunk, stride), 8);
        assert_eq!(offset_of!(SpaChunk, flags), 12);

        assert_eq!(size_of::<SpaData>(), 40);
        assert_eq!(offset_of!(SpaData, kind), 0);
        assert_eq!(offset_of!(SpaData, flags), 4);
        assert_eq!(offset_of!(SpaData, fd), 8);
        assert_eq!(offset_of!(SpaData, mapoffset), 16);
        assert_eq!(offset_of!(SpaData, maxsize), 20);
        assert_eq!(offset_of!(SpaData, data), 24);
        assert_eq!(offset_of!(SpaData, chunk), 32);

        assert_eq!(size_of::<SpaBuffer>(), 24);
        assert_eq!(offset_of!(SpaBuffer, n_metas), 0);
        assert_eq!(offset_of!(SpaBuffer, n_datas), 4);
        assert_eq!(offset_of!(SpaBuffer, metas), 8);
        assert_eq!(offset_of!(SpaBuffer, datas), 16);
    }

    #[test]
    fn spa_video_format_admits_only_linear_dma_buf() {
        let make_format = |modifier| {
            object(
                OBJECT_FORMAT,
                PARAM_FORMAT,
                &[
                    (
                        FORMAT_VIDEO_FORMAT,
                        0,
                        TYPE_ID,
                        u64::from(PixelFormat::Bgra as u32),
                    ),
                    (FORMAT_VIDEO_SIZE, 0, TYPE_RECTANGLE, word(320, 240)),
                    (FORMAT_VIDEO_MODIFIER, PROP_MANDATORY, TYPE_LONG, modifier),
                ],
            )
        };
        let bytes = |modifier| {
            make_format(modifier)
                .into_iter()
                .flat_map(u64::to_ne_bytes)
                .collect::<Vec<_>>()
        };
        let format = VideoFormat::parse(&bytes(0)).unwrap();
        assert_eq!((format.width, format.height), (320, 240));
        assert!(format.linear_dma_buf);
        assert!(VideoFormat::parse(&bytes(1)).is_none());
    }

    #[test]
    fn spa_packed_video_reorders_pixels_and_preserves_padded_row_geometry() {
        let pixels = [1, 2, 3, 0, 99, 99, 99, 99, 4, 5, 6, 0];
        assert_eq!(
            packed_rgba(&pixels, 1, 2, 8, PixelFormat::Bgrx, false).unwrap(),
            [3, 2, 1, 255, 6, 5, 4, 255]
        );
        assert!(packed_rgba(&pixels[..11], 1, 2, 8, PixelFormat::Bgrx, false).is_none());
    }

    #[test]
    fn spa_cursor_reads_shape_hotspot_and_motion_without_a_new_bitmap() {
        let mut bytes: Vec<u8> = [5_u32, 0, 20, 35, 2, 1, 28, 12, 1, 1, 8, 20]
            .into_iter()
            .flat_map(u32::to_ne_bytes)
            .collect();
        bytes.extend_from_slice(&[1, 2, 3, 128]);
        let cursor = parse_cursor(&bytes).unwrap();
        assert_eq!(cursor.cursor_id, "5");
        assert_eq!((cursor.hotspot_x, cursor.hotspot_y), (2, 1));
        assert_eq!(cursor.rgba, [3, 2, 1, 128]);
        assert!(parse_cursor(&bytes[..bytes.len() - 1]).is_none());
        bytes[24..28].copy_from_slice(&0_u32.to_ne_bytes());
        let motion = parse_cursor(&bytes[..28]).unwrap();
        assert!(motion.visible);
        assert_eq!(motion.rgba, [] as [u8; 0]);
    }

    #[test]
    fn dma_buf_read_honors_offset_and_synchronizes_before_and_after_mapping() {
        use std::cell::RefCell;
        use std::io::Write;
        use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
        // SAFETY: Creates a private descriptor with no access to the host desktop.
        let fd = unsafe { libc::memfd_create(c"lmx-test-dma-mapping".as_ptr(), libc::MFD_CLOEXEC) };
        assert!(fd >= 0);
        // SAFETY: The new descriptor is uniquely owned by the fixture.
        let mut fd = std::fs::File::from(unsafe { OwnedFd::from_raw_fd(fd) });
        fd.write_all(&[9, 8, 7, 6, 5, 4]).unwrap();
        let raw = fd.as_raw_fd();
        let operations = RefCell::new(Vec::new());
        let result = read_dma_buf(
            raw,
            2,
            3,
            |fd, flags| {
                assert_eq!(fd, raw);
                operations.borrow_mut().push(flags);
                Ok(())
            },
            |bytes| {
                assert_eq!(*operations.borrow(), [DMA_BUF_SYNC_READ]);
                Some(bytes.to_vec())
            },
        )
        .unwrap();
        assert_eq!(result, [7, 6, 5]);
        assert_eq!(
            *operations.borrow(),
            [DMA_BUF_SYNC_READ, DMA_BUF_SYNC_READ | DMA_BUF_SYNC_END]
        );
        assert!(read_dma_buf(raw, 2, 3, sync_dma_buf, |bytes| Some(bytes.to_vec())).is_none());
        assert!(read_dma_buf(raw, 5, 2, |_, _| Ok(()), |bytes| Some(bytes.to_vec())).is_none());
    }
}
