//! The external programs that single functions of a desktop need.

use super::isolated::VirtualCompositorKind;

/// A desktop that the backend can control.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Desktop {
    PhysicalX11,
    Virtual(VirtualCompositorKind),
}

impl Desktop {
    const fn is_x11(self) -> bool {
        !self.is_sway()
    }

    const fn is_sway(self) -> bool {
        matches!(self, Self::Virtual(VirtualCompositorKind::SwayHeadless))
    }

    const fn is_virtual(self) -> bool {
        matches!(self, Self::Virtual(_))
    }

    const fn is_physical(self) -> bool {
        !self.is_virtual()
    }
}

struct Program {
    name: &'static str,
    /// Completes the sentence "install ... to".
    purpose: &'static str,
    is_needed: fn(Desktop) -> bool,
}

const PROGRAMS: [Program; 8] = [
    Program {
        name: "gtk-launch",
        purpose: "open an installed application",
        is_needed: |_| true,
    },
    Program {
        name: "wmctrl",
        purpose: "move, resize, focus and close windows on an X11 desktop",
        is_needed: Desktop::is_x11,
    },
    Program {
        name: "xclip",
        purpose: "use the clipboard of an X11 desktop",
        is_needed: Desktop::is_x11,
    },
    Program {
        name: "parec",
        purpose: "hear the sound of the physical desktop",
        is_needed: Desktop::is_physical,
    },
    Program {
        name: "wl-paste",
        purpose: "read the clipboard of a virtual desktop with Sway",
        is_needed: Desktop::is_sway,
    },
    Program {
        name: "wl-copy",
        purpose: "write the clipboard of a virtual desktop with Sway",
        is_needed: Desktop::is_sway,
    },
    Program {
        name: "Xwayland",
        purpose: "run X11 applications on a virtual desktop with Sway",
        is_needed: Desktop::is_sway,
    },
    Program {
        name: "dbus-daemon",
        purpose: "read the elements of the applications on a virtual desktop",
        is_needed: Desktop::is_virtual,
    },
];

/// Returns an instruction for each program that is not installed and that one of `desktops`
/// needs. A desktop also works without them, except for the function in the instruction.
#[must_use]
pub fn missing_programs(desktops: &[Desktop], is_installed: impl Fn(&str) -> bool) -> Vec<String> {
    PROGRAMS
        .iter()
        .filter(|program| desktops.iter().any(|desktop| (program.is_needed)(*desktop)))
        .filter(|program| !is_installed(program.name))
        .map(|program| format!("install {} to {}", program.name, program.purpose))
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn each_desktop_reports_only_the_programs_that_it_needs() {
        let sway = Desktop::Virtual(VirtualCompositorKind::SwayHeadless);
        let xvfb = Desktop::Virtual(VirtualCompositorKind::Xvfb);
        let missing = |desktops: &[Desktop], installed: &[&str]| {
            missing_programs(desktops, |program| installed.contains(&program))
                .iter()
                .map(|text| text.split(' ').nth(1).unwrap().to_owned())
                .collect::<Vec<_>>()
        };
        assert_eq!(
            missing(&[sway], &["wl-paste", "wl-copy", "dbus-daemon"]),
            ["gtk-launch", "Xwayland"]
        );
        assert_eq!(
            missing(&[Desktop::PhysicalX11, xvfb], &["gtk-launch", "xclip"]),
            ["wmctrl", "parec", "dbus-daemon"]
        );
        assert_eq!(missing(&[], &[]), [] as [&str; 0]);
        assert_eq!(
            missing_programs(&[xvfb], |program| program != "xclip"),
            ["install xclip to use the clipboard of an X11 desktop"]
        );
    }
}
