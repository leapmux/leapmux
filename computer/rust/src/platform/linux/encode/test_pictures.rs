//! Synthetic pictures for the tests of the codecs.

/// A picture that shows `number` as eight vertical bars, one for each bit.
pub fn numbered(number: u8, width: usize, height: usize) -> Vec<u8> {
    let row: Vec<u8> = (0..width)
        .flat_map(|x| {
            let level = if number >> (x * 8 / width) & 1 == 1 {
                235
            } else {
                20
            };
            [level, level, level, 255]
        })
        .collect();
    row.repeat(height)
}

/// Reads the number of a picture of [`numbered`].
pub fn number_of(rgba: &[u8], width: usize, height: usize) -> u8 {
    (0..8)
        .map(|bit| {
            let x = (bit * 2 + 1) * width / 16;
            u8::from(rgba[(height / 2 * width + x) * 4] > 128) << bit
        })
        .sum()
}

/// Dark text on a bright page that is scrolled to `first_line`. A line is one pixel high.
pub fn scrolling_text(first_line: usize, width: usize, height: usize) -> Vec<u8> {
    let mut rgba = Vec::with_capacity(width * height * 4);
    for y in first_line..first_line + height {
        for x in 0..width {
            let (row, column) = (y % 16, x % 8);
            let mut glyph =
                (x as u32 / 8).wrapping_mul(73_856_093) ^ (y as u32 / 16).wrapping_mul(19_349_663);
            glyph = (glyph ^ glyph >> 13).wrapping_mul(0x5bd1_e995);
            glyph ^= glyph >> 15;
            let is_ink = column != 7
                && (2..12).contains(&row)
                && glyph >> ((column + row * 3) % 31) & 1 == 1;
            let level = if is_ink { 40 } else { 235 };
            rgba.extend_from_slice(&[level, level, level, 255]);
        }
    }
    rgba
}
