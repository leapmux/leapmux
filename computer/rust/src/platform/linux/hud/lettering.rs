//! Pango shapes UTF-8 and selects fallback fonts. Cairo draws its glyphs into a memory
//! surface, without an Xlib connection or a dependency on a particular desktop toolkit.

use crate::platform::indicator::{Font, Lettering, Weight};
use crate::platform::linux::xcb::system_library;
use std::ffi::{c_char, c_void};

type Handle = *mut c_void;

system_library!(Pango, "libpangocairo-1.0.so.0", {
    cairo_image_surface_create_for_data(*mut u8, i32, i32, i32, i32) -> Handle;
    cairo_create(Handle) -> Handle;
    cairo_status(Handle) -> i32;
    cairo_set_source_rgb(Handle, f64, f64, f64);
    cairo_move_to(Handle, f64, f64);
    cairo_surface_flush(Handle);
    cairo_destroy(Handle);
    cairo_surface_destroy(Handle);
    pango_cairo_create_layout(Handle) -> Handle;
    pango_cairo_show_layout(Handle, Handle);
    pango_font_description_new() -> Handle;
    pango_font_description_set_family(Handle, *const c_char);
    pango_font_description_set_weight(Handle, i32);
    pango_font_description_set_absolute_size(Handle, f64);
    pango_font_description_free(Handle);
    pango_attr_list_new() -> Handle;
    pango_attr_letter_spacing_new(i32) -> Handle;
    pango_attr_list_insert(Handle, Handle);
    pango_attr_list_unref(Handle);
    pango_layout_set_font_description(Handle, Handle);
    pango_layout_set_attributes(Handle, Handle);
    pango_layout_set_text(Handle, *const c_char, i32);
    pango_layout_get_pixel_size(Handle, *mut i32, *mut i32);
    g_object_unref(Handle);
});

impl Lettering for Pango {
    fn run(&self, text: &str, weight: Weight, font: Font, mut pixels: Option<&mut [u32]>) -> i32 {
        const SCALE: f64 = 1024.;
        const ARGB32: i32 = 0;
        let mut scratch = [0];
        let (buffer, h) = match &mut pixels {
            Some(buffer) => (&mut **buffer, font.height),
            None => (&mut scratch[..], 1),
        };
        let w = buffer.len() as i32 / h;
        // SAFETY: The buffer has h rows with a stride of w * 4 bytes and lives longer than
        // the surface. The layout copies the text and retains the attributes. Each owned
        // object is released after its last use, including Cairo's error objects.
        unsafe {
            let surface = (self.cairo_image_surface_create_for_data)(
                buffer.as_mut_ptr().cast(),
                ARGB32,
                w,
                h,
                w * 4,
            );
            let cr = (self.cairo_create)(surface);
            let layout = (self.pango_cairo_create_layout)(cr);
            let desc = (self.pango_font_description_new)();
            (self.pango_font_description_set_family)(desc, c"Noto Sans, sans-serif".as_ptr());
            (self.pango_font_description_set_weight)(desc, weight as i32);
            (self.pango_font_description_set_absolute_size)(desc, font.size * SCALE);
            (self.pango_layout_set_font_description)(layout, desc);
            (self.pango_font_description_free)(desc);
            let attrs = (self.pango_attr_list_new)();
            (self.pango_attr_list_insert)(
                attrs,
                (self.pango_attr_letter_spacing_new)((font.tracking * SCALE).round() as i32),
            );
            (self.pango_layout_set_attributes)(layout, attrs);
            (self.pango_attr_list_unref)(attrs);
            (self.pango_layout_set_text)(layout, text.as_ptr().cast(), text.len() as i32);
            let (mut width, mut height) = (0, 0);
            (self.pango_layout_get_pixel_size)(layout, &raw mut width, &raw mut height);
            if pixels.is_some() {
                (self.cairo_set_source_rgb)(cr, 1., 1., 1.);
                (self.cairo_move_to)(cr, 0., f64::from(h - height) * 0.5);
                (self.pango_cairo_show_layout)(cr, layout);
                (self.cairo_surface_flush)(surface);
            }
            if (self.cairo_status)(cr) != 0 {
                width = 0;
            }
            (self.g_object_unref)(layout);
            (self.cairo_destroy)(cr);
            (self.cairo_surface_destroy)(surface);
            width
        }
    }
}
