//! One override-redirect window. Its SHAPE region leaves the applications inside the
//! border visible to the compositor. Its input region is empty even on the border.

use std::time::{Duration, Instant};

use super::lettering::Pango;
use crate::platform::indicator::{Indicator, IndicatorState};
use crate::platform::linux::x11_windows::INDICATOR_CLASS;
use crate::platform::linux::xcb::{Area, Extension, X11Connection, X11Cookie};
use crate::proto::leapmux::v1::ComputerDisplay;

pub(super) struct NativeX11HudWindow {
    connection: X11Connection,
    window: u32,
    gc: u32,
    shape: Extension,
    area: Area,
    depth: u8,
    scale: f64,
    font: &'static Pango,
    shown: Option<Indicator>,
    last_raise: Instant,
}

impl NativeX11HudWindow {
    pub(super) fn open(
        display_name: &str,
        cookie: Option<&X11Cookie>,
        display: &ComputerDisplay,
    ) -> Option<Self> {
        const BORDER_PIXEL: u32 = 1 << 3;
        const OVERRIDE_REDIRECT: u32 = 1 << 9;
        const EVENT_MASK: u32 = 1 << 11;
        const COLORMAP: u32 = 1 << 13;
        const EXPOSURE_EVENTS: u32 = 1 << 15;
        const INPUT: u8 = 2;
        const INPUT_OUTPUT: u16 = 1;
        const STRING: u32 = 31;
        const WM_CLASS: u32 = 67;
        let font = Pango::get().ok()?;
        let connection = X11Connection::open(display_name, cookie).ok()?;
        let shape = connection.extension("SHAPE")?;
        let area = Area::of_display(display)?;
        let visual = connection.composited_visual();
        let depth = if visual.is_some() {
            32
        } else {
            connection.pixel_layout()?.depth
        };
        let class = INDICATOR_CLASS.map(|part| format!("{part}\0")).concat();
        let (xcb, raw) = (connection.xcb, connection.raw());
        // SAFETY: The connection owns all resources until it closes. XCB copies the
        // attributes in mask order and copies both strings of WM_CLASS.
        let (window, gc) = unsafe {
            let window = (xcb.xcb_generate_id)(raw);
            let mut mask = BORDER_PIXEL | OVERRIDE_REDIRECT | EVENT_MASK;
            let mut attributes = [0, 1, EXPOSURE_EVENTS, 0];
            if let Some(id) = visual {
                mask |= COLORMAP;
                attributes[3] = (xcb.xcb_generate_id)(raw);
                (xcb.xcb_create_colormap)(raw, 0, attributes[3], connection.root(), id);
            }
            (xcb.xcb_create_window)(
                raw,
                depth,
                window,
                connection.root(),
                area.x,
                area.y,
                area.width,
                area.height,
                0,
                INPUT_OUTPUT,
                visual.unwrap_or(0),
                mask,
                attributes.as_ptr(),
            );
            (xcb.xcb_change_property)(
                raw,
                0,
                window,
                WM_CLASS,
                STRING,
                8,
                class.len() as u32,
                class.as_ptr().cast(),
            );
            let gc = (xcb.xcb_generate_id)(raw);
            (xcb.xcb_create_gc)(raw, gc, window, 0, std::ptr::null());
            (window, gc)
        };
        let scale = display_scale(&connection, display);
        let hud = Self {
            connection,
            window,
            gc,
            shape,
            area,
            depth,
            scale,
            font,
            shown: None,
            last_raise: Instant::now(),
        };
        // Never map a window when the server cannot pass clicks through it.
        hud.set_shape(INPUT, &[]).then_some(hud)
    }

    fn set_shape(&self, kind: u8, rectangles: &[Area]) -> bool {
        const RECTANGLES: u8 = 1;
        // Set, unsorted, with an offset of (0,0).
        let mut body = vec![0, kind, 0, 0];
        body.extend(self.window.to_ne_bytes());
        body.extend([0; 4]);
        for r in rectangles {
            body.extend(r.x.to_ne_bytes());
            body.extend(r.y.to_ne_bytes());
            body.extend(r.width.to_ne_bytes());
            body.extend(r.height.to_ne_bytes());
        }
        self.connection.request(self.shape, RECTANGLES, &body)
    }

    fn edges(&self, picture: &Indicator) -> [Area; 4] {
        let Area { width, height, .. } = self.area;
        let b = picture.border as u16;
        [
            Area {
                x: 0,
                y: 0,
                width,
                height: b,
            },
            Area {
                x: 0,
                y: (height - b) as i16,
                width,
                height: b,
            },
            Area {
                x: 0,
                y: 0,
                width: b,
                height,
            },
            Area {
                x: (width - b) as i16,
                y: 0,
                width: b,
                height,
            },
        ]
    }

    fn shape_picture(&self, picture: &Indicator) -> bool {
        const OUTLINE: u8 = 0;
        let mut rects = self.edges(picture).to_vec();
        let label = picture.label;
        // A server without a compositor has no alpha. Clip each row at half coverage.
        let threshold = if self.depth == 32 { 1 } else { 128 };
        for (y, row) in picture
            .pixels
            .chunks_exact(label.width as usize)
            .enumerate()
        {
            let Some(inset) = row.iter().position(|pixel| pixel >> 24 >= threshold) else {
                continue;
            };
            rects.push(Area {
                x: (label.x + inset as i32) as i16,
                y: (label.y + y as i32) as i16,
                width: (row.len() - 2 * inset) as u16,
                height: 1,
            });
        }
        self.set_shape(OUTLINE, &rects)
    }

    fn raise(&mut self) {
        const POSITION_SIZE_AND_STACK: u16 = 1 | 2 | 4 | 8 | 64;
        const ABOVE: u32 = 0;
        let Area {
            x,
            y,
            width,
            height,
        } = self.area;
        let values = [
            i32::from(x).cast_unsigned(),
            i32::from(y).cast_unsigned(),
            width.into(),
            height.into(),
            ABOVE,
        ];
        // SAFETY: The connection owns the window. XCB copies the five values.
        unsafe {
            (self.connection.xcb.xcb_configure_window)(
                self.connection.raw(),
                self.window,
                POSITION_SIZE_AND_STACK,
                values.as_ptr(),
            );
        }
        self.last_raise = Instant::now();
    }

    pub(super) fn move_to(&mut self, display: &ComputerDisplay, state: &IndicatorState) {
        let Some(area) = Area::of_display(display) else {
            self.hide();
            return;
        };
        let scale = display_scale(&self.connection, display);
        if self.area == area && (scale - self.scale).abs() < f64::EPSILON {
            return;
        }
        self.area = area;
        self.scale = scale;
        if state.visible {
            self.show(state);
        }
    }

    pub(super) fn is_missing(&self) -> bool {
        const IS_VIEWABLE: u8 = 2;
        self.shown.is_none()
            || self
                .connection
                .attributes(self.window)
                .wait()
                .is_none_or(|a| a.map_state != IS_VIEWABLE)
    }

    pub(super) fn show(&mut self, state: &IndicatorState) {
        let size = (self.area.width.into(), self.area.height.into());
        let inset = panel_height(&self.connection, self.area);
        let Some(picture) = Indicator::render(
            state,
            size,
            self.scale,
            (inset, 0),
            self.font,
            self.depth == 32,
        )
        .filter(|picture| self.shape_picture(picture)) else {
            self.hide();
            return;
        };
        self.shown = Some(picture);
        self.raise();
        // SAFETY: The connection owns the window, whose input region is empty.
        unsafe {
            (self.connection.xcb.xcb_map_window)(self.connection.raw(), self.window);
        }
        // Mapping or reshaping the window queues Expose events. Wait for the server
        // and consume them before painting. Otherwise a later poll repeats this paint
        // and reports a change to the recording of an idle desktop.
        if !self.is_missing() {
            while self.connection.poll_event().is_some() {}
            self.draw();
        }
    }

    fn draw(&self) {
        const FOREGROUND: u32 = 1 << 2;
        const Z_PIXMAP: u8 = 2;
        let Some(picture) = &self.shown else {
            return;
        };
        let (xcb, raw) = (self.connection.xcb, self.connection.raw());
        let [r, g, b] = picture.accent;
        let accent = u32::from_be_bytes([255, r, g, b]);
        let edges = self.edges(picture);
        let label = picture.label;
        // SAFETY: The connection owns the window and GC. XCB copies the rectangles and
        // complete rows of 32-bit pixels. Split large labels below the X11 request limit.
        unsafe {
            (xcb.xcb_change_gc)(raw, self.gc, FOREGROUND, &raw const accent);
            (xcb.xcb_poly_fill_rectangle)(raw, self.window, self.gc, 4, edges.as_ptr());
            let width = label.width as usize;
            let rows = (60_000 / width).max(1);
            for (i, strip) in picture.pixels.chunks(rows * width).enumerate() {
                (xcb.xcb_put_image)(
                    raw,
                    Z_PIXMAP,
                    self.window,
                    self.gc,
                    width as u16,
                    (strip.len() / width) as u16,
                    label.x as i16,
                    label.y as i16 + (i * rows) as i16,
                    0,
                    self.depth,
                    std::mem::size_of_val(strip) as u32,
                    strip.as_ptr().cast(),
                );
            }
        }
        self.connection.flush();
    }

    pub(super) fn poll(&mut self) {
        const EXPOSE: u8 = 12;
        let mut exposed = false;
        while let Some(event) = self.connection.poll_event() {
            exposed |= event.kind() == EXPOSE;
        }
        if self.shown.is_none() {
            return;
        }
        if exposed {
            self.draw();
        }
        // Reassert the stack order after another application opens a fullscreen window.
        // Configuring an unchanged window must not repaint the resting desktop.
        if self.last_raise.elapsed() >= Duration::from_millis(500) {
            self.raise();
            self.connection.flush();
        }
    }

    pub(super) fn hide(&mut self) {
        if self.shown.take().is_none() {
            return;
        }
        // SAFETY: The connection owns the window.
        unsafe {
            (self.connection.xcb.xcb_unmap_window)(self.connection.raw(), self.window);
        }
        self.connection.flush();
    }
}

fn display_scale(connection: &X11Connection, display: &ComputerDisplay) -> f64 {
    // RandR reports pixels. GNOME and Plasma publish the scale used by X11 applications
    // as the font resolution, with 96 dpi at the default scale.
    const RESOURCE_MANAGER: u32 = 23;
    connection
        .property(connection.root(), RESOURCE_MANAGER, 16384)
        .wait()
        .and_then(|property| {
            std::str::from_utf8(property.bytes())
                .ok()?
                .lines()
                .find_map(|line| {
                    let (key, value) = line.split_once(':')?;
                    if key.trim() != "Xft.dpi" {
                        return None;
                    }
                    value.trim().parse::<f64>().ok().map(|dpi| dpi / 96.)
                })
        })
        .unwrap_or(display.scale_factor)
}

fn panel_height(connection: &X11Connection, area: Area) -> i32 {
    let property = |name: &str| {
        connection
            .property(connection.root(), connection.atom(name).value(), 1024)
            .wait()
    };
    let desktop = property("_NET_CURRENT_DESKTOP")
        .and_then(|p| p.values().first().copied())
        .unwrap_or(0);
    let center = i32::from(area.x) + i32::from(area.width) / 2;
    let top = i32::from(area.y);
    let inset = |[x, y, width, _]: &[u32; 4]| {
        let y = y.cast_signed();
        (center >= x.cast_signed()
            && center < x.cast_signed().saturating_add_unsigned(*width)
            && y >= top
            && y < top + i32::from(area.height))
        .then(|| y - top)
    };
    // Mutter gives a work area per monitor. EWMH gives one for the desktop.
    property(&format!("_GTK_WORKAREAS_D{desktop}"))
        .and_then(|p| p.values().as_chunks::<4>().0.iter().find_map(inset))
        .or_else(|| {
            property("_NET_WORKAREA")
                .and_then(|p| inset(p.values().as_chunks::<4>().0.get(desktop as usize)?))
        })
        .unwrap_or(0)
}
