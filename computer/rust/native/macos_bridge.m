#import "macos_bridge.h"

#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <AudioToolbox/AudioToolbox.h>
#import <AVFoundation/AVFoundation.h>
#import <Carbon/Carbon.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreText/CoreText.h>
#import <CoreVideo/CoreVideo.h>
#import <Foundation/Foundation.h>
#import <ImageIO/ImageIO.h>
#import <IOKit/pwr_mgt/IOPMLib.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <UniformTypeIdentifiers/UniformTypeIdentifiers.h>
#import <VideoToolbox/VideoToolbox.h>

#import <dlfcn.h>
#import <errno.h>
#import <signal.h>
#import <stdatomic.h>
#import <stdlib.h>
#import <string.h>

static const int32_t kLmxCodecH264 = 1;
static const int32_t kLmxCodecHevc444 = 3;
static const int32_t kLmxCodecJpeg = 5;
// The headers of the SDK do not declare this profile.
#define kLmxHevc444Profile CFSTR("HEVC_Main444_AutoLevel")
static const size_t kLmxMaxLiveQueueDepth = 8;
static const size_t kLmxMaxRecQueueDepth = 64;

static int64_t lmx_cmtime_to_us(CMTime t) {
    if (!CMTIME_IS_VALID(t) || CMTIME_IS_INDEFINITE(t) || t.timescale <= 0) {
        return 0;
    }
    CMTime scaled = CMTimeConvertScale(t, 1000000, kCMTimeRoundingMethod_Default);
    return CMTIME_IS_VALID(scaled) ? scaled.value : 0;
}

static int64_t lmx_cmtime_to_ms(CMTime t) {
    if (!CMTIME_IS_VALID(t) || CMTIME_IS_INDEFINITE(t) || t.timescale <= 0) {
        return 0;
    }
    CMTime scaled = CMTimeConvertScale(t, 1000, kCMTimeRoundingMethod_Default);
    return CMTIME_IS_VALID(scaled) ? scaled.value : 0;
}

int64_t lmx_macos_cmtime_to_us(int64_t value, int32_t timescale) {
    if (timescale <= 0) return 0;
    return lmx_cmtime_to_us(CMTimeMake(value, timescale));
}

static char *lmx_dup_nsstring(NSString *s) {
    if (!s) {
        return strdup("");
    }
    const char *utf8 = [s UTF8String];
    return strdup(utf8 ? utf8 : "");
}

static LmxByteBuf lmx_copy_bytes(const void *src, size_t len) {
    LmxByteBuf out = {NULL, 0};
    if (!src || len == 0) {
        return out;
    }
    uint8_t *dst = (uint8_t *)malloc(len);
    if (!dst) {
        return out;
    }
    memcpy(dst, src, len);
    out.data = dst;
    out.len = len;
    return out;
}

static LmxByteBuf lmx_copy_nsdata(NSData *data) {
    if (!data || data.length == 0) {
        LmxByteBuf empty = {NULL, 0};
        return empty;
    }
    return lmx_copy_bytes(data.bytes, data.length);
}

void lmx_free_bytes(LmxByteBuf buf) {
    if (buf.data) {
        free(buf.data);
    }
}

void lmx_free_string(char *s) {
    if (s) {
        free(s);
    }
}

void lmx_free_encoded_video_frame(LmxEncodedVideoFrame *frame) {
    if (!frame) return;
    lmx_free_bytes(frame->data);
    lmx_free_bytes(frame->codec_config);
    lmx_free_bytes(frame->still_jpeg);
    memset(frame, 0, sizeof(*frame));
}

void lmx_free_encoded_audio_frame(LmxEncodedAudioFrame *frame) {
    if (!frame) return;
    lmx_free_bytes(frame->opus_data);
    memset(frame, 0, sizeof(*frame));
}

void lmx_free_decoded_still_list(LmxDecodedStillList *list) {
    if (!list) return;
    for (size_t i = 0; i < list->count; i++) {
        lmx_free_bytes(list->frames[i].jpeg_data);
    }
    free(list->frames);
    list->frames = NULL;
    list->count = 0;
}

void lmx_free_authority_info(LmxAuthorityInfo *info) {
    if (!info) return;
    lmx_free_string(info->frontmost_bundle_id);
    lmx_free_string(info->frontmost_app_name);
    info->frontmost_bundle_id = NULL;
    info->frontmost_app_name = NULL;
}

void lmx_free_clipboard_text(LmxClipboardText *content) {
    if (!content) return;
    lmx_free_string(content->text);
    memset(content, 0, sizeof(*content));
}

void lmx_free_window_list(LmxWindowList *list) {
    if (!list) return;
    for (size_t i = 0; i < list->count; i++) {
        lmx_free_string(list->items[i].app_id);
        lmx_free_string(list->items[i].app_name);
        lmx_free_string(list->items[i].title);
    }
    free(list->items);
    list->items = NULL;
    list->count = 0;
}

void lmx_free_app_list(LmxAppList *list) {
    if (!list) return;
    for (size_t i = 0; i < list->count; i++) {
        lmx_free_string(list->items[i].app_id);
        lmx_free_string(list->items[i].app_name);
    }
    free(list->items);
    list->items = NULL;
    list->count = 0;
}

void lmx_free_ax_node(LmxAxNode *node) {
    lmx_free_string(node->role);
    lmx_free_string(node->subrole);
    lmx_free_string(node->title);
    lmx_free_string(node->value);
    lmx_free_string(node->app_id);
    lmx_free_string(node->app_name);
    lmx_free_string(node->window_title);
    lmx_macos_ax_release(node->element);
    memset(node, 0, sizeof(*node));
}

void lmx_free_ax_node_list(LmxAxNodeList *list) {
    if (!list) return;
    for (size_t i = 0; i < list->count; i++) lmx_free_ax_node(&list->items[i]);
    free(list->items);
    list->items = NULL;
    list->count = 0;
}

void lmx_free_installed_app(LmxInstalledApp *app) {
    if (!app) return;
    lmx_free_string(app->path);
    lmx_free_string(app->app_id);
    lmx_free_string(app->app_name);
    memset(app, 0, sizeof(*app));
}

// ---------------------------------------------------------------------------
// Hardware encoder probe (real VTCopyVideoEncoderList)
// ---------------------------------------------------------------------------

static uint32_t lmx_macos_hw_encoder_list_mask(void) {
    uint32_t mask = 0;
    CFArrayRef list = NULL;
    OSStatus st = VTCopyVideoEncoderList(NULL, &list);
    if (st == noErr && list != NULL) {
        CFIndex n = CFArrayGetCount(list);
        for (CFIndex i = 0; i < n; i++) {
            NSDictionary *entry = (__bridge NSDictionary *)CFArrayGetValueAtIndex(list, i);
            NSNumber *codecNum = entry[(__bridge NSString *)kVTVideoEncoderList_CodecType];
            NSNumber *hwNum = entry[(__bridge NSString *)kVTVideoEncoderList_IsHardwareAccelerated];
            uint32_t ct = codecNum ? codecNum.unsignedIntValue : 0;
            BOOL isHw = hwNum ? hwNum.boolValue : NO;
            if (ct == kCMVideoCodecType_H264 && isHw) {
                mask |= (1u << 0);
            } else if (ct == kCMVideoCodecType_HEVC && isHw) {
                mask |= (1u << 1);
            }
        }
        CFRelease(list);
    }
    return mask;
}

uint32_t lmx_macos_probe_hw_encoders(void) {
    @autoreleasepool {
        uint32_t mask = lmx_macos_hw_encoder_list_mask();
        // Probe HEVC 4:4:4 only when a hardware HEVC encoder is present, and require
        // hardware so VideoToolbox never stalls in a software XPC encoder (e.g. VirtualMac).
        if ((mask & (1u << 1)) != 0) {
            NSDictionary *encSpec = @{
                (__bridge NSString *)kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: @YES,
                (__bridge NSString *)kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder: @YES,
            };
            VTCompressionSessionRef testSession = NULL;
            if (VTCompressionSessionCreate(
                    kCFAllocatorDefault, 64, 64, kCMVideoCodecType_HEVC,
                    (__bridge CFDictionaryRef)encSpec, NULL, NULL, NULL, NULL, &testSession) == noErr && testSession != NULL) {
                if (VTSessionSetProperty(
                        testSession, kVTCompressionPropertyKey_ProfileLevel, kLmxHevc444Profile) == noErr) {
                    mask |= (1u << 2);
                }
                VTCompressionSessionInvalidate(testSession);
                CFRelease(testSession);
            }
        }
        return mask;
    }
}

// Runs `block` on the main thread, whose run loop AppKit runs while the companion serves requests.
static void lmx_run_on_main(dispatch_block_t block) {
    if ([NSThread isMainThread]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

// ---------------------------------------------------------------------------
// Authority & TCC checks
// ---------------------------------------------------------------------------

// Reads the lock state and the console state of a window server session.
//
// A process without such a session gets no dictionary, and then nobody is at the console. The
// console key is documented, so its absence means the same. The lock key is not documented, and its
// absence means that the screen is not locked.
static void lmx_read_session_dictionary(CFDictionaryRef session, LmxAuthorityInfo *info) {
    NSDictionary *values = (__bridge NSDictionary *)session;
    info->on_console = [values[(__bridge NSString *)kCGSessionOnConsoleKey] boolValue];
    info->screen_locked = [values[@"CGSSessionScreenIsLocked"] boolValue];
}

// Reports whether every connected display sleeps. ScreenCaptureKit then delivers no picture, and
// nobody can see the control indicator.
static bool lmx_displays_asleep(void) {
    CGDirectDisplayID displays[16];
    uint32_t count = 0;
    if (CGGetOnlineDisplayList(16, displays, &count) != kCGErrorSuccess) return false;
    for (uint32_t i = 0; i < count; i++) {
        if (!CGDisplayIsAsleep(displays[i])) return false;
    }
    return count > 0;
}

// Returns the options that ask for the permission for all applications. macOS knows them since 27.3,
// and older versions of the SDK do not declare them. Returns nil on an older macOS.
static NSDictionary *lmx_trust_options(void) {
    static NSDictionary *options;
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        CFStringRef const *option = dlsym(RTLD_DEFAULT, "kAXTrustedCheckOptionTargetBundleIdentifier");
        CFStringRef const *all = dlsym(RTLD_DEFAULT, "kAXTrustedCheckTargetAllApplications");
        if (option && all) options = @{(__bridge NSString *)*option: (__bridge NSString *)*all};
    });
    return options;
}

bool lmx_macos_screen_recording_granted(void) {
    return CGPreflightScreenCaptureAccess();
}

// Since macOS 27.3, a user can give the permission for single applications, and AXIsProcessTrusted
// returns true then also. It is not known whether the event tap sees the stop shortcut while another
// application is active, so LeapMux needs the permission for all of them.
bool lmx_macos_ax_is_trusted(void) {
    @autoreleasepool {
        if (!AXIsProcessTrusted()) return false;
        NSDictionary *options = lmx_trust_options();
        return !options || AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)options);
    }
}

void lmx_macos_version(int32_t *major, int32_t *minor) {
    @autoreleasepool {
        NSOperatingSystemVersion version = NSProcessInfo.processInfo.operatingSystemVersion;
        *major = (int32_t)version.majorVersion;
        *minor = (int32_t)version.minorVersion;
    }
}

void lmx_macos_request_screen_recording(void) {
    // Diagnostics run on the main thread and exit before the AppKit event
    // loop starts. A request queued there would never run.
    if ([NSThread isMainThread]) {
        CGRequestScreenCaptureAccess();
        return;
    }
    dispatch_async(dispatch_get_main_queue(), ^{
        CGRequestScreenCaptureAccess();
    });
}

LmxAuthorityInfo lmx_macos_query_authority(void) {
    @autoreleasepool {
        LmxAuthorityInfo info;
        memset(&info, 0, sizeof(info));

        CFDictionaryRef session = CGSessionCopyCurrentDictionary();
        lmx_read_session_dictionary(session, &info);
        if (session) CFRelease(session);

        info.display_asleep = lmx_displays_asleep();
        info.screen_recording_granted = CGPreflightScreenCaptureAccess();
        info.accessibility_granted = lmx_macos_ax_is_trusted();
        info.accessibility_granted_for_some = AXIsProcessTrusted();

        info.frontmost_pid = info.accessibility_granted ? lmx_macos_keyboard_pid() : 0;
        NSRunningApplication *front = info.frontmost_pid > 0
            ? [NSRunningApplication runningApplicationWithProcessIdentifier:info.frontmost_pid] : nil;
        info.frontmost_bundle_id = lmx_dup_nsstring(front.bundleIdentifier);
        info.frontmost_app_name = lmx_dup_nsstring(front.localizedName);
        return info;
    }
}

// ---------------------------------------------------------------------------
// The power of the display
// ---------------------------------------------------------------------------

uint32_t lmx_macos_display_keep_on(void) {
    IOPMAssertionID assertion = kIOPMNullAssertionID;
    IOReturn result = IOPMAssertionCreateWithName(
        kIOPMAssertPreventUserIdleDisplaySleep, kIOPMAssertionLevelOn,
        CFSTR("LeapMux Computer Use: somebody watches this desktop"), &assertion
    );
    return result == kIOReturnSuccess ? assertion : kIOPMNullAssertionID;
}

uint32_t lmx_macos_display_report_activity(uint32_t last) {
    IOPMAssertionID assertion = last;
    // `IOPMLib.h` asks for the remote type when the remote user needs the picture of the screen.
    IOReturn result = IOPMAssertionDeclareUserActivity(
        CFSTR("LeapMux Computer Use: somebody uses this desktop"), kIOPMUserActiveRemote, &assertion
    );
    return result == kIOReturnSuccess ? assertion : kIOPMNullAssertionID;
}

void lmx_macos_assertion_release(uint32_t assertion) {
    IOPMAssertionRelease(assertion);
}

// ---------------------------------------------------------------------------
// A passive CGEventTap that reports the stop shortcut
// ---------------------------------------------------------------------------

// Only the stop shortcut ends remote control, so the tap gets no other input of the local user.
static const CGEventMask kLmxWatchedEvents = CGEventMaskBit(kCGEventKeyDown);

struct LmxInputMonitor {
    CFMachPortRef tap;
    CFRunLoopSourceRef source;
    CFRunLoopRef run_loop;
    dispatch_semaphore_t finished; // The last thing that the thread of the run loop signals.
    int64_t synthetic_tag;
    LmxStopCallback on_stop;
    const void *context;
    bool is_off; // For a monitor of a test, which has no tap.
    atomic_uint panic_hotkey;
    atomic_bool stopped;
};

bool lmx_macos_is_stop_key(int64_t keycode, uint64_t flags, uint32_t chord) {
    bool ctrl = (flags & kCGEventFlagMaskControl) != 0;
    bool alt = (flags & kCGEventFlagMaskAlternate) != 0;
    bool shift = (flags & kCGEventFlagMaskShift) != 0;
    if (keycode != kVK_Escape || (flags & kCGEventFlagMaskCommand) != 0) return false;
    return ctrl && ((alt && !shift) ||
        (shift && ((!alt && chord == 1u) || (alt && chord == 2u))));
}

bool lmx_macos_is_local_stop(LmxInputEvent event, int64_t synthetic_tag, uint32_t chord) {
    return event.tag != synthetic_tag && event.type == kCGEventKeyDown
        && lmx_macos_is_stop_key(event.keycode, event.flags, chord);
}

static void lmx_input_monitor_receive(struct LmxInputMonitor *mon, LmxInputEvent event) {
    if (lmx_macos_is_local_stop(event, mon->synthetic_tag, atomic_load(&mon->panic_hotkey))) {
        mon->on_stop(mon->context);
    }
}

static CGEventRef lmx_input_tap_callback(
    CGEventTapProxy proxy,
    CGEventType type,
    CGEventRef event,
    void *refcon
) {
    struct LmxInputMonitor *mon = (struct LmxInputMonitor *)refcon;
    if (!mon || atomic_load(&mon->stopped)) {
        return event;
    }
    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        if (mon->tap) {
            CGEventTapEnable(mon->tap, true);
        }
        return event;
    }
    LmxInputEvent input = {
        .type = type,
        .tag = CGEventGetIntegerValueField(event, kCGEventSourceUserData),
        .keycode = CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode),
        .flags = CGEventGetFlags(event),
    };
    lmx_input_monitor_receive(mon, input);
    return event;
}

// Serves `mon->source` on a thread of its own, and returns when the run loop of that thread runs.
static void lmx_input_monitor_start_thread(struct LmxInputMonitor *mon) {
    dispatch_semaphore_t running = dispatch_semaphore_create(0);
    dispatch_semaphore_t finished = dispatch_semaphore_create(0);
    mon->finished = finished;
    NSThread *thread = [[NSThread alloc] initWithBlock:^{
        mon->run_loop = (CFRunLoopRef)CFRetain(CFRunLoopGetCurrent());
        CFRunLoopAddSource(mon->run_loop, mon->source, kCFRunLoopCommonModes);
        if (mon->tap) CGEventTapEnable(mon->tap, true);
        // CFRunLoopStop does not affect a run loop that does not run yet, so the signal comes from
        // inside of the loop.
        CFRunLoopPerformBlock(mon->run_loop, kCFRunLoopDefaultMode, ^{
            dispatch_semaphore_signal(running);
        });
        CFRunLoopRun();
        dispatch_semaphore_signal(finished);
    }];
    thread.name = @"leapmux-computer-input-monitor";
    [thread start];
    dispatch_semaphore_wait(running, DISPATCH_TIME_FOREVER);
}

// Turns an event tap on that macOS turned off. Returns false when it stays off, as after the user
// removed the Accessibility permission. Nothing then watches for the stop shortcut.
static bool lmx_input_tap_is_on(CFMachPortRef tap) {
    if (!CGEventTapIsEnabled(tap)) CGEventTapEnable(tap, true);
    return CGEventTapIsEnabled(tap);
}

LmxInputMonitor *lmx_macos_input_monitor_start(int64_t synthetic_tag, LmxStopCallback on_stop, const void *context) {
    @autoreleasepool {
        if (!lmx_macos_ax_is_trusted()) {
            return NULL;
        }
        struct LmxInputMonitor *mon = calloc(1, sizeof(struct LmxInputMonitor));
        if (!mon) return NULL;
        mon->synthetic_tag = synthetic_tag;
        mon->on_stop = on_stop;
        mon->context = context;
        atomic_init(&mon->panic_hotkey, 0u);
        atomic_init(&mon->stopped, false);

        CFMachPortRef tap = CGEventTapCreate(
            kCGSessionEventTap,
            kCGHeadInsertEventTap,
            kCGEventTapOptionListenOnly,
            kLmxWatchedEvents,
            lmx_input_tap_callback,
            mon
        );
        if (!tap) {
            free(mon);
            return NULL;
        }
        mon->tap = tap;
        mon->source = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0);
        lmx_input_monitor_start_thread(mon);
        if (!lmx_input_tap_is_on(tap)) {
            lmx_macos_input_monitor_stop(mon);
            return NULL;
        }
        return mon;
    }
}

void lmx_macos_input_monitor_set_hotkey(LmxInputMonitor *mon, uint32_t chord) {
    atomic_store(&mon->panic_hotkey, chord);
}

bool lmx_macos_input_monitor_is_off(LmxInputMonitor *mon) {
    return mon->tap ? !lmx_input_tap_is_on(mon->tap) : mon->is_off;
}

void lmx_macos_input_monitor_stop(LmxInputMonitor *mon) {
    if (!mon) return;
    atomic_store(&mon->stopped, true);
    if (mon->tap) {
        CGEventTapEnable(mon->tap, false);
    }
    CFRunLoopStop(mon->run_loop);
    dispatch_semaphore_wait(mon->finished, DISPATCH_TIME_FOREVER);
    CFRelease(mon->run_loop);
    CFRelease(mon->source);
    if (mon->tap) {
        CFRelease(mon->tap);
    }
    mon->finished = nil;
    free(mon);
}

// ---------------------------------------------------------------------------
// Keyboard layout
// ---------------------------------------------------------------------------

LmxByteBuf lmx_macos_copy_keyboard_layout(uint32_t *keyboard_type) {
    __block LmxByteBuf layout = {NULL, 0};
    // The Text Input Sources functions require the main thread.
    lmx_run_on_main(^{
        TISInputSourceRef source = TISCopyCurrentKeyboardLayoutInputSource();
        if (!source) return;
        CFDataRef data = (CFDataRef)TISGetInputSourceProperty(source, kTISPropertyUnicodeKeyLayoutData);
        if (data) layout = lmx_copy_bytes(CFDataGetBytePtr(data), (size_t)CFDataGetLength(data));
        *keyboard_type = LMGetKbdType();
        CFRelease(source);
    });
    return layout;
}

uint16_t lmx_macos_layout_character(
    const uint8_t *layout,
    uint32_t keyboard_type,
    uint16_t keycode,
    uint32_t modifier_state
) {
    UInt32 dead_key_state = 0;
    UniChar characters[4] = {0};
    UniCharCount length = 0;
    OSStatus status = UCKeyTranslate(
        (const UCKeyboardLayout *)layout, keycode, kUCKeyActionDown, modifier_state, keyboard_type,
        kUCKeyTranslateNoDeadKeysMask, &dead_key_state, 4, &length, characters
    );
    return status == noErr && length == 1 ? characters[0] : 0;
}

// ---------------------------------------------------------------------------
// Clipboard & save/paste/restore fallback
// ---------------------------------------------------------------------------

// The markers of nspasteboard.org. A password manager adds the first one to a copied secret, and
// the second one tells a clipboard history to ignore the content.
static NSPasteboardType const kLmxConcealedType = @"org.nspasteboard.ConcealedType";
static NSPasteboardType const kLmxTransientType = @"org.nspasteboard.TransientType";

static bool lmx_is_concealed(NSArray<NSPasteboardItem *> *items) {
    for (NSPasteboardItem *item in items) {
        if ([item.types containsObject:kLmxConcealedType]) return true;
    }
    return false;
}

// Reads the marker before the text. An item gives nothing after another application wrote, so a
// secret that arrives between the two reads does not pass without its marker.
static LmxClipboardText lmx_clipboard_text(NSArray<NSPasteboardItem *> *items) {
    LmxClipboardText content = {0};
    content.concealed = lmx_is_concealed(items);
    NSString *text = nil;
    for (NSPasteboardItem *item in items) {
        text = text ?: [item stringForType:NSPasteboardTypeString];
    }
    content.text = lmx_dup_nsstring(content.concealed ? nil : text);
    return content;
}

LmxClipboardText lmx_macos_clipboard_read(void) {
    @autoreleasepool {
        return lmx_clipboard_text([NSPasteboard generalPasteboard].pasteboardItems);
    }
}

bool lmx_macos_clipboard_write(const char *utf8_text) {
    @autoreleasepool {
        if (!utf8_text) return false;
        NSString *s = [NSString stringWithUTF8String:utf8_text];
        if (!s) return false;
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        [pb clearContents];
        return [pb setString:s forType:NSPasteboardTypeString];
    }
}

// Copies every type of every item. An item of a pasteboard loses its data when the pasteboard gets
// new content, so the originals cannot go back.
static NSArray<NSPasteboardItem *> *lmx_copy_pasteboard_items(NSArray<NSPasteboardItem *> *items) {
    NSMutableArray<NSPasteboardItem *> *copies = [NSMutableArray arrayWithCapacity:items.count];
    for (NSPasteboardItem *item in items) {
        NSPasteboardItem *copy = [[NSPasteboardItem alloc] init];
        for (NSPasteboardType type in item.types) {
            NSData *data = [item dataForType:type];
            if (data) [copy setData:data forType:type];
        }
        if (copy.types.count > 0) [copies addObject:copy];
    }
    return copies;
}

static void lmx_restore_pasteboard(NSPasteboard *pasteboard, NSArray<NSPasteboardItem *> *items) {
    [pasteboard clearContents];
    if (items.count > 0) [pasteboard writeObjects:items];
}

// Gives the text when the target application reads the clipboard, and reports that read.
@interface LmxPastedText : NSObject <NSPasteboardItemDataProvider>
@property (nonatomic, copy) NSString *text;
@property (nonatomic, strong) dispatch_semaphore_t was_read;
@end

@implementation LmxPastedText
- (void)pasteboard:(NSPasteboard *)pasteboard item:(NSPasteboardItem *)item provideDataForType:(NSPasteboardType)type {
    [item setString:self.text forType:type];
    dispatch_semaphore_signal(self.was_read);
}
@end

// A slow application can read the clipboard late. A restore before that read makes it paste the
// content of the user.
static const int64_t kLmxPasteReadLimitNs = NSEC_PER_SEC;
// The target gets the text only after the provider returns.
static const useconds_t kLmxPasteDeliveryUs = 50 * 1000;

bool lmx_macos_paste_text_preserving_clipboard(
    const char *utf8_text,
    uint16_t paste_keycode,
    int64_t synthetic_tag
) {
    @autoreleasepool {
        NSString *text = utf8_text ? [NSString stringWithUTF8String:utf8_text] : nil;
        if (!text) return false;
        CGEventRef down = CGEventCreateKeyboardEvent(NULL, paste_keycode, true);
        CGEventRef up = CGEventCreateKeyboardEvent(NULL, paste_keycode, false);
        LmxPastedText *pasted = [[LmxPastedText alloc] init];
        pasted.text = text;
        pasted.was_read = dispatch_semaphore_create(0);

        __block NSArray<NSPasteboardItem *> *saved = nil;
        __block NSInteger change_count = 0;
        __block bool is_ready = false;
        // The run loop of the main thread also serves the read of the target.
        if (down && up) lmx_run_on_main(^{
            NSPasteboard *pasteboard = [NSPasteboard generalPasteboard];
            NSArray<NSPasteboardItem *> *items = pasteboard.pasteboardItems;
            // A copy of a secret would escape the cleanup of the password manager.
            if (lmx_is_concealed(items)) return;
            saved = lmx_copy_pasteboard_items(items);

            NSPasteboardItem *item = [[NSPasteboardItem alloc] init];
            [item setDataProvider:pasted forTypes:@[NSPasteboardTypeString]];
            [item setString:@"" forType:kLmxConcealedType];
            [item setString:@"" forType:kLmxTransientType];
            [pasteboard prepareForNewContentsWithOptions:NSPasteboardContentsCurrentHostOnly];
            is_ready = [pasteboard writeObjects:@[item]];
            change_count = pasteboard.changeCount;
            if (!is_ready) lmx_restore_pasteboard(pasteboard, saved);
        });
        if (is_ready) {
            for (int i = 0; i < 2; i++) {
                CGEventRef event = i == 0 ? down : up;
                CGEventSetFlags(event, kCGEventFlagMaskCommand);
                CGEventSetIntegerValueField(event, kCGEventSourceUserData, synthetic_tag);
                CGEventPost(kCGHIDEventTap, event);
            }
            if (dispatch_semaphore_wait(pasted.was_read, dispatch_time(DISPATCH_TIME_NOW, kLmxPasteReadLimitNs)) == 0) {
                usleep(kLmxPasteDeliveryUs);
            }
            lmx_run_on_main(^{
                NSPasteboard *pasteboard = [NSPasteboard generalPasteboard];
                // Another application can write in the meantime. Its content stays.
                if (pasteboard.changeCount == change_count) lmx_restore_pasteboard(pasteboard, saved);
            });
        }
        if (down) CFRelease(down);
        if (up) CFRelease(up);
        return is_ready;
    }
}

// ---------------------------------------------------------------------------
// Real Window & App Enumeration (CGWindowListCopyWindowInfo + NSWorkspace)
// ---------------------------------------------------------------------------

LmxWindowList lmx_macos_list_windows(void) {
    @autoreleasepool {
        LmxWindowList out = {NULL, 0};
        CFArrayRef winList = CGWindowListCopyWindowInfo(
            kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
            kCGNullWindowID
        );
        if (!winList) return out;

        NSArray<NSDictionary *> *entries = (__bridge NSArray *)winList;
        // Many windows belong to one process, and the lookup of a process is slow.
        NSMutableDictionary<NSNumber *, NSRunningApplication *> *apps = [NSMutableDictionary dictionary];
        if (entries.count > 0) {
            out.items = (LmxWindowInfo *)calloc(entries.count, sizeof(LmxWindowInfo));
            size_t idx = 0;
            for (NSDictionary *entry in entries) {
                NSNumber *wid = entry[(__bridge NSString *)kCGWindowNumber];
                NSNumber *pidNum = entry[(__bridge NSString *)kCGWindowOwnerPID];
                NSString *ownerName = entry[(__bridge NSString *)kCGWindowOwnerName] ?: @"";
                NSString *title = entry[(__bridge NSString *)kCGWindowName] ?: @"";
                NSDictionary *boundsDict = entry[(__bridge NSString *)kCGWindowBounds];
                CGRect bounds = CGRectZero;
                if (boundsDict) {
                    CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)boundsDict, &bounds);
                }
                pid_t pid = pidNum ? pidNum.intValue : 0;
                NSRunningApplication *app = pid > 0 ? apps[pidNum] : nil;
                if (!app && pid > 0) {
                    app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
                    apps[pidNum] = app;
                }
                NSString *bundleId = app.bundleIdentifier ?: ownerName;
                int32_t layer = [entry[(__bridge NSString *)kCGWindowLayer] intValue];

                out.items[idx].window_id = wid ? wid.unsignedIntValue : 0;
                out.items[idx].pid = (int32_t)pid;
                out.items[idx].layer = layer;
                out.items[idx].app_id = lmx_dup_nsstring(bundleId);
                out.items[idx].app_name = lmx_dup_nsstring(app.localizedName ?: ownerName);
                out.items[idx].title = lmx_dup_nsstring(title);
                out.items[idx].x = bounds.origin.x;
                out.items[idx].y = bounds.origin.y;
                out.items[idx].width = bounds.size.width;
                out.items[idx].height = bounds.size.height;
                idx++;
            }
            out.count = idx;
        }
        CFRelease(winList);
        return out;
    }
}

LmxAppList lmx_macos_list_apps(int32_t keyboard_pid) {
    @autoreleasepool {
        LmxAppList out = {NULL, 0};
        NSArray<NSRunningApplication *> *apps = [[NSWorkspace sharedWorkspace] runningApplications];
        // The process list can lag a launch as well.
        if (keyboard_pid > 0) {
            NSRunningApplication *active = [NSRunningApplication runningApplicationWithProcessIdentifier:keyboard_pid];
            if (active) {
                BOOL listed = NO;
                for (NSRunningApplication *app in apps) {
                    if (app.processIdentifier == keyboard_pid) {
                        listed = YES;
                        break;
                    }
                }
                if (!listed) apps = [apps arrayByAddingObject:active];
            }
        }
        if (apps.count == 0) return out;
        out.items = (LmxAppInfo *)calloc(apps.count, sizeof(LmxAppInfo));
        for (NSUInteger i = 0; i < apps.count; i++) {
            NSRunningApplication *app = apps[i];
            out.items[i].pid = (int32_t)app.processIdentifier;
            out.items[i].app_id = lmx_dup_nsstring(app.bundleIdentifier ?: @"");
            out.items[i].app_name = lmx_dup_nsstring(app.localizedName ?: @"");
            out.items[i].regular = app.activationPolicy == NSApplicationActivationPolicyRegular;
        }
        out.count = apps.count;
        return out;
    }
}

// Returns an ordinary application. An agent or a helper has no Dock icon and no menu bar.
static NSRunningApplication *lmx_regular_app(int32_t pid) {
    NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
    return app.activationPolicy == NSApplicationActivationPolicyRegular ? app : nil;
}

bool lmx_macos_focus_app(int32_t pid) {
    @autoreleasepool {
        return [lmx_regular_app(pid) activateWithOptions:NSApplicationActivateAllWindows];
    }
}

bool lmx_macos_quit_app(int32_t pid) {
    @autoreleasepool {
        return [lmx_regular_app(pid) terminate];
    }
}

LmxInstalledApp lmx_macos_find_installed_app(
    const char *app_id_or_name,
    const char *const *directories,
    size_t directory_count
) {
    @autoreleasepool {
        LmxInstalledApp out = {NULL, NULL, NULL};
        NSString *name = [NSString stringWithUTF8String:app_id_or_name];
        if (name.length == 0 || [name containsString:@"/"]) return out;
        NSMutableArray<NSString *> *places = [NSMutableArray array];
        for (size_t i = 0; i < directory_count; i++) {
            [places addObject:[NSString stringWithUTF8String:directories[i]] ?: @""];
        }
        NSString *path = [[NSWorkspace sharedWorkspace] URLForApplicationWithBundleIdentifier:name].path;
        for (NSString *place in places) {
            if (path) break;
            NSString *candidate = [[place stringByAppendingPathComponent:name] stringByAppendingPathExtension:@"app"];
            if ([[NSFileManager defaultManager] fileExistsAtPath:candidate]) path = candidate;
        }
        NSBundle *bundle = path ? [NSBundle bundleWithPath:path] : nil;
        NSDictionary *info = bundle.infoDictionary;
        if (![info[@"CFBundlePackageType"] isEqual:@"APPL"]
            || [info[@"LSUIElement"] boolValue] || [info[@"LSBackgroundOnly"] boolValue]) return out;
        out.path = lmx_dup_nsstring(path);
        out.app_id = lmx_dup_nsstring(bundle.bundleIdentifier);
        out.app_name = lmx_dup_nsstring(
            info[@"CFBundleDisplayName"] ?: info[@"CFBundleName"] ?: path.lastPathComponent.stringByDeletingPathExtension
        );
        return out;
    }
}

char *lmx_macos_application_directories(void) {
    @autoreleasepool {
        NSArray<NSString *> *directories = NSSearchPathForDirectoriesInDomains(
            NSAllApplicationsDirectory, NSAllDomainsMask, YES
        );
        return lmx_dup_nsstring([directories componentsJoinedByString:@"\n"]);
    }
}

bool lmx_macos_open_app(const char *path) {
    @autoreleasepool {
        NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path] ?: @""];
        __block BOOL ok = NO;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [[NSWorkspace sharedWorkspace] openApplicationAtURL:url
                                              configuration:[NSWorkspaceOpenConfiguration configuration]
                                          completionHandler:^(NSRunningApplication *app, NSError *err) {
                                              ok = (app != nil && err == nil);
                                              dispatch_semaphore_signal(sem);
                                          }];
        return dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) == 0 && ok;
    }
}

// ---------------------------------------------------------------------------
// Accessibility: the limits of a request
// ---------------------------------------------------------------------------

// The thread of a request also serves the other sessions. By default, an application that does not
// answer holds each call for several seconds.
static const float kLmxAxCallLimitSeconds = 0.5f;
static const uint64_t kLmxAxRequestLimitNs = 2 * NSEC_PER_SEC;

// The Accessibility calls of one request. `ended` becomes true when an application did not answer or
// when the time is over. Each later read then fails at once.
typedef struct {
    uint64_t deadline_ns;
    bool ended;
    bool unanswered; // A question got no answer, so nobody knows what it would have told.
    const LmxInputPermit *permit; // For a request that reads before its change, or NULL.
} LmxAxRequest;

static LmxAxRequest lmx_ax_request_with_limit(uint64_t limit_ns) {
    return (LmxAxRequest){clock_gettime_nsec_np(CLOCK_UPTIME_RAW) + limit_ns, false, false, NULL};
}

// Starts a request. Returns false without the Accessibility permission.
static bool lmx_ax_begin(LmxAxRequest *request) {
    if (!lmx_macos_ax_is_trusted()) return false;
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        // On this element, the limit applies to each call of the process.
        AXUIElementRef system = AXUIElementCreateSystemWide();
        AXUIElementSetMessagingTimeout(system, kLmxAxCallLimitSeconds);
        CFRelease(system);
    });
    *request = lmx_ax_request_with_limit(kLmxAxRequestLimitNs);
    return true;
}

static bool lmx_ax_can_continue(LmxAxRequest *request) {
    request->ended = request->ended || clock_gettime_nsec_np(CLOCK_UPTIME_RAW) >= request->deadline_ns;
    return !request->ended;
}

static bool lmx_ax_succeeded(LmxAxRequest *request, AXError error) {
    if (error == kAXErrorCannotComplete) request->ended = request->unanswered = true;
    return error == kAXErrorSuccess;
}

static id lmx_copy_ax_property(LmxAxRequest *request, id element, CFStringRef attribute) {
    CFTypeRef value = NULL;
    if (!lmx_ax_can_continue(request) || !lmx_ax_succeeded(
            request, AXUIElementCopyAttributeValue((__bridge AXUIElementRef)element, attribute, &value))) return nil;
    return CFBridgingRelease(value);
}

// NSWorkspace can still report the previous application until AppKit handles another event.
// Ask Accessibility for the keyboard owner on every read. During an activation there can be
// no answer. Never substitute a visible window or the previous owner in that interval.
int32_t lmx_macos_keyboard_pid(void) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return 0;
        id system = CFBridgingRelease(AXUIElementCreateSystemWide());
        id app = lmx_copy_ax_property(&request, system, kAXFocusedApplicationAttribute);
        if (!app || CFGetTypeID((__bridge CFTypeRef)app) != AXUIElementGetTypeID()) return 0;
        pid_t pid = 0;
        AXError error = AXUIElementGetPid((__bridge AXUIElementRef)app, &pid);
        return error == kAXErrorSuccess && pid > 0 ? pid : 0;
    }
}

// Whether the request can change something now.
static bool lmx_ax_can_change(LmxAxRequest *request) {
    const LmxInputPermit *permit = request->permit;
    return lmx_ax_can_continue(request) && !(permit && permit->is_ended(permit->context));
}

// Sends an action to an element. An application can show a dialog inside of the action and answer
// only when the dialog closes, so a missing answer is no failure.
static bool lmx_ax_perform(LmxAxRequest *request, id element, CFStringRef action) {
    if (!lmx_ax_can_change(request)) return false;
    AXError error = AXUIElementPerformAction((__bridge AXUIElementRef)element, action);
    return error == kAXErrorSuccess || error == kAXErrorCannotComplete;
}

static bool lmx_ax_set_value(LmxAxRequest *request, id element, CFStringRef attribute, CFTypeRef value) {
    return value && lmx_ax_can_change(request) && lmx_ax_succeeded(
        request, AXUIElementSetAttributeValue((__bridge AXUIElementRef)element, attribute, value)
    );
}

// ---------------------------------------------------------------------------
// Accessibility: windows and menus
// ---------------------------------------------------------------------------

static bool lmx_ax_window_matches(LmxAxRequest *request, id window, CGRect expected) {
    id pos = lmx_copy_ax_property(request, window, kAXPositionAttribute);
    id sz = lmx_copy_ax_property(request, window, kAXSizeAttribute);
    CGPoint origin;
    CGSize size;
    if (!pos || !sz || CFGetTypeID((__bridge CFTypeRef)pos) != AXValueGetTypeID()
        || CFGetTypeID((__bridge CFTypeRef)sz) != AXValueGetTypeID()
        || !AXValueGetValue((__bridge AXValueRef)pos, kAXValueTypeCGPoint, &origin)
        || !AXValueGetValue((__bridge AXValueRef)sz, kAXValueTypeCGSize, &size)) return false;
    CGRect actual = (CGRect){origin, size};
    return CGRectEqualToRect(actual, expected);
}

// Accessibility has no window ID. Chrome appends its name to the title. Prefer an exact
// title when several windows occupy the same rectangle, and reject a tie at the best rank.
static NSInteger lmx_ax_choose_window(NSArray *matches, NSString *title, NSString *(^readTitle)(id)) {
    if (matches.count == 1) return 0;
    if (title.length == 0) return -1;
    // "Form - Google Chrome" can be "Form". "Formula" cannot.
    NSString *prefix = [title stringByAppendingString:@" - "];
    NSInteger best = -1;
    int rank = 0;
    for (NSUInteger i = 0; i < matches.count; ++i) {
        NSString *candidate = readTitle(matches[i]);
        int score = [candidate isEqualToString:title] ? 2 : [candidate hasPrefix:prefix] ? 1 : 0;
        if (score > rank) {
            best = (NSInteger)i;
            rank = score;
        } else if (score == rank) {
            best = -1;
        }
    }
    return best;
}

ptrdiff_t lmx_macos_test_window_match(const char *title, const char *const *names, size_t count) {
    @autoreleasepool {
        NSMutableArray *titles = [NSMutableArray arrayWithCapacity:count];
        for (size_t i = 0; i < count; ++i) [titles addObject:@(names[i])];
        return lmx_ax_choose_window(titles, @(title), ^NSString *(id value) { return value; });
    }
}

static id lmx_copy_ax_window(LmxAxRequest *request, int32_t pid, uint32_t cg_window_id) {
    LmxWindowList wins = lmx_macos_list_windows();
    CGRect expected = CGRectNull;
    NSString *title = nil;
    for (size_t i = 0; i < wins.count; i++) {
        LmxWindowInfo win = wins.items[i];
        if (win.window_id == cg_window_id && win.pid == pid) {
            expected = CGRectMake(win.x, win.y, win.width, win.height);
            title = [NSString stringWithUTF8String:win.title];
            break;
        }
    }
    lmx_free_window_list(&wins);
    if (CGRectIsNull(expected)) return nil;
    id app = CFBridgingRelease(AXUIElementCreateApplication(pid));
    id windows = lmx_copy_ax_property(request, app, kAXWindowsAttribute);
    if (![windows isKindOfClass:NSArray.class]) return nil;
    NSMutableArray *matches = [NSMutableArray array];
    for (id candidate in (NSArray *)windows) {
        if (lmx_ax_window_matches(request, candidate, expected)) [matches addObject:candidate];
    }
    NSInteger index = lmx_ax_choose_window(matches, title, ^NSString *(id candidate) {
        id value = lmx_copy_ax_property(request, candidate, kAXTitleAttribute);
        return [value isKindOfClass:NSString.class] ? value : nil;
    });
    // Without an answer for each window, another one can be equal.
    return request->ended || index < 0 ? nil : matches[(NSUInteger)index];
}

bool lmx_macos_window_action(
    uint32_t cg_window_id,
    int32_t pid,
    LmxWindowAction action,
    double x,
    double y,
    LmxInputPermit permit
) {
    @autoreleasepool {
        LmxAxRequest request;
        NSRunningApplication *app = lmx_regular_app(pid);
        if (cg_window_id == 0 || !app || !lmx_ax_begin(&request)) return false;
        request.permit = &permit;
        id window = lmx_copy_ax_window(&request, pid, cg_window_id);
        if (!window) return false;
        switch (action) {
            case LmxWindowFocus:
                return lmx_ax_can_change(&request)
                    && (lmx_macos_keyboard_pid() == pid || [app activateWithOptions:NSApplicationActivateAllWindows])
                    && lmx_ax_perform(&request, window, kAXRaiseAction);
            case LmxWindowMove: {
                CGPoint origin = CGPointMake(x, y);
                id value = CFBridgingRelease(AXValueCreate(kAXValueTypeCGPoint, &origin));
                return lmx_ax_set_value(&request, window, kAXPositionAttribute, (__bridge CFTypeRef)value);
            }
            case LmxWindowResize: {
                CGSize size = CGSizeMake(x, y);
                id value = CFBridgingRelease(AXValueCreate(kAXValueTypeCGSize, &size));
                return lmx_ax_set_value(&request, window, kAXSizeAttribute, (__bridge CFTypeRef)value);
            }
            case LmxWindowClose: {
                id button = lmx_copy_ax_property(&request, window, kAXCloseButtonAttribute);
                return button && lmx_ax_perform(&request, button, kAXPressAction);
            }
        }
        return false;
    }
}

static NSArray *lmx_ax_menu_items(LmxAxRequest *request, id parent) {
    id children = lmx_copy_ax_property(request, parent, kAXChildrenAttribute);
    if (![children isKindOfClass:NSArray.class]) return nil;
    NSArray *items = children;
    if (items.count == 1
        && [lmx_copy_ax_property(request, items.firstObject, kAXRoleAttribute) isEqual:(__bridge NSString *)kAXMenuRole]) {
        id menuItems = lmx_copy_ax_property(request, items.firstObject, kAXChildrenAttribute);
        if (![menuItems isKindOfClass:NSArray.class]) return nil;
        items = menuItems;
    }
    return items;
}

// Returns the only item with a title, or nil with the reason in `result`.
static id lmx_ax_menu_child(LmxAxRequest *request, id parent, NSString *title, LmxMenuResult *result) {
    NSMutableArray<NSString *> *entries = [NSMutableArray array];
    id match = nil;
    for (id candidate in lmx_ax_menu_items(request, parent)) {
        id name = lmx_copy_ax_property(request, candidate, kAXTitleAttribute);
        if ([name isEqual:title]) {
            if (match) {
                result->outcome = LmxMenuSeveralEntries;
                return nil;
            }
            match = candidate;
        } else if ([name isKindOfClass:NSString.class] && [name length] > 0) {
            // A separator has an empty title.
            [entries addObject:[name stringByReplacingOccurrencesOfString:@"\n" withString:@" "]];
        }
    }
    if (request->ended) {
        result->outcome = LmxMenuNoAnswer;
        return nil;
    }
    if (!match) {
        result->outcome = LmxMenuNoEntry;
        result->entries = lmx_dup_nsstring([entries componentsJoinedByString:@"\n"]);
    }
    return match;
}

LmxMenuResult lmx_macos_select_menu_item(int32_t pid, const char *const *path, size_t count, LmxInputPermit permit) {
    @autoreleasepool {
        LmxMenuResult result = {LmxMenuNotRun, 0, NULL};
        LmxAxRequest request;
        if (count == 0 || !lmx_regular_app(pid) || !lmx_ax_begin(&request)) return result;
        request.permit = &permit;
        id root = CFBridgingRelease(AXUIElementCreateApplication(pid));
        id target = lmx_copy_ax_property(&request, root, kAXMenuBarAttribute);
        if (!target) {
            result.outcome = request.ended ? LmxMenuNoAnswer : LmxMenuNoBar;
            return result;
        }
        for (; result.level < count; result.level++) {
            NSString *title = [NSString stringWithUTF8String:path[result.level]];
            if (!title) return result;
            target = lmx_ax_menu_child(&request, target, title, &result);
            if (!target) return result;
        }
        // The local user can activate another application at any time.
        if (lmx_macos_keyboard_pid() == pid
            && lmx_ax_perform(&request, target, kAXPressAction)) {
            result.outcome = LmxMenuSelected;
        }
        return result;
    }
}

// ---------------------------------------------------------------------------
// Accessibility: elements
// ---------------------------------------------------------------------------

int32_t lmx_macos_ax_set_app_attribute(int32_t pid, const char *attribute, bool enabled) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return 0;
        id app = CFBridgingRelease(AXUIElementCreateApplication(pid));
        CFStringRef name = (__bridge CFStringRef)[NSString stringWithUTF8String:attribute];
        id present = lmx_copy_ax_property(&request, app, name);
        if ([present isKindOfClass:NSNumber.class] && [present boolValue] == enabled) return 2;
        return lmx_ax_set_value(&request, app, name, enabled ? kCFBooleanTrue : kCFBooleanFalse) ? 1 : 0;
    }
}

static NSString *lmx_ax_text(id value) {
    if ([value isKindOfClass:NSString.class]) return value;
    // The state of a checkbox, of a switch and of a slider is a number.
    return [value isKindOfClass:NSNumber.class] ? [value stringValue] : @"";
}

// Fills `node` with the attributes of an element, without the value of a password field.
static void lmx_ax_fill_node(NSDictionary<NSString *, id> *attributes, LmxAxNode *node) {
    NSString *role = lmx_ax_text(attributes[(__bridge NSString *)kAXRoleAttribute]);
    NSString *subrole = lmx_ax_text(attributes[(__bridge NSString *)kAXSubroleAttribute]);
    NSString *title = lmx_ax_text(attributes[(__bridge NSString *)kAXTitleAttribute]);
    NSString *description = lmx_ax_text(attributes[(__bridge NSString *)kAXDescriptionAttribute]);
    NSString *value = lmx_ax_text(attributes[(__bridge NSString *)kAXValueAttribute]);
    CGPoint origin = CGPointZero;
    CGSize size = CGSizeZero;
    CFTypeRef position = (__bridge CFTypeRef)attributes[(__bridge NSString *)kAXPositionAttribute];
    if (position && CFGetTypeID(position) == AXValueGetTypeID()) {
        AXValueGetValue((AXValueRef)position, kAXValueTypeCGPoint, &origin);
    }
    CFTypeRef extent = (__bridge CFTypeRef)attributes[(__bridge NSString *)kAXSizeAttribute];
    if (extent && CFGetTypeID(extent) == AXValueGetTypeID()) {
        AXValueGetValue((AXValueRef)extent, kAXValueTypeCGSize, &size);
    }
    // The label stays, so that a caller can find the field.
    bool is_password = [role caseInsensitiveCompare:@"AXSecureTextField"] == NSOrderedSame ||
        [subrole caseInsensitiveCompare:@"AXSecureTextField"] == NSOrderedSame;

    node->role = lmx_dup_nsstring(role);
    node->subrole = lmx_dup_nsstring(subrole);
    node->title = lmx_dup_nsstring(title.length > 0 ? title : description);
    node->value = lmx_dup_nsstring(is_password ? nil : value);
    id present = attributes[(__bridge NSString *)kAXValueAttribute];
    node->has_value = !is_password && ([present isKindOfClass:NSString.class] || [present isKindOfClass:NSNumber.class]);
    node->x = origin.x;
    node->y = origin.y;
    node->width = size.width;
    node->height = size.height;
}

// Returns the process that draws an element, or 0. WebKit draws each page in a process of its own, and the
// window belongs to the application.
static pid_t lmx_ax_process(id element) {
    pid_t pid = 0;
    return AXUIElementGetPid((__bridge AXUIElementRef)element, &pid) == kAXErrorSuccess ? pid : 0;
}

// Takes the reply to a question for several attributes. Returns nil for an element that gave none.
static NSDictionary<NSString *, id> *lmx_ax_take_attributes(
    LmxAxRequest *request,
    NSArray<NSString *> *names,
    AXError error,
    NSArray *values
) {
    if (!lmx_ax_succeeded(request, error) || values.count != names.count) {
        // An element that just ended is not missing.
        request->unanswered = request->unanswered || error != kAXErrorInvalidUIElement;
        return nil;
    }
    for (id value in values) {
        // An attribute can fail alone, and its error is then in the place of its value. Each other error
        // is ordinary there: most elements have no value, and the last ones no children.
        AXValueRef failed = (__bridge AXValueRef)value;
        AXError reason = kAXErrorSuccess;
        if (CFGetTypeID(failed) == AXValueGetTypeID() && AXValueGetType(failed) == kAXValueTypeAXError
            && AXValueGetValue(failed, kAXValueTypeAXError, &reason) && reason == kAXErrorCannotComplete) {
            request->unanswered = true;
        }
    }
    return [NSDictionary dictionaryWithObjects:values forKeys:names];
}

// Asks an element for several attributes with one call. Returns nil for an element that gave none.
static NSDictionary<NSString *, id> *lmx_copy_ax_attributes(LmxAxRequest *request, id element, NSArray<NSString *> *names) {
    if (!lmx_ax_can_continue(request)) return nil;
    CFArrayRef values = NULL;
    AXError error = AXUIElementCopyMultipleAttributeValues(
        (__bridge AXUIElementRef)element, (__bridge CFArrayRef)names, 0, &values
    );
    return lmx_ax_take_attributes(request, names, error, CFBridgingRelease(values));
}

// Reads an element of `app` with one call. Returns false when the element is gone, or when the
// request ended.
static bool lmx_ax_read_node(
    LmxAxRequest *request,
    id element,
    NSRunningApplication *app,
    LmxAxNode *node,
    NSArray **children
) {
    NSArray<NSString *> *names = @[
        (__bridge NSString *)kAXRoleAttribute, (__bridge NSString *)kAXSubroleAttribute,
        (__bridge NSString *)kAXTitleAttribute, (__bridge NSString *)kAXDescriptionAttribute,
        (__bridge NSString *)kAXValueAttribute, (__bridge NSString *)kAXPositionAttribute,
        (__bridge NSString *)kAXSizeAttribute, (__bridge NSString *)kAXChildrenAttribute,
    ];
    NSDictionary<NSString *, id> *attributes = lmx_copy_ax_attributes(request, element, names);
    if (!attributes) return false;
    lmx_ax_fill_node(attributes, node);
    node->app_id = lmx_dup_nsstring(app.bundleIdentifier);
    node->app_name = lmx_dup_nsstring(app.localizedName);
    node->pid = app.processIdentifier;
    node->is_remote = lmx_ax_process(element) != app.processIdentifier;
    node->element = CFBridgingRetain(element);
    if (children) {
        id list = attributes[(__bridge NSString *)kAXChildrenAttribute];
        *children = [list isKindOfClass:NSArray.class] ? list : nil;
    }
    return true;
}

static void lmx_ax_set_clip(LmxAxNode *node, CGRect clip) {
    // The origin of an empty intersection is infinite.
    CGRect area = CGRectIsNull(clip) ? CGRectZero : clip;
    node->clip_x = area.origin.x;
    node->clip_y = area.origin.y;
    node->clip_width = area.size.width;
    node->clip_height = area.size.height;
}

// Whether the element is a window, or has one of its own. A popover or a menu can leave the frame of the
// window that opened it.
static bool lmx_ax_has_own_window(const LmxAxNode *node) {
    NSArray<NSString *> *roles = @[@"AXWindow", @"AXSheet", @"AXDrawer", @"AXPopover", @"AXMenu"];
    return [roles containsObject:@(node->role)];
}

static char *lmx_dup_cstring(const char *text) {
    return text ? strdup(text) : NULL;
}

static CGRect lmx_ax_frame(const LmxAxNode *node) {
    return CGRectMake(node->x, node->y, node->width, node->height);
}

// Returns the area that can show the children of `node`. A scroll area hides the rows outside of its
// frame.
static CGRect lmx_ax_child_clip(const LmxAxNode *node, CGRect clip) {
    if (lmx_ax_has_own_window(node)) return lmx_ax_frame(node);
    return strcmp(node->role, "AXScrollArea") == 0 ? CGRectIntersection(clip, lmx_ax_frame(node)) : clip;
}

static bool lmx_ax_is_row(const LmxAxNode *node) {
    return strcmp(node->role, "AXRow") == 0 || strcmp(node->role, "AXCell") == 0;
}

// Gives the next parent, the nearest one first. Returns false after the last one.
typedef bool (^LmxAxParentReader)(LmxAxNode *parent);

// Sets what the parents of `node` tell: the area that can show it, as a walk from its window does, the
// window itself, and whether it is part of a row or a web page.
static void lmx_ax_place_node(LmxAxNode *node, LmxAxParentReader next_parent) {
    CGRect clip = CGRectInfinite;
    bool has_window = lmx_ax_has_own_window(node);
    CGRect window = has_window ? lmx_ax_frame(node) : CGRectZero;
    if (has_window) node->window_title = lmx_dup_cstring(node->title);
    node->in_row = lmx_ax_is_row(node);
    LmxAxNode parent = {0};
    while (!has_window && next_parent(&parent)) {
        clip = CGRectIntersection(clip, lmx_ax_child_clip(&parent, CGRectInfinite));
        node->in_row = node->in_row || lmx_ax_is_row(&parent);
        node->in_web_area |= strcmp(parent.role, "AXWebArea") == 0;
        has_window = lmx_ax_has_own_window(&parent);
        if (has_window) {
            window = lmx_ax_frame(&parent);
            node->window_title = lmx_dup_cstring(parent.title);
        }
        lmx_free_ax_node(&parent);
    }
    lmx_ax_set_clip(node, clip);
    node->window_x = window.origin.x;
    node->window_y = window.origin.y;
    node->window_width = window.size.width;
    node->window_height = window.size.height;
}

// An element that waits for its turn in a walk, with the area that can show it.
@interface LmxAxPending : NSObject
@property (nonatomic, strong) id element;
@property (nonatomic) CGRect clip;
@property (nonatomic) BOOL inWebArea;
@end

@implementation LmxAxPending
@end

// Reads an element into `node`, and gives its children. Returns false for an element without a reply.
typedef bool (^LmxAxReader)(id element, LmxAxNode *node, NSArray **children);

// Reads `root` and the elements below it, level by level. So a limit cuts the deepest elements, and a
// long list does not use up the nodes of the window beside it.
static LmxAxNodeList lmx_ax_walk(id root, LmxAxSearch search, LmxAxRequest *request, LmxAxReader read) {
    LmxAxNodeList out = {(LmxAxNode *)calloc(search.max_nodes, sizeof(LmxAxNode)), 0, false, false};
    size_t read_count = 0;
    LmxAxPending *first = [[LmxAxPending alloc] init];
    first.element = root;
    first.clip = CGRectInfinite;
    NSMutableArray<LmxAxPending *> *queue = [NSMutableArray arrayWithObject:first];
    for (NSUInteger next = 0; next < queue.count; next++) {
        if (out.count == search.max_nodes || read_count == search.max_read || !lmx_ax_can_continue(request)) {
            out.truncated = true;
            break;
        }
        LmxAxPending *pending = queue[next];
        LmxAxNode *node = &out.items[out.count];
        NSArray *children = nil;
        if (!read(pending.element, node, &children)) continue;
        read_count++;
        lmx_ax_set_clip(node, pending.clip);
        node->in_web_area = pending.inWebArea;
        bool web = node->in_web_area || strcmp(node->role, "AXWebArea") == 0;
        CGRect clip = lmx_ax_child_clip(node, pending.clip);
        if (search.keeps(node, search.context)) {
            out.count++;
        } else {
            lmx_free_ax_node(node);
        }
        for (id child in children) {
            // A table can have many thousand rows, and no later turn reaches them.
            if (queue.count > next + search.max_read) {
                out.truncated = true;
                break;
            }
            LmxAxPending *entry = [[LmxAxPending alloc] init];
            entry.element = child;
            entry.clip = clip;
            entry.inWebArea = web;
            [queue addObject:entry];
        }
    }
    // Without any element, the application did not answer.
    out.unanswered = request->unanswered;
    out.truncated = out.truncated || out.unanswered || request->ended || read_count == 0;
    return out;
}

LmxAxNodeList lmx_macos_ax_snapshot(int32_t pid, LmxAxSearch search) {
    @autoreleasepool {
        LmxAxNodeList empty = {NULL, 0, true, false};
        LmxAxRequest request;
        NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
        if (!app || !lmx_ax_begin(&request)) return empty;
        id root = CFBridgingRelease(AXUIElementCreateApplication(pid));
        id window = lmx_copy_ax_property(&request, root, kAXFocusedWindowAttribute);
        LmxAxRequest *calls = &request;
        return lmx_ax_walk(window ?: root, search, calls, ^bool(id element, LmxAxNode *node, NSArray **children) {
            return lmx_ax_read_node(calls, element, app, node, children);
        });
    }
}

// Returns the element that an application shows at a point. The search covers only that application,
// so a window of another process in front of it, such as the control indicator, is not the result.
static id lmx_copy_element_at(LmxAxRequest *request, int32_t pid, double x, double y) {
    id app = CFBridgingRelease(AXUIElementCreateApplication(pid));
    AXUIElementRef hit = NULL;
    if (!lmx_ax_can_continue(request) || !lmx_ax_succeeded(request, AXUIElementCopyElementAtPosition(
            (__bridge AXUIElementRef)app, (float)x, (float)y, &hit))) return nil;
    return CFBridgingRelease(hit);
}

LmxAxNodeList lmx_macos_ax_hit(double x, double y, int32_t pid, size_t max_nodes) {
    @autoreleasepool {
        LmxAxNodeList out = {NULL, 0, false, false};
        LmxAxRequest request;
        NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
        if (!app || !lmx_ax_begin(&request)) return out;
        out.items = (LmxAxNode *)calloc(max_nodes, sizeof(LmxAxNode));
        id element = lmx_copy_element_at(&request, pid, x, y);
        while (element && out.count < max_nodes) {
            LmxAxNode *node = &out.items[out.count];
            if (!lmx_ax_read_node(&request, element, app, node, NULL)) break;
            if (strcmp(node->role, "AXApplication") == 0) {
                // The application has nothing at this point, or the last element was its window.
                lmx_free_ax_node(node);
                break;
            }
            if (strcmp(node->role, "AXWebArea") == 0) {
                for (size_t i = out.count; i > 0 && !out.items[i - 1].in_web_area; --i) {
                    out.items[i - 1].in_web_area = true;
                }
            }
            lmx_ax_set_clip(node, CGRectInfinite);
            out.count++;
            element = lmx_copy_ax_property(&request, element, kAXParentAttribute);
        }
        return out;
    }
}

const void *lmx_macos_ax_retain(const void *element) {
    return element ? CFRetain(element) : NULL;
}

void lmx_macos_ax_release(const void *element) {
    if (element) CFRelease(element);
}

bool lmx_macos_ax_is_same(const void *one, const void *other) {
    return CFEqual(one, other);
}

// The number of parents that a search reads. A page in a browser nests its elements deeply.
static const int kLmxAxMaxParents = 200;

// Reads what `lmx_ax_place_node` needs of a parent. Its children can be many thousand rows.
static bool lmx_ax_read_parent(LmxAxRequest *request, id element, LmxAxNode *node) {
    NSArray<NSString *> *names = @[
        (__bridge NSString *)kAXRoleAttribute, (__bridge NSString *)kAXPositionAttribute,
        (__bridge NSString *)kAXSizeAttribute, (__bridge NSString *)kAXTitleAttribute,
    ];
    NSDictionary<NSString *, id> *attributes = lmx_copy_ax_attributes(request, element, names);
    if (!attributes) return false;
    lmx_ax_fill_node(attributes, node);
    return true;
}

LmxAxState lmx_macos_ax_read(const void *element, int32_t app_pid, LmxAxNode *out) {
    @autoreleasepool {
        *out = (LmxAxNode){0};
        id target = (__bridge id)element;
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return LmxAxSilent;
        NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:app_pid];
        // A page can end before its application, such as when the user left it.
        pid_t pid = lmx_ax_process(target);
        bool has_ended = pid <= 0 || (kill(pid, 0) == -1 && errno == ESRCH);
        if (!app || has_ended) return LmxAxGone;
        CFTypeRef role = NULL;
        AXError error = AXUIElementCopyAttributeValue((__bridge AXUIElementRef)target, kAXRoleAttribute, &role);
        if (role) CFRelease(role);
        if (error == kAXErrorInvalidUIElement) return LmxAxGone;
        if (!lmx_ax_succeeded(&request, error) || !lmx_ax_read_node(&request, target, app, out, NULL)) return LmxAxSilent;
        LmxAxRequest *calls = &request;
        __block id next = target;
        __block int count = 0;
        lmx_ax_place_node(out, ^bool(LmxAxNode *parent) {
            next = count++ < kLmxAxMaxParents ? lmx_copy_ax_property(calls, next, kAXParentAttribute) : nil;
            return next && lmx_ax_read_parent(calls, next, parent);
        });
        return LmxAxPresent;
    }
}

bool lmx_macos_ax_set_value(const void *element, const char *value) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return false;
        NSString *text = [NSString stringWithUTF8String:value];
        return lmx_ax_set_value(&request, (__bridge id)element, kAXValueAttribute, (__bridge CFTypeRef)text);
    }
}

bool lmx_macos_ax_set_focus(const void *element) {
    @autoreleasepool {
        LmxAxRequest request;
        return lmx_ax_begin(&request)
            && lmx_ax_set_value(&request, (__bridge id)element, kAXFocusedAttribute, kCFBooleanTrue);
    }
}

// Gives the role of an element and the address of its page, and then those of its next parent. Returns nil
// after the last one.
typedef NSString *(^LmxAxPageReader)(NSString **address);

// Returns the address of the outermost page around an element, or nil. A page can hold other ones.
static NSString *lmx_ax_outermost_page(LmxAxPageReader next) {
    NSString *outermost = nil;
    NSString *role = nil;
    NSString *address = nil;
    while ((role = next(&address))) {
        if ([role isEqualToString:@"AXWebArea"]) outermost = address;
        address = nil;
    }
    return outermost;
}

// Returns nil also when the request ended before the last parent, because a page around the found one can
// follow.
static NSString *lmx_ax_page_address(LmxAxRequest *request, id element) {
    __block id next = element;
    __block int count = 0;
    NSString *page = lmx_ax_outermost_page(^NSString *(NSString **address) {
        id present = next;
        if (!present || count++ > kLmxAxMaxParents) return nil;
        id role = lmx_copy_ax_property(request, present, kAXRoleAttribute);
        if ([role isEqual:@"AXWebArea"]) {
            id url = lmx_copy_ax_property(request, present, kAXURLAttribute);
            *address = [url isKindOfClass:NSURL.class] ? [url absoluteString] : nil;
        }
        next = lmx_copy_ax_property(request, present, kAXParentAttribute);
        return lmx_ax_text(role);
    });
    return request->ended ? nil : page;
}

char *lmx_macos_ax_page_at(int32_t app_pid, double x, double y) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return NULL;
        NSString *page = lmx_ax_page_address(&request, lmx_copy_element_at(&request, app_pid, x, y));
        return page ? lmx_dup_nsstring(page) : NULL;
    }
}

LmxAxState lmx_macos_ax_page_of(const void *element, char **address) {
    @autoreleasepool {
        *address = NULL;
        id target = (__bridge id)element;
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return LmxAxSilent;
        CFTypeRef role = NULL;
        AXError error = AXUIElementCopyAttributeValue((__bridge AXUIElementRef)target, kAXRoleAttribute, &role);
        if (role) CFRelease(role);
        if (error == kAXErrorInvalidUIElement) return LmxAxGone;
        if (error == kAXErrorCannotComplete) return LmxAxSilent;
        NSString *page = lmx_ax_page_address(&request, target);
        if (page) *address = lmx_dup_nsstring(page);
        return LmxAxPresent;
    }
}

bool lmx_macos_ax_select_all(const void *element, size_t length) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return false;
        CFRange range = CFRangeMake(0, (CFIndex)length);
        id value = CFBridgingRelease(AXValueCreate(kAXValueTypeCFRange, &range));
        if (!value) return false;
        return lmx_ax_set_value(&request, (__bridge id)element, kAXSelectedTextRangeAttribute,
                                (__bridge CFTypeRef)value);
    }
}

bool lmx_macos_ax_all_selected(const void *element, size_t length, bool *selected) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return false;
        id value = lmx_copy_ax_property(&request, (__bridge id)element, kAXSelectedTextRangeAttribute);
        CFRange range;
        if (!value || CFGetTypeID((__bridge CFTypeRef)value) != AXValueGetTypeID()
            || !AXValueGetValue((__bridge AXValueRef)value, kAXValueTypeCFRange, &range)) return false;
        *selected = range.location == 0 && range.length == (CFIndex)length;
        return true;
    }
}

bool lmx_macos_ax_range(const void *element, uint32_t *low, uint32_t *high) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!element || !lmx_ax_begin(&request)) return false;
        id min = lmx_copy_ax_property(&request, (__bridge id)element, kAXMinValueAttribute);
        id max = lmx_copy_ax_property(&request, (__bridge id)element, kAXMaxValueAttribute);
        if (![min isKindOfClass:NSNumber.class] || ![max isKindOfClass:NSNumber.class]) return false;
        if ([min doubleValue] < 0 || [max doubleValue] > UINT32_MAX) return false;
        *low = [min unsignedIntValue];
        *high = [max unsignedIntValue];
        return true;
    }
}

LmxAxNodeList lmx_macos_ax_date_parts(const void *element, int32_t pid, char **pattern) {
    @autoreleasepool {
        LmxAxNodeList result = {0};
        LmxAxRequest request;
        if (!element || !lmx_ax_begin(&request)) return result;
        NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
        if (!app) return result;
        id root = (__bridge id)element;
        *pattern = lmx_dup_nsstring(lmx_ax_text(lmx_copy_ax_property(&request, root, kAXPlaceholderValueAttribute)));
        NSMutableArray *queue = [NSMutableArray arrayWithObject:root];
        result.items = calloc(8, sizeof(LmxAxNode));
        if (!result.items) return result;
        for (NSUInteger index = 0; index < queue.count && index < 16; index++) {
            id children = lmx_copy_ax_property(&request, queue[index], kAXChildrenAttribute);
            if (![children isKindOfClass:NSArray.class]) continue;
            for (id child in children) {
                if (!lmx_ax_can_continue(&request) || result.count == 8) {
                    result.truncated = true;
                    return result;
                }
                NSString *role = lmx_ax_text(lmx_copy_ax_property(&request, child, kAXRoleAttribute));
                if ([role isEqualToString:@"AXGroup"] && queue.count < 16) [queue addObject:child];
                if (![role isEqualToString:@"AXIncrementor"] && ![role isEqualToString:@"AXStepper"]) continue;
                LmxAxNode *part = &result.items[result.count];
                if (!lmx_ax_read_node(&request, child, app, part, NULL)) continue;
                // Safari gives an unnamed period a zero-based AXValue and describes it as AM or PM.
                if (!part->title || !*part->title) {
                    NSString *description = lmx_ax_text(lmx_copy_ax_property(&request, child, kAXValueDescriptionAttribute));
                    if (description.length) {
                        // WebKit describes an unset period as PM. Its numeric value is -1.
                        if (part->value && strcmp(part->value, "-1") == 0) part->has_value = false;
                        free(part->value);
                        part->value = lmx_dup_nsstring(description);
                    }
                }
                result.count++;
            }
        }
        return result;
    }
}

bool lmx_macos_ax_inside(const void *element, const void *root) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!element || !root || !lmx_ax_begin(&request)) return false;
        id current = (__bridge id)element;
        while (current && lmx_ax_can_continue(&request)) {
            if (CFEqual((__bridge CFTypeRef)current, root)) return true;
            current = lmx_copy_ax_property(&request, current, kAXParentAttribute);
        }
        return false;
    }
}

bool lmx_macos_ax_reveal(const void *element, LmxInputPermit permit) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!element || !lmx_ax_begin(&request)) return false;
        request.permit = &permit;
        return lmx_ax_perform(&request, (__bridge id)element, CFSTR("AXScrollToVisible"));
    }
}

char *lmx_macos_ax_parent_label(const void *element) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!element || !lmx_ax_begin(&request)) return NULL;
        id parent = lmx_copy_ax_property(&request, (__bridge id)element, kAXParentAttribute);
        if (!parent) return NULL;
        NSString *title = lmx_ax_text(lmx_copy_ax_property(&request, parent, kAXTitleAttribute));
        if (!title.length) title = lmx_ax_text(lmx_copy_ax_property(&request, parent, kAXDescriptionAttribute));
        return lmx_dup_nsstring(title);
    }
}

bool lmx_macos_ax_has_focus(const void *element) {
    @autoreleasepool {
        LmxAxRequest request;
        if (!lmx_ax_begin(&request)) return false;
        id system = CFBridgingRelease(AXUIElementCreateSystemWide());
        id next = lmx_copy_ax_property(&request, system, kAXFocusedUIElementAttribute);
        for (int count = 0; next && count <= kLmxAxMaxParents; count++) {
            if (CFEqual((__bridge CFTypeRef)next, element)) return true;
            next = lmx_copy_ax_property(&request, next, kAXParentAttribute);
        }
        return false;
    }
}

// ---------------------------------------------------------------------------
// ImageIO RGBA <-> PNG/JPEG + Synthetic text image
// ---------------------------------------------------------------------------

static CGImageRef lmx_cgimage_from_rgba(const uint8_t *rgba, int32_t width, int32_t height) {
    if (!rgba || width <= 0 || height <= 0) return NULL;
    size_t byteCount = (size_t)width * (size_t)height * 4;
    NSData *data = [NSData dataWithBytes:rgba length:byteCount];
    CGDataProviderRef provider = CGDataProviderCreateWithCFData((__bridge CFDataRef)data);
    if (!provider) return NULL;
    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    CGImageRef img = CGImageCreate(
        (size_t)width, (size_t)height, 8, 32, (size_t)width * 4,
        cs, kCGBitmapByteOrderDefault | kCGImageAlphaPremultipliedLast,
        provider, NULL, false, kCGRenderingIntentDefault
    );
    CGColorSpaceRelease(cs);
    CGDataProviderRelease(provider);
    return img;
}

static LmxByteBuf lmx_encode_cgimage(CGImageRef img, CFStringRef uti, float quality) {
    LmxByteBuf out = {NULL, 0};
    if (!img) return out;
    NSMutableData *dst = [NSMutableData data];
    CGImageDestinationRef dest = CGImageDestinationCreateWithData(
        (__bridge CFMutableDataRef)dst, uti, 1, NULL
    );
    if (!dest) return out;
    NSDictionary *props = (quality > 0.0f && quality <= 1.0f)
        ? @{ (__bridge NSString *)kCGImageDestinationLossyCompressionQuality: @(quality) }
        : nil;
    CGImageDestinationAddImage(dest, img, (__bridge CFDictionaryRef)props);
    if (CGImageDestinationFinalize(dest)) {
        out = lmx_copy_nsdata(dst);
    }
    CFRelease(dest);
    return out;
}

LmxByteBuf lmx_macos_encode_rgba_to_jpeg(const uint8_t *rgba, int32_t width, int32_t height, float quality) {
    @autoreleasepool {
        CGImageRef img = lmx_cgimage_from_rgba(rgba, width, height);
        if (!img) {
            LmxByteBuf empty = {NULL, 0};
            return empty;
        }
        LmxByteBuf out = lmx_encode_cgimage(img, (__bridge CFStringRef)UTTypeJPEG.identifier, quality);
        CGImageRelease(img);
        return out;
    }
}

LmxByteBuf lmx_macos_render_synthetic_text_png(const char *text, int32_t width, int32_t height) {
    @autoreleasepool {
        LmxByteBuf empty = {NULL, 0};
        if (!text || width <= 0 || height <= 0) return empty;
        CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
        CGContextRef ctx = CGBitmapContextCreate(
            NULL, (size_t)width, (size_t)height, 8, (size_t)width * 4,
            cs, kCGBitmapByteOrderDefault | kCGImageAlphaPremultipliedLast
        );
        CGColorSpaceRelease(cs);
        if (!ctx) return empty;

        CGContextSetRGBFillColor(ctx, 1.0, 1.0, 1.0, 1.0);
        CGContextFillRect(ctx, CGRectMake(0, 0, width, height));

        NSString *nsText = [NSString stringWithUTF8String:text];
        CTFontRef font = CTFontCreateWithName(CFSTR("Helvetica-Bold"), 42.0, NULL);
        CGColorRef black = CGColorCreateGenericRGB(0.0, 0.0, 0.0, 1.0);
        NSDictionary *attrs = @{
            (__bridge NSString *)kCTFontAttributeName: (__bridge id)font,
            (__bridge NSString *)kCTForegroundColorAttributeName: (__bridge id)black,
        };
        NSAttributedString *attrStr = [[NSAttributedString alloc] initWithString:nsText ?: @"" attributes:attrs];
        CTLineRef line = CTLineCreateWithAttributedString((__bridge CFAttributedStringRef)attrStr);
        CGContextSetTextPosition(ctx, 24.0, (double)height * 0.45);
        CTLineDraw(line, ctx);
        CFRelease(line);
        CFRelease(black);
        CFRelease(font);

        CGImageRef img = CGBitmapContextCreateImage(ctx);
        CGContextRelease(ctx);
        if (!img) return empty;
        LmxByteBuf out = lmx_encode_cgimage(img, (__bridge CFStringRef)UTTypePNG.identifier, 0.0f);
        CGImageRelease(img);
        return out;
    }
}

// ---------------------------------------------------------------------------
// Real VideoToolbox zero-B-frame H.264 / HEVC 4:4:4 Encoder
// ---------------------------------------------------------------------------

typedef OSStatus (*LmxParameterSetGetter)(
    CMFormatDescriptionRef, size_t, const uint8_t **, size_t *, size_t *, int *
);

static void lmx_append_annexb_unit(NSMutableData *out, const void *bytes, size_t length) {
    static const uint8_t start_code[4] = {0, 0, 0, 1};
    [out appendBytes:start_code length:sizeof(start_code)];
    [out appendBytes:bytes length:length];
}

// Returns the parameter sets of an H.264 or an HEVC stream in Annex B form.
static NSData *lmx_parameter_sets(CMFormatDescriptionRef format, LmxParameterSetGetter get) {
    NSMutableData *sets = [NSMutableData data];
    size_t count = 0;
    if (get(format, 0, NULL, NULL, &count, NULL) != noErr) return sets;
    for (size_t i = 0; i < count; i++) {
        const uint8_t *set = NULL;
        size_t length = 0;
        if (get(format, i, &set, &length, NULL, NULL) == noErr && set && length > 0) {
            lmx_append_annexb_unit(sets, set, length);
        }
    }
    return sets;
}

static void lmx_extract_avcc_or_annexb(
    CMSampleBufferRef sampleBuffer,
    int32_t codec,
    LmxEncodedVideoFrame *outFrame
) {
    memset(outFrame, 0, sizeof(*outFrame));
    outFrame->codec = codec;

    CMTime pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer);
    outFrame->pts_us = lmx_cmtime_to_us(pts);

    bool keyframe = true;
    CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (attachments && CFArrayGetCount(attachments) > 0) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(attachments, 0);
        CFBooleanRef notSync = (CFBooleanRef)CFDictionaryGetValue(dict, kCMSampleAttachmentKey_NotSync);
        if (notSync && CFBooleanGetValue(notSync)) {
            keyframe = false;
        }
    }
    outFrame->keyframe = keyframe;

    CMFormatDescriptionRef fmt = CMSampleBufferGetFormatDescription(sampleBuffer);
    if (fmt) {
        CMVideoDimensions dims = CMVideoFormatDescriptionGetDimensions(fmt);
        outFrame->encoded_width = dims.width;
        outFrame->encoded_height = dims.height;

        if (keyframe) {
            LmxParameterSetGetter get = codec == kLmxCodecHevc444
                ? CMVideoFormatDescriptionGetHEVCParameterSetAtIndex
                : CMVideoFormatDescriptionGetH264ParameterSetAtIndex;
            outFrame->codec_config = lmx_copy_nsdata(lmx_parameter_sets(fmt, get));
        }
    }

    // Convert length-prefixed AVCC/HVCC NALUs to Annex-B start-code stream (prepend parameter sets on keyframe).
    CMBlockBufferRef source = CMSampleBufferGetDataBuffer(sampleBuffer);
    CMBlockBufferRef block = NULL;
    // A buffer can have several segments, and its data pointer covers only the first one. The call
    // copies only such a buffer.
    if (!source || CMBlockBufferCreateContiguous(
            kCFAllocatorDefault, source, kCFAllocatorDefault, NULL, 0, 0, 0, &block) != kCMBlockBufferNoErr) return;
    size_t totalLen = 0;
    char *dataPtr = NULL;
    if (CMBlockBufferGetDataPointer(block, 0, NULL, &totalLen, &dataPtr) == kCMBlockBufferNoErr && dataPtr) {
        NSMutableData *annexB = [NSMutableData dataWithCapacity:totalLen + outFrame->codec_config.len + 32];
        if (outFrame->codec_config.len > 0) {
            [annexB appendBytes:outFrame->codec_config.data length:outFrame->codec_config.len];
        }
        size_t offset = 0;
        while (offset + 4 <= totalLen) {
            uint32_t naluLen = 0;
            memcpy(&naluLen, dataPtr + offset, 4);
            naluLen = CFSwapInt32BigToHost(naluLen);
            offset += 4;
            if (naluLen == 0 || offset + naluLen > totalLen) break;
            lmx_append_annexb_unit(annexB, dataPtr + offset, naluLen);
            offset += naluLen;
        }
        outFrame->data = lmx_copy_nsdata(annexB);
    }
    CFRelease(block);
}

struct LmxVtEncoder {
    VTCompressionSessionRef session;
    int32_t width;
    int32_t height;
    int32_t codec;
    int32_t target_fps;
    int32_t bitrate_kbps;
    NSLock *lock;
    LmxEncodedVideoFrame latest;
    bool has_latest;
    bool failed; // The session reported an error for a picture.
};

static void lmx_vt_output_callback(
    void *outputCallbackRefCon,
    void *sourceFrameRefCon,
    OSStatus status,
    VTEncodeInfoFlags infoFlags,
    CMSampleBufferRef sampleBuffer
) {
    struct LmxVtEncoder *enc = (struct LmxVtEncoder *)outputCallbackRefCon;
    if (!enc) return;
    if (status != noErr) {
        [enc->lock lock];
        enc->failed = true;
        [enc->lock unlock];
        return;
    }
    if (!sampleBuffer || !CMSampleBufferDataIsReady(sampleBuffer)) return;
    LmxEncodedVideoFrame frame;
    lmx_extract_avcc_or_annexb(sampleBuffer, enc->codec, &frame);
    [enc->lock lock];
    if (enc->has_latest) {
        lmx_free_encoded_video_frame(&enc->latest);
    }
    enc->latest = frame;
    enc->has_latest = true;
    [enc->lock unlock];
}

static void lmx_vt_apply_rate(VTCompressionSessionRef session, int32_t fps, int32_t bitrate_kbps) {
    VTSessionSetProperty(session, kVTCompressionPropertyKey_ExpectedFrameRate, (__bridge CFTypeRef)@(fps));
    VTSessionSetProperty(session, kVTCompressionPropertyKey_MaxKeyFrameInterval, (__bridge CFTypeRef)@(fps * 2));
    VTSessionSetProperty(session, kVTCompressionPropertyKey_AverageBitRate, (__bridge CFTypeRef)@(bitrate_kbps * 1000));
}

static void lmx_vt_close_session(struct LmxVtEncoder *enc) {
    if (!enc->session) return;
    VTCompressionSessionInvalidate(enc->session);
    CFRelease(enc->session);
    enc->session = NULL;
}

// Opens a session for the values of `enc`. Returns false when the encoder does not have the profile
// of the codec, because another profile would not agree with the label of the pictures.
static bool lmx_vt_configure_session(struct LmxVtEncoder *enc) {
    bool hevc = (enc->codec == kLmxCodecHevc444);
    CMVideoCodecType vtCodec = hevc
        ? kCMVideoCodecType_HEVC
        : kCMVideoCodecType_H264;
    NSDictionary *encSpec = hevc
        ? @{
            (__bridge NSString *)kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: @YES,
            (__bridge NSString *)kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder: @YES,
          }
        : @{
            (__bridge NSString *)kVTVideoEncoderSpecification_EnableHardwareAcceleratedVideoEncoder: @YES,
          };
    VTCompressionSessionRef sess = NULL;
    OSStatus st = VTCompressionSessionCreate(
        kCFAllocatorDefault,
        enc->width,
        enc->height,
        vtCodec,
        (__bridge CFDictionaryRef)encSpec,
        NULL,
        NULL,
        lmx_vt_output_callback,
        enc,
        &sess
    );
    if (st != noErr || !sess) {
        return false;
    }
    // Zero B-frames, real-time low latency!
    VTSessionSetProperty(sess, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue);
    VTSessionSetProperty(sess, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse);
    lmx_vt_apply_rate(sess, enc->target_fps, enc->bitrate_kbps);
    // A player guesses the colors of a stream that does not state them. With these properties, the
    // encoder states them. It also converts a picture whose attachments state other primaries or
    // another transfer function. A picture without these two attachments must have sRGB values.
    VTSessionSetProperty(sess, kVTCompressionPropertyKey_ColorPrimaries, kCVImageBufferColorPrimaries_ITU_R_709_2);
    VTSessionSetProperty(sess, kVTCompressionPropertyKey_TransferFunction, kCVImageBufferTransferFunction_sRGB);
    VTSessionSetProperty(sess, kVTCompressionPropertyKey_YCbCrMatrix, kCVImageBufferYCbCrMatrix_ITU_R_709_2);

    CFStringRef profile = enc->codec == kLmxCodecHevc444
        ? kLmxHevc444Profile
        : kVTProfileLevel_H264_High_AutoLevel;
    enc->session = sess;
    if (VTSessionSetProperty(sess, kVTCompressionPropertyKey_ProfileLevel, profile) != noErr) {
        lmx_vt_close_session(enc);
        return false;
    }
    VTCompressionSessionPrepareToEncodeFrames(sess);
    return true;
}

LmxVtEncoder *lmx_macos_vt_encoder_create(
    int32_t width,
    int32_t height,
    int32_t codec,
    int32_t target_fps,
    int32_t bitrate_kbps
) {
    @autoreleasepool {
        if (width <= 0 || height <= 0) return NULL;
        struct LmxVtEncoder *enc = calloc(1, sizeof(struct LmxVtEncoder));
        if (!enc) return NULL;
        enc->width = (width + 1) & ~1;
        enc->height = (height + 1) & ~1;
        enc->codec = (codec == kLmxCodecHevc444) ? kLmxCodecHevc444 : kLmxCodecH264;
        enc->target_fps = target_fps > 0 ? target_fps : 30;
        enc->bitrate_kbps = bitrate_kbps > 0 ? bitrate_kbps : 4000;
        enc->lock = [[NSLock alloc] init];
        if (!lmx_vt_configure_session(enc)) {
            enc->lock = nil;
            free(enc);
            return NULL;
        }
        return enc;
    }
}

// Returns the area of a picture with the size `width` x `height` in which another picture fits completely.
// `fitted` in `pictures.rs` has the same rule for the other systems.
static CGRect lmx_fitted_area(double source_width, double source_height, int32_t width, int32_t height) {
    double scale = fmin(width / source_width, height / source_height);
    double fitted_width = fmax(round(source_width * scale), 1.0);
    double fitted_height = fmax(round(source_height * scale), 1.0);
    return CGRectMake(
        floor((width - fitted_width) / 2.0), floor((height - fitted_height) / 2.0), fitted_width, fitted_height
    );
}

// Makes a bitmap black outside of `target`, in which a picture follows.
static void lmx_fill_bars(CGContextRef context, int32_t width, int32_t height, CGRect target) {
    CGRect complete = CGRectMake(0, 0, width, height);
    if (CGRectContainsRect(target, complete)) return;
    CGContextSetRGBFillColor(context, 0.0, 0.0, 0.0, 1.0);
    CGContextFillRect(context, complete);
}

// Returns a picture with the size `dstW` x `dstH` that shows `img` in `target`, and black around it.
static CVPixelBufferRef lmx_pixelbuffer_from_cgimage(CGImageRef img, int32_t dstW, int32_t dstH, CGRect target) {
    if (!img || dstW <= 0 || dstH <= 0) return NULL;
    NSDictionary *attrs = @{
        (__bridge NSString *)kCVPixelBufferCGImageCompatibilityKey: @YES,
        (__bridge NSString *)kCVPixelBufferCGBitmapContextCompatibilityKey: @YES,
        (__bridge NSString *)kCVPixelBufferIOSurfacePropertiesKey: @{},
    };
    CVPixelBufferRef pb = NULL;
    if (CVPixelBufferCreate(
            kCFAllocatorDefault, (size_t)dstW, (size_t)dstH,
            kCVPixelFormatType_32BGRA, (__bridge CFDictionaryRef)attrs, &pb) != kCVReturnSuccess || !pb) {
        return NULL;
    }
    CVPixelBufferLockBaseAddress(pb, 0);
    void *base = CVPixelBufferGetBaseAddress(pb);
    size_t bpr = CVPixelBufferGetBytesPerRow(pb);
    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    CGContextRef ctx = CGBitmapContextCreate(
        base, (size_t)dstW, (size_t)dstH, 8, bpr, cs,
        kCGBitmapByteOrder32Little | kCGImageAlphaPremultipliedFirst
    );
    CGColorSpaceRelease(cs);
    if (ctx) {
        lmx_fill_bars(ctx, dstW, dstH, target);
        CGContextDrawImage(ctx, target, img);
        CGContextRelease(ctx);
    }
    CVPixelBufferUnlockBaseAddress(pb, 0);
    return pb;
}

// Encodes a picture with the present session. A session that fails is closed.
static bool lmx_vt_encode_in_session(
    struct LmxVtEncoder *enc,
    CVPixelBufferRef pb,
    int64_t pts_us,
    bool force_keyframe,
    LmxEncodedVideoFrame *out_frame
) {
    NSDictionary *frameProps = force_keyframe
        ? @{ (__bridge NSString *)kVTEncodeFrameOptionKey_ForceKeyFrame: @YES }
        : nil;
    CMTime pts = CMTimeMake(pts_us, 1000000);
    CMTime dur = CMTimeMake(1, enc->target_fps > 0 ? enc->target_fps : 30);

    [enc->lock lock];
    if (enc->has_latest) {
        lmx_free_encoded_video_frame(&enc->latest);
        enc->has_latest = false;
    }
    enc->failed = false;
    [enc->lock unlock];

    OSStatus st = VTCompressionSessionEncodeFrame(
        enc->session, pb, pts, dur, (__bridge CFDictionaryRef)frameProps, NULL, NULL
    );
    if (st == noErr) VTCompressionSessionCompleteFrames(enc->session, pts);

    bool ok = false;
    [enc->lock lock];
    bool failed = st != noErr || enc->failed;
    if (!failed && enc->has_latest && enc->latest.data.len > 0) {
        *out_frame = enc->latest;
        memset(&enc->latest, 0, sizeof(enc->latest));
        enc->has_latest = false;
        ok = true;
    }
    [enc->lock unlock];
    if (failed) lmx_vt_close_session(enc);
    return ok;
}

// Encodes a picture. A keyframe carries a JPEG of it when `emit_still_jpeg` is set.
//
// A session can fail at any time, such as after a crash of the encoder service of macOS. A new one
// then gets the same picture, and its first picture is a keyframe.
static bool lmx_vt_encode_pixelbuffer(
    struct LmxVtEncoder *enc,
    CVPixelBufferRef pb,
    int64_t pts_us,
    bool force_keyframe,
    bool emit_still_jpeg,
    LmxEncodedVideoFrame *out_frame
) {
    if (!enc || !pb || !out_frame) return false;
    bool ok = false;
    for (int attempt = 0; attempt < 2 && !ok; attempt++) {
        if (!enc->session && !lmx_vt_configure_session(enc)) return false;
        ok = lmx_vt_encode_in_session(enc, pb, pts_us, force_keyframe, out_frame);
        // The encoder dropped the picture, and its session still works.
        if (enc->session) break;
    }

    if (ok && emit_still_jpeg && out_frame->keyframe) {
        CGImageRef stillImg = NULL;
        if (VTCreateCGImageFromCVPixelBuffer(pb, NULL, &stillImg) == noErr && stillImg != NULL) {
            out_frame->still_jpeg = lmx_encode_cgimage(stillImg, (__bridge CFStringRef)UTTypeJPEG.identifier, 0.85f);
            CGImageRelease(stillImg);
        }
    }
    return ok;
}

bool lmx_macos_vt_encoder_transcode_jpeg(
    LmxVtEncoder *enc,
    const uint8_t *jpeg,
    size_t jpeg_len,
    int64_t pts_us,
    bool force_keyframe,
    int32_t fit_width,
    int32_t fit_height,
    LmxEncodedVideoFrame *out_frame
) {
    @autoreleasepool {
        if (!enc || !jpeg || jpeg_len == 0 || !out_frame) return false;
        NSData *data = [NSData dataWithBytes:jpeg length:jpeg_len];
        CGImageSourceRef src = CGImageSourceCreateWithData((__bridge CFDataRef)data, NULL);
        if (!src) return false;
        CGImageRef img = CGImageSourceCreateImageAtIndex(src, 0, NULL);
        CFRelease(src);
        if (!img) return false;
        bool has_size = fit_width > 0 && fit_height > 0;
        // H.264 needs an even size. A picture with its own size fills it, so it gets no bar of one pixel.
        int32_t iw = ((has_size ? fit_width : (int32_t)CGImageGetWidth(img)) + 1) & ~1;
        int32_t ih = ((has_size ? fit_height : (int32_t)CGImageGetHeight(img)) + 1) & ~1;
        if (iw <= 0 || ih <= 0) {
            CGImageRelease(img);
            return false;
        }
        if (iw != enc->width || ih != enc->height) {
            lmx_vt_close_session(enc);
            enc->width = iw;
            enc->height = ih;
        }
        CGRect target = has_size
            ? lmx_fitted_area((double)CGImageGetWidth(img), (double)CGImageGetHeight(img), iw, ih)
            : CGRectMake(0, 0, iw, ih);
        CVPixelBufferRef pb = lmx_pixelbuffer_from_cgimage(img, iw, ih, target);
        CGImageRelease(img);
        if (!pb) return false;
        bool ok = lmx_vt_encode_pixelbuffer(enc, pb, pts_us, force_keyframe, false, out_frame);
        CVPixelBufferRelease(pb);
        return ok;
    }
}

void lmx_macos_vt_encoder_destroy(LmxVtEncoder *enc) {
    if (!enc) return;
    lmx_vt_close_session(enc);
    if (enc->has_latest) {
        lmx_free_encoded_video_frame(&enc->latest);
    }
    enc->lock = nil;
    free(enc);
}

// ---------------------------------------------------------------------------
// Real AudioToolbox Opus Encoder
// ---------------------------------------------------------------------------

typedef struct {
    AudioConverterRef converter;
    int32_t sample_rate;
    int32_t channels;
    const float *pending_pcm;
    size_t pending_frames;
    size_t consumed_frames;
    size_t carried_frames; // The converter has these frames, and no packet holds them yet.
} LmxOpusEncoder;

// The result of the input callback when the next buffer has not arrived yet. No packet with `noErr`
// would end the stream.
static const OSStatus kLmxOpusNeedsInput = 'more';

static OSStatus lmx_opus_input_proc(
    AudioConverterRef inAudioConverter,
    UInt32 *ioNumberDataPackets,
    AudioBufferList *ioData,
    AudioStreamPacketDescription **outDataPacketDescription,
    void *inUserData
) {
    LmxOpusEncoder *enc = (LmxOpusEncoder *)inUserData;
    size_t remaining = enc->pending_frames > enc->consumed_frames
        ? enc->pending_frames - enc->consumed_frames
        : 0;
    if (remaining == 0) {
        *ioNumberDataPackets = 0;
        return kLmxOpusNeedsInput;
    }
    UInt32 toProvide = (UInt32)remaining;
    if (toProvide > *ioNumberDataPackets) {
        toProvide = *ioNumberDataPackets;
    }
    ioData->mNumberBuffers = 1;
    ioData->mBuffers[0].mNumberChannels = (UInt32)enc->channels;
    ioData->mBuffers[0].mData = (void *)(enc->pending_pcm + enc->consumed_frames * (size_t)enc->channels);
    ioData->mBuffers[0].mDataByteSize = toProvide * (UInt32)enc->channels * (UInt32)sizeof(float);
    enc->consumed_frames += toProvide;
    *ioNumberDataPackets = toProvide;
    return noErr;
}

static LmxOpusEncoder *lmx_opus_encoder_create(int32_t sr, int32_t ch, int32_t bitrate_bps) {
    AudioStreamBasicDescription inDesc;
    memset(&inDesc, 0, sizeof(inDesc));
    inDesc.mSampleRate = (Float64)sr;
    inDesc.mFormatID = kAudioFormatLinearPCM;
    inDesc.mFormatFlags = kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked;
    inDesc.mBitsPerChannel = 32;
    inDesc.mChannelsPerFrame = (UInt32)ch;
    inDesc.mBytesPerFrame = (UInt32)(ch * 4);
    inDesc.mFramesPerPacket = 1;
    inDesc.mBytesPerPacket = inDesc.mBytesPerFrame;

    AudioStreamBasicDescription outDesc;
    memset(&outDesc, 0, sizeof(outDesc));
    outDesc.mSampleRate = (Float64)sr;
    outDesc.mFormatID = kAudioFormatOpus;
    outDesc.mChannelsPerFrame = (UInt32)ch;
    outDesc.mFramesPerPacket = (UInt32)(sr / 50); // 20 ms Opus frame (960 @ 48 kHz)

    AudioConverterRef conv = NULL;
    if (AudioConverterNew(&inDesc, &outDesc, &conv) != noErr || !conv) {
        return NULL;
    }
    UInt32 br = (UInt32)bitrate_bps;
    AudioConverterSetProperty(conv, kAudioConverterEncodeBitRate, sizeof(br), &br);

    LmxOpusEncoder *enc = calloc(1, sizeof(LmxOpusEncoder));
    if (!enc) {
        AudioConverterDispose(conv);
        return NULL;
    }
    enc->converter = conv;
    enc->sample_rate = sr;
    enc->channels = ch;
    return enc;
}

// Encodes the frames of one buffer, and gives each packet of 20 ms that is complete. The converter
// keeps the rest for the next buffer, so a buffer can have any length.
static void lmx_opus_encode(
    LmxOpusEncoder *enc,
    const float *interleaved_pcm,
    size_t frame_count,
    int64_t pts_us,
    void (^emit)(LmxEncodedAudioFrame frame)
) {
    enc->pending_pcm = interleaved_pcm;
    enc->pending_frames = frame_count;
    enc->consumed_frames = 0;
    // The carried frames are older than this buffer.
    int64_t packet_pts_us = pts_us - (int64_t)enc->carried_frames * 1000000 / enc->sample_rate;
    size_t packet_frames = (size_t)enc->sample_rate / 50;
    enc->carried_frames += frame_count;

    for (;;) {
        uint8_t data[4096];
        AudioBufferList abl;
        abl.mNumberBuffers = 1;
        abl.mBuffers[0].mNumberChannels = (UInt32)enc->channels;
        abl.mBuffers[0].mData = data;
        abl.mBuffers[0].mDataByteSize = sizeof(data);
        UInt32 packets = 1;
        AudioStreamPacketDescription packet = {0};
        OSStatus status = AudioConverterFillComplexBuffer(
            enc->converter, lmx_opus_input_proc, enc, &packets, &abl, &packet
        );
        if (packets == 0 || packet.mDataByteSize == 0) break;
        emit((LmxEncodedAudioFrame){
            .pts_us = packet_pts_us,
            .sample_rate = enc->sample_rate,
            .channels = enc->channels,
            .opus_data = lmx_copy_bytes(data + packet.mStartOffset, packet.mDataByteSize),
        });
        packet_pts_us += 20000;
        enc->carried_frames -= enc->carried_frames < packet_frames ? enc->carried_frames : packet_frames;
        if (status != noErr) break;
    }
}

static void lmx_opus_encoder_destroy(LmxOpusEncoder *enc) {
    if (!enc) return;
    AudioConverterDispose(enc->converter);
    free(enc);
}

// ---------------------------------------------------------------------------
// Real AVAssetReader fMP4/MP4 Decoder + Synthetic MP4 Writer for Tests
// ---------------------------------------------------------------------------

// Returns the first video track of a recording, or nil.
static AVAssetTrack *lmx_video_track(AVAsset *asset) {
    __block NSArray<AVAssetTrack *> *tracks = nil;
    dispatch_semaphore_t loaded = dispatch_semaphore_create(0);
    [asset loadTracksWithMediaType:AVMediaTypeVideo completionHandler:^(NSArray<AVAssetTrack *> *found, __unused NSError *error) {
        tracks = found;
        dispatch_semaphore_signal(loaded);
    }];
    dispatch_semaphore_wait(loaded, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC)));
    return tracks.firstObject;
}

LmxDecodedStillList lmx_macos_decode_mp4_frames(
    const char *mp4_path,
    int64_t start_offset_ms,
    int32_t max_frames,
    int32_t target_fps,
    int64_t limit_ms
) {
    @autoreleasepool {
        LmxDecodedStillList out = {.failed = true};
        if (limit_ms <= 0) return out;
        uint64_t deadline_ns = clock_gettime_nsec_np(CLOCK_UPTIME_RAW) + (uint64_t)limit_ms * NSEC_PER_MSEC;
        NSString *pathStr = [NSString stringWithUTF8String:mp4_path];
        NSURL *url = [NSURL fileURLWithPath:pathStr];
        AVURLAsset *asset = [AVURLAsset URLAssetWithURL:url options:@{AVURLAssetPreferPreciseDurationAndTimingKey: @YES}];

        // Use AVAssetImageGenerator for exact single-frame seek (target_fps == 0) or AVAssetReader for paced sequences.
        int32_t limit = max_frames <= 0 ? 1 : (max_frames > 30 ? 30 : max_frames);
        if (target_fps == 0) {
            AVAssetImageGenerator *gen = [AVAssetImageGenerator assetImageGeneratorWithAsset:asset];
            gen.appliesPreferredTrackTransform = YES;
            gen.requestedTimeToleranceBefore = kCMTimeZero;
            gen.requestedTimeToleranceAfter = kCMTimeZero;
            CMTime target = CMTimeMake(start_offset_ms, 1000);
            CMTime actual = kCMTimeZero;
            NSError *err = nil;
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
            CGImageRef img = [gen copyCGImageAtTime:target actualTime:&actual error:&err];
#pragma clang diagnostic pop
            if (!img) {
                // A time after the end has no picture, and only an earlier one means a damaged file.
                AVAssetTrack *track = lmx_video_track(asset);
                out.failed = !track || CMTimeCompare(target, CMTimeRangeGetEnd(track.timeRange)) < 0;
                return out;
            }
            LmxByteBuf jpg = lmx_encode_cgimage(img, (__bridge CFStringRef)UTTypeJPEG.identifier, 0.85f);
            CGImageRelease(img);
            if (jpg.len > 0) {
                out.frames = (LmxDecodedStillFrame *)calloc(1, sizeof(LmxDecodedStillFrame));
                out.frames[0].offset_ms = CMTIME_IS_VALID(actual)
                    ? lmx_cmtime_to_ms(actual)
                    : start_offset_ms;
                out.frames[0].jpeg_data = jpg;
                out.count = 1;
                out.failed = false;
            }
            return out;
        }

        // Paced multi-frame decode using AVAssetReader + VideoToolbox hardware decoding.
        AVAssetTrack *track = lmx_video_track(asset);
        if (!track) return out;

        NSError *readerErr = nil;
        AVAssetReader *reader = [[AVAssetReader alloc] initWithAsset:asset error:&readerErr];
        if (!reader || readerErr != nil) return out;

        NSDictionary *outSettings = @{
            (__bridge NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_32BGRA)
        };
        AVAssetReaderTrackOutput *trackOut = [AVAssetReaderTrackOutput assetReaderTrackOutputWithTrack:track outputSettings:outSettings];
        trackOut.alwaysCopiesSampleData = NO;
        if (![reader canAddOutput:trackOut]) return out;
        [reader addOutput:trackOut];
        // The reader gives the start of the range to the frame that is on the screen then. One
        // millisecond earlier, that frame is before the first one that the caller wants.
        CMTime start = CMTimeMake(start_offset_ms > 0 ? start_offset_ms - 1 : 0, 1000);
        reader.timeRange = CMTimeRangeMake(start, kCMTimePositiveInfinity);
        if (![reader startReading]) return out;

        int64_t stepMs = 1000 / target_fps;
        if (stepMs < 33) stepMs = 33;
        int64_t nextDueMs = start_offset_ms;

        out.frames = (LmxDecodedStillFrame *)calloc((size_t)limit, sizeof(LmxDecodedStillFrame));
        bool ended = false;
        while (out.count < (size_t)limit) {
            // The caller asks for the rest from the last frame of this page.
            ended = clock_gettime_nsec_np(CLOCK_UPTIME_RAW) >= deadline_ns;
            if (ended) break;
            CMSampleBufferRef sb = [trackOut copyNextSampleBuffer];
            if (!sb) break;
            CMTime pts = CMSampleBufferGetPresentationTimeStamp(sb);
            int64_t ptsMs = CMTIME_IS_VALID(pts) ? lmx_cmtime_to_ms(pts) : nextDueMs;
            CVImageBufferRef pb = CMSampleBufferGetImageBuffer(sb);
            CGImageRef cgImg = NULL;
            if (ptsMs >= nextDueMs && pb && VTCreateCGImageFromCVPixelBuffer(pb, NULL, &cgImg) == noErr) {
                LmxByteBuf jpg = lmx_encode_cgimage(cgImg, (__bridge CFStringRef)UTTypeJPEG.identifier, 0.85f);
                CGImageRelease(cgImg);
                if (jpg.len > 0) {
                    out.frames[out.count].offset_ms = ptsMs;
                    out.frames[out.count].jpeg_data = jpg;
                    out.count++;
                    nextDueMs = ptsMs + stepMs;
                }
            }
            CFRelease(sb);
        }
        // The reader also returns no sample at a damaged part of the file. Only its status tells the
        // end of the recording from it.
        out.failed = ended || reader.status == AVAssetReaderStatusFailed;
        [reader cancelReading];
        return out;
    }
}

bool lmx_macos_write_synthetic_mp4(
    const char *mp4_path,
    int32_t width,
    int32_t height,
    int32_t frame_count,
    int32_t fps
) {
    @autoreleasepool {
        if (!mp4_path || width <= 0 || height <= 0 || frame_count <= 0 || fps <= 0) return false;
        NSString *pathStr = [NSString stringWithUTF8String:mp4_path];
        [[NSFileManager defaultManager] removeItemAtPath:pathStr error:nil];
        NSURL *url = [NSURL fileURLWithPath:pathStr];

        NSError *err = nil;
        AVAssetWriter *writer = [AVAssetWriter assetWriterWithURL:url fileType:AVFileTypeMPEG4 error:&err];
        if (!writer || err != nil) return false;

        NSDictionary *settings = @{
            AVVideoCodecKey: AVVideoCodecTypeH264,
            AVVideoWidthKey: @(width),
            AVVideoHeightKey: @(height),
        };
        AVAssetWriterInput *input = [AVAssetWriterInput assetWriterInputWithMediaType:AVMediaTypeVideo outputSettings:settings];
        input.expectsMediaDataInRealTime = NO;

        NSDictionary *pbAttrs = @{
            (__bridge NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_32BGRA),
            (__bridge NSString *)kCVPixelBufferWidthKey: @(width),
            (__bridge NSString *)kCVPixelBufferHeightKey: @(height),
        };
        AVAssetWriterInputPixelBufferAdaptor *adaptor =
            [AVAssetWriterInputPixelBufferAdaptor assetWriterInputPixelBufferAdaptorWithAssetWriterInput:input
                                                                             sourcePixelBufferAttributes:pbAttrs];
        [writer addInput:input];
        if (![writer startWriting]) return false;
        [writer startSessionAtSourceTime:kCMTimeZero];

        for (int32_t f = 0; f < frame_count; f++) {
            while (!input.readyForMoreMediaData) {
                if (writer.status != AVAssetWriterStatusWriting) return false;
                usleep(1000);
            }
            CVPixelBufferRef pb = NULL;
            if (CVPixelBufferPoolCreatePixelBuffer(kCFAllocatorDefault, adaptor.pixelBufferPool, &pb) != kCVReturnSuccess || !pb) {
                return false;
            }
            CVPixelBufferLockBaseAddress(pb, 0);
            uint8_t *base = (uint8_t *)CVPixelBufferGetBaseAddress(pb);
            size_t bpr = CVPixelBufferGetBytesPerRow(pb);
            uint8_t tone = (uint8_t)((f * 40 + 30) & 0xFF);
            for (int32_t y = 0; y < height; y++) {
                uint8_t *row = base + (size_t)y * bpr;
                for (int32_t x = 0; x < width; x++) {
                    row[x * 4 + 0] = tone;
                    row[x * 4 + 1] = (uint8_t)((x + tone) & 0xFF);
                    row[x * 4 + 2] = (uint8_t)((y + tone) & 0xFF);
                    row[x * 4 + 3] = 255;
                }
            }
            CVPixelBufferUnlockBaseAddress(pb, 0);
            CMTime pts = CMTimeMake(f, fps);
            BOOL appended = [adaptor appendPixelBuffer:pb withPresentationTime:pts];
            CVPixelBufferRelease(pb);
            if (!appended) return false;
        }
        [input markAsFinished];
        dispatch_semaphore_t done = dispatch_semaphore_create(0);
        [writer finishWritingWithCompletionHandler:^{
            dispatch_semaphore_signal(done);
        }];
        dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC)));
        return writer.status == AVAssetWriterStatusCompleted;
    }
}

// ---------------------------------------------------------------------------
// Real ScreenCaptureKit Live Stream + Separate Recording Encoder + Opus Audio
// ---------------------------------------------------------------------------

@interface LmxStreamDelegate : NSObject <SCStreamOutput, SCStreamDelegate>
@property (nonatomic, assign) struct LmxCaptureStream *owner;
// ScreenCaptureKit reports a stop on a queue of its own, so this value never goes through `owner`.
@property (atomic, assign) int64_t stopCode;
@end

struct LmxCaptureStream {
    SCStream *sc_stream;
    LmxStreamDelegate *delegate;
    dispatch_queue_t sample_queue;
    uint32_t cg_display_id;
    int32_t codec;
    int32_t target_fps;
    int32_t bitrate_kbps;
    bool capture_audio;

    LmxVtEncoder *live_encoder;
    LmxVtEncoder *recording_encoder;
    LmxOpusEncoder *opus_encoder;
    bool recording_active;
    bool rec_need_idr;
    int32_t recording_keyframe_ms;
    int32_t recording_width; // The size of each recorded picture, or 0 for the size of the captured one.
    int32_t recording_height;
    int64_t last_recording_keyframe_us;
    atomic_bool stopping;
    atomic_bool allow_live_encode;
    atomic_bool force_live_keyframe;
    atomic_bool new_video_damage;
    atomic_int picture_state; // An LmxPictureState.
    CVPixelBufferRef last_live_buffer;
    int64_t last_live_pts_us;
    int64_t last_live_captured_unix_us;
    int64_t live_due_us; // The time from which the live encoder accepts the next picture.
    float jpeg_quality;
    bool live_frame_pending;
    atomic_uint live_queue_depth;
    atomic_uint rec_queue_depth;

    NSLock *queue_lock;
    NSMutableArray<NSValue *> *live_video_queue;
    NSMutableArray<NSValue *> *rec_video_queue;
    NSMutableArray<NSValue *> *audio_queue;
};

static void lmx_push_video_frame_no_evict(
    NSMutableArray<NSValue *> *q,
    NSLock *lock,
    atomic_uint *depth_counter,
    LmxEncodedVideoFrame frame
) {
    LmxEncodedVideoFrame *heap = (LmxEncodedVideoFrame *)malloc(sizeof(LmxEncodedVideoFrame));
    if (!heap) {
        lmx_free_encoded_video_frame(&frame);
        return;
    }
    *heap = frame;
    [lock lock];
    [q addObject:[NSValue valueWithPointer:heap]];
    atomic_store(depth_counter, (unsigned int)q.count);
    [lock unlock];
}

static bool lmx_pop_video_frame(
    NSMutableArray<NSValue *> *q,
    NSLock *lock,
    atomic_uint *depth_counter,
    LmxEncodedVideoFrame *out_frame
) {
    if (!out_frame) return false;
    [lock lock];
    if (q.count == 0) {
        atomic_store(depth_counter, 0u);
        [lock unlock];
        return false;
    }
    LmxEncodedVideoFrame *heap = (LmxEncodedVideoFrame *)q.firstObject.pointerValue;
    [q removeObjectAtIndex:0];
    atomic_store(depth_counter, (unsigned int)q.count);
    [lock unlock];
    *out_frame = *heap;
    free(heap);
    return true;
}

static void lmx_drain_video_queue(NSMutableArray<NSValue *> *q, NSLock *lock, atomic_uint *depth_counter) {
    LmxEncodedVideoFrame frame;
    while (lmx_pop_video_frame(q, lock, depth_counter, &frame)) lmx_free_encoded_video_frame(&frame);
}

static bool lmx_pop_audio_frame(NSMutableArray<NSValue *> *q, NSLock *lock, LmxEncodedAudioFrame *out_frame) {
    [lock lock];
    LmxEncodedAudioFrame *heap = (LmxEncodedAudioFrame *)q.firstObject.pointerValue;
    if (heap) [q removeObjectAtIndex:0];
    [lock unlock];
    if (!heap) return false;
    *out_frame = *heap;
    free(heap);
    return true;
}

static void lmx_drain_audio_queue(NSMutableArray<NSValue *> *q, NSLock *lock) {
    LmxEncodedAudioFrame frame;
    while (lmx_pop_audio_frame(q, lock, &frame)) lmx_free_encoded_audio_frame(&frame);
}

static void lmx_push_audio_frame(NSMutableArray<NSValue *> *q, NSLock *lock, LmxEncodedAudioFrame frame) {
    LmxEncodedAudioFrame *heap = (LmxEncodedAudioFrame *)malloc(sizeof(LmxEncodedAudioFrame));
    if (!heap) {
        lmx_free_encoded_audio_frame(&frame);
        return;
    }
    *heap = frame;
    [lock lock];
    while (q.count >= 32) {
        LmxEncodedAudioFrame *old = (LmxEncodedAudioFrame *)q.firstObject.pointerValue;
        [q removeObjectAtIndex:0];
        lmx_free_encoded_audio_frame(old);
        free(old);
    }
    [q addObject:[NSValue valueWithPointer:heap]];
    [lock unlock];
}

// Copies the first two channels of an audio buffer as interleaved stereo. A mono source gives both.
// Supports float32 and int16 samples, planar or interleaved. The result must be freed.
static float *lmx_copy_stereo_pcm(CMSampleBufferRef sampleBuffer, size_t *frame_count) {
    CMFormatDescriptionRef fmtDesc = CMSampleBufferGetFormatDescription(sampleBuffer);
    const AudioStreamBasicDescription *asbd = fmtDesc
        ? CMAudioFormatDescriptionGetStreamBasicDescription(fmtDesc)
        : NULL;
    if (!asbd || asbd->mChannelsPerFrame == 0) return NULL;
    bool is_float = (asbd->mFormatFlags & kAudioFormatFlagIsFloat) != 0 && asbd->mBitsPerChannel == 32;
    bool is_int16 = (asbd->mFormatFlags & kAudioFormatFlagIsSignedInteger) != 0 && asbd->mBitsPerChannel == 16;
    bool is_planar = (asbd->mFormatFlags & kAudioFormatFlagIsNonInterleaved) != 0;
    if (!is_float && !is_int16) return NULL;

    size_t ablSize = 0;
    if (CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
            sampleBuffer, &ablSize, NULL, 0, NULL, NULL, 0, NULL) != noErr) return NULL;
    AudioBufferList *abl = (AudioBufferList *)malloc(ablSize);
    CMBlockBufferRef retainedBlock = NULL;
    float *stereo = NULL;
    if (abl && CMSampleBufferGetAudioBufferListWithRetainedBlockBuffer(
            sampleBuffer, NULL, abl, ablSize, kCFAllocatorDefault, kCFAllocatorDefault,
            kCMSampleBufferFlag_AudioBufferList_Assure16ByteAlignment, &retainedBlock) == noErr
        && abl->mNumberBuffers > 0) {
        size_t sample_size = is_float ? sizeof(float) : sizeof(int16_t);
        // The distance between two samples of a channel.
        size_t stride = is_planar ? 1 : asbd->mChannelsPerFrame;
        const uint8_t *channels[2];
        size_t frames = (size_t)CMSampleBufferGetNumSamples(sampleBuffer);
        for (size_t i = 0; i < 2; i++) {
            size_t channel = i < asbd->mChannelsPerFrame ? i : 0;
            const AudioBuffer *buffer = &abl->mBuffers[is_planar && channel < abl->mNumberBuffers ? channel : 0];
            channels[i] = (const uint8_t *)buffer->mData + (is_planar ? 0 : channel * sample_size);
            // The buffer of each channel has a size of its own.
            size_t available = buffer->mData ? buffer->mDataByteSize / (stride * sample_size) : 0;
            if (available < frames) frames = available;
        }
        if (frames > 0) stereo = (float *)malloc(frames * 2 * sizeof(float));
        for (size_t i = 0; stereo && i < frames * 2; i++) {
            const uint8_t *sample = channels[i % 2] + i / 2 * stride * sample_size;
            stereo[i] = is_float ? *(const float *)sample : (float)*(const int16_t *)sample / 32768.0f;
        }
        *frame_count = frames;
    }
    if (retainedBlock) CFRelease(retainedBlock);
    free(abl);
    return stereo;
}

// Returns the time from which the live encoder takes the next picture, after it took one at `now_us`.
//
// The capture has the same rate, and each picture comes a little early or late. The schedule
// continues from the last time and not from the last picture, so a late picture does not make the
// next one too early. After an idle time, it starts again at the present one.
static int64_t lmx_next_live_due(int64_t due_us, int32_t fps, int64_t now_us) {
    int64_t next_us = due_us + 1000000 / fps;
    return next_us > now_us ? next_us : now_us;
}

// Returns the complete picture in the size `width` x `height`, with black bars when it has another shape.
// Returns `buffer` itself when it has this size. The encoder could also scale a picture, but its filter
// drops lines of one pixel, such as thin text.
static CVPixelBufferRef lmx_copy_fitted_buffer(CVPixelBufferRef buffer, int32_t width, int32_t height) CF_RETURNS_RETAINED;
static CVPixelBufferRef lmx_copy_fitted_buffer(CVPixelBufferRef buffer, int32_t width, int32_t height) {
    double source_width = (double)CVPixelBufferGetWidth(buffer);
    double source_height = (double)CVPixelBufferGetHeight(buffer);
    if (source_width == width && source_height == height) return CVPixelBufferRetain(buffer);
    CGRect target = lmx_fitted_area(source_width, source_height, width, height);
    CGImageRef image = NULL;
    CVPixelBufferRef scaled = NULL;
    NSDictionary *attributes = @{(__bridge NSString *)kCVPixelBufferIOSurfacePropertiesKey: @{}};
    if (VTCreateCGImageFromCVPixelBuffer(buffer, NULL, &image) != noErr || !image) return NULL;
    if (CVPixelBufferCreate(
            kCFAllocatorDefault, (size_t)width, (size_t)height, kCVPixelFormatType_32BGRA,
            (__bridge CFDictionaryRef)attributes, &scaled) == kCVReturnSuccess) {
        CVPixelBufferLockBaseAddress(scaled, 0);
        CGContextRef context = CGBitmapContextCreate(
            CVPixelBufferGetBaseAddress(scaled), (size_t)width, (size_t)height, 8,
            CVPixelBufferGetBytesPerRow(scaled), CGImageGetColorSpace(image),
            kCGBitmapByteOrder32Little | kCGImageAlphaNoneSkipFirst
        );
        if (context) {
            lmx_fill_bars(context, width, height, target);
            CGContextSetInterpolationQuality(context, kCGInterpolationMedium);
            CGContextDrawImage(context, target, image);
            CGContextRelease(context);
        }
        CVPixelBufferUnlockBaseAddress(scaled, 0);
        // The scaled picture has the color space of the original one.
        CVBufferPropagateAttachments(buffer, scaled);
        if (!context) {
            CVPixelBufferRelease(scaled);
            scaled = NULL;
        }
    }
    CGImageRelease(image);
    return scaled;
}

static int32_t lmx_even_width(CVPixelBufferRef buffer) {
    return ((int32_t)CVPixelBufferGetWidth(buffer) + 1) & ~1;
}

static int32_t lmx_even_height(CVPixelBufferRef buffer) {
    return ((int32_t)CVPixelBufferGetHeight(buffer) + 1) & ~1;
}

static bool lmx_encode_jpeg_buffer(
    struct LmxCaptureStream *owner,
    CVPixelBufferRef buffer,
    int64_t pts_us,
    LmxEncodedVideoFrame *frame
) {
    CGImageRef image = NULL;
    if (VTCreateCGImageFromCVPixelBuffer(buffer, NULL, &image) != noErr || !image) return false;
    frame->data = lmx_encode_cgimage(image, (__bridge CFStringRef)UTTypeJPEG.identifier, owner->jpeg_quality);
    frame->codec = kLmxCodecJpeg;
    frame->keyframe = true;
    frame->encoded_width = (int32_t)CGImageGetWidth(image);
    frame->encoded_height = (int32_t)CGImageGetHeight(image);
    frame->pts_us = pts_us;
    CGImageRelease(image);
    return frame->data.len > 0;
}

// Encodes a picture for the viewers, in its own size.
static bool lmx_encode_live_buffer(
    struct LmxCaptureStream *owner,
    CVPixelBufferRef buffer,
    int64_t pts_us,
    LmxEncodedVideoFrame *frame
) {
    if (owner->codec == kLmxCodecJpeg) {
        return lmx_encode_jpeg_buffer(owner, buffer, pts_us, frame);
    }
    if (owner->codec != kLmxCodecH264 && owner->codec != kLmxCodecHevc444) return false;
    int32_t width = lmx_even_width(buffer);
    int32_t height = lmx_even_height(buffer);
    if (!owner->live_encoder || owner->live_encoder->width != width || owner->live_encoder->height != height) {
        lmx_macos_vt_encoder_destroy(owner->live_encoder);
        owner->live_encoder = lmx_macos_vt_encoder_create(width, height, owner->codec, owner->target_fps, owner->bitrate_kbps);
    }
    if (!owner->live_encoder) {
        // Fall back to JPEG so a stream on a Mac without the requested encoder still delivers frames.
        return lmx_encode_jpeg_buffer(owner, buffer, pts_us, frame);
    }
    bool force_keyframe = atomic_exchange(&owner->force_live_keyframe, false);
    if (lmx_vt_encode_pixelbuffer(owner->live_encoder, buffer, pts_us, force_keyframe, false, frame)) return true;
    atomic_store(&owner->force_live_keyframe, true);
    return false;
}

// Encodes while the sample queue owns the supplied buffer and transport credit is available.
static bool lmx_submit_live_buffer(
    struct LmxCaptureStream *owner,
    CVPixelBufferRef buffer,
    int64_t pts_us,
    int64_t captured_unix_us
) {
    if (!atomic_load(&owner->allow_live_encode) ||
        atomic_load(&owner->live_queue_depth) >= kLmxMaxLiveQueueDepth) return false;
    int64_t now_us = lmx_cmtime_to_us(CMClockGetTime(CMClockGetHostTimeClock()));
    if (now_us < owner->live_due_us) return false;

    LmxEncodedVideoFrame frame = {0};
    if (!lmx_encode_live_buffer(owner, buffer, pts_us, &frame)) return false;
    frame.captured_unix_us = captured_unix_us;
    owner->live_due_us = lmx_next_live_due(owner->live_due_us, owner->target_fps, now_us);
    lmx_push_video_frame_no_evict(owner->live_video_queue, owner->queue_lock, &owner->live_queue_depth, frame);
    return true;
}

static void lmx_clear_last_live_buffer(struct LmxCaptureStream *stream) {
    if (stream->last_live_buffer) {
        CVPixelBufferRelease(stream->last_live_buffer);
        stream->last_live_buffer = NULL;
    }
    stream->live_frame_pending = false;
}

static int64_t lmx_unix_now_us(void) {
    return (int64_t)(NSDate.date.timeIntervalSince1970 * 1000000.0);
}

// Gives a picture to the encoder of the recording. Runs on the sample queue.
static void lmx_submit_recording_buffer(
    struct LmxCaptureStream *owner,
    CVPixelBufferRef pb,
    int64_t pts_us,
    int64_t captured_unix_us
) {
    // If recorder consumer falls behind, skip raw frames pre-encoder and force clean IDR on resume.
    if (atomic_load(&owner->rec_queue_depth) >= kLmxMaxRecQueueDepth) {
        owner->rec_need_idr = true;
        return;
    }
    bool has_size = owner->recording_width > 0 && owner->recording_height > 0;
    int32_t w = has_size ? owner->recording_width : lmx_even_width(pb);
    int32_t h = has_size ? owner->recording_height : lmx_even_height(pb);
    if (!owner->recording_encoder || owner->recording_encoder->width != w || owner->recording_encoder->height != h) {
        lmx_macos_vt_encoder_destroy(owner->recording_encoder);
        owner->recording_encoder = lmx_macos_vt_encoder_create(w, h, kLmxCodecH264, 30, 4000);
        owner->rec_need_idr = true;
    }
    int64_t intervalUs = (int64_t)(owner->recording_keyframe_ms > 0 ? owner->recording_keyframe_ms : 10000) * 1000LL;
    bool recKey = owner->rec_need_idr ||
        (owner->last_recording_keyframe_us == 0) ||
        (pts_us - owner->last_recording_keyframe_us >= intervalUs);
    CVPixelBufferRef picture = has_size ? lmx_copy_fitted_buffer(pb, w, h) : CVPixelBufferRetain(pb);
    LmxEncodedVideoFrame recFrame;
    // The encoder also makes keyframes by itself, and each one needs a still.
    bool is_encoded = owner->recording_encoder && picture &&
        lmx_vt_encode_pixelbuffer(owner->recording_encoder, picture, pts_us, recKey, true, &recFrame);
    CVPixelBufferRelease(picture);
    if (!is_encoded) return;
    recFrame.captured_unix_us = captured_unix_us;
    if (recFrame.keyframe) {
        owner->last_recording_keyframe_us = pts_us;
        owner->rec_need_idr = false;
    }
    lmx_push_video_frame_no_evict(owner->rec_video_queue, owner->queue_lock, &owner->rec_queue_depth, recFrame);
}

// Shows a picture to the live encoder and to the recording encoder. Runs on the sample queue.
static void lmx_accept_picture(struct LmxCaptureStream *owner, CVPixelBufferRef pb, int64_t ptsUs) {
    if (CVPixelBufferGetWidth(pb) == 0 || CVPixelBufferGetHeight(pb) == 0) return;
    int64_t host_now_us = lmx_cmtime_to_us(CMClockGetTime(CMClockGetHostTimeClock()));
    int64_t captured_unix_us = lmx_unix_now_us() - (host_now_us - ptsUs);
    atomic_store(&owner->picture_state, LmxPictureShown);
    atomic_store(&owner->new_video_damage, true);
    lmx_clear_last_live_buffer(owner);
    // Keep one raw frame for settled resubmission, the lossless patch, and the start of a recording.
    owner->last_live_buffer = CVPixelBufferRetain(pb);
    owner->last_live_pts_us = ptsUs;
    owner->last_live_captured_unix_us = captured_unix_us;
    owner->live_frame_pending = !lmx_submit_live_buffer(owner, pb, ptsUs, captured_unix_us);
    if (owner->recording_active) lmx_submit_recording_buffer(owner, pb, ptsUs, captured_unix_us);
}

// Encodes the sound of a buffer, and queues each complete packet. Runs on the sample queue.
static void lmx_accept_audio(struct LmxCaptureStream *owner, CMSampleBufferRef sampleBuffer, int64_t pts_us) {
    if (!owner->opus_encoder) owner->opus_encoder = lmx_opus_encoder_create(48000, 2, 64000);
    size_t frames = 0;
    float *pcm = owner->opus_encoder ? lmx_copy_stereo_pcm(sampleBuffer, &frames) : NULL;
    if (!pcm) return;
    lmx_opus_encode(owner->opus_encoder, pcm, frames, pts_us, ^(LmxEncodedAudioFrame frame) {
        lmx_push_audio_frame(owner->audio_queue, owner->queue_lock, frame);
    });
    free(pcm);
}

// Reports whether a frame with this state has a picture, and remembers that the capture has none. An
// idle frame changes nothing, because the last picture is still on the screen.
static bool lmx_follow_frame_status(struct LmxCaptureStream *owner, SCFrameStatus status) {
    switch (status) {
        case SCFrameStatusComplete:
        case SCFrameStatusStarted:
            return true;
        case SCFrameStatusBlank:
        case SCFrameStatusSuspended:
        case SCFrameStatusStopped:
            atomic_store(&owner->picture_state, LmxPictureBlank);
            return false;
        case SCFrameStatusIdle:
            return false;
    }
    return false;
}

@implementation LmxStreamDelegate

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
    self.stopCode = error.code != 0 ? error.code : SCStreamErrorInternalError;
}

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer ofType:(SCStreamOutputType)type {
    struct LmxCaptureStream *owner = self.owner;
    if (!owner || atomic_load(&owner->stopping) || !CMSampleBufferIsValid(sampleBuffer)) return;

    CMTime pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer);
    int64_t ptsUs = lmx_cmtime_to_us(pts);

    if (type == SCStreamOutputTypeScreen) {
        NSArray *attachments = (__bridge NSArray *)CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
        NSDictionary *frame_info = attachments.firstObject;
        NSNumber *status = frame_info[SCStreamFrameInfoStatus];
        if (!status || !lmx_follow_frame_status(owner, status.integerValue)) return;

        CVPixelBufferRef pb = CMSampleBufferGetImageBuffer(sampleBuffer);
        if (!pb) return;
        lmx_accept_picture(owner, pb, ptsUs);
    } else if (type == SCStreamOutputTypeAudio && owner->capture_audio) {
        lmx_accept_audio(owner, sampleBuffer, ptsUs);
    }
}

@end

static SCStreamConfiguration *lmx_build_sc_config(
    size_t width,
    size_t height,
    bool capture_audio,
    int32_t target_fps
) {
    SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
    cfg.width = width;
    cfg.height = height;
    cfg.showsCursor = NO;
    cfg.capturesAudio = capture_audio ? YES : NO;
    cfg.sampleRate = 48000;
    cfg.channelCount = 2;
    cfg.pixelFormat = kCVPixelFormatType_32BGRA;
    // Without it, a picture has the colors of its display, such as Display P3. The encoder can
    // convert them only when ScreenCaptureKit also attaches their description.
    cfg.colorSpaceName = kCGColorSpaceSRGB;
    cfg.queueDepth = 4;
    int32_t fps = target_fps > 0 ? target_fps : 30;
    cfg.minimumFrameInterval = CMTimeMake(1, fps);
    return cfg;
}

// Builds a filter that shows a display without the windows of the companion itself. An application
// filter also leaves out each window that opens later. A list of windows does not.
// `out_hides_companion`, which can be NULL, states whether ScreenCaptureKit knew the companion.
static SCContentFilter *lmx_build_sc_filter(
    uint32_t cg_display_id,
    bool *out_hides_companion,
    SCDisplay **outDisplay
) {
    if (out_hides_companion) *out_hides_companion = false;
    __block SCShareableContent *content = nil;
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);
    [SCShareableContent getShareableContentWithCompletionHandler:^(SCShareableContent *c, __unused NSError *e) {
        content = c;
        dispatch_semaphore_signal(sem);
    }];
    dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC)));
    if (!content || content.displays.count == 0) return nil;

    SCDisplay *target = nil;
    for (SCDisplay *d in content.displays) {
        if (d.displayID == cg_display_id) {
            target = d;
            break;
        }
    }
    if (!target && cg_display_id == 0) target = content.displays.firstObject;
    if (!target) return nil;
    if (outDisplay) *outDisplay = target;

    NSMutableArray<SCRunningApplication *> *companion = [NSMutableArray array];
    for (SCRunningApplication *app in content.applications) {
        if (app.processID == getpid()) [companion addObject:app];
    }
    if (out_hides_companion) *out_hides_companion = companion.count > 0;
    return [[SCContentFilter alloc] initWithDisplay:target excludingApplications:companion exceptingWindows:@[]];
}

// Allocates a stream that captures nothing yet, with its queues and its delegate.
static struct LmxCaptureStream *lmx_capture_stream_alloc(int32_t codec, int32_t target_fps, int32_t bitrate_kbps) {
    struct LmxCaptureStream *cs = calloc(1, sizeof(struct LmxCaptureStream));
    if (!cs) return NULL;
    cs->codec = codec;
    cs->jpeg_quality = 0.88f;
    cs->target_fps = target_fps > 0 ? target_fps : 30;
    cs->bitrate_kbps = bitrate_kbps > 0 ? bitrate_kbps : 4000;
    cs->rec_need_idr = true;
    cs->queue_lock = [[NSLock alloc] init];
    cs->live_video_queue = [NSMutableArray array];
    cs->rec_video_queue = [NSMutableArray array];
    cs->audio_queue = [NSMutableArray array];
    atomic_init(&cs->stopping, false);
    atomic_init(&cs->allow_live_encode, false);
    atomic_init(&cs->force_live_keyframe, true);
    atomic_init(&cs->new_video_damage, false);
    atomic_init(&cs->picture_state, LmxPictureAwaited);
    atomic_init(&cs->live_queue_depth, 0u);
    atomic_init(&cs->rec_queue_depth, 0u);
    cs->sample_queue = dispatch_queue_create("dev.leapmux.computer.scstream", DISPATCH_QUEUE_SERIAL);
    cs->delegate = [[LmxStreamDelegate alloc] init];
    cs->delegate.owner = cs;
    return cs;
}

LmxCaptureStream *lmx_macos_capture_start(
    uint32_t cg_display_id,
    int32_t codec,
    int32_t target_fps,
    int32_t bitrate_kbps,
    bool capture_audio,
    int32_t width,
    int32_t height,
    bool *out_hides_companion
) {
    @autoreleasepool {
        if (!CGPreflightScreenCaptureAccess()) return NULL;
        SCDisplay *display = nil;
        SCContentFilter *filter = lmx_build_sc_filter(cg_display_id, out_hides_companion, &display);
        if (!filter || !display) return NULL;

        int32_t fps = target_fps > 0 ? target_fps : 30;
        SCStreamConfiguration *cfg = lmx_build_sc_config((size_t)width, (size_t)height, capture_audio, fps);

        struct LmxCaptureStream *cs = lmx_capture_stream_alloc(codec, fps, bitrate_kbps);
        if (!cs) return NULL;
        cs->cg_display_id = display.displayID;
        cs->capture_audio = capture_audio;
        LmxStreamDelegate *del = cs->delegate;

        SCStream *stream = [[SCStream alloc] initWithFilter:filter configuration:cfg delegate:del];
        NSError *err = nil;
        [stream addStreamOutput:del type:SCStreamOutputTypeScreen sampleHandlerQueue:cs->sample_queue error:&err];
        if (err != nil) {
            lmx_macos_capture_stop(cs);
            return NULL;
        }
        [stream addStreamOutput:del type:SCStreamOutputTypeAudio sampleHandlerQueue:cs->sample_queue error:&err];

        cs->sc_stream = stream;
        __block BOOL started = NO;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [stream startCaptureWithCompletionHandler:^(NSError *startErr) {
            started = (startErr == nil);
            dispatch_semaphore_signal(sem);
        }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC)));
        if (!started) {
            lmx_macos_capture_stop(cs);
            return NULL;
        }
        return cs;
    }
}

bool lmx_macos_capture_update_filter(LmxCaptureStream *stream, bool *out_hides_companion) {
    @autoreleasepool {
        if (!stream || !stream->sc_stream || atomic_load(&stream->stopping)) return false;
        SCDisplay *display = nil;
        SCContentFilter *filter = lmx_build_sc_filter(stream->cg_display_id, out_hides_companion, &display);
        if (!filter || !display) return false;

        dispatch_semaphore_t done = dispatch_semaphore_create(0);
        __block BOOL updated = NO;
        [stream->sc_stream updateContentFilter:filter completionHandler:^(NSError *err) {
            updated = (err == nil);
            dispatch_semaphore_signal(done);
        }];
        dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(3 * NSEC_PER_SEC)));
        return updated;
    }
}

bool lmx_macos_capture_update_config(
    LmxCaptureStream *stream,
    bool capture_audio,
    int32_t max_fps,
    int32_t width,
    int32_t height
) {
    @autoreleasepool {
        if (!stream || !stream->sc_stream || atomic_load(&stream->stopping)) return false;
        SCStreamConfiguration *config = lmx_build_sc_config((size_t)width, (size_t)height, capture_audio, max_fps);
        dispatch_semaphore_t done = dispatch_semaphore_create(0);
        __block BOOL updated = NO;
        [stream->sc_stream updateConfiguration:config completionHandler:^(NSError *err) {
            updated = (err == nil);
            dispatch_semaphore_signal(done);
        }];
        dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(3 * NSEC_PER_SEC)));
        if (!updated) return false;

        // The sample queue owns this field.
        dispatch_sync(stream->sample_queue, ^{
            stream->capture_audio = capture_audio;
        });
        return true;
    }
}

void lmx_macos_capture_discard_audio(LmxCaptureStream *stream) {
    dispatch_sync(stream->sample_queue, ^{
        lmx_opus_encoder_destroy(stream->opus_encoder);
        stream->opus_encoder = NULL;
        lmx_drain_audio_queue(stream->audio_queue, stream->queue_lock);
    });
}

int64_t lmx_macos_capture_stop_code(LmxCaptureStream *stream) {
    return stream ? stream->delegate.stopCode : 0;
}

LmxPictureState lmx_macos_capture_picture_state(LmxCaptureStream *stream) {
    return atomic_load(&stream->picture_state);
}

bool lmx_macos_capture_start_recording(
    LmxCaptureStream *stream,
    int32_t keyframe_interval_ms,
    int32_t width,
    int32_t height
) {
    if (!stream || atomic_load(&stream->stopping)) return false;
    dispatch_sync(stream->sample_queue, ^{
        if (atomic_load(&stream->stopping)) return;
        // A picture of an earlier recording does not belong into this one.
        lmx_drain_video_queue(stream->rec_video_queue, stream->queue_lock, &stream->rec_queue_depth);
        stream->recording_keyframe_ms = keyframe_interval_ms > 0 ? keyframe_interval_ms : 10000;
        stream->recording_width = width;
        stream->recording_height = height;
        stream->last_recording_keyframe_us = 0;
        stream->rec_need_idr = true;
        stream->recording_active = true;
        // A still screen sends no other picture. The recording starts now, so its first picture has
        // the time of the start and not the one of its capture.
        if (stream->last_live_buffer) {
            lmx_submit_recording_buffer(stream, stream->last_live_buffer, stream->last_live_pts_us, lmx_unix_now_us());
        }
    });
    return true;
}

void lmx_macos_capture_stop_recording(LmxCaptureStream *stream) {
    if (!stream) return;
    dispatch_sync(stream->sample_queue, ^{
        stream->recording_active = false;
        stream->rec_need_idr = true;
        lmx_macos_vt_encoder_destroy(stream->recording_encoder);
        stream->recording_encoder = NULL;
    });
}

bool lmx_macos_capture_pop_video(LmxCaptureStream *stream, LmxEncodedVideoFrame *out_frame) {
    if (!stream) return false;
    return lmx_pop_video_frame(
        stream->live_video_queue,
        stream->queue_lock,
        &stream->live_queue_depth,
        out_frame
    );
}

bool lmx_macos_capture_pop_recording_video(LmxCaptureStream *stream, LmxEncodedVideoFrame *out_frame) {
    if (!stream) return false;
    return lmx_pop_video_frame(
        stream->rec_video_queue,
        stream->queue_lock,
        &stream->rec_queue_depth,
        out_frame
    );
}

bool lmx_macos_capture_pop_audio(LmxCaptureStream *stream, LmxEncodedAudioFrame *out_frame) {
    return lmx_pop_audio_frame(stream->audio_queue, stream->queue_lock, out_frame);
}

bool lmx_macos_capture_take_damage(LmxCaptureStream *stream) {
    return stream && atomic_exchange(&stream->new_video_damage, false);
}

bool lmx_macos_capture_last_picture_size(LmxCaptureStream *stream, int32_t *width, int32_t *height) {
    __block bool has_picture = false;
    // The sample queue owns the picture.
    dispatch_sync(stream->sample_queue, ^{
        if (!stream->last_live_buffer) return;
        *width = (int32_t)CVPixelBufferGetWidth(stream->last_live_buffer);
        *height = (int32_t)CVPixelBufferGetHeight(stream->last_live_buffer);
        has_picture = true;
    });
    return has_picture;
}

LmxPicture *lmx_macos_capture_settled_picture(LmxCaptureStream *stream) {
    if (atomic_load(&stream->stopping)) return NULL;
    __block CVPixelBufferRef buffer = NULL;
    dispatch_sync(stream->sample_queue, ^{
        if (!atomic_load(&stream->stopping) && stream->last_live_buffer &&
            !stream->live_frame_pending && atomic_load(&stream->live_queue_depth) == 0u) {
            buffer = CVPixelBufferRetain(stream->last_live_buffer);
        }
    });
    CGImageRef image = NULL;
    if (buffer) VTCreateCGImageFromCVPixelBuffer(buffer, NULL, &image);
    CVPixelBufferRelease(buffer);
    return (LmxPicture *)image;
}

bool lmx_macos_read_cursor_image(LmxCursorImage *out) {
    if (!out) return false;
    memset(out, 0, sizeof(*out));
    @autoreleasepool {
        CGEventRef position_event = CGEventCreate(NULL);
        if (!position_event) return false;
        CGPoint point = CGEventGetLocation(position_event);
        CFRelease(position_event);
        out->x = point.x;
        out->y = point.y;

        // AppKit provides the active system cursor shape for separate cursor rendering.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        NSCursor *cursor = NSCursor.currentSystemCursor;
#pragma clang diagnostic pop
        NSImage *cursor_image = cursor.image;
        CGImageRef image = [cursor_image CGImageForProposedRect:NULL context:nil hints:nil];
        if (!image) return true;
        size_t width = CGImageGetWidth(image);
        size_t height = CGImageGetHeight(image);
        if (width == 0 || height == 0 || width > 512 || height > 512) return true;

        size_t length = width * height * 4;
        uint8_t *pixels = calloc(length, 1);
        if (!pixels) return false;
        CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
        if (!space) {
            free(pixels);
            return false;
        }
        CGContextRef context = CGBitmapContextCreate(
            pixels, width, height, 8, width * 4, space,
            kCGBitmapByteOrder32Big | kCGImageAlphaPremultipliedLast
        );
        CGColorSpaceRelease(space);
        if (!context) {
            free(pixels);
            return false;
        }
        CGContextDrawImage(context, CGRectMake(0, 0, width, height), image);
        CGContextRelease(context);
        for (size_t i = 0; i < length; i += 4) {
            unsigned alpha = pixels[i + 3];
            if (alpha == 0 || alpha == 255) continue;
            for (size_t channel = 0; channel < 3; channel++) {
                unsigned rgba = ((unsigned)pixels[i + channel] * 255u + alpha / 2u) / alpha;
                pixels[i + channel] = (uint8_t)(rgba > 255u ? 255u : rgba);
            }
        }
        NSSize logical = cursor_image.size;
        NSPoint hotspot = cursor.hotSpot;
        out->width = (int32_t)width;
        out->height = (int32_t)height;
        out->hotspot_x = logical.width > 0 ? (int32_t)round(hotspot.x * width / logical.width) : 0;
        out->hotspot_y = logical.height > 0 ? (int32_t)round(hotspot.y * height / logical.height) : 0;
        out->image_scale = logical.width > 0 ? width / logical.width : 1.0;
        out->rgba = (LmxByteBuf){pixels, length};
        return true;
    }
}

void lmx_macos_capture_set_live_codec(LmxCaptureStream *stream, int32_t codec) {
    dispatch_sync(stream->sample_queue, ^{
        if (stream->codec == codec) return;
        stream->codec = codec;
        lmx_macos_vt_encoder_destroy(stream->live_encoder);
        stream->live_encoder = NULL;
        lmx_drain_video_queue(stream->live_video_queue, stream->queue_lock, &stream->live_queue_depth);
        atomic_store(&stream->force_live_keyframe, true);
    });
}

void lmx_macos_capture_set_live_rate(LmxCaptureStream *stream, int32_t fps, int32_t bitrate_kbps, float jpeg_quality) {
    dispatch_sync(stream->sample_queue, ^{
        if (stream->target_fps == fps && stream->bitrate_kbps == bitrate_kbps && stream->jpeg_quality == jpeg_quality) return;
        stream->target_fps = fps;
        stream->bitrate_kbps = bitrate_kbps;
        stream->jpeg_quality = jpeg_quality;
        LmxVtEncoder *encoder = stream->live_encoder;
        if (!encoder) return;
        encoder->target_fps = fps;
        encoder->bitrate_kbps = bitrate_kbps;
        if (encoder->session) lmx_vt_apply_rate(encoder->session, fps, bitrate_kbps);
    });
}

void lmx_macos_capture_set_flow_budget(LmxCaptureStream *stream, bool allow_encode, bool force_keyframe) {
    if (!stream) return;
    if (force_keyframe) atomic_store(&stream->force_live_keyframe, true);
    atomic_store(&stream->allow_live_encode, allow_encode);
    if (allow_encode) {
        dispatch_async(stream->sample_queue, ^{
            if (force_keyframe && stream->last_live_buffer) stream->live_frame_pending = true;
            if (!atomic_load(&stream->stopping) && stream->last_live_buffer &&
                stream->live_frame_pending &&
                lmx_submit_live_buffer(stream, stream->last_live_buffer, stream->last_live_pts_us, stream->last_live_captured_unix_us)) {
                stream->live_frame_pending = false;
            }
        });
    }
}

void lmx_macos_capture_stop(LmxCaptureStream *stream) {
    @autoreleasepool {
        if (!stream) return;
        // 1. Mark stopping and unlink delegate.owner on sample_queue FIRST so any in-flight or late
        //    callbacks immediately become safe no-ops even if stopCapture times out.
        atomic_store(&stream->stopping, true);
        if (stream->sample_queue) {
            dispatch_sync(stream->sample_queue, ^{
                if (stream->delegate) {
                    stream->delegate.owner = NULL;
                }
            });
        } else if (stream->delegate) {
            stream->delegate.owner = NULL;
        }

        // 2. Stop ScreenCaptureKit capture stream.
        if (stream->sc_stream) {
            SCStream *sc = stream->sc_stream;
            stream->sc_stream = nil;
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            [sc stopCaptureWithCompletionHandler:^(__unused NSError *e) {
                dispatch_semaphore_signal(sem);
            }];
            dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
        }

        // 3. Final barrier on sample_queue guaranteeing no callback still holds a reference to `stream`
        //    before destroying encoders, draining queues, and freeing `stream`.
        if (stream->sample_queue) {
            dispatch_sync(stream->sample_queue, ^{
                stream->recording_active = false;
                lmx_clear_last_live_buffer(stream);
                lmx_macos_vt_encoder_destroy(stream->live_encoder);
                lmx_macos_vt_encoder_destroy(stream->recording_encoder);
                lmx_opus_encoder_destroy(stream->opus_encoder);
            });
        }

        lmx_drain_video_queue(stream->live_video_queue, stream->queue_lock, &stream->live_queue_depth);
        lmx_drain_video_queue(stream->rec_video_queue, stream->queue_lock, &stream->rec_queue_depth);
        lmx_drain_audio_queue(stream->audio_queue, stream->queue_lock);

        // `free` does not release the objects of the struct, so each reference ends here.
        stream->delegate.owner = NULL;
        stream->delegate = nil;
        stream->sample_queue = nil;
        stream->queue_lock = nil;
        stream->live_video_queue = nil;
        stream->rec_video_queue = nil;
        stream->audio_queue = nil;
        free(stream);
    }
}

// ---------------------------------------------------------------------------
// One Picture of a Display: Capture, Pixels and Encoding
// ---------------------------------------------------------------------------

static void lmx_picture_size(CGSize points, float pixels_per_point, bool all_pixels, size_t *width, size_t *height) {
    double scale = all_pixels && pixels_per_point > 1.0f ? (double)pixels_per_point : 1.0;
    *width = (size_t)llround(points.width * scale);
    *height = (size_t)llround(points.height * scale);
}

@interface LmxPictureCamera : NSObject
@property (nonatomic, strong) SCContentFilter *filter;
@property (nonatomic, strong) SCStreamConfiguration *configuration;
@end

@implementation LmxPictureCamera
@end

LmxPictureSource *lmx_macos_picture_source_open(uint32_t cg_display_id, bool all_pixels) {
    @autoreleasepool {
        if (!CGPreflightScreenCaptureAccess()) return NULL;
        SCDisplay *display = nil;
        SCContentFilter *filter = lmx_build_sc_filter(cg_display_id, NULL, &display);
        if (!filter || !display) return NULL;

        SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
        size_t width = 0;
        size_t height = 0;
        lmx_picture_size(CGSizeMake(display.width, display.height), filter.pointPixelScale, all_pixels, &width, &height);
        cfg.width = width;
        cfg.height = height;
        cfg.showsCursor = NO;

        LmxPictureCamera *camera = [[LmxPictureCamera alloc] init];
        camera.filter = filter;
        camera.configuration = cfg;
        return (LmxPictureSource *)CFBridgingRetain(camera);
    }
}

void lmx_macos_picture_source_set_size(LmxPictureSource *source, int32_t width, int32_t height) {
    LmxPictureCamera *camera = (__bridge LmxPictureCamera *)(void *)source;
    camera.configuration.width = (size_t)width;
    camera.configuration.height = (size_t)height;
}

LmxPicture *lmx_macos_picture_source_capture(LmxPictureSource *source) {
    @autoreleasepool {
        LmxPictureCamera *camera = (__bridge LmxPictureCamera *)(void *)source;
        // An object, so that a picture that comes after the time limit is released with the block.
        __block id captured = nil;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [SCScreenshotManager captureImageWithFilter:camera.filter
                                      configuration:camera.configuration
                                  completionHandler:^(CGImageRef img, __unused NSError *err) {
                                      captured = (__bridge id)img;
                                      dispatch_semaphore_signal(sem);
                                  }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC)));
        return (LmxPicture *)CFBridgingRetain(captured);
    }
}

// Set up direct access without a Worker or a session. A single small
// capture exercises the same permission as a Computer tab. Return only
// success to the caller. No pixels leave this function.
bool lmx_macos_check_direct_access(void) {
    @autoreleasepool {
        LmxPictureSource *source = lmx_macos_picture_source_open(0, false);
        if (!source) return false;
        lmx_macos_picture_source_set_size(source, 16, 16);
        LmxPicture *picture = lmx_macos_picture_source_capture(source);
        lmx_macos_picture_source_close(source);
        if (!picture) return false;
        lmx_macos_picture_free(picture);
        return true;
    }
}

void lmx_macos_picture_source_close(LmxPictureSource *source) {
    CFBridgingRelease(source);
}

LmxByteBuf lmx_macos_picture_pixels(const LmxPicture *picture, int32_t *out_width, int32_t *out_height) {
    CGImageRef image = (CGImageRef)picture;
    size_t width = CGImageGetWidth(image);
    size_t height = CGImageGetHeight(image);
    size_t length = width * height * 4;
    uint8_t *pixels = length > 0 ? malloc(length) : NULL;
    CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    CGContextRef context = pixels ? CGBitmapContextCreate(
        pixels, width, height, 8, width * 4, space,
        kCGBitmapByteOrder32Big | kCGImageAlphaNoneSkipLast
    ) : NULL;
    CGColorSpaceRelease(space);
    if (!context) {
        free(pixels);
        return (LmxByteBuf){NULL, 0};
    }
    // A transparent pixel would otherwise show the old content of the memory, and two equal pictures
    // would differ.
    CGContextSetBlendMode(context, kCGBlendModeCopy);
    CGContextDrawImage(context, CGRectMake(0, 0, width, height), image);
    CGContextRelease(context);
    *out_width = (int32_t)width;
    *out_height = (int32_t)height;
    return (LmxByteBuf){pixels, length};
}

void lmx_macos_picture_free(LmxPicture *picture) {
    CGImageRelease((CGImageRef)picture);
}

// ---------------------------------------------------------------------------
// Real AppKit NSWindowSharingNone Click-Through Warm Precision HUD
// ---------------------------------------------------------------------------

static const CGBitmapInfo kHudFormat = kCGImageAlphaPremultipliedFirst | kCGBitmapByteOrder32Little;

int32_t lmx_macos_hud_letters(const char *text, bool semibold, double size, double tracking,
                             int32_t height, uint32_t *pixels, size_t count) {
    @autoreleasepool {
        NSFontWeight weight = semibold ? NSFontWeightSemibold : NSFontWeightRegular;
        NSAttributedString *run = [[NSAttributedString alloc] initWithString:[NSString stringWithUTF8String:text]
            attributes:@{
                NSFontAttributeName: [NSFont systemFontOfSize:size weight:weight],
                NSForegroundColorAttributeName: NSColor.whiteColor,
                NSKernAttributeName: @(tracking),
            }];
        CTLineRef line = CTLineCreateWithAttributedString((__bridge CFAttributedStringRef)run);
        CGFloat ascent, descent;
        int32_t width = (int32_t)ceil(CTLineGetTypographicBounds(line, &ascent, &descent, NULL));
        if (pixels && width > 0 && count == (size_t)width * height) {
            CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
            CGContextRef context = CGBitmapContextCreate(pixels, width, height, 8, width * 4, space, kHudFormat);
            CGColorSpaceRelease(space);
            if (context) {
                CGContextSetShouldSmoothFonts(context, false);
                CGContextSetTextPosition(context, 0, round((height - ascent + descent) / 2));
                CTLineDraw(line, context);
                CGContextRelease(context);
            } else {
                width = 0;
            }
        }
        CFRelease(line);
        return width;
    }
}

@interface LmxHudView : NSView
@property (nonatomic, assign) BOOL privateEntry;
@property (nonatomic, copy) NSString *pillText;
@property (nonatomic) LmxHudPicture picture;
@property (nonatomic, strong) NSData *pixels;
@end

@implementation LmxHudView
- (void)drawRect:(NSRect)dirtyRect {
    [[NSColor clearColor] setFill];
    NSRectFill(dirtyRect);
    LmxHudPicture p = self.picture;
    if (!self.pixels) return;
    NSColor *accent = [NSColor colorWithSRGBRed:p.accent[0] / 255.0 green:p.accent[1] / 255.0
                                          blue:p.accent[2] / 255.0 alpha:1.0];
    CGFloat thickness = p.border / p.scale;
    NSBezierPath *border = [NSBezierPath bezierPathWithRect:NSInsetRect(self.bounds, thickness / 2, thickness / 2)];
    border.lineWidth = thickness;
    [accent setStroke];
    [border stroke];

    NSScreen *screen = self.window.screen;
    CGFloat panel = NSMaxY(screen.frame) - NSMaxY(screen.visibleFrame);
    CGFloat top = MAX(panel, screen.safeAreaInsets.top) + p.y / p.scale;
    CGRect label = CGRectMake(p.x / p.scale, NSHeight(self.bounds) - top - p.height / p.scale,
                              p.width / p.scale, p.height / p.scale);
    CGDataProviderRef provider = CGDataProviderCreateWithCFData((__bridge CFDataRef)self.pixels);
    CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    CGImageRef image = CGImageCreate(p.width, p.height, 8, 32, p.width * 4, space, kHudFormat,
                                     provider, NULL, false, kCGRenderingIntentDefault);
    CGContextDrawImage(NSGraphicsContext.currentContext.CGContext, label, image);
    CGImageRelease(image);
    CGColorSpaceRelease(space);
    CGDataProviderRelease(provider);
}
@end

// Makes `window` a click-through indicator that only the host shows.
static void lmx_configure_hud_window(NSWindow *window) {
    // ARC owns the window, so the release that `close` does by default would be one too many.
    window.releasedWhenClosed = NO;
    // Hide Others must leave the control indicator on the screen.
    window.canHide = NO;
    window.opaque = NO;
    window.backgroundColor = [NSColor clearColor];
    window.ignoresMouseEvents = YES;
    window.sharingType = NSWindowSharingNone;
    window.level = NSScreenSaverWindowLevel;
    window.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces |
                                NSWindowCollectionBehaviorStationary |
                                NSWindowCollectionBehaviorFullScreenAuxiliary;
    // The window covers the display. A search for the element at a point must not find it.
    window.accessibilityElement = NO;
    window.accessibilityHidden = YES;
}

// The control indicator. Rust owns one reference, and each queued block owns another one, so a
// block that runs after `lmx_macos_hud_destroy` still has a valid object. Only a block on `queue`
// uses `window`, and the blocks run in the order of the calls. The last one closes the window.
@interface LmxHudIndicator : NSObject {
    atomic_bool _isShown;
}
@property (nonatomic, readonly) dispatch_queue_t queue;
@property (nonatomic, strong) NSWindow *window;
@end

@implementation LmxHudIndicator
- (instancetype)initWithQueue:(dispatch_queue_t)queue {
    self = [super init];
    if (self) {
        _queue = queue;
        atomic_init(&_isShown, false);
    }
    return self;
}

// A test replaces this method, because it must not show a window.
- (NSWindow *)createWindow {
    NSWindow *window = [[NSWindow alloc] initWithContentRect:NSZeroRect
                                                   styleMask:NSWindowStyleMaskBorderless
                                                     backing:NSBackingStoreBuffered
                                                       defer:NO];
    window.contentView = [[LmxHudView alloc] initWithFrame:NSZeroRect];
    return window;
}

- (void)showInFrame:(NSRect)frame text:(NSString *)text privateEntry:(BOOL)privateEntry
            picture:(LmxHudPicture)picture pixels:(NSData *)pixels {
    if (!self.window) {
        self.window = [self createWindow];
        lmx_configure_hud_window(self.window);
    }
    [self.window setFrame:frame display:NO];
    LmxHudView *view = (LmxHudView *)self.window.contentView;
    view.privateEntry = privateEntry;
    view.pillText = text;
    view.picture = picture;
    view.pixels = pixels;
    [view setNeedsDisplay:YES];
    [self.window orderFrontRegardless];
    atomic_store(&_isShown, self.window.visible);
}

- (void)hide {
    atomic_store(&_isShown, false);
    [self.window orderOut:nil];
}

- (void)close {
    [self hide];
    [self.window close];
    self.window = nil;
}

- (BOOL)isShown {
    return atomic_load(&_isShown);
}
@end

static LmxHudIndicator *lmx_hud_indicator(LmxHudWindow *hud) {
    return (__bridge LmxHudIndicator *)(void *)hud;
}

void lmx_macos_appkit_start_accessory(void) {
    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        [app setActivationPolicy:NSApplicationActivationPolicyAccessory];
        [app finishLaunching];
    }
}

void lmx_macos_appkit_run_main_loop(void) {
    @autoreleasepool {
        lmx_macos_appkit_start_accessory();
        [NSApp run];
    }
}

void lmx_macos_appkit_stop_main_loop(void) {
    // The main queue keeps the block until the loop runs, so an early request is not lost.
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp stop:nil];
        NSEvent *noop = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
                                           location:NSZeroPoint
                                      modifierFlags:0
                                          timestamp:0
                                       windowNumber:0
                                            context:nil
                                            subtype:0
                                              data1:0
                                              data2:0];
        [NSApp postEvent:noop atStart:YES];
    });
}

LmxHudWindow *lmx_macos_hud_create(void) {
    LmxHudIndicator *indicator = [[LmxHudIndicator alloc] initWithQueue:dispatch_get_main_queue()];
    return (LmxHudWindow *)CFBridgingRetain(indicator);
}

void lmx_macos_hud_show(
    LmxHudWindow *hud,
    double x,
    double y,
    double width,
    double height,
    bool private_entry,
    const char *text,
    const LmxHudPicture *picture
) {
    @autoreleasepool {
        LmxHudIndicator *indicator = lmx_hud_indicator(hud);
        NSString *pill_text = [NSString stringWithUTF8String:text];
        // The Rust buffer expires before the main queue can use it.
        LmxHudPicture copy = *picture;
        NSData *pixels = [NSData dataWithBytes:copy.pixels length:(size_t)copy.width * copy.height * 4];
        copy.pixels = NULL;
        dispatch_async(indicator.queue, ^{
            [indicator showInFrame:NSMakeRect(x, y, width, height) text:pill_text
                      privateEntry:private_entry picture:copy pixels:pixels];
        });
    }
}

void lmx_macos_hud_hide(LmxHudWindow *hud) {
    LmxHudIndicator *indicator = lmx_hud_indicator(hud);
    dispatch_async(indicator.queue, ^{
        [indicator hide];
    });
}

bool lmx_macos_hud_is_shown(LmxHudWindow *hud) {
    return lmx_hud_indicator(hud).isShown;
}

void lmx_macos_hud_destroy(LmxHudWindow *hud) {
    LmxHudIndicator *indicator = CFBridgingRelease(hud);
    dispatch_async(indicator.queue, ^{
        [indicator close];
    });
}

// ---------------------------------------------------------------------------
// Synthetic Deterministic Bridge Verification Hooks (zero host-screen access)
// ---------------------------------------------------------------------------

// Appends samples as a memory block of their own.
static void lmx_test_append_samples(CMBlockBufferRef buffer, const LmxTestSound *sound, int32_t first, int32_t step, int32_t count) {
    size_t sample_size = sound->is_float ? sizeof(float) : sizeof(int16_t);
    size_t length = (size_t)count * sample_size;
    uint8_t *samples = (uint8_t *)malloc(length);
    for (int32_t i = 0; i < count; i++) {
        // An interleaved block has the channels one after the other.
        int32_t position = first + i * step;
        int32_t frame = position / sound->channels;
        int16_t value = (int16_t)((frame % 64 + 1) * 256 * (position % sound->channels == 1 ? -1 : 1));
        if (sound->is_float) ((float *)samples)[i] = (float)value / 32768.0f;
        else ((int16_t *)samples)[i] = value;
    }
    CMBlockBufferAppendMemoryBlock(buffer, samples, length, kCFAllocatorMalloc, NULL, 0, length, 0);
}

static CMSampleBufferRef lmx_test_create_audio(const LmxTestSound *sound) CF_RETURNS_RETAINED;
static CMSampleBufferRef lmx_test_create_audio(const LmxTestSound *sound) {
    UInt32 sample_size = sound->is_float ? 4 : 2;
    UInt32 frame_size = sample_size * (sound->is_planar ? 1 : (UInt32)sound->channels);
    AudioStreamBasicDescription description = {
        .mSampleRate = 48000,
        .mFormatID = kAudioFormatLinearPCM,
        .mFormatFlags = kAudioFormatFlagIsPacked
            | (sound->is_float ? kAudioFormatFlagIsFloat : kAudioFormatFlagIsSignedInteger)
            | (sound->is_planar ? kAudioFormatFlagIsNonInterleaved : 0),
        .mBytesPerPacket = frame_size,
        .mFramesPerPacket = 1,
        .mBytesPerFrame = frame_size,
        .mChannelsPerFrame = (UInt32)sound->channels,
        .mBitsPerChannel = sample_size * 8,
    };
    CMAudioFormatDescriptionRef format = NULL;
    CMAudioFormatDescriptionCreate(kCFAllocatorDefault, &description, 0, NULL, 0, NULL, NULL, &format);
    CMBlockBufferRef buffer = NULL;
    CMBlockBufferCreateEmpty(kCFAllocatorDefault, 2, 0, &buffer);
    if (sound->is_planar) {
        for (int32_t channel = 0; channel < sound->channels; channel++) {
            lmx_test_append_samples(buffer, sound, channel, sound->channels, sound->frames);
        }
    } else {
        lmx_test_append_samples(buffer, sound, 0, 1, sound->frames * sound->channels);
    }
    CMSampleBufferRef sample = NULL;
    CMAudioSampleBufferCreateWithPacketDescriptions(
        kCFAllocatorDefault, buffer, true, NULL, NULL, format, sound->frames, kCMTimeZero, NULL, &sample
    );
    CFRelease(buffer);
    CFRelease(format);
    return sample;
}

void lmx_macos_test_capture_stream_push_audio(LmxCaptureStream *stream, LmxTestSound sound, int64_t pts_us) {
    @autoreleasepool {
        CMSampleBufferRef sample = lmx_test_create_audio(&sound);
        dispatch_sync(stream->sample_queue, ^{
            lmx_accept_audio(stream, sample, pts_us);
        });
        CFRelease(sample);
    }
}

LmxByteBuf lmx_macos_test_stereo_pcm(LmxTestSound sound) {
    @autoreleasepool {
        CMSampleBufferRef sample = lmx_test_create_audio(&sound);
        size_t frames = 0;
        float *pcm = lmx_copy_stereo_pcm(sample, &frames);
        CFRelease(sample);
        LmxByteBuf out = lmx_copy_bytes(pcm, frames * 2 * sizeof(float));
        free(pcm);
        return out;
    }
}

size_t lmx_macos_test_count_due_pictures(const int64_t *times_us, size_t count, int32_t fps) {
    int64_t due_us = 0;
    size_t taken = 0;
    for (size_t i = 0; i < count; i++) {
        if (times_us[i] < due_us) continue;
        due_us = lmx_next_live_due(due_us, fps, times_us[i]);
        taken++;
    }
    return taken;
}

LmxByteBuf lmx_macos_test_annexb_of_segments(const uint8_t *first, size_t first_len, const uint8_t *second, size_t second_len) {
    @autoreleasepool {
        CMBlockBufferRef buffer = NULL;
        CMBlockBufferCreateEmpty(kCFAllocatorDefault, 2, 0, &buffer);
        CMBlockBufferAppendMemoryBlock(
            buffer, lmx_copy_bytes(first, first_len).data, first_len, kCFAllocatorMalloc, NULL, 0, first_len, 0
        );
        CMBlockBufferAppendMemoryBlock(
            buffer, lmx_copy_bytes(second, second_len).data, second_len, kCFAllocatorMalloc, NULL, 0, second_len, 0
        );
        CMVideoFormatDescriptionRef format = NULL;
        CMVideoFormatDescriptionCreate(kCFAllocatorDefault, kCMVideoCodecType_H264, 64, 48, NULL, &format);
        CMSampleBufferRef sample = NULL;
        size_t length = first_len + second_len;
        CMSampleBufferCreateReady(kCFAllocatorDefault, buffer, format, 1, 0, NULL, 1, &length, &sample);
        LmxEncodedVideoFrame frame;
        lmx_extract_avcc_or_annexb(sample, kLmxCodecH264, &frame);
        CFRelease(sample);
        CFRelease(format);
        CFRelease(buffer);
        lmx_free_bytes(frame.codec_config);
        return frame.data;
    }
}

void lmx_macos_test_vt_encoder_break_session(LmxVtEncoder *enc) {
    if (enc && enc->session) VTCompressionSessionInvalidate(enc->session);
}

void lmx_macos_test_capture_stream_break_encoders(LmxCaptureStream *stream) {
    dispatch_sync(stream->sample_queue, ^{
        lmx_macos_test_vt_encoder_break_session(stream->live_encoder);
        lmx_macos_test_vt_encoder_break_session(stream->recording_encoder);
    });
}

LmxAuthorityInfo lmx_macos_test_session_dictionary(bool present, int32_t on_console, int32_t locked) {
    @autoreleasepool {
        NSMutableDictionary *session = [NSMutableDictionary dictionary];
        // The value of kCGSessionOnConsoleKey, as the window server sends it.
        if (on_console >= 0) session[@"kCGSSessionOnConsoleKey"] = @(on_console != 0);
        if (locked >= 0) session[@"CGSSessionScreenIsLocked"] = @(locked != 0);
        LmxAuthorityInfo info;
        memset(&info, 0, sizeof(info));
        lmx_read_session_dictionary(present ? (__bridge CFDictionaryRef)session : NULL, &info);
        return info;
    }
}

void lmx_macos_test_picture_size(double points_wide, double points_high, float pixels_per_point, bool all_pixels, size_t *width, size_t *height) {
    lmx_picture_size(CGSizeMake(points_wide, points_high), pixels_per_point, all_pixels, width, height);
}

LmxPicture *lmx_macos_test_picture(const uint8_t *image, size_t len) {
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:image length:len];
        CGImageSourceRef source = CGImageSourceCreateWithData((__bridge CFDataRef)data, NULL);
        if (!source) return NULL;
        CGImageRef decoded = CGImageSourceCreateImageAtIndex(source, 0, NULL);
        CFRelease(source);
        return (LmxPicture *)decoded;
    }
}

bool lmx_macos_test_trust_options_are_the_ones_of_the_sdk(void) {
    @autoreleasepool {
        NSDictionary *options = lmx_trust_options();
        if (@available(macOS 27.3, *)) {
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 270300
            return [options isEqual:@{
                (__bridge NSString *)kAXTrustedCheckOptionTargetBundleIdentifier: (__bridge NSString *)kAXTrustedCheckTargetAllApplications
            }];
#else
            return options.count == 1;
#endif
        }
        return options == nil;
    }
}

uint64_t lmx_macos_test_watched_events(void) {
    return kLmxWatchedEvents;
}

static void lmx_test_ignore(__unused void *info) {
}

LmxInputMonitor *lmx_macos_test_input_monitor_create(int64_t synthetic_tag, bool is_off, LmxStopCallback on_stop, const void *context) {
    @autoreleasepool {
        struct LmxInputMonitor *mon = calloc(1, sizeof(struct LmxInputMonitor));
        mon->synthetic_tag = synthetic_tag;
        mon->is_off = is_off;
        mon->on_stop = on_stop;
        mon->context = context;
        CFRunLoopSourceContext source = {.perform = lmx_test_ignore};
        mon->source = CFRunLoopSourceCreate(kCFAllocatorDefault, 0, &source);
        lmx_input_monitor_start_thread(mon);
        return mon;
    }
}

void lmx_macos_test_input_monitor_receive(LmxInputMonitor *mon, LmxInputEvent event) {
    lmx_input_monitor_receive(mon, event);
}

struct LmxTestCallback {
    struct LmxInputMonitor *monitor;
    dispatch_semaphore_t started;
    atomic_bool ended;
};

static void lmx_test_run_slow_callback(void *info) {
    struct LmxTestCallback *test = info;
    dispatch_semaphore_signal(test->started);
    usleep(50 * 1000);
    // This event type carries no event, so the callback reads only the monitor.
    lmx_input_tap_callback(NULL, kCGEventTapDisabledByTimeout, NULL, test->monitor);
    atomic_store(&test->ended, true);
}

bool lmx_macos_test_input_monitor_stop_waits_for_the_callback(void) {
    @autoreleasepool {
        // Static, because the callback outlives this function when the stop does not wait.
        static struct LmxTestCallback test;
        test.monitor = calloc(1, sizeof(struct LmxInputMonitor));
        test.started = dispatch_semaphore_create(0);
        atomic_store(&test.ended, false);
        CFRunLoopSourceContext context = {.info = &test, .perform = lmx_test_run_slow_callback};
        test.monitor->source = CFRunLoopSourceCreate(kCFAllocatorDefault, 0, &context);
        lmx_input_monitor_start_thread(test.monitor);
        CFRunLoopSourceSignal(test.monitor->source);
        CFRunLoopWakeUp(test.monitor->run_loop);
        dispatch_semaphore_wait(test.started, DISPATCH_TIME_FOREVER);
        lmx_macos_input_monitor_stop(test.monitor);
        return atomic_load(&test.ended);
    }
}

LmxClipboardText lmx_macos_test_clipboard_text(const char *text, bool concealed) {
    @autoreleasepool {
        NSPasteboardItem *item = [[NSPasteboardItem alloc] init];
        [item setString:@(text) forType:NSPasteboardTypeString];
        if (concealed) [item setString:@"" forType:kLmxConcealedType];
        return lmx_clipboard_text(@[item]);
    }
}

bool lmx_macos_test_clipboard_copy_keeps_every_type(void) {
    @autoreleasepool {
        NSData *png = [NSData dataWithBytes:"\x89PNG" length:4];
        NSPasteboardItem *image = [[NSPasteboardItem alloc] init];
        [image setData:png forType:NSPasteboardTypePNG];
        NSPasteboardItem *text = [[NSPasteboardItem alloc] init];
        [text setString:@"plain" forType:NSPasteboardTypeString];
        [text setString:@"<b>rich</b>" forType:NSPasteboardTypeHTML];
        [text setString:@"" forType:kLmxTransientType];

        NSArray<NSPasteboardItem *> *copies = lmx_copy_pasteboard_items(@[image, text]);
        return copies.count == 2 && copies[0] != image && copies[1] != text
            && [[copies[0] dataForType:NSPasteboardTypePNG] isEqual:png]
            && [[copies[1] stringForType:NSPasteboardTypeString] isEqual:@"plain"]
            && [[copies[1] stringForType:NSPasteboardTypeHTML] isEqual:@"<b>rich</b>"]
            && [copies[1].types containsObject:kLmxTransientType];
    }
}

char *lmx_macos_test_outermost_page(const char *const *roles, const char *const *addresses, size_t count) {
    @autoreleasepool {
        __block size_t next = 0;
        NSString *page = lmx_ax_outermost_page(^NSString *(NSString **address) {
            if (next == count) return nil;
            *address = addresses[next] ? @(addresses[next]) : nil;
            return @(roles[next++]);
        });
        return page ? lmx_dup_nsstring(page) : NULL;
    }
}

typedef struct {
    LmxInputPermit permit;
    int count;
} LmxCountedPermit;

static bool lmx_count_question(const void *context) {
    LmxCountedPermit *counted = (LmxCountedPermit *)context;
    counted->count++;
    return counted->permit.is_ended(counted->permit.context);
}

bool lmx_macos_test_changes_ask(LmxInputPermit permit) {
    LmxCountedPermit counted = {permit, 0};
    LmxInputPermit asked = {lmx_count_question, &counted};
    LmxAxRequest request = lmx_ax_request_with_limit(NSEC_PER_SEC);
    request.permit = &asked;
    // A change without an element changes nothing, also when nobody asks.
    bool is_changed = lmx_ax_perform(&request, nil, kAXPressAction)
        || lmx_ax_set_value(&request, nil, kAXFocusedAttribute, kCFBooleanTrue);
    return !is_changed && counted.count == 2;
}

LmxAxNodeList lmx_macos_test_ax_walk(int32_t depth, int32_t children, LmxAxSearch search, int32_t read_us, int32_t limit_ms) {
    @autoreleasepool {
        LmxAxRequest request = lmx_ax_request_with_limit((uint64_t)limit_ms * NSEC_PER_MSEC);
        // Each element is its level. Only the last child of an element has children of its own.
        return lmx_ax_walk(@0, search, &request, ^bool(id element, LmxAxNode *node, NSArray **out_children) {
            int32_t level = [element intValue];
            usleep((useconds_t)read_us);
            lmx_ax_fill_node(@{(__bridge NSString *)kAXTitleAttribute: [@(abs(level)) stringValue]}, node);
            node->app_id = lmx_dup_nsstring(nil);
            node->app_name = lmx_dup_nsstring(nil);
            if (level < 0 || level >= depth) return true;
            NSMutableArray *list = [NSMutableArray array];
            for (int32_t i = 1; i < children; i++) [list addObject:@(-(level + 1))];
            [list addObject:@(level + 1)];
            *out_children = list;
            return true;
        });
    }
}

LmxAxNodeList lmx_macos_test_ax_walk_with_errors(int32_t element_error, int32_t children_error, LmxAxSearch search) {
    @autoreleasepool {
        LmxAxRequest request = lmx_ax_request_with_limit(NSEC_PER_SEC);
        LmxAxRequest *calls = &request;
        NSArray<NSString *> *names = @[(__bridge NSString *)kAXTitleAttribute, (__bridge NSString *)kAXChildrenAttribute];
        return lmx_ax_walk(@"window", search, calls, ^bool(id element, LmxAxNode *node, NSArray **children) {
            bool is_window = [element isEqual:@"window"];
            AXError reason = children_error;
            id list = is_window
                ? @[@"list"]
                : (__bridge_transfer id)AXValueCreate(kAXValueTypeAXError, &reason);
            NSDictionary *attributes = lmx_ax_take_attributes(
                calls, names, is_window ? kAXErrorSuccess : element_error, @[element, list]
            );
            if (!attributes) return false;
            lmx_ax_fill_node(attributes, node);
            node->app_id = lmx_dup_nsstring(nil);
            node->app_name = lmx_dup_nsstring(nil);
            id found = attributes[(__bridge NSString *)kAXChildrenAttribute];
            *children = [found isKindOfClass:NSArray.class] ? found : nil;
            return true;
        });
    }
}

void lmx_macos_test_ax_node(const char *role, const char *title, double value, bool is_boolean, LmxAxNode *out) {
    @autoreleasepool {
        id state = is_boolean ? (value != 0 ? @YES : @NO) : @(value);
        lmx_ax_fill_node(@{
            (__bridge NSString *)kAXRoleAttribute: @(role),
            (__bridge NSString *)kAXTitleAttribute: @(title),
            (__bridge NSString *)kAXValueAttribute: state,
            // An attribute that the element does not have.
            (__bridge NSString *)kAXDescriptionAttribute: [NSNull null],
        }, out);
    }
}

void lmx_macos_test_child_clip(const LmxAxNode *parent, LmxAxNode *child) {
    @autoreleasepool {
        CGRect clip = CGRectMake(parent->clip_x, parent->clip_y, parent->clip_width, parent->clip_height);
        lmx_ax_set_clip(child, lmx_ax_child_clip(parent, clip));
    }
}

void lmx_macos_test_ax_place(const LmxAxNode *parents, size_t count, LmxAxNode *node) {
    @autoreleasepool {
        __block size_t next = 0;
        lmx_ax_place_node(node, ^bool(LmxAxNode *parent) {
            if (next == count) return false;
            *parent = parents[next++];
            // `lmx_ax_place_node` frees them.
            parent->role = lmx_dup_cstring(parent->role);
            parent->title = lmx_dup_cstring(parent->title);
            return true;
        });
    }
}

// Stands for the window of the indicator, and for its view, because a test must not show a window.
@interface LmxTestHudWindow : NSObject
@property (nonatomic) BOOL canHide;
@property (nonatomic) BOOL releasedWhenClosed;
@property (nonatomic) BOOL opaque;
@property (nonatomic, strong) NSColor *backgroundColor;
@property (nonatomic) BOOL ignoresMouseEvents;
@property (nonatomic) NSWindowSharingType sharingType;
@property (nonatomic) NSWindowLevel level;
@property (nonatomic) NSWindowCollectionBehavior collectionBehavior;
@property (nonatomic) BOOL accessibilityElement;
@property (nonatomic) BOOL accessibilityHidden;
@property (nonatomic) BOOL privateEntry;
@property (nonatomic, copy) NSString *pillText;
@property (nonatomic) LmxHudPicture picture;
@property (nonatomic, strong) NSData *pixels;
@property (nonatomic) NSRect frame;
@property (nonatomic, getter=isVisible) BOOL visible;
@property (nonatomic, strong) NSMutableArray<NSString *> *calls;
@end

@implementation LmxTestHudWindow
- (instancetype)init {
    self = [super init];
    if (self) {
        // The defaults of an NSWindow.
        _canHide = YES;
        _releasedWhenClosed = YES;
        _opaque = YES;
        _sharingType = NSWindowSharingReadOnly;
        _accessibilityElement = YES;
    }
    return self;
}
- (id)contentView {
    return self;
}
- (void)setFrame:(NSRect)frame display:(BOOL)display {
    self.frame = frame;
}
- (void)setNeedsDisplay:(BOOL)needed {
}
- (void)orderFrontRegardless {
    self.visible = YES;
    [self.calls addObject:@"show"];
}
- (void)orderOut:(id)sender {
    self.visible = NO;
    [self.calls addObject:@"hide"];
}
- (void)close {
    [self.calls addObject:self.releasedWhenClosed ? @"close and release" : @"close"];
}
@end

@interface LmxTestHudIndicator : LmxHudIndicator
@property (nonatomic, strong) NSMutableArray<NSString *> *calls;
@end

@implementation LmxTestHudIndicator
- (NSWindow *)createWindow {
    LmxTestHudWindow *window = [[LmxTestHudWindow alloc] init];
    window.calls = self.calls;
    return (NSWindow *)window;
}
@end

LmxHudWindow *lmx_macos_test_hud_create(void) {
    dispatch_queue_t queue = dispatch_queue_create("dev.leapmux.computer.test-hud", DISPATCH_QUEUE_SERIAL);
    return (LmxHudWindow *)CFBridgingRetain([[LmxTestHudIndicator alloc] initWithQueue:queue]);
}

LmxTestHudState lmx_macos_test_hud_state(LmxHudWindow *hud) {
    @autoreleasepool {
        LmxHudIndicator *indicator = lmx_hud_indicator(hud);
        __block LmxTestHudState state = {0};
        // The earlier updates run first, because the queue is serial.
        dispatch_sync(indicator.queue, ^{
            LmxTestHudWindow *window = (LmxTestHudWindow *)indicator.window;
            state.visible = window.visible;
            state.can_hide = window.canHide;
            state.private_entry = window.privateEntry;
            state.takes_mouse_events = window && !window.ignoresMouseEvents;
            state.is_shared = window && window.sharingType != NSWindowSharingNone;
            state.is_accessible = window && (window.accessibilityElement || !window.accessibilityHidden);
            state.x = window.frame.origin.x;
            state.y = window.frame.origin.y;
            state.width = window.frame.size.width;
            state.height = window.frame.size.height;
            state.text = lmx_dup_nsstring(window.pillText);
        });
        return state;
    }
}

bool lmx_macos_test_hud_outlives_its_queued_updates(void) {
    dispatch_queue_t queue = dispatch_queue_create("dev.leapmux.computer.test-hud", DISPATCH_QUEUE_SERIAL);
    NSMutableArray<NSString *> *calls = [NSMutableArray array];
    __weak LmxTestHudIndicator *owner = nil;
    // The main thread is busy while the companion shows, hides and destroys the indicator.
    dispatch_suspend(queue);
    @autoreleasepool {
        LmxTestHudIndicator *indicator = [[LmxTestHudIndicator alloc] initWithQueue:queue];
        indicator.calls = calls;
        owner = indicator;
        LmxHudWindow *hud = (LmxHudWindow *)CFBridgingRetain(indicator);
        lmx_macos_hud_show(hud, 0, 0, 1512, 982, false, "Agent controls", &(LmxHudPicture){0});
        lmx_macos_hud_hide(hud);
        lmx_macos_hud_destroy(hud);
    }
    bool is_alive_while_queued = owner != nil && calls.count == 0;
    dispatch_resume(queue);
    dispatch_sync(queue, ^{});
    return is_alive_while_queued && [calls isEqual:@[@"show", @"hide", @"hide", @"close"]] && owner == nil;
}

LmxCaptureStream *lmx_macos_test_capture_stream_create(void) {
    @autoreleasepool {
        return lmx_capture_stream_alloc(kLmxCodecH264, 30, 1500);
    }
}

// Shows a picture of one color for each row. `bgra_of_row` gives it as the four bytes of a pixel.
static void lmx_test_push_rows(
    LmxCaptureStream *stream,
    int32_t width,
    int32_t height,
    NSDictionary *attachments,
    uint32_t (^bgra_of_row)(int32_t row)
) {
    @autoreleasepool {
        CVPixelBufferRef picture = NULL;
        NSDictionary *attrs = @{(__bridge NSString *)kCVPixelBufferIOSurfacePropertiesKey: @{}};
        if (CVPixelBufferCreate(
                kCFAllocatorDefault, (size_t)width, (size_t)height, kCVPixelFormatType_32BGRA,
                (__bridge CFDictionaryRef)attrs, &picture) != kCVReturnSuccess) return;
        CVBufferSetAttachments(picture, (__bridge CFDictionaryRef)attachments, kCVAttachmentMode_ShouldPropagate);
        CVPixelBufferLockBaseAddress(picture, 0);
        for (int32_t row = 0; row < height; row++) {
            uint8_t *pixels = (uint8_t *)CVPixelBufferGetBaseAddress(picture) + (size_t)row * CVPixelBufferGetBytesPerRow(picture);
            uint32_t bgra = bgra_of_row(row);
            memset_pattern4(pixels, &bgra, (size_t)width * 4);
        }
        CVPixelBufferUnlockBaseAddress(picture, 0);
        int64_t now_us = lmx_cmtime_to_us(CMClockGetTime(CMClockGetHostTimeClock()));
        dispatch_sync(stream->sample_queue, ^{
            lmx_accept_picture(stream, picture, now_us);
        });
        CVPixelBufferRelease(picture);
    }
}

void lmx_macos_test_capture_stream_push_picture(LmxCaptureStream *stream, int32_t width, int32_t height) {
    lmx_test_push_rows(stream, width, height, @{}, ^uint32_t(__unused int32_t row) {
        return 0x80808080;
    });
}

void lmx_macos_test_capture_stream_push_lines(LmxCaptureStream *stream, int32_t width, int32_t height) {
    lmx_test_push_rows(stream, width, height, @{}, ^uint32_t(int32_t row) {
        return row % 16 == 0 ? 0x00000000 : 0xFFFFFFFF;
    });
}

void lmx_macos_test_capture_stream_push_display_p3(LmxCaptureStream *stream, int32_t width, int32_t height, uint8_t red, uint8_t green, uint8_t blue) {
    NSDictionary *attachments = @{
        (__bridge NSString *)kCVImageBufferColorPrimariesKey: (__bridge NSString *)kCVImageBufferColorPrimaries_P3_D65,
        (__bridge NSString *)kCVImageBufferTransferFunctionKey: (__bridge NSString *)kCVImageBufferTransferFunction_sRGB,
    };
    lmx_test_push_rows(stream, width, height, attachments, ^uint32_t(__unused int32_t row) {
        return 0xFF000000u | (uint32_t)red << 16 | (uint32_t)green << 8 | blue;
    });
}

bool lmx_macos_test_decode_pixel(const uint8_t *keyframe, size_t len, int32_t column, int32_t row, uint8_t out_ycbcr[3]) {
    @autoreleasepool {
        // The units with the parameter sets describe the stream. Each other unit belongs to the
        // picture, and gets its length in place of the start code.
        const uint8_t start_code[] = {0, 0, 0, 1};
        const uint8_t *sets[2];
        size_t set_sizes[2];
        size_t set_count = 0;
        NSMutableData *units = [NSMutableData data];
        const uint8_t *end = keyframe + len;
        for (const uint8_t *unit = keyframe + 4; unit < end;) {
            const uint8_t *next = memmem(unit, (size_t)(end - unit), start_code, sizeof(start_code));
            size_t size = (size_t)((next ?: end) - unit);
            uint8_t type = unit[0] & 0x1F;
            if ((type == 7 || type == 8) && set_count < 2) {
                sets[set_count] = unit;
                set_sizes[set_count++] = size;
            } else {
                uint32_t big_endian_size = CFSwapInt32HostToBig((uint32_t)size);
                [units appendBytes:&big_endian_size length:sizeof(big_endian_size)];
                [units appendBytes:unit length:size];
            }
            unit = next ? next + sizeof(start_code) : end;
        }
        CMVideoFormatDescriptionRef format = NULL;
        if (CMVideoFormatDescriptionCreateFromH264ParameterSets(
                kCFAllocatorDefault, set_count, sets, set_sizes, 4, &format) != noErr) return false;
        CMBlockBufferRef buffer = NULL;
        size_t length = units.length;
        CMBlockBufferCreateWithMemoryBlock(
            kCFAllocatorDefault, units.mutableBytes, length, kCFAllocatorNull, NULL, 0, length, 0, &buffer
        );
        CMSampleBufferRef sample = NULL;
        CMSampleBufferCreateReady(kCFAllocatorDefault, buffer, format, 1, 0, NULL, 1, &length, &sample);

        // This format has the values of the stream, without a conversion to RGB.
        NSDictionary *pixels = @{
            (__bridge NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_444YpCbCr8BiPlanarVideoRange),
        };
        VTDecompressionSessionRef session = NULL;
        __block bool is_decoded = false;
        VTDecompressionSessionCreate(kCFAllocatorDefault, format, NULL, (__bridge CFDictionaryRef)pixels, NULL, &session);
        if (session) {
            VTDecompressionSessionDecodeFrameWithOutputHandler(session, sample, 0, NULL, ^(
                __unused OSStatus status, __unused VTDecodeInfoFlags flags, CVImageBufferRef picture, __unused CMTime pts, __unused CMTime duration
            ) {
                if (!picture) return;
                CVPixelBufferLockBaseAddress(picture, kCVPixelBufferLock_ReadOnly);
                const uint8_t *luma = CVPixelBufferGetBaseAddressOfPlane(picture, 0);
                const uint8_t *chroma = CVPixelBufferGetBaseAddressOfPlane(picture, 1);
                out_ycbcr[0] = luma[(size_t)row * CVPixelBufferGetBytesPerRowOfPlane(picture, 0) + (size_t)column];
                memcpy(out_ycbcr + 1, chroma + (size_t)row * CVPixelBufferGetBytesPerRowOfPlane(picture, 1) + (size_t)column * 2, 2);
                CVPixelBufferUnlockBaseAddress(picture, kCVPixelBufferLock_ReadOnly);
                is_decoded = true;
            });
            VTDecompressionSessionWaitForAsynchronousFrames(session);
            VTDecompressionSessionInvalidate(session);
            CFRelease(session);
        }
        CFRelease(sample);
        CFRelease(buffer);
        CFRelease(format);
        return is_decoded;
    }
}

bool lmx_macos_test_capture_hides_the_pointer(void) {
    @autoreleasepool {
        return !lmx_build_sc_config(640, 480, true, 30).showsCursor;
    }
}

bool lmx_macos_test_capture_gives_srgb(void) {
    @autoreleasepool {
        CFStringRef name = lmx_build_sc_config(640, 480, true, 30).colorSpaceName;
        return name && CFEqual(name, kCGColorSpaceSRGB);
    }
}

bool lmx_macos_test_picture_source_takes_a_size(void) {
    @autoreleasepool {
        LmxPictureCamera *camera = [[LmxPictureCamera alloc] init];
        camera.configuration = [[SCStreamConfiguration alloc] init];
        lmx_macos_picture_source_set_size((__bridge LmxPictureSource *)camera, 2078, 1350);
        return camera.configuration.width == 2078 && camera.configuration.height == 1350;
    }
}

bool lmx_macos_test_capture_stop_frees_its_queues(void) {
    __weak NSMutableArray *live = nil;
    __weak NSMutableArray *recorded = nil;
    __weak NSMutableArray *audio = nil;
    @autoreleasepool {
        LmxCaptureStream *stream = lmx_macos_test_capture_stream_create();
        live = stream->live_video_queue;
        recorded = stream->rec_video_queue;
        audio = stream->audio_queue;
        if (!live || !recorded || !audio) return false;
        lmx_macos_capture_stop(stream);
    }
    return !live && !recorded && !audio;
}

void lmx_macos_test_capture_stream_report_stop(LmxCaptureStream *stream, int64_t code) {
    @autoreleasepool {
        NSError *error = [NSError errorWithDomain:SCStreamErrorDomain code:code userInfo:nil];
        SCStream *none = nil;
        [stream->delegate stream:none didStopWithError:error];
    }
}

bool lmx_macos_test_capture_stream_report_status(LmxCaptureStream *stream, int32_t status) {
    return lmx_follow_frame_status(stream, status);
}

bool lmx_macos_test_stream_stop_drains_recording_and_clears_owner(void) {
    @autoreleasepool {
        // A stream without an SCStream captures nothing of the desktop.
        struct LmxCaptureStream *cs = lmx_capture_stream_alloc(kLmxCodecH264, 30, 1500);
        if (!cs) return false;
        LmxStreamDelegate *del = cs->delegate;

        // 1. Verify serialized recording start/stop on sample_queue works cleanly.
        if (!lmx_macos_capture_start_recording(cs, 5000, 0, 0)) {
            lmx_macos_capture_stop(cs);
            return false;
        }
        // Push kLmxMaxRecQueueDepth synthetic encoded frames without evicting any reference frame.
        for (size_t i = 0; i < kLmxMaxRecQueueDepth; i++) {
            LmxEncodedVideoFrame f;
            memset(&f, 0, sizeof(f));
            f.codec = kLmxCodecH264;
            f.keyframe = (i == 0);
            f.pts_us = (int64_t)(i * 33333);
            uint8_t dummy[5] = {0, 0, 0, 1, (uint8_t)(i & 0xFF)};
            f.data = lmx_copy_bytes(dummy, sizeof(dummy));
            lmx_push_video_frame_no_evict(cs->rec_video_queue, cs->queue_lock, &cs->rec_queue_depth, f);
        }
        // Confirm ZERO frames were evicted (oldest frame 0 is still front of queue!).
        if (atomic_load(&cs->rec_queue_depth) != kLmxMaxRecQueueDepth) {
            lmx_macos_capture_stop(cs);
            return false;
        }
        LmxEncodedVideoFrame first;
        if (!lmx_macos_capture_pop_recording_video(cs, &first) || !first.keyframe || first.pts_us != 0) {
            lmx_free_encoded_video_frame(&first);
            lmx_macos_capture_stop(cs);
            return false;
        }
        lmx_free_encoded_video_frame(&first);

        // 2. Verify stop unlinks delegate.owner on sample_queue and drains before freeing.
        lmx_macos_capture_stop_recording(cs);
        lmx_macos_capture_stop(cs);
        // Delegate's owner pointer MUST be NULL after stop so any late callback is a guaranteed no-op.
        return del.owner == NULL;
    }
}
