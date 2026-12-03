//! macOS: observe screen lock (`com.apple.screenIsLocked`) and system sleep
//! (`NSWorkspaceWillSleepNotification`) via AppKit/Foundation notification
//! centers using `objc2` directly (no extra crates).

use std::ffi::CStr;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::ptr::{self, NonNull};
use std::sync::{Arc, OnceLock};

use objc2::rc::Retained;
use objc2::runtime::{AnyClass, AnyObject, ClassBuilder, NSObject, Sel};
use objc2::{msg_send, sel, ClassType};

use crate::DesktopShell;

const SCREEN_LOCK_NOTIFICATION: &CStr = c"com.apple.screenIsLocked";
const WILL_SLEEP_NOTIFICATION: &CStr = c"NSWorkspaceWillSleepNotification";

struct ObserverHook {
    on_event: Box<dyn Fn(&'static str) + Send + Sync>,
}

/// Retained observer instance kept alive for the lifetime of the process so
/// AppKit/Foundation notification centers always hold a valid target.
struct LiveObserver(*mut AnyObject);

// SAFETY: The observer is created once during install and never mutated or
// released; keeping its pointer in a process-global `OnceLock` only pins its
// lifetime.
unsafe impl Send for LiveObserver {}
// SAFETY: same.
unsafe impl Sync for LiveObserver {}

static HOOK: OnceLock<ObserverHook> = OnceLock::new();
static OBSERVER: OnceLock<LiveObserver> = OnceLock::new();

pub(crate) fn install(shell: Arc<DesktopShell>) {
    if HOOK
        .set(ObserverHook {
            on_event: Box::new(move |reason| {
                super::spawn_notify_os_session_locked(shell.clone(), reason);
            }),
        })
        .is_err()
    {
        return;
    }

    let Some(class) = register_observer_class(c"LeapMuxSessionLockObserver") else {
        crate::shell_log!("failed to register macOS session-lock observer class");
        return;
    };

    // SAFETY: `class` is a registered NSObject subclass; `new` returns an owned
    // (+1 retained) instance that stays alive for the lifetime of the process.
    let observer: *mut AnyObject = unsafe { msg_send![class, new] };
    if observer.is_null() {
        crate::shell_log!("failed to allocate macOS session-lock observer");
        return;
    }
    let _ = OBSERVER.set(LiveObserver(observer));
    let Some(live_observer) = OBSERVER.get() else {
        return;
    };
    let observer = live_observer.0;

    // SAFETY: Notification-center registration happens on setup with a live
    // process-global observer and valid Objective-C selectors/NSStrings.
    unsafe {
        if let Some(dist_center_cls) = AnyClass::get(c"NSDistributedNotificationCenter") {
            let center: *mut AnyObject = msg_send![dist_center_cls, defaultCenter];
            if !center.is_null() {
                if let Some(name) = ns_string(SCREEN_LOCK_NOTIFICATION) {
                    let _: () = msg_send![
                        center,
                        addObserver: observer,
                        selector: sel!(onScreenLocked:),
                        name: &*name,
                        object: ptr::null::<AnyObject>(),
                    ];
                }
            }
        }

        if let Some(workspace_cls) = AnyClass::get(c"NSWorkspace") {
            let workspace: *mut AnyObject = msg_send![workspace_cls, sharedWorkspace];
            if !workspace.is_null() {
                let center: *mut AnyObject = msg_send![workspace, notificationCenter];
                if !center.is_null() {
                    if let Some(name) = ns_string(WILL_SLEEP_NOTIFICATION) {
                        let _: () = msg_send![
                            center,
                            addObserver: observer,
                            selector: sel!(onWillSleep:),
                            name: &*name,
                            object: ptr::null::<AnyObject>(),
                        ];
                    }
                }
            }
        }
    }
}

fn register_observer_class(name: &CStr) -> Option<&'static AnyClass> {
    if let Some(existing) = AnyClass::get(name) {
        return Some(existing);
    }
    let mut builder = ClassBuilder::new(name, NSObject::class())?;
    // SAFETY: Selector signatures match `- (void)method:(NSNotification *)note`.
    unsafe {
        builder.add_method(
            sel!(onScreenLocked:),
            on_screen_locked as extern "C-unwind" fn(_, _, _),
        );
        builder.add_method(
            sel!(onWillSleep:),
            on_will_sleep as extern "C-unwind" fn(_, _, _),
        );
    }
    Some(builder.register())
}

fn ns_string(value: &CStr) -> Option<Retained<AnyObject>> {
    let cls = AnyClass::get(c"NSString")?;
    // SAFETY: `alloc` + `initWithUTF8String:` returns a +1 retained `NSString`
    // (or nil) without requiring an active autorelease pool.
    unsafe {
        let alloc: *mut AnyObject = msg_send![cls, alloc];
        if alloc.is_null() {
            return None;
        }
        let init: *mut AnyObject = msg_send![alloc, initWithUTF8String: value.as_ptr()];
        NonNull::new(init).and_then(|ptr| Retained::from_raw(ptr.as_ptr()))
    }
}

extern "C-unwind" fn on_screen_locked(_this: &AnyObject, _cmd: Sel, _note: *mut AnyObject) {
    let _ = catch_unwind(AssertUnwindSafe(|| {
        if let Some(hook) = HOOK.get() {
            (hook.on_event)("screen_lock");
        }
    }));
}

extern "C-unwind" fn on_will_sleep(_this: &AnyObject, _cmd: Sel, _note: *mut AnyObject) {
    let _ = catch_unwind(AssertUnwindSafe(|| {
        if let Some(hook) = HOOK.get() {
            (hook.on_event)("sleep");
        }
    }));
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn observer_class_registers_selectors_and_constructs_ns_strings() {
        let class = register_observer_class(c"LeapMuxSessionLockObserverTest")
            .expect("register test observer class");
        assert!(class
            .instance_methods()
            .iter()
            .any(|m| m.name() == sel!(onScreenLocked:)));
        assert!(class
            .instance_methods()
            .iter()
            .any(|m| m.name() == sel!(onWillSleep:)));
        assert!(ns_string(SCREEN_LOCK_NOTIFICATION).is_some());
        assert!(ns_string(WILL_SLEEP_NOTIFICATION).is_some());
    }
}
