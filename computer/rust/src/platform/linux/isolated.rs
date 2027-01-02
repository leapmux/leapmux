//! Isolated per-tab Linux virtual desktop (`VIRTUAL` mode): headless `sway`
//! (`WLR_BACKENDS=headless`) with `Xwayland`, private `DBUS_SESSION_BUS_ADDRESS`,
//! `AT-SPI2`, and `Xvfb` when `sway` is not installed or does not start.
//!
//! Each compositor and each D-Bus daemon runs in its own process group, which `reap` ends. After
//! a crash of the companion, `PR_SET_PDEATHSIG` ends the direct children, except a program with
//! file capabilities. `runtime_dir::remove_abandoned` ends such a program at the next start.

use std::collections::BTreeMap;
#[cfg(target_os = "linux")]
use std::collections::HashMap;
use std::fs;
use std::io::{self, BufRead};
use std::path::{Path, PathBuf};
use std::process::{Child, ChildStderr, Command, Stdio};
#[cfg(target_os = "linux")]
use std::sync::atomic::{AtomicBool, Ordering::Relaxed};
use std::sync::{Arc, Mutex, PoisonError};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

use super::clipboard::ClipboardProgram;
use super::desktop_window::{process_name, DesktopWindow};
#[cfg(target_os = "linux")]
use super::runtime_dir::{self, RuntimeDirectory};
#[cfg(target_os = "linux")]
use super::sway_client::SwayClient;
#[cfg(target_os = "linux")]
use super::sway_ipc;
pub use super::tool::find_in_path;
use super::tool::{self, find_tool};
#[cfg(target_os = "linux")]
use super::x11_keyboard::{FoundReader, Reader, DOES_NOT_READ, READ_LIMIT, READ_TIME};
#[cfg(target_os = "linux")]
use super::x11_live::PrivateServer;
#[cfg(target_os = "linux")]
use super::xcb::{X11Connection, X11Cookie, COOKIE_PROTOCOL};
use crate::platform::action::{Button, WindowChange};
use crate::platform::clipboard::ClipboardText;
use crate::proto::leapmux::v1::{ComputerDisplay, ComputerRect, ComputerWindow};
use crate::session::{CapturePermit, InputPermit};

#[cfg(target_os = "linux")]
use super::runtime_dir::SWAY_SOCKET;
#[cfg(not(target_os = "linux"))]
const SWAY_SOCKET: &str = "sway.sock";

/// The variables that make a program give its elements to the accessibility bus.
///
/// Chromium and Firefox read the first one only when they start, and they stay away from the bus
/// without it. Many systems do not set it. Qt reads the second one. Each variable has no effect on
/// the other programs.
pub(super) const ACCESSIBILITY_VARIABLES: [(&str, &str); 2] = [
    ("GNOME_ACCESSIBILITY", "1"),
    ("QT_LINUX_ACCESSIBILITY_ALWAYS_ON", "1"),
];

/// Selected virtual desktop compositor backend.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum VirtualCompositorKind {
    SwayHeadless,
    Xvfb,
}

impl VirtualCompositorKind {
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::SwayHeadless => "sway",
            Self::Xvfb => "xvfb",
        }
    }
}

/// Launch specification for one isolated per-tab Linux virtual desktop session.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct IsolatedDesktopPlan {
    pub kind: VirtualCompositorKind,
    pub binary: PathBuf,
    pub args: Vec<String>,
    pub env: BTreeMap<String, String>,
    pub config_path: Option<PathBuf>,
    pub wayland_display: Option<String>,
    pub x11_display: Option<String>,
    pub sway_socket: Option<PathBuf>,
    /// The file with the key that Xvfb requires from its clients.
    pub authority_file: Option<PathBuf>,
    pub dbus_address: String,
    pub output_width: u32,
    pub output_height: u32,
}

/// The directory for the profile of Firefox, below the settings of an isolated desktop. Firefox
/// does not create it.
const FIREFOX_PROFILE: &str = "firefox";

/// The variables of the desktop of the user that are wrong on an isolated one.
///
/// - The first ones select another display.
/// - `SESSION_MANAGER` adds a program to the login session of the user, which then starts it again
///   at the next login.
/// - The others tell a program that it runs on GNOME or KDE. Chrome then uses the key store of the
///   user, which can ask for its password.
const FOREIGN_VARIABLES: [&str; 12] = [
    "WAYLAND_SOCKET",
    "WAYLAND_DISPLAY",
    "DISPLAY",
    "SWAYSOCK",
    "GDK_BACKEND",
    "QT_QPA_PLATFORM",
    "SESSION_MANAGER",
    "XDG_CURRENT_DESKTOP",
    "XDG_SESSION_DESKTOP",
    "DESKTOP_SESSION",
    "GNOME_DESKTOP_SESSION_ID",
    "KDE_FULL_SESSION",
];

impl IsolatedDesktopPlan {
    /// Gives the programs of the desktop their own settings.
    ///
    /// Some applications run only once for each directory of settings, such as Chrome. With the
    /// settings of the user, a second start passes its request to the one that already runs, and
    /// the window opens on the desktop of the user. `XDG_DATA_HOME` stays, because it holds the
    /// applications that the user installed.
    #[cfg_attr(
        not(any(target_os = "linux", test)),
        expect(dead_code, reason = "only Linux runs a compositor")
    )]
    fn use_own_settings(&mut self, directory: &Path) {
        for (name, subdirectory) in [
            ("XDG_CONFIG_HOME", "config"),
            ("XDG_CACHE_HOME", "cache"),
            ("XDG_STATE_HOME", "state"),
            // Firefox does not use `XDG_CONFIG_HOME` when `~/.mozilla` exists. This variable, which
            // it also uses for its own new start, gives it a profile in each case.
            ("XRE_PROFILE_PATH", FIREFOX_PROFILE),
        ] {
            let path = directory.join(subdirectory);
            self.env.insert(name.into(), path.display().to_string());
        }
    }

    /// Asks Sway for the display of its X server. `None` means that Xwayland is not installed.
    #[cfg(target_os = "linux")]
    fn xwayland_display(&self) -> io::Result<Option<String>> {
        const LIMIT: Duration = Duration::from_secs(5);
        // Sway has the variable only in its own environment, and no request returns it.
        let report = Path::new(&self.env["XDG_RUNTIME_DIR"]).join("x11-display");
        let silent = || io::Error::new(io::ErrorKind::TimedOut, "Sway did not report its display");
        if !report.exists() {
            let command = format!("exec echo \"$DISPLAY\" > {}", report.display());
            self.sway_command(&command)
                .then_some(())
                .ok_or_else(silent)?;
        }
        let deadline = Instant::now() + LIMIT;
        loop {
            let text = fs::read_to_string(&report).unwrap_or_default();
            if let Some(display) = text.strip_suffix('\n') {
                return Ok((!display.is_empty()).then(|| display.into()));
            }
            if Instant::now() >= deadline {
                return Err(silent());
            }
            std::thread::sleep(Duration::from_millis(5));
        }
    }

    #[cfg(target_os = "linux")]
    fn sway_command(&self, command: &str) -> bool {
        self.sway_socket.as_ref().is_some_and(|socket| {
            sway_ipc::request(socket, sway_ipc::Request::RunCommand, command)
                .is_ok_and(|reply| sway_command_succeeded(&reply))
        })
    }

    /// Waits until the X11 application with the focus read its events. Nothing waits for a Wayland
    /// application, or without an application.
    ///
    /// # Errors
    /// Returns an error when the application does not read them.
    #[cfg(target_os = "linux")]
    fn wait_for_x11_reader(&self) -> Result<(), String> {
        let window = self
            .sway_socket
            .as_ref()
            .and_then(|socket| sway_ipc::request(socket, sway_ipc::Request::GetTree, "").ok())
            .and_then(|reply| parse_sway_tree(&reply))
            .and_then(|tree| focused_x11_window(&tree));
        let Some(window) = window else {
            return Ok(());
        };
        let display = self.xwayland_display().ok().flatten();
        let connection = X11Connection::open(&display.unwrap_or_default(), None)?;
        match Reader::find(&connection, window) {
            FoundReader::Reader(reader) if !reader.has_read(READ_LIMIT) => {
                Err(DOES_NOT_READ.into())
            }
            FoundReader::None => {
                std::thread::sleep(READ_TIME);
                Ok(())
            }
            FoundReader::Reader(_) | FoundReader::Closed => Ok(()),
        }
    }

    /// Prepares a program that runs in the environment of the desktop.
    fn command(&self, binary: impl AsRef<Path>) -> Command {
        let mut command = Command::new(binary.as_ref());
        for name in FOREIGN_VARIABLES {
            command.env_remove(name);
        }
        command.envs(&self.env);
        command
    }
}

/// Returns the installed compositors in the order of preference.
#[must_use]
pub fn installed_compositors(
    find: impl Fn(&str) -> Option<PathBuf>,
) -> Vec<(VirtualCompositorKind, PathBuf)> {
    [
        (VirtualCompositorKind::SwayHeadless, "sway"),
        (VirtualCompositorKind::Xvfb, "Xvfb"),
    ]
    .into_iter()
    .filter_map(|(kind, program)| Some((kind, find(program)?)))
    .collect()
}

/// Why a compositor did not start.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct CompositorFailure {
    pub kind: VirtualCompositorKind,
    pub reason: String,
}

/// Starts the first compositor that works. The second value has a failure for each one before
/// it, or for all of them.
pub fn start_first<T>(
    compositors: Vec<(VirtualCompositorKind, PathBuf)>,
    mut start: impl FnMut(VirtualCompositorKind, PathBuf) -> Result<T, String>,
) -> (Option<T>, Vec<CompositorFailure>) {
    let mut failures = Vec::new();
    for (kind, binary) in compositors {
        match start(kind, binary) {
            Ok(desktop) => return (Some(desktop), failures),
            Err(reason) => failures.push(CompositorFailure { kind, reason }),
        }
    }
    (None, failures)
}

/// Builds the isolated launch plan for `tab_id` inside `runtime_dir` with private D-Bus
/// and `WLR_BACKENDS=headless` (for `sway`) or `Xvfb` display fallback.
#[must_use]
pub fn build_isolated_plan(
    tab_id: &str,
    runtime_dir: &Path,
    kind: VirtualCompositorKind,
    binary: PathBuf,
    width: u32,
    height: u32,
) -> IsolatedDesktopPlan {
    let w = width.clamp(640, 3840);
    let h = height.clamp(480, 2160);
    let safe_id: String = tab_id
        .chars()
        .map(|c| if c.is_ascii_alphanumeric() { c } else { '_' })
        .take(24)
        .collect();
    let dbus_socket = runtime_dir.join(format!("dbus-{safe_id}.sock"));
    let dbus_address = format!("unix:path={}", dbus_socket.display());

    let mut env = BTreeMap::new();
    env.insert("DBUS_SESSION_BUS_ADDRESS".into(), dbus_address.clone());
    env.insert("XDG_RUNTIME_DIR".into(), runtime_dir.display().to_string());
    env.insert("GTK_MODULES".into(), "gail:atk-bridge".into());
    env.insert("NO_AT_BRIDGE".into(), "0".into());
    // The programs otherwise wait for the setting `org.a11y.Status.IsEnabled`. A write of that
    // setting changes the configuration of the user for good, also outside this desktop. A program
    // that D-Bus starts gets these variables only from here.
    for (name, value) in ACCESSIBILITY_VARIABLES {
        env.insert(name.into(), value.into());
    }

    match kind {
        VirtualCompositorKind::SwayHeadless => {
            let sway_socket = runtime_dir.join(SWAY_SOCKET);
            env.insert("XDG_SESSION_TYPE".into(), "wayland".into());
            env.insert("XDG_CURRENT_DESKTOP".into(), "sway".into());
            env.insert("WLR_BACKENDS".into(), "headless".into());
            // LeapMux copies each picture into memory, so a GPU gives nothing here. Sway selects
            // one also when it cannot draw with it, as on a virtual machine without 3D, and its
            // output then never gets its size.
            env.insert("WLR_RENDERER".into(), "pixman".into());
            env.insert("WLR_LIBINPUT_NO_DEVICES".into(), "1".into());
            env.insert("SWAYSOCK".into(), sway_socket.display().to_string());
            let config_path = runtime_dir.join(format!("sway-{safe_id}.conf"));
            IsolatedDesktopPlan {
                kind,
                binary,
                args: vec!["-c".into(), config_path.display().to_string()],
                env,
                config_path: Some(config_path),
                wayland_display: None,
                x11_display: None,
                sway_socket: Some(sway_socket),
                authority_file: None,
                dbus_address,
                output_width: w,
                output_height: h,
            }
        }
        VirtualCompositorKind::Xvfb => {
            let authority_file = runtime_dir.join(format!("xauthority-{safe_id}"));
            env.insert("XAUTHORITY".into(), authority_file.display().to_string());
            env.insert("XDG_SESSION_TYPE".into(), "x11".into());
            IsolatedDesktopPlan {
                kind,
                binary,
                args: vec![
                    "-displayfd".into(),
                    "1".into(),
                    "-screen".into(),
                    "0".into(),
                    format!("{w}x{h}x24"),
                    "-nolisten".into(),
                    "tcp".into(),
                    // Without a key, each local user can view and control the desktop.
                    "-auth".into(),
                    authority_file.display().to_string(),
                ],
                env,
                config_path: None,
                wayland_display: None,
                x11_display: None,
                sway_socket: None,
                authority_file: Some(authority_file),
                dbus_address,
                output_width: w,
                output_height: h,
            }
        }
    }
}

/// Renders the minimal headless `sway` configuration enabling `Xwayland` and sizing the
/// `HEADLESS-1` virtual output.
///
/// The Xwayland server needs no key, because it accepts only the user that started it.
#[must_use]
pub fn render_sway_headless_config(width: u32, height: u32) -> String {
    let w = width.clamp(640, 3840);
    let h = height.clamp(480, 2160);
    format!(
        "xwayland enable\noutput HEADLESS-1 mode {w}x{h}@60Hz position 0 0\n\
         default_border none\ndefault_floating_border none\n"
    )
}

/// Parses the reply of Sway to `GET_TREE`. Returns `None` when it holds no tree.
#[must_use]
fn parse_sway_tree(reply: &[u8]) -> Option<serde_json::Value> {
    let root = serde_json::from_slice::<serde_json::Value>(reply).ok()?;
    let is_tree = root.get("type")?.as_str()? == "root" && root.get("nodes")?.is_array();
    is_tree.then_some(root)
}

/// Returns the X11 window with the focus, or `None` when a Wayland window has it.
#[must_use]
#[cfg_attr(
    not(any(target_os = "linux", test)),
    expect(dead_code, reason = "only Linux runs Sway")
)]
fn focused_x11_window(node: &serde_json::Value) -> Option<u32> {
    if node.get("focused").and_then(serde_json::Value::as_bool) == Some(true) {
        return node.get("window")?.as_u64()?.try_into().ok();
    }
    ["nodes", "floating_nodes"]
        .into_iter()
        .filter_map(|key| node.get(key)?.as_array())
        .flatten()
        .find_map(focused_x11_window)
}

/// Returns the area of each output of a tree.
#[must_use]
fn sway_outputs(root: &serde_json::Value) -> Vec<ComputerRect> {
    /// This output holds the windows of the scratchpad, and no screen shows it.
    const SCRATCHPAD: &str = "__i3";
    let nodes = root.get("nodes").and_then(serde_json::Value::as_array);
    nodes
        .into_iter()
        .flatten()
        .filter(|output| output.get("name").and_then(serde_json::Value::as_str) != Some(SCRATCHPAD))
        .filter_map(|output| json_rect(output, "rect"))
        .collect()
}

/// Returns the windows of a tree: the visible ones in front-to-back order, and then the hidden
/// ones.
#[must_use]
fn sway_windows(root: &serde_json::Value, display_id: &str) -> Vec<DesktopWindow> {
    let mut out = Vec::new();
    collect_sway_windows(root, 1, display_id, &mut out);
    // Sway draws the nodes in the order of the tree, with the floating ones above the others.
    out.reverse();
    out.sort_by_key(|window| !window.visible);
    out
}

/// `title_bars` is the number of the title bars above each window of the parent.
fn collect_sway_windows(
    node: &serde_json::Value,
    title_bars: u32,
    display_id: &str,
    out: &mut Vec<DesktopWindow>,
) {
    let node_type = node
        .get("type")
        .and_then(serde_json::Value::as_str)
        .unwrap_or("");
    let pid = node
        .get("pid")
        .and_then(serde_json::Value::as_i64)
        .unwrap_or(0) as i32;
    let has_window = pid > 0
        || node.get("app_id").is_some_and(serde_json::Value::is_string)
        || node.get("window").is_some_and(serde_json::Value::is_number);
    if (node_type == "con" || node_type == "floating_con") && has_window {
        let id = node
            .get("id")
            .and_then(serde_json::Value::as_u64)
            .unwrap_or(0);
        let text = |value: Option<&serde_json::Value>| {
            value
                .and_then(serde_json::Value::as_str)
                .filter(|text| !text.is_empty())
                .map(str::to_owned)
        };
        let properties = node.get("window_properties");
        let app_id = text(node.get("app_id"))
            .or_else(|| text(properties?.get("class")))
            .or_else(|| text(properties?.get("instance")))
            .or_else(|| process_name(pid.try_into().ok()?))
            .unwrap_or_else(|| "unknown".into());
        let title = node
            .get("name")
            .and_then(serde_json::Value::as_str)
            .unwrap_or("")
            .to_string();
        let focused = node
            .get("focused")
            .and_then(serde_json::Value::as_bool)
            .unwrap_or(false);
        let rect = json_rect(node, "rect");
        // `rect` has no title bar. An application can ask for one, and it shows the title.
        let title_height =
            json_rect(node, "deco_rect").map_or(0.0, |title| title.height) * f64::from(title_bars);
        let bounds = rect.map(|rect| ComputerRect {
            y: rect.y - title_height,
            height: rect.height + title_height,
            ..rect
        });
        // The position of the content is relative to `rect`, and it leaves out the border.
        let content = rect.map(|rect| {
            json_rect(node, "window_rect")
                .filter(|content| content.width > 0.0 && content.height > 0.0)
                .map_or(rect, |content| ComputerRect {
                    x: rect.x + content.x,
                    y: rect.y + content.y,
                    ..content
                })
        });
        let info = ComputerWindow {
            window_id: format!("sway-{id}"),
            app_id: app_id.clone(),
            app_name: app_id,
            pid,
            title,
            display_id: display_id.to_string(),
            bounds,
            focused,
            ..Default::default()
        };
        out.push(DesktopWindow {
            info,
            content,
            input_regions: Vec::new(),
            // Only a window that a tab or a full-screen window hides is not visible.
            visible: node
                .get("visible")
                .and_then(serde_json::Value::as_bool)
                .unwrap_or(true),
            is_application: true,
        });
    }
    let is_stacked = node.get("layout").and_then(serde_json::Value::as_str) == Some("stacked");
    for key in ["nodes", "floating_nodes"] {
        if let Some(children) = node.get(key).and_then(serde_json::Value::as_array) {
            let title_bars = if is_stacked && key == "nodes" {
                u32::try_from(children.len()).unwrap_or(u32::MAX)
            } else {
                1
            };
            for child in children {
                collect_sway_windows(child, title_bars, display_id, out);
            }
        }
    }
}

fn json_rect(node: &serde_json::Value, name: &str) -> Option<ComputerRect> {
    let rect = node.get(name)?;
    let value = |key: &str| rect.get(key)?.as_f64();
    Some(ComputerRect {
        x: value("x")?,
        y: value("y")?,
        width: value("width")?,
        height: value("height")?,
    })
}

/// The number of the container in the ID of a window, or `None` for an ID of another desktop.
fn sway_container(window_id: &str) -> Option<u64> {
    window_id
        .strip_prefix("sway-")?
        .parse()
        .ok()
        .filter(|id| *id != 0)
}

/// Returns the command for a window action. Sway moves and resizes only a floating window.
fn sway_window_command(id: u64, change: WindowChange) -> String {
    let operation = match change {
        WindowChange::Focus => "focus".into(),
        WindowChange::Close => "kill".into(),
        WindowChange::Move(x, y) => format!(
            "floating enable, move absolute position {} px {} px",
            x.round() as i32,
            y.round() as i32
        ),
        WindowChange::Resize(width, height) => format!(
            "floating enable, resize set width {} px height {} px",
            width.round() as i32,
            height.round() as i32
        ),
    };
    format!("[con_id={id}] {operation}")
}

/// Sends a command that changes the area of a floating window, and returns whether the window got
/// the area.
///
/// Sway gives a floating window each size that its application draws. An application that draws an
/// older size a moment later replaces the new one, so the command then repeats. An application can
/// also prefer another size, such as a terminal that shows only complete characters. It keeps its
/// size after the last command.
#[cfg_attr(
    not(any(target_os = "linux", test)),
    expect(dead_code, reason = "only Linux runs Sway")
)]
fn change_area(mut send: impl FnMut() -> bool, has_area: impl Fn() -> bool) -> bool {
    const LIMIT: Duration = Duration::from_millis(500);
    /// The time in which an application draws its older size.
    const SETTLE_TIME: Duration = Duration::from_millis(100);
    const COMMANDS: usize = 3;
    // Returns whether the state of the area became `expected` within `limit`.
    let wait_for = |expected: bool, limit: Duration| {
        let started = Instant::now();
        loop {
            if has_area() == expected {
                return true;
            }
            if started.elapsed() >= limit {
                return false;
            }
            std::thread::sleep(Duration::from_millis(10));
        }
    };
    for _ in 0..COMMANDS {
        if !send() || !wait_for(true, LIMIT) {
            return false;
        }
        if !wait_for(false, SETTLE_TIME) {
            break;
        }
    }
    true
}

/// Reports whether a window has the position or the size that a change requests.
#[cfg_attr(
    not(target_os = "linux"),
    expect(dead_code, reason = "only Linux runs Sway")
)]
fn has_requested_area(window: &ComputerWindow, change: WindowChange) -> bool {
    window.bounds.is_some_and(|area| match change {
        WindowChange::Move(x, y) => (area.x, area.y) == (x.round(), y.round()),
        WindowChange::Resize(width, height) => {
            (area.width, area.height) == (width.round(), height.round())
        }
        WindowChange::Focus | WindowChange::Close => true,
    })
}

/// Writes the key of a private X server into a file that only the user can read.
///
/// The entry has the wildcard family and an empty display number, because the server selects
/// its number after it reads the file.
#[cfg(target_os = "linux")]
fn write_x11_authority(path: &Path) -> io::Result<X11Cookie> {
    use std::io::{Read, Write};
    use std::os::unix::fs::OpenOptionsExt;

    const FAMILY_WILD: u16 = 0xffff;
    let mut key = [0; 16];
    fs::File::open("/dev/urandom")?.read_exact(&mut key)?;
    let mut entry = FAMILY_WILD.to_be_bytes().to_vec();
    for field in [&[][..], &[], COOKIE_PROTOCOL.as_bytes(), &key] {
        entry.extend_from_slice(&(field.len() as u16).to_be_bytes());
        entry.extend_from_slice(field);
    }
    fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(path)?
        .write_all(&entry)?;
    Ok(X11Cookie(key))
}

/// Live isolated per-tab compositor + private D-Bus instance that reliably reaps its
/// entire process group on `reap()` or `Drop`.
pub struct IsolatedDesktopInstance {
    pub plan: IsolatedDesktopPlan,
    compositor_child: Option<Child>,
    dbus_child: Option<Child>,
    reaped: bool,
    #[cfg(target_os = "linux")]
    cookie: Option<X11Cookie>,
    #[cfg(target_os = "linux")]
    sway: Option<SwayClient>,
    /// The last tree of Sway had other outputs than the one of the start.
    #[cfg(target_os = "linux")]
    has_new_layout: AtomicBool,
    /// The private directories. They go away with the desktop.
    #[cfg(target_os = "linux")]
    directories: Vec<RuntimeDirectory>,
}

#[cfg_attr(
    not(target_os = "linux"),
    expect(
        clippy::unused_self,
        reason = "only Linux runs a compositor, and the other systems compile the callers for tests"
    )
)]
impl IsolatedDesktopInstance {
    /// Starts a desktop with a private directory in `parent`.
    #[cfg(target_os = "linux")]
    pub(super) fn spawn_private(
        tab_id: &str,
        parent: &Path,
        kind: VirtualCompositorKind,
        binary: PathBuf,
        width: u32,
        height: u32,
    ) -> io::Result<Self> {
        let runtime = RuntimeDirectory::create_in(parent)?;
        let settings = RuntimeDirectory::create_in(&runtime_dir::settings_parent())
            .or_else(|_| RuntimeDirectory::create_in(parent))?;
        let mut plan = build_isolated_plan(tab_id, runtime.path(), kind, binary, width, height);
        plan.use_own_settings(settings.path());
        fs::create_dir(settings.path().join(FIREFOX_PROFILE))?;
        let mut instance = Self::spawn(plan)?;
        instance.directories = vec![runtime, settings];
        Ok(instance)
    }

    /// Spawns the isolated per-tab private D-Bus daemon (if installed) and headless `sway`
    /// or `Xvfb` compositor in its own process group (`setsid` + `PR_SET_PDEATHSIG` on Linux).
    ///
    /// # Errors
    /// Returns an `io::Error` if config creation or compositor spawning fails.
    pub fn spawn(plan: IsolatedDesktopPlan) -> io::Result<Self> {
        if let Some(runtime_dir) = plan.env.get("XDG_RUNTIME_DIR") {
            fs::create_dir_all(runtime_dir)?;
        }
        if let Some(ref cfg_path) = plan.config_path {
            if let Some(parent) = cfg_path.parent() {
                fs::create_dir_all(parent)?;
            }
            fs::write(
                cfg_path,
                render_sway_headless_config(plan.output_width, plan.output_height),
            )?;
        }

        let dbus_child = if let Some(dbus_bin) = find_in_path("dbus-daemon") {
            let mut cmd = plan.command(dbus_bin);
            cmd.args([
                "--session",
                "--nofork",
                &format!("--address={}", plan.dbus_address),
            ])
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null());
            attach_linux_pdeathsig(&mut cmd);
            cmd.spawn().ok()
        } else {
            None
        };

        let mut instance = Self {
            plan,
            compositor_child: None,
            dbus_child,
            reaped: false,
            #[cfg(target_os = "linux")]
            cookie: None,
            #[cfg(target_os = "linux")]
            sway: None,
            #[cfg(target_os = "linux")]
            has_new_layout: AtomicBool::new(false),
            #[cfg(target_os = "linux")]
            directories: Vec::new(),
        };
        #[cfg(target_os = "linux")]
        if let Some(path) = &instance.plan.authority_file {
            instance.cookie = Some(write_x11_authority(path)?);
        }
        let mut cmd = instance.desktop_command(&instance.plan.binary);
        cmd.args(&instance.plan.args)
            .stdin(Stdio::null())
            .stdout(if instance.plan.kind == VirtualCompositorKind::Xvfb {
                Stdio::piped()
            } else {
                Stdio::null()
            })
            .stderr(Stdio::piped());
        attach_linux_pdeathsig(&mut cmd);
        let mut child = cmd.spawn()?;
        let last_message = child.stderr.take().map(LastMessage::follow);
        instance.compositor_child = Some(child);
        instance.wait_until_ready().map_err(|error| {
            match last_message.and_then(LastMessage::take) {
                Some(message) => io::Error::new(error.kind(), format!("{error}: {message}")),
                None => error,
            }
        })?;
        #[cfg(target_os = "linux")]
        if instance.dbus_child.is_some() {
            super::accessibility::start_private_service(instance.plan.dbus_address.clone());
        }
        Ok(instance)
    }

    /// Waits for the display of the started compositor, and connects to it.
    fn wait_until_ready(&mut self) -> io::Result<()> {
        let instance = self;
        if let Some((child, stdout)) = instance.compositor_child.as_mut().and_then(|child| {
            let stdout = child.stdout.take()?;
            Some((child, stdout))
        }) {
            let display = wait_for_xvfb_display(stdout)?;
            if child.try_wait()?.is_some() {
                return Err(io::Error::new(
                    io::ErrorKind::BrokenPipe,
                    "Xvfb exited after reporting its display",
                ));
            }
            instance.plan.env.insert("DISPLAY".into(), display.clone());
            instance.plan.x11_display = Some(display);
        }
        #[cfg(target_os = "linux")]
        if instance.plan.kind == VirtualCompositorKind::SwayHeadless {
            let child = instance
                .compositor_child
                .as_mut()
                .ok_or_else(|| io::Error::other("Sway process is missing"))?;
            let runtime_dir = PathBuf::from(&instance.plan.env["XDG_RUNTIME_DIR"]);
            let display = wait_for_sway_display(child, &runtime_dir)?;
            instance.wait_for_sway_output()?;
            instance
                .plan
                .env
                .insert("WAYLAND_DISPLAY".into(), display.clone());
            instance.sway = Some(SwayClient::connect(
                &runtime_dir.join(&display),
                (instance.plan.output_width, instance.plan.output_height),
            )?);
            instance.plan.wayland_display = Some(display);
        }
        Ok(())
    }

    fn desktop_command(&self, binary: impl AsRef<Path>) -> Command {
        self.plan.command(binary)
    }

    /// Prepares the start of a program of an agent.
    ///
    /// # Errors
    /// Returns an error when the D-Bus daemon or Sway does not answer.
    #[cfg(target_os = "linux")]
    pub(super) fn program(&self, binary: impl AsRef<Path>) -> io::Result<Command> {
        let mut command = self.desktop_command(binary);
        let mut display: HashMap<_, _> = ["DISPLAY", "WAYLAND_DISPLAY"]
            .into_iter()
            .filter_map(|name| Some((name, self.plan.env.get(name)?.clone())))
            .collect();
        if self.plan.kind == VirtualCompositorKind::SwayHeadless {
            if let Some(x11_display) = self.plan.xwayland_display()? {
                command.env("DISPLAY", &x11_display);
                display.insert("DISPLAY", x11_display);
            }
        }
        self.tell_display_to_dbus(display)?;
        Ok(command)
    }

    /// Gives the display to each program that the private D-Bus daemon starts. The daemon starts
    /// before the compositor, so it does not know the display.
    #[cfg(target_os = "linux")]
    fn tell_display_to_dbus(&self, display: HashMap<&str, String>) -> io::Result<()> {
        if self.dbus_child.is_none() {
            return Ok(());
        }
        let address = self.plan.dbus_address.clone();
        super::dbus::connect(move || zbus::blocking::connection::Builder::address(&*address))
            .and_then(|bus| {
                bus.call_method(
                    Some("org.freedesktop.DBus"),
                    "/org/freedesktop/DBus",
                    Some("org.freedesktop.DBus"),
                    "UpdateActivationEnvironment",
                    &(display,),
                )
            })
            .map(|_| ())
            .map_err(io::Error::other)
    }

    /// The access to the private Xvfb, or `None` for Sway.
    #[cfg(target_os = "linux")]
    pub(super) fn x11_server(&self) -> Option<PrivateServer> {
        Some(PrivateServer {
            cookie: self.cookie.clone()?,
            authority_file: self.plan.authority_file.clone()?,
        })
    }

    /// Reports whether the compositor ended.
    pub(super) fn has_exited(&mut self) -> bool {
        self.compositor_child
            .as_mut()
            .is_none_or(|child| !matches!(child.try_wait(), Ok(None)))
    }

    /// The process groups of the compositor and of the D-Bus daemon. `setsid` made each child the
    /// leader of the group with its ID.
    #[cfg(all(test, target_os = "linux"))]
    pub(super) fn process_groups(&self) -> Vec<libc::pid_t> {
        [&self.compositor_child, &self.dbus_child]
            .into_iter()
            .flatten()
            .map(|child| child.id() as libc::pid_t)
            .collect()
    }

    /// Sends a signal to the compositor and its children.
    #[cfg(all(test, target_os = "linux"))]
    pub(super) fn signal_compositor(&self, signal: libc::c_int) {
        let compositor = self.process_groups()[0];
        // SAFETY: The call has no memory argument. Nobody collected the child, so its ID is not
        // in use again.
        assert_eq!(unsafe { libc::kill(-compositor, signal) }, 0);
    }

    /// Waits until the output of Sway has its size. Sway can apply its configuration after it
    /// accepts the first client.
    #[cfg(target_os = "linux")]
    fn wait_for_sway_output(&mut self) -> io::Result<()> {
        const LIMIT: Duration = Duration::from_secs(5);
        let started = Instant::now();
        while self.sway_tree().is_none() {
            if self.has_exited() {
                return Err(io::Error::new(
                    io::ErrorKind::BrokenPipe,
                    "Sway exited before its output had the requested size",
                ));
            }
            if started.elapsed() >= LIMIT {
                return Err(io::Error::new(
                    io::ErrorKind::TimedOut,
                    "Sway did not give its output the requested size",
                ));
            }
            std::thread::sleep(Duration::from_millis(5));
        }
        Ok(())
    }

    /// Reads the tree of Sway. `None` means that Sway did not answer, or that its outputs are not
    /// the one of the start. A point of a picture is then another point of the desktop.
    #[cfg(target_os = "linux")]
    fn sway_tree(&self) -> Option<serde_json::Value> {
        let socket = self.plan.sway_socket.as_ref()?;
        let reply = sway_ipc::request(socket, sway_ipc::Request::GetTree, "").ok()?;
        let root = parse_sway_tree(&reply)?;
        let display = super::display_area(&self.virtual_display());
        let has_new_layout = sway_outputs(&root) != [display];
        self.has_new_layout.store(has_new_layout, Relaxed);
        (!has_new_layout).then_some(root)
    }

    /// Reports whether the last tree of Sway had other outputs than the one of the start, such as
    /// after a change of the size or of the scale.
    pub(super) fn has_new_layout(&self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.has_new_layout.load(Relaxed)
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    /// Reads the windows of the private Sway desktop. `None` means that no list fits the present
    /// picture of the desktop.
    #[must_use]
    pub(super) fn windows(&self, display_id: &str) -> Option<Vec<DesktopWindow>> {
        #[cfg(target_os = "linux")]
        {
            Some(sway_windows(&self.sway_tree()?, display_id))
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = display_id;
            None
        }
    }

    /// Captures the output of the private Sway desktop as RGBA.
    pub(super) fn capture_rgba(&mut self, _: &CapturePermit) -> Option<(Vec<u8>, u32, u32)> {
        #[cfg(target_os = "linux")]
        {
            self.sway.as_mut()?.capture().ok()
        }
        #[cfg(not(target_os = "linux"))]
        {
            None
        }
    }

    /// Reports whether the picture of the private Sway desktop changed since the last call. A
    /// failed client reports a change, so that the next capture fails visibly.
    pub(super) fn has_new_damage(&mut self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.sway
                .as_mut()
                .is_none_or(|sway| sway.take_damage().unwrap_or(true))
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    /// Reads the clipboard of the private Sway desktop.
    ///
    /// # Errors
    /// Returns the errors of `ClipboardProgram::read`.
    pub fn read_clipboard(&self) -> io::Result<ClipboardText> {
        ClipboardProgram {
            command: &|| {
                let mut wl_paste = self.desktop_command(find_tool("wl-paste")?);
                wl_paste.arg("--no-newline");
                Ok(wl_paste)
            },
            list_types: &["--list-types"],
            select_type: "--type",
            // Without a type, `wl-paste` also returns the bytes of an image.
            select_text: &["--type", "text"],
        }
        .read()
    }

    /// Writes clipboard text inside the private Sway desktop without logging content.
    #[must_use]
    pub fn write_clipboard(&self, _: &InputPermit, text: &str) -> bool {
        find_tool("wl-copy").is_ok_and(|wl_copy| {
            tool::succeeds(&mut self.desktop_command(wl_copy), Some(text.into()))
        })
    }

    /// Performs a window action. A move and a resize succeed only when the window gets the new
    /// area, because Sway also reports a success when one of its limits prevents it.
    pub(super) fn control_window(&self, _: &InputPermit, id: &str, change: WindowChange) -> bool {
        let Some(container) = sway_container(id) else {
            return false;
        };
        let command = sway_window_command(container, change);
        #[cfg(target_os = "linux")]
        {
            let send = || self.plan.sway_command(&command);
            if matches!(change, WindowChange::Move(..) | WindowChange::Resize(..)) {
                change_area(send, || self.has_area(id, change))
            } else {
                send()
            }
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = command;
            false
        }
    }

    /// Reports whether a window has the area that a change requests.
    #[cfg(target_os = "linux")]
    fn has_area(&self, id: &str, change: WindowChange) -> bool {
        self.windows("")
            .unwrap_or_default()
            .iter()
            .find(|window| window.info.window_id == id)
            .is_some_and(|window| has_requested_area(&window.info, change))
    }

    /// Reports whether a key gives `symbol` only together with Shift.
    pub(super) fn needs_shift(&self, symbol: u32) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.sway
                .as_ref()
                .is_some_and(|sway| sway.needs_shift(symbol))
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = symbol;
            false
        }
    }

    /// Presses or releases the key of `symbol` in the private Sway desktop.
    pub(super) fn inject_key(&mut self, _: &InputPermit, symbol: u32, down: bool) -> bool {
        self.turn_key(symbol, down)
    }

    fn turn_key(&mut self, symbol: u32, down: bool) -> bool {
        #[cfg(target_os = "linux")]
        {
            let Self { sway, plan, .. } = self;
            sway.as_mut()
                .is_some_and(|sway| sway.key(symbol, down, || plan.wait_for_x11_reader()))
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (symbol, down);
            false
        }
    }

    /// Releases a held key. An ended desktop holds no key.
    pub(super) fn release_key(&mut self, symbol: u32) -> bool {
        self.turn_key(symbol, false) || self.has_exited()
    }

    /// Types the first characters of `text`, and returns their length in bytes.
    ///
    /// # Errors
    /// Returns the reason for the user when none of them arrives.
    pub(super) fn type_part(&mut self, _: &InputPermit, text: &str) -> Result<usize, String> {
        #[cfg(target_os = "linux")]
        {
            let Self { sway, plan, .. } = self;
            let sway = sway.as_mut().ok_or("The desktop takes no input")?;
            sway.type_part(text, || plan.wait_for_x11_reader())
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = text;
            Err("only Linux types on a Sway desktop".into())
        }
    }

    /// Scrolls the private Sway desktop at the present position of the pointer.
    pub(super) fn inject_scroll(&mut self, _: &InputPermit, dx: f64, dy: f64) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.sway.as_mut().is_some_and(|sway| sway.scroll(dx, dy))
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (dx, dy);
            false
        }
    }

    /// Moves the pointer of the private Sway desktop, and then presses or releases a button
    /// when `down` is set.
    pub(super) fn inject_mouse(
        &mut self,
        _: &InputPermit,
        point: (f64, f64),
        button: Button,
        down: Option<bool>,
    ) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.sway.as_mut().is_some_and(|sway| {
                sway.move_pointer(point) && down.is_none_or(|down| sway.button(button, down))
            })
        }
        #[cfg(not(target_os = "linux"))]
        {
            let _ = (point, button, down);
            false
        }
    }

    /// Releases a button without a motion, because a motion would drag the held item. An ended
    /// desktop holds no button.
    pub(super) fn release_button(&mut self, button: Button) -> bool {
        #[cfg(target_os = "linux")]
        if self
            .sway
            .as_mut()
            .is_some_and(|sway| sway.button(button, false))
        {
            return true;
        }
        let _ = button;
        self.has_exited()
    }

    /// Ends the process groups of the compositor and of the private D-Bus daemon.
    pub fn reap(&mut self) {
        if self.reaped {
            return;
        }
        #[cfg(target_os = "linux")]
        self.end_programs();
        // The client must close its connection before the compositor ends.
        #[cfg(target_os = "linux")]
        {
            self.sway = None;
        }
        reap_child_group(&mut self.compositor_child);
        reap_child_group(&mut self.dbus_child);
        if let Some(ref cfg) = self.plan.config_path {
            let _ = fs::remove_file(cfg);
        }
        self.reaped = true;
    }

    /// Ends each program of the desktop, and keeps the compositor and the D-Bus daemon.
    #[cfg(target_os = "linux")]
    fn end_programs(&self) {
        let desktop: Vec<_> = [&self.compositor_child, &self.dbus_child]
            .into_iter()
            .flatten()
            .map(|child| child.id() as libc::pid_t)
            .collect();
        let directory = Path::new(&self.plan.env["XDG_RUNTIME_DIR"]);
        runtime_dir::end_programs(directory, |process| {
            // SAFETY: The call has no memory argument. It returns -1 for an ended process.
            desktop.contains(&unsafe { libc::getsid(process) })
        });
    }

    #[must_use]
    pub fn virtual_display(&self) -> ComputerDisplay {
        ComputerDisplay {
            display_id: self
                .plan
                .x11_display
                .clone()
                .unwrap_or_else(|| "HEADLESS-1".into()),
            name: format!("Isolated Virtual Display ({})", self.plan.kind.as_str()),
            origin_x: 0,
            origin_y: 0,
            logical_width: f64::from(self.plan.output_width),
            logical_height: f64::from(self.plan.output_height),
            physical_width: self.plan.output_width as i32,
            physical_height: self.plan.output_height as i32,
            scale_factor: 1.0,
            primary: true,
            ..Default::default()
        }
    }
}

impl Drop for IsolatedDesktopInstance {
    fn drop(&mut self) {
        self.reap();
    }
}

/// The line of Sway for an output without a configuration of its own. Sway writes it at each
/// start, also at one that succeeds.
const HARMLESS_MESSAGE: &str = "Could not find config for output";

/// The last line that a compositor wrote, except `HARMLESS_MESSAGE`. It tells why the start
/// failed.
struct LastMessage {
    line: Arc<Mutex<String>>,
    reader: JoinHandle<()>,
}

impl LastMessage {
    /// Reads `output` until its end in a thread, because the compositor writes to it for its
    /// complete life.
    fn follow(output: ChildStderr) -> Self {
        const MAX_LENGTH: usize = 300;
        let line = Arc::<Mutex<String>>::default();
        let last = line.clone();
        let reader = std::thread::spawn(move || {
            for text in io::BufReader::new(output)
                .split(b'\n')
                .map_while(Result::ok)
            {
                let mut text = String::from_utf8_lossy(&text).trim().to_owned();
                text.truncate(text.floor_char_boundary(MAX_LENGTH));
                if !text.is_empty() && !text.contains(HARMLESS_MESSAGE) {
                    *last.lock().unwrap_or_else(PoisonError::into_inner) = text;
                }
            }
        });
        Self { line, reader }
    }

    /// Returns the last line of a compositor that ended.
    fn take(self) -> Option<String> {
        // A child of the compositor can keep the output open.
        let deadline = Instant::now() + Duration::from_millis(200);
        while !self.reader.is_finished() && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(5));
        }
        let line = self.line.lock().unwrap_or_else(PoisonError::into_inner);
        (!line.is_empty()).then(|| line.clone())
    }
}

#[cfg(target_os = "linux")]
fn sway_command_succeeded(output: &[u8]) -> bool {
    let Ok(replies) = serde_json::from_slice::<Vec<serde_json::Value>>(output) else {
        return false;
    };
    !replies.is_empty()
        && replies
            .iter()
            .all(|reply| reply.get("success").and_then(serde_json::Value::as_bool) == Some(true))
}

#[cfg(target_os = "linux")]
fn wait_for_sway_display(child: &mut Child, directory: &Path) -> io::Result<String> {
    use std::os::unix::fs::FileTypeExt;
    use std::time::{Duration, Instant};

    // Sway chooses the socket name in its private runtime directory.
    let started = Instant::now();
    loop {
        if child.try_wait()?.is_some() {
            return Err(io::Error::new(
                io::ErrorKind::BrokenPipe,
                "Sway exited before reporting a display",
            ));
        }
        for entry in fs::read_dir(directory)? {
            let entry = entry?;
            if !entry.file_type()?.is_socket() {
                continue;
            }
            let display = entry.file_name().to_string_lossy().into_owned();
            if display.strip_prefix("wayland-").is_some_and(|number| {
                !number.is_empty() && number.bytes().all(|byte| byte.is_ascii_digit())
            }) {
                return Ok(display);
            }
        }
        if started.elapsed() >= Duration::from_secs(5) {
            return Err(io::Error::new(
                io::ErrorKind::TimedOut,
                "Sway did not report a display",
            ));
        }
        std::thread::sleep(Duration::from_millis(20));
    }
}

fn parse_xvfb_display(report: &[u8]) -> io::Result<String> {
    let invalid = || {
        io::Error::new(
            io::ErrorKind::InvalidData,
            "Xvfb reported an invalid display number",
        )
    };
    let number = report.strip_suffix(b"\n").ok_or_else(invalid)?;
    if number.is_empty() || !number.iter().all(u8::is_ascii_digit) {
        return Err(invalid());
    }
    let number = std::str::from_utf8(number).map_err(|_| invalid())?;
    let number: u16 = number.parse().map_err(|_| invalid())?;
    Ok(format!(":{number}"))
}

#[cfg(unix)]
fn wait_for_xvfb_display(mut stdout: std::process::ChildStdout) -> io::Result<String> {
    use std::io::Read;
    use std::os::fd::AsRawFd;

    let deadline = Instant::now() + Duration::from_secs(5);
    let mut report = Vec::new();
    // Xvfb writes the number and the newline separately.
    while !report.ends_with(b"\n") && report.len() < 32 {
        let remaining = deadline.saturating_duration_since(Instant::now());
        let mut pipe = libc::pollfd {
            fd: stdout.as_raw_fd(),
            events: libc::POLLIN,
            revents: 0,
        };
        // SAFETY: `stdout` keeps the descriptor open, and `pipe` is one writable structure.
        match unsafe { libc::poll(&raw mut pipe, 1, remaining.as_millis() as libc::c_int) } {
            -1 => return Err(io::Error::last_os_error()),
            0 => {
                return Err(io::Error::new(
                    io::ErrorKind::TimedOut,
                    "Xvfb did not report a display",
                ))
            }
            _ => {}
        }
        let mut byte = [0];
        if stdout.read(&mut byte)? == 0 {
            break;
        }
        report.push(byte[0]);
    }
    parse_xvfb_display(&report)
}

#[cfg(not(unix))]
fn wait_for_xvfb_display(_stdout: std::process::ChildStdout) -> io::Result<String> {
    Err(io::Error::new(
        io::ErrorKind::Unsupported,
        "Xvfb readiness requires a Unix pipe",
    ))
}

/// Ends a child and each process of its group, and collects the child.
///
/// The child gets `SIGTERM` first, and the others after its end. Sway ends Xwayland itself. When
/// both get the signal at once, Sway can crash, and it then leaves the socket and the lock file of
/// the X server behind.
fn reap_child_group(slot: &mut Option<Child>) {
    const LIMIT: Duration = Duration::from_millis(250);
    let Some(mut child) = slot.take() else {
        return;
    };
    #[cfg(unix)]
    let group = child.id() as libc::pid_t;
    // SAFETY: The child is not collected yet, so its ID is not in use again.
    #[cfg(unix)]
    unsafe {
        let _ = libc::kill(group, libc::SIGTERM);
    }
    let deadline = Instant::now() + LIMIT;
    while Instant::now() < deadline {
        if matches!(child.try_wait(), Ok(Some(_))) {
            // SAFETY: `setsid` made the ID of the child the ID of a group that has only the child
            // and its descendants. The ID is not in use again as long as the group has a process.
            // Without one, the call changes nothing and returns `ESRCH`.
            #[cfg(unix)]
            let is_empty = unsafe { libc::kill(-group, libc::SIGTERM) } == -1
                && io::Error::last_os_error().raw_os_error() == Some(libc::ESRCH);
            #[cfg(not(unix))]
            let is_empty = true;
            if is_empty {
                return;
            }
        }
        std::thread::sleep(Duration::from_millis(10));
    }
    // SAFETY: A process of the group still exists, or the child is not collected yet, so the ID
    // still belongs to this group.
    #[cfg(unix)]
    unsafe {
        let _ = libc::kill(-group, libc::SIGKILL);
    }
    let _ = child.kill();
    let _ = child.wait();
}

#[cfg(target_os = "linux")]
fn attach_linux_pdeathsig(cmd: &mut Command) {
    use std::os::unix::process::CommandExt;
    // SAFETY: After `fork`, the closure runs only system calls, which are safe in a copy of a
    // process with several threads. It allocates nothing on the success path.
    unsafe {
        cmd.pre_exec(|| {
            if libc::setsid() == -1 {
                return Err(io::Error::last_os_error());
            }
            if libc::prctl(libc::PR_SET_PDEATHSIG, libc::SIGTERM) == -1 {
                return Err(io::Error::last_os_error());
            }
            Ok(())
        });
    }
}

#[cfg(not(target_os = "linux"))]
fn attach_linux_pdeathsig(_cmd: &mut Command) {}

#[cfg(test)]
mod tests {
    use super::*;

    fn parse(tree: &str) -> Option<Vec<DesktopWindow>> {
        let root = parse_sway_tree(tree.as_bytes())?;
        Some(sway_windows(&root, "HEADLESS-1"))
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn native_regression_reaps_descendant_when_group_leader_exits_on_term() {
        use std::io::BufReader;

        let mut command = Command::new("sh");
        command
            .args([
                "-c",
                r#"sh -c 'trap "" TERM; printf "%s\n" "$$"; exec sleep 30' & wait"#,
            ])
            .stdout(Stdio::piped());
        attach_linux_pdeathsig(&mut command);
        let mut child = command.spawn().unwrap();
        let stdout = child.stdout.take().unwrap();
        let mut descendant = String::new();
        BufReader::new(stdout).read_line(&mut descendant).unwrap();
        let descendant = descendant.trim().parse::<libc::pid_t>().unwrap();
        let mut child = Some(child);
        reap_child_group(&mut child);

        let stat = format!("/proc/{descendant}/stat");
        let live = || {
            fs::read_to_string(&stat).is_ok_and(|stat| {
                stat.rsplit_once(") ")
                    .is_some_and(|(_, fields)| !fields.starts_with('Z') && !fields.starts_with('X'))
            })
        };
        let deadline = Instant::now() + Duration::from_secs(1);
        while live() && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(10));
        }
        if live() {
            // SAFETY: The process still runs, so the ID belongs to it.
            unsafe { libc::kill(descendant, libc::SIGKILL) };
            panic!("isolated descendant survived process-group teardown");
        }
        assert!(child.is_none());
    }

    #[test]
    fn xvfb_plan_requests_a_server_allocated_display() {
        let plan = build_isolated_plan(
            "tab-a",
            Path::new("/isolated"),
            VirtualCompositorKind::Xvfb,
            PathBuf::from("/usr/bin/Xvfb"),
            1280,
            800,
        );
        assert_eq!(&plan.args[..2], &["-displayfd", "1"]);
        assert!(plan.x11_display.is_none());
        assert!(!plan.env.contains_key("DISPLAY"));
        let authority = plan.authority_file.unwrap().display().to_string();
        assert!(plan.args.ends_with(&["-auth".into(), authority.clone()]));
        assert_eq!(plan.env["XAUTHORITY"], authority);
    }

    /// Xvfb reads this format, and a wrong byte would make it accept every client.
    #[cfg(target_os = "linux")]
    #[test]
    fn the_key_of_a_private_server_is_readable_only_for_the_user() {
        use std::os::unix::fs::PermissionsExt;

        let directory = tempfile::tempdir().unwrap();
        let path = directory.path().join("xauthority");
        let X11Cookie(key) = write_x11_authority(&path).unwrap();
        assert_eq!(
            fs::metadata(&path).unwrap().permissions().mode() & 0o777,
            0o600
        );
        let entry = fs::read(&path).unwrap();
        let expected = [
            &[0xff, 0xff, 0, 0, 0, 0, 0, 18][..],
            b"MIT-MAGIC-COOKIE-1",
            &[0, 16],
            &key,
        ]
        .concat();
        assert_eq!(entry, expected);
        assert!(write_x11_authority(&path).is_err(), "the file is new");
    }

    #[test]
    fn xvfb_readiness_requires_one_complete_display_number() {
        assert_eq!(parse_xvfb_display(b"0\n").unwrap(), ":0");
        assert_eq!(parse_xvfb_display(b"153\n").unwrap(), ":153");
        for invalid in [b"".as_slice(), b"12", b":3\n", b"1\n2\n", b"65536\n"] {
            assert!(parse_xvfb_display(invalid).is_err());
        }
    }

    #[cfg(unix)]
    #[test]
    fn a_display_number_can_arrive_in_two_parts() {
        let report = |script: &str| {
            let mut child = Command::new("/bin/sh")
                .args(["-c", script])
                .stdout(Stdio::piped())
                .spawn()
                .unwrap();
            let result = wait_for_xvfb_display(child.stdout.take().unwrap());
            child.wait().unwrap();
            result
        };
        assert_eq!(report("printf 7; sleep 0.2; echo").unwrap(), ":7");
        assert!(report("printf 7").is_err());
        assert!(report("true").is_err());
    }

    #[test]
    fn a_compositor_that_does_not_start_gives_its_place_to_the_next_one() {
        use VirtualCompositorKind::{SwayHeadless, Xvfb};
        let path = |program: &str| Some(PathBuf::from(format!("/usr/bin/{program}")));
        let both = installed_compositors(path);
        assert_eq!(
            both,
            [
                (SwayHeadless, path("sway").unwrap()),
                (Xvfb, path("Xvfb").unwrap())
            ]
        );
        assert_eq!(
            installed_compositors(|program| (program == "Xvfb").then(|| path(program))?),
            [(Xvfb, path("Xvfb").unwrap())]
        );
        assert_eq!(installed_compositors(|_| None), []);

        let start = |works: VirtualCompositorKind| {
            start_first(both.clone(), |kind, _| {
                (kind == works)
                    .then_some(kind)
                    .ok_or_else(|| "it ended".into())
            })
        };
        assert_eq!(start(SwayHeadless), (Some(SwayHeadless), Vec::new()));
        let failure = |kind| CompositorFailure {
            kind,
            reason: "it ended".into(),
        };
        assert_eq!(start(Xvfb), (Some(Xvfb), vec![failure(SwayHeadless)]));
        let (none, failures) = start_first(both.clone(), |_, _| Err::<(), _>("it ended".into()));
        assert_eq!((none, failures.len()), (None, 2));
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn a_failed_start_gives_the_last_message_of_the_compositor() {
        use std::os::unix::fs::PermissionsExt;

        let directory = tempfile::tempdir().unwrap();
        let sway = directory.path().join("sway");
        fs::write(
            &sway,
            "#!/bin/sh\n\
             echo 'first' >&2\n\
             echo 'unsupported driver' >&2\n\
             echo '[main.c:278] Could not find config for output HEADLESS-1' >&2\n\
             exit 1\n",
        )
        .unwrap();
        fs::set_permissions(&sway, fs::Permissions::from_mode(0o700)).unwrap();
        // A process that another test starts can hold the new file open for a moment.
        let deadline = Instant::now() + Duration::from_secs(5);
        let error = loop {
            let error = IsolatedDesktopInstance::spawn_private(
                "failing",
                directory.path(),
                VirtualCompositorKind::SwayHeadless,
                sway.clone(),
                640,
                480,
            )
            .err()
            .unwrap();
            if error.kind() != io::ErrorKind::ExecutableFileBusy || Instant::now() > deadline {
                break error;
            }
        };
        assert!(error.to_string().contains("unsupported driver"), "{error}");
        assert_eq!(fs::read_dir(directory.path()).unwrap().count(), 1);
    }

    #[test]
    fn sway_plan_sets_wlr_backends_headless_and_private_dbus() {
        let plan = build_isolated_plan(
            "tab-123",
            Path::new("/run/user/1000/leapmux"),
            VirtualCompositorKind::SwayHeadless,
            PathBuf::from("/usr/bin/sway"),
            1920,
            1080,
        );
        assert_eq!(
            plan.env.get("WLR_BACKENDS").map(String::as_str),
            Some("headless")
        );
        let dbus_prefix = format!(
            "unix:path={}",
            Path::new("/run/user/1000/leapmux")
                .join("dbus-tab_123")
                .display()
        );
        assert!(plan.dbus_address.starts_with(&dbus_prefix));
        assert!(plan.wayland_display.is_none());
        assert_eq!(plan.env["QT_LINUX_ACCESSIBILITY_ALWAYS_ON"], "1");
        assert_eq!(plan.env["GNOME_ACCESSIBILITY"], "1");
        // The container of the tests has no GPU, so only this shows that Sway never uses one.
        assert_eq!(plan.env["WLR_RENDERER"], "pixman");
        // A debug option of Sway, such as `-Dnoatomic`, can show a window before the application
        // has the size of the window. The pointer then reaches another point of the window.
        assert_eq!(
            plan.args,
            ["-c", plan.config_path.unwrap().to_str().unwrap()]
        );
        let cfg = render_sway_headless_config(1920, 1080);
        assert!(cfg.contains("xwayland enable"));
        assert!(cfg
            .lines()
            .any(|line| line == "default_floating_border none"));
        assert!(cfg.contains("HEADLESS-1 mode 1920x1080@60Hz"));
    }

    #[test]
    fn parses_sway_get_tree_windows_recursively() {
        let sample = r#"{
            "type": "root",
            "nodes": [{
                "type": "output",
                "nodes": [{
                    "type": "workspace",
                    "nodes": [{
                        "id": 99,
                        "type": "con",
                        "pid": 4321,
                        "app_id": "org.gnome.TextEditor",
                        "name": "notes.md",
                        "focused": true,
                        "rect": {"x": 10, "y": 20, "width": 800, "height": 600}
                    }]
                }]
            }]
        }"#;
        let wins = parse(sample).unwrap();
        assert_eq!(wins.len(), 1);
        assert_eq!(wins[0].info.window_id, "sway-99");
        assert_eq!(wins[0].info.pid, 4321);
        assert_eq!(wins[0].info.app_id, "org.gnome.TextEditor");
        assert!(wins[0].info.focused && wins[0].visible);
        assert_eq!(wins[0].content, wins[0].info.bounds);
    }

    #[test]
    fn sway_inventory_distinguishes_missing_tree_or_geometry_from_empty_desktop() {
        assert!(parse("{}").is_none());
        assert!(parse("{").is_none());
        let empty = parse(r#"{"type":"root","nodes":[]}"#).unwrap();
        assert_eq!(empty, [] as [DesktopWindow; 0]);

        let tree = r#"{"type":"root","nodes":[{
            "id":9,"type":"con","window":99,"window_properties":{"class":"test-app"},
            "rect":{"y":2,"width":5,"height":8}
        }]}"#;
        let windows = parse(tree).unwrap();
        assert_eq!(windows.len(), 1);
        assert_eq!(windows[0].info.app_id, "test-app");
        assert!(windows[0].info.bounds.is_none());
    }

    #[test]
    fn a_window_without_an_identity_is_unknown() {
        let app_id = |fields: &str| {
            let tree = format!(
                r#"{{"type":"root","nodes":[{{"id":1,"type":"con","window":9,{fields}}}]}}"#
            );
            parse(&tree).unwrap().remove(0).info.app_id
        };
        // No process has the ID 0.
        for unknown in [
            r#""pid":0"#,
            r#""pid":0,"app_id":"","window_properties":{"class":""}"#,
        ] {
            assert_eq!(app_id(unknown), "unknown");
        }
        let instance = r#""pid":0,"window_properties":{"instance":"notes"}"#;
        assert_eq!(app_id(instance), "notes");
    }

    /// Many small programs give Wayland no application ID.
    #[cfg(target_os = "linux")]
    #[test]
    fn the_program_of_a_window_identifies_it_without_an_application_id() {
        let mut program = Command::new("/bin/sleep").arg("30").spawn().unwrap();
        let tree = format!(
            r#"{{"type":"root","nodes":[{{"id":1,"type":"con","pid":{}}}]}}"#,
            program.id()
        );
        let described = || parse(&tree).unwrap().remove(0).info;
        // The process has the name of this test until the program starts.
        let deadline = Instant::now() + Duration::from_secs(5);
        while described().app_id != "sleep" && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(5));
        }
        let window = described();
        program.kill().unwrap();
        program.wait().unwrap();
        assert_eq!(window.app_id, "sleep");
    }

    #[test]
    fn the_outputs_of_a_tree_leave_out_the_scratchpad() {
        let output = |name: &str, x: i32, width: i32| {
            format!(
                r#"{{"type":"output","name":"{name}","nodes":[],
                "rect":{{"x":{x},"y":0,"width":{width},"height":600}}}}"#
            )
        };
        let outputs = |outputs: &[String]| -> Vec<(f64, f64)> {
            let tree = format!(r#"{{"type":"root","nodes":[{}]}}"#, outputs.join(","));
            sway_outputs(&parse_sway_tree(tree.as_bytes()).unwrap())
                .iter()
                .map(|area| (area.x, area.width))
                .collect()
        };
        let scratchpad = output("__i3", 0, 0);
        let first = output("HEADLESS-1", 0, 800);
        assert_eq!(
            outputs(&[scratchpad.clone(), first.clone()]),
            [(0.0, 800.0)]
        );
        assert_eq!(
            outputs(&[scratchpad, first, output("HEADLESS-2", 800, 1280)]),
            [(0.0, 800.0), (800.0, 1280.0)]
        );
    }

    #[test]
    fn the_area_of_a_window_includes_its_title_bar() {
        let window = |layout: &str| {
            format!(
                r#"{{"type":"root","nodes":[{{"type":"con","layout":"{layout}","nodes":[
                    {{"id":1,"type":"con","pid":1,"app_id":"a",
                      "rect":{{"x":100,"y":340,"width":304,"height":122}},
                      "window_rect":{{"x":2,"y":0,"width":300,"height":120}},
                      "deco_rect":{{"x":0,"y":315,"width":304,"height":25}}}},
                    {{"id":2,"type":"con","pid":2,"app_id":"b"}}]}}]}}"#
            )
        };
        let area = |x, y, width, height| {
            Some(ComputerRect {
                x,
                y,
                width,
                height,
            })
        };
        let windows = parse(&window("splith")).unwrap();
        let titled = windows.iter().find(|window| window.info.pid == 1).unwrap();
        assert_eq!(titled.info.bounds, area(100.0, 315.0, 304.0, 147.0));
        // The accessibility positions start below the title bar and beside the border.
        assert_eq!(titled.content, area(102.0, 340.0, 300.0, 120.0));
        // A stack shows the title of each of its windows above the visible one.
        let windows = parse(&window("stacked")).unwrap();
        let titled = windows.iter().find(|window| window.info.pid == 1).unwrap();
        assert_eq!(titled.info.bounds, area(100.0, 290.0, 304.0, 172.0));
    }

    #[test]
    fn a_window_action_floats_the_window_before_it_changes_the_area() {
        let command = |change| sway_window_command(7, change);
        assert_eq!(
            command(WindowChange::Move(40.4, 59.6)),
            "[con_id=7] floating enable, move absolute position 40 px 60 px"
        );
        assert_eq!(
            command(WindowChange::Resize(40.4, 59.6)),
            "[con_id=7] floating enable, resize set width 40 px height 60 px"
        );
        assert_eq!(command(WindowChange::Focus), "[con_id=7] focus");
        assert_eq!(command(WindowChange::Close), "[con_id=7] kill");
        assert_eq!(sway_container("sway-7"), Some(7));
        for invalid in ["sway-0", "0x7", "sway-7; exit", ""] {
            assert_eq!(sway_container(invalid), None);
        }
    }

    #[test]
    fn a_late_answer_of_an_application_does_not_replace_the_new_area() {
        use std::cell::Cell;

        // Each command gives the window its area. The application replaces it after the first
        // `replaced` commands, one read later.
        let change = |replaced: usize, is_possible: bool| {
            let (commands, reads) = (Cell::new(0), Cell::new(0));
            let changed = change_area(
                || {
                    commands.set(commands.get() + 1);
                    reads.set(0);
                    true
                },
                || {
                    reads.set(reads.get() + 1);
                    is_possible && (commands.get() > replaced || reads.get() == 1)
                },
            );
            (changed, commands.get())
        };
        assert_eq!(change(0, true), (true, 1));
        assert_eq!(change(1, true), (true, 2));
        // This application keeps its own size.
        assert_eq!(change(usize::MAX, true), (true, 3));
        assert_eq!(change(0, false), (false, 1));
        assert!(!change_area(|| false, || true));
    }

    #[test]
    fn a_program_has_its_own_settings_and_no_variable_of_the_user_desktop() {
        let kind = VirtualCompositorKind::Xvfb;
        let mut plan = build_isolated_plan("tab", Path::new("/run/x"), kind, "Xvfb".into(), 0, 0);
        plan.use_own_settings(Path::new("/cache/x"));
        let command = plan.command("program");
        let value = |name: &str| {
            let mut variables = command.get_envs();
            let (_, value) = variables.find(|(known, _)| *known == name)?;
            value?.to_str()
        };
        let root = Path::new("/cache/x");
        for (name, sub) in [
            ("XDG_CONFIG_HOME", "config"),
            ("XDG_CACHE_HOME", "cache"),
            ("XDG_STATE_HOME", "state"),
            ("XRE_PROFILE_PATH", "firefox"),
        ] {
            let expected = root.join(sub);
            assert_eq!(value(name), expected.to_str(), "{name}");
        }
        let removed: Vec<_> = command
            .get_envs()
            .filter(|(_, value)| value.is_none())
            .filter_map(|(name, _)| name.to_str())
            .collect();
        for name in ["SESSION_MANAGER", "QT_QPA_PLATFORM", "XDG_CURRENT_DESKTOP"] {
            assert!(removed.contains(&name), "{name}");
        }
        // The applications of the user stay.
        assert!(!removed.contains(&"XDG_DATA_HOME") && value("XDG_DATA_HOME").is_none());
    }

    #[test]
    fn only_an_x11_window_with_the_focus_has_a_number() {
        let tree = |window: &str| {
            let tree = format!(
                r#"{{"type":"root","nodes":[{{"focused":false,"window":7}},
                {{"nodes":[],"floating_nodes":[{{"focused":true,"window":{window}}}]}}]}}"#
            );
            focused_x11_window(&parse_sway_tree(tree.as_bytes()).unwrap())
        };
        assert_eq!(tree("4194311"), Some(4_194_311));
        assert_eq!(tree("null"), None, "a Wayland window has the focus");
        assert_eq!(focused_x11_window(&serde_json::json!({})), None);
    }

    #[test]
    fn a_sway_window_behind_a_tab_is_hidden_and_a_floating_one_is_on_top() {
        let window = |id: u32, app: &str, visible: bool| {
            format!(
                r#"{{"id":{id},"type":"con","pid":{id},"app_id":"{app}","name":"","visible":{visible},
                "rect":{{"x":0,"y":0,"width":800,"height":600}}}}"#
            )
        };
        let tree = format!(
            r#"{{"type":"root","nodes":[{{"type":"workspace",
                "nodes":[{},{}],"floating_nodes":[{},{}]}}]}}"#,
            window(1, "mail", false),
            window(2, "editor", true),
            window(3, "dialog", true),
            window(4, "calculator", true),
        );
        let windows = parse(&tree).unwrap();
        let order: Vec<_> = windows
            .iter()
            .map(|window| (window.info.pid, window.visible))
            .collect();
        assert_eq!(order, [(4, true), (3, true), (2, true), (1, false)]);
    }

    #[test]
    fn a_desktop_whose_compositor_ended_reports_it() {
        let plan = build_isolated_plan(
            "ended",
            Path::new("/isolated"),
            VirtualCompositorKind::Xvfb,
            PathBuf::from("/usr/bin/Xvfb"),
            640,
            480,
        );
        let mut instance = IsolatedDesktopInstance {
            plan,
            compositor_child: None,
            dbus_child: None,
            reaped: false,
            #[cfg(target_os = "linux")]
            cookie: None,
            #[cfg(target_os = "linux")]
            sway: None,
            #[cfg(target_os = "linux")]
            has_new_layout: AtomicBool::new(false),
            #[cfg(target_os = "linux")]
            directories: Vec::new(),
        };
        assert!(instance.has_exited());
        #[cfg(unix)]
        {
            instance.compositor_child = Some(Command::new("/bin/sleep").arg("30").spawn().unwrap());
            assert!(!instance.has_exited());
            let child = instance.compositor_child.as_mut().unwrap();
            child.kill().unwrap();
            child.wait().unwrap();
            assert!(instance.has_exited());
        }
    }
}
