//! Tests with a real Chromium, a real Firefox and a real Visual Studio Code on private desktops. Each
//! test uses the ones that the host has, because no small package contains one.

use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

use super::accessibility::{AccessibleNode, Found};
use super::desktop_tests::{
    act, change_displays, check_pause_meanwhile, screenshot, session, sway_client, sway_fixture,
    x11_fixture, Client, TAB,
};
use super::tests::XvfbBackendFixture;
use super::tool::find_in_path;
use super::{display_area, LinuxBackend, LinuxSession};
use crate::backend::{BackendError, PlatformBackend as _};
use crate::inspect::ElementSearch;
use crate::platform::action::samples;
use crate::proto::leapmux::computer_ipc::v1::{ExecuteActionRequest, HitTestRequest};
use crate::proto::leapmux::v1::{
    ComputerAction, ComputerActionEffect, ComputerActionEffectStatus, ComputerFindQuery,
    ComputerTarget, HitTestComputerElementRequest,
};
use crate::runner::samples::{polled_each, without_polls};
use crate::session::InputPermit;
use crate::shots::{Element, RefSource};

/// The page shows the state of its fields in the title, except the password, of which it shows
/// the length.
const FORM: &str = r#"<!doctype html><meta charset="utf-8"><title>Form</title>
<div><div><div><p><label>Customer <input id="customer" value="old text"></label></p></div></div></div>
<p><label>Password <input id="password" type="password" value="old secret"></label></p>
<p><label>Comments <textarea id="comments">old comment</textarea></label></p>
<div contenteditable id="rich" role="textbox" aria-label="Rich text">some <b>old</b> text</div>
<p><label>Fixed <input id="fixed" readonly value="fixed"></label></p>
<p><a href="\#talk">Talk</a></p>
<div onclick="clicks++" style="width:80px;height:30px"></div>
<div>Plain text in a box</div>
<p><label>Size <select id="size"><option>Small<option>Medium<option>Large</select></label></p>
<script>
let clicks = 0;
onsubmit = () => false;
setInterval(() => {
  const value = id => document.getElementById(id).value;
  document.title = [value("customer"), value("password").length, value("comments"),
    document.getElementById("rich").innerText, clicks, value("size")].join("|");
}, 50);
</script>"#;

/// The articles of a long page, of which the window shows only the first ones.
const ARTICLE: &str = r#"<!doctype html><meta charset="utf-8"><title>Article</title>
<main><div id="all"></div></main><script>
let html = "";
for (let i = 0; i < 200; i++)
  html += `<section><div><div><p>Paragraph ${i} about <a href="\#a${i}">river ${i}</a> and <b>bold</b> text</p></div></div></section>`;
all.innerHTML = html;
</script>"#;

/// Fields and buttons below layers, as many pages have them: the list of a search field covers the
/// next field, and a picture covers the real check box. The title shows the state.
const LAYERS: &str = r#"<!doctype html><meta charset="utf-8"><title>Layers</title>
<style>body>*{position:absolute;left:20px;margin:0} #list{background:#ddd;width:300px;height:90px;z-index:2}
#picture{width:30px;height:30px;background:#00f} #check{width:30px;height:30px;margin:0;z-index:-1}
#glass{width:300px;height:60px;z-index:3}</style>
<input id="query" aria-label="Query" style="top:10px">
<ul id="list" hidden style="top:35px"><li>first<li>second</ul>
<input id="note" aria-label="Note" value="old note" style="top:50px">
<input id="city" aria-label="City" list="cities" style="top:140px">
<datalist id="cities"><option>Seoul<option>Suwon<option>Sydney</datalist>
<input id="street" aria-label="Street" style="top:170px">
<label style="top:200px;left:78px;width:30px;height:30px"><input id="check" type="checkbox" aria-label="Agree"
  style="position:absolute;left:0"><span id="picture" style="position:absolute;left:0"></span></label>
<textarea id="code" aria-label="Code" style="top:235px;width:290px;height:50px"></textarea>
<div id="glass" style="top:235px"></div>
<button id="save" onclick="saves++" style="top:300px">Save</button>
<a href="\#talk" style="top:325px;left:200px">Talk</a>
<script>
let saves = 0;
const field = id => document.getElementById(id);
field("query").onfocus = () => list.hidden = false;
field("query").onblur = () => list.hidden = true;
setInterval(() => {
  const text = id => field(id).value;
  // The page grows above the button.
  save.style.top = text("query") == "down" ? "345px" : "300px";
  save.textContent = `Save (${text("query").length})`;
  document.title = [text("query"), text("note"), text("city"), text("street"), text("code"),
    field("check").checked, saves].join("|");
}, 50);
</script>"#;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Engine {
    Chromium,
    Gecko,
    /// An editor on Electron, which draws its text above an input field.
    Code,
}

impl Engine {
    fn find(self) -> Option<PathBuf> {
        let names: &[&str] = match self {
            Self::Chromium => &["google-chrome", "chromium"],
            Self::Gecko => &["firefox", "firefox-esr"],
            Self::Code => &["code"],
        };
        names.iter().find_map(|name| find_in_path(name))
    }

    fn arguments(self, profile: &Path) -> Vec<String> {
        match self {
            Self::Chromium => vec![
                // The tests can run as root, which has no sandbox.
                "--no-sandbox".into(),
                "--test-type".into(),
                "--no-first-run".into(),
                "--no-default-browser-check".into(),
                "--disable-gpu".into(),
                "--window-size=780,580".into(),
                "--window-position=0,0".into(),
                format!("--user-data-dir={}", profile.display()),
            ],
            Self::Gecko => {
                // Without the welcome page and the other questions of a new profile.
                let settings = r#"user_pref("termsofuse.bypassNotification", true);
user_pref("browser.shell.checkDefaultBrowser", false);"#;
                std::fs::create_dir_all(profile).unwrap();
                std::fs::write(profile.join("user.js"), settings).unwrap();
                ["--width=780", "--height=580"].map(str::to_owned).into()
            }
            Self::Code => {
                // The chat has an editor of its own.
                let settings =
                    r#"{"chat.disableAIFeatures": true, "workbench.startupEditor": "none"}"#;
                std::fs::create_dir_all(profile.join("User")).unwrap();
                std::fs::write(profile.join("User/settings.json"), settings).unwrap();
                vec![
                    "--no-sandbox".into(),
                    "--disable-gpu".into(),
                    "--skip-welcome".into(),
                    "--skip-release-notes".into(),
                    "--disable-workspace-trust".into(),
                    format!("--user-data-dir={}", profile.display()),
                ]
            }
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Desktop {
    X11,
    /// The program draws more than one pixel for each of its units.
    ScaledX11,
    Sway,
}

/// An element that a search found.
type Control = (Element, AccessibleNode);

/// A browser window on a private desktop.
struct Browser {
    engine: Engine,
    desktop: Desktop,
    fixture: XvfbBackendFixture,
    /// An application on the same X11 desktop.
    client: Option<Client>,
    /// The file that the browser shows.
    file: PathBuf,
    _directory: tempfile::TempDir,
}

impl Browser {
    /// Starts the program with a file on X11, or on Sway.
    fn start(engine: Engine, (name, content): (&str, &str), desktop: Desktop) -> Option<Self> {
        let program = engine.find()?;
        // The directory of the Sway desktop holds its sockets.
        let (fixture, client, directory) = if desktop == Desktop::Sway {
            let (fixture, directory) = sway_fixture(None)?;
            (fixture, None, directory)
        } else {
            let (fixture, client) = x11_fixture(None)?;
            (fixture, Some(client), tempfile::tempdir().unwrap())
        };
        let file = directory.path().join(name);
        std::fs::write(&file, content).unwrap();
        // Visual Studio Code has settings in the home directory that its option does not move.
        let home = format!("HOME={}", directory.path().display());
        let profile = directory.path().join("profile");
        // The profile of the virtual desktop has precedence over `--profile`.
        let firefox_profile = format!("XRE_PROFILE_PATH={}", profile.display());
        let mut args = vec!["env".into(), home, firefox_profile];
        if desktop == Desktop::ScaledX11 && engine == Engine::Gecko {
            args.push("GDK_SCALE=2".into());
        }
        args.push(program.display().to_string());
        args.extend(engine.arguments(&profile));
        // The last one of two equal options counts.
        args.extend(match (desktop, engine) {
            (Desktop::ScaledX11, Engine::Chromium) => vec![
                "--force-device-scale-factor=1.5".to_owned(),
                "--window-size=520,390".to_owned(),
            ],
            (Desktop::ScaledX11, Engine::Gecko) => {
                vec!["--width=450".to_owned(), "--height=290".to_owned()]
            }
            _ => Vec::new(),
        });
        args.push(if engine == Engine::Code {
            file.display().to_string()
        } else {
            format!("file://{}", file.display())
        });
        let mut browser = Self {
            engine,
            desktop,
            fixture,
            client,
            file,
            _directory: directory,
        };
        let permit = InputPermit::for_test();
        let backend = browser.backend();
        without_polls(|meanwhile| backend.run_program(TAB, &permit, &args, meanwhile)).unwrap();
        Some(browser)
    }

    /// Opens `page` on X11, or on Sway.
    fn open(engine: Engine, page: &str, desktop: Desktop) -> Option<Self> {
        let page = page.replace("\\#", "#");
        let mut browser = Self::start(engine, ("page.html", &page), desktop)?;
        let has_page = |found: &Found| {
            let is_shown =
                |element: &Element| element.name.contains("river 0") || element.name == "Talk";
            found.elements.iter().any(|(element, _)| is_shown(element))
        };
        browser.wait_for("the page", |_, found| has_page(found));
        Some(browser)
    }

    fn backend(&mut self) -> &mut LinuxBackend {
        &mut self.fixture.0
    }

    /// The elements of a snapshot.
    fn snapshot(&mut self) -> Found {
        self.search(&ElementSearch::snapshot())
    }

    /// The elements whose name or value holds `text`, from a complete search.
    fn find(&mut self, text: &str) -> Found {
        self.complete(|browser| browser.find_once(text))
    }

    /// As `find`, from one search, which can be incomplete.
    fn find_once(&mut self, text: &str) -> Found {
        let text = text.into();
        let query = ComputerFindQuery {
            text,
            ..Default::default()
        };
        self.search(&ElementSearch::find(&query).unwrap())
    }

    fn search(&mut self, search: &ElementSearch) -> Found {
        let session = session(self.backend());
        let windows = session.windows().unwrap();
        let display = display_area(&session.displays[0]);
        session
            .accessibility_bus()
            .and_then(|bus| {
                bus.search(&windows, &display, search, &mut || {})
                    .map_err(BackendError::unavailable)
            })
            .unwrap()
    }

    /// Repeats a search until it is complete. A browser on a busy host can leave a question without an
    /// answer, and the reply then says so.
    fn complete(&mut self, search: impl Fn(&mut Self) -> Found) -> Found {
        let deadline = Instant::now() + Duration::from_secs(20);
        loop {
            let found = search(self);
            if !found.is_truncated {
                return found;
            }
            assert!(Instant::now() < deadline, "{found:?}");
        }
    }

    fn wait_for(&mut self, what: &str, mut is_ready: impl FnMut(&mut Self, &Found) -> bool) {
        let deadline = Instant::now() + Duration::from_secs(60);
        loop {
            let found = self.snapshot();
            if is_ready(self, &found) {
                return;
            }
            let names: Vec<_> = found
                .elements
                .iter()
                .map(|(element, _)| &element.name)
                .collect();
            let notice = found.notice;
            assert!(Instant::now() < deadline, "no {what}: {notice:?} {names:?}");
            std::thread::sleep(Duration::from_millis(50));
        }
    }

    /// Performs an action on an element through a ref, as an agent does.
    fn act_on(
        &mut self,
        control: Control,
        action: impl FnOnce(Option<ComputerTarget>) -> ComputerAction,
    ) -> Result<ComputerActionEffect, BackendError> {
        let LinuxSession { core, elements, .. } = session(self.backend());
        let refs = elements.register(&mut core.shots, RefSource::Snapshot, vec![control]);
        let reply = act(self.backend(), false, action(samples::by_ref(&refs[0])))?;
        Ok(reply.effect.unwrap())
    }

    fn click_on(&mut self, control: Control) -> Result<(), BackendError> {
        self.act_on(control, |target| samples::action("click", target))
            .map(|_| ())
    }

    /// The control with a name.
    fn control(&mut self, name: &str) -> Control {
        let mut found = self.find(name).elements;
        found.retain(|(element, _)| {
            element.name.starts_with(name) && !matches!(&*element.role, "static" | "label")
        });
        assert_eq!(found.len(), 1, "{name}: {found:?}");
        found.remove(0)
    }

    /// Fills the field with a name.
    fn fill(&mut self, name: &str, text: &str) -> Result<ComputerActionEffect, BackendError> {
        let field = self.control(name);
        self.fill_element(field, text)
    }

    fn fill_element(
        &mut self,
        field: Control,
        text: &str,
    ) -> Result<ComputerActionEffect, BackendError> {
        self.act_on(field, |target| samples::fill(target, text))
    }

    /// Waits until the title of the page has the state of the fields.
    fn expect(&mut self, state: &str) {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            let titles: Vec<_> = session(self.backend())
                .windows()
                .unwrap()
                .into_iter()
                .map(|window| window.info.title)
                .collect();
            if titles.iter().any(|title| title.starts_with(state)) {
                return;
            }
            assert!(Instant::now() < deadline, "{titles:?} instead of {state:?}");
            std::thread::sleep(Duration::from_millis(20));
        }
    }
}

fn on_each_desktop(engines: &[Engine], page: &str, check: impl Fn(&mut Browser)) {
    on_desktops(&[Desktop::X11, Desktop::Sway], engines, page, check);
}

fn on_desktops(desktops: &[Desktop], engines: &[Engine], page: &str, check: impl Fn(&mut Browser)) {
    for engine in engines {
        for desktop in desktops {
            if let Some(mut browser) = Browser::open(*engine, page, *desktop) {
                check(&mut browser);
            }
        }
    }
}

const BOTH: [Engine; 2] = [Engine::Chromium, Engine::Gecko];

const EACH_DESKTOP: [Desktop; 3] = [Desktop::X11, Desktop::ScaledX11, Desktop::Sway];

#[test]
fn a_browser_shows_its_page_without_an_option() {
    on_each_desktop(&BOTH, FORM, |browser| {
        let found = browser.complete(Browser::snapshot);
        assert!(found.notice.is_none(), "{found:?}");
        let names: Vec<_> = found
            .elements
            .iter()
            .map(|(element, _)| &*element.name)
            .collect();
        for name in [
            "Customer",
            "Password",
            "Comments",
            "Rich text",
            "Fixed",
            "Talk",
        ] {
            assert!(names.contains(&name), "{name} is missing: {names:?}");
        }
        let unnamed: Vec<_> = found
            .elements
            .iter()
            .map(|(element, _)| element)
            .filter(|element| element.name.is_empty() && element.value.is_empty())
            .collect();
        // Only the boxes that react to a click, such as the one in the page.
        let (width, height) = (80.0, 30.0);
        let is_in_page =
            |element: &&&Element| (element.bounds.width, element.bounds.height) == (width, height);
        assert_eq!(unnamed.iter().filter(is_in_page).count(), 1, "{unnamed:?}");
        assert!(unnamed.len() <= 4, "{unnamed:?}");
        let is_plain_text = |(element, _): &Control| {
            [&element.name, &element.value].contains(&&"Plain text in a box".to_owned())
        };
        assert!(found.elements.iter().any(is_plain_text), "{names:?}");
        let password = found
            .elements
            .iter()
            .map(|(element, _)| element)
            .find(|element| element.name == "Password" && element.role == "password text");
        assert!(password.is_some_and(|field| field.redacted && field.value.is_empty()));
    });
}

/// An agent takes a complete reply without the element as the proof that the page has none.
#[test]
fn no_complete_reply_misses_an_element_that_the_page_replaces_all_the_time() {
    const CHANGING: &str = r#"<!doctype html><meta charset="utf-8"><title>Changing</title>
<p><a href="\#talk">Talk</a></p>
<div id="part"><p><label>Customer <input value="text"></label></p></div>
<script>setInterval(() => part.replaceWith(part.cloneNode(true)), 25);</script>"#;
    for engine in BOTH {
        let Some(mut browser) = Browser::open(engine, CHANGING, Desktop::X11) else {
            continue;
        };
        for _ in 0..10 {
            let found = browser.find_once("Customer");
            assert!(
                found.is_truncated || !found.elements.is_empty(),
                "{engine:?}: {found:?}"
            );
        }
    }
}

#[test]
fn fill_replaces_the_text_of_each_kind_of_field_in_a_browser() {
    on_each_desktop(&BOTH, FORM, |browser| {
        browser.expect("old text|10|old comment|some old text|0");
        let effect = browser.fill("Customer", "Grüße 日本").unwrap();
        assert_eq!(effect.status(), ComputerActionEffectStatus::Confirmed);
        browser.expect("Grüße 日本|10|old comment|some old text|0");
        browser.fill("Customer", "").unwrap();
        browser.expect("|10|old comment|some old text|0");
        // Nobody reads a password, so nothing confirms it.
        let effect = browser.fill("Password", "new secret 1").unwrap();
        assert_ne!(effect.status(), ComputerActionEffectStatus::Confirmed);
        assert!(effect.error_message.contains("password field"));
        browser.expect("|12|old comment|some old text|0");
        browser.fill("Password", "").unwrap();
        browser.expect("|0|old comment|some old text|0");
        let effect = browser.fill("Comments", "first\nsecond").unwrap();
        assert_eq!(effect.status(), ComputerActionEffectStatus::Confirmed);
        browser.expect("|0|first second|some old text|0");
        let effect = browser.fill("Rich text", "new").unwrap();
        assert_eq!(effect.status(), ComputerActionEffectStatus::Confirmed);
        browser.expect("|0|first second|new|0");
        let error = browser.fill("Fixed", "text").unwrap_err();
        assert!(error.message.contains("read-only"), "{}", error.message);
        if browser.engine == Engine::Chromium {
            let error = browser.fill("Customer", "a\tb").unwrap_err();
            assert!(error.message.contains("tab character"), "{error:?}");
        }
        browser.expect("|0|first second|new|0");
    });
}

#[test]
fn a_pause_before_a_field_has_the_focus_types_nothing() {
    /// The field never keeps the focus.
    const SHY: &str = r#"<!doctype html><title>Shy</title>
<input aria-label="river 0" onfocus="this.blur()" value="old">"#;
    let Some(mut browser) = Browser::open(Engine::Chromium, SHY, Desktop::X11) else {
        return;
    };
    let mut found = browser.find("river 0").elements;
    found.retain(|(element, _)| element.role == "entry");
    let backend = browser.backend();
    let LinuxSession { core, elements, .. } = session(backend);
    let refs = elements.register(&mut core.shots, RefSource::Snapshot, found);
    let request = || ExecuteActionRequest {
        tab_id: TAB.into(),
        session_generation: 1,
        action: Some(samples::fill(samples::by_ref(&refs[0]), "new")),
        ..Default::default()
    };
    let refused = without_polls(|meanwhile| backend.execute_action(request(), meanwhile));
    let refused = refused.err().unwrap();
    assert!(refused.message.contains("focus"), "{}", refused.message);
    change_displays(backend);
    let (result, events) = polled_each(Duration::ZERO, |meanwhile| {
        backend.execute_action(request(), meanwhile)
    });
    check_pause_meanwhile(&result.err().unwrap(), &events);
}

#[test]
fn a_ref_of_a_part_of_a_formatted_text_replaces_the_complete_text() {
    on_each_desktop(&[Engine::Chromium], FORM, |browser| {
        let mut parts = browser.find("old").elements;
        parts.retain(|(element, _)| element.name == "old");
        assert_eq!(parts.len(), 1, "{parts:?}");
        let effect = browser.fill_element(parts.remove(0), "new").unwrap();
        assert_eq!(effect.status(), ComputerActionEffectStatus::Confirmed);
        browser.expect("old text|10|old comment|new|0");
    });
}

#[test]
fn a_picked_element_has_a_ref_for_an_action() {
    let Some(mut browser) = Browser::open(Engine::Chromium, FORM, Desktop::X11) else {
        return;
    };
    let (x, y) = browser.control("Customer").0.click_point.unwrap();
    let request = HitTestRequest {
        tab_id: TAB.into(),
        session_generation: 1,
        req: Some(HitTestComputerElementRequest {
            x,
            y,
            ..Default::default()
        }),
    };
    let pick = browser.backend().hit_test(request).unwrap().pick.unwrap();
    assert_eq!(pick.name, "Customer");
    let fill = samples::fill(samples::by_ref(&pick.ref_id), "Maria");
    act(browser.backend(), false, fill).unwrap();
    browser.expect("Maria|10|");
}

#[test]
fn a_fill_in_a_window_without_the_focus_clicks_the_field_first() {
    let Some(mut browser) = Browser::open(Engine::Chromium, FORM, Desktop::Sway) else {
        return;
    };
    let field = browser.control("Customer");
    let directory = browser.file.parent().unwrap().to_owned();
    let Some(client) = sway_client(browser.backend(), &directory) else {
        return;
    };
    let window = client.open((0, 0, 200, 200), [9, 9, 9, 0], ("notes", "Notes"));
    client.set_text(window, "WM_NAME", "Shopping list");
    client.sync();
    let has_focus = |browser: &mut Browser, title: &str| {
        let windows = session(browser.backend()).windows().unwrap();
        windows
            .iter()
            .any(|window| window.info.focused && window.info.title.contains(title))
    };
    let deadline = Instant::now() + Duration::from_secs(10);
    while !has_focus(&mut browser, "Shopping list") {
        assert!(Instant::now() < deadline, "the new window gets the focus");
        std::thread::sleep(Duration::from_millis(20));
    }
    browser.fill_element(field, "Maria").unwrap();
    browser.expect("Maria|10|");
    assert!(has_focus(&mut browser, "Maria"));
}

#[test]
fn a_text_never_reaches_the_field_that_took_the_focus_from_the_right_one() {
    const PAGE: &str = r#"<!doctype html><meta charset="utf-8"><title>Focus</title>
<input id="other" aria-label="Other" value="kept">
<input aria-label="Name" onfocus="other.focus()"> <a href="\\#talk">Talk</a>
<script>setInterval(() => document.title = other.value, 50);</script>"#;
    on_each_desktop(&[Engine::Chromium], PAGE, |browser| {
        let error = browser.fill("Name", "text").unwrap_err();
        assert!(
            error.message.contains("did not take the focus"),
            "{error:?}"
        );
        browser.expect("kept");
    });
}

#[test]
fn an_item_of_an_open_list_gets_a_click_by_its_ref() {
    let check = |browser: &mut Browser| {
        let click = |browser: &mut Browser, name: &str| {
            let mut element = None;
            browser.wait_for(name, |_, found| {
                let is_target = |(element, _): &&Control| {
                    element.name == name && !matches!(&*element.role, "static" | "label")
                };
                element = found.elements.iter().find(is_target).cloned();
                element.is_some()
            });
            browser.click_on(element.unwrap())
        };
        browser.expect("old text|10|old comment|some old text|0|Small");
        click(browser, "Size").unwrap();
        // Firefox ignores a click directly after it opened a list.
        std::thread::sleep(Duration::from_secs(1));
        click(browser, "Large").unwrap();
        browser.expect("old text|10|old comment|some old text|0|Large");
    };
    on_each_desktop(&[Engine::Chromium], FORM, check);
    // Without a window manager, a list of Firefox on X11 takes only keys.
    if let Some(mut browser) = Browser::open(Engine::Gecko, FORM, Desktop::Sway) {
        check(&mut browser);
    }
}

#[test]
fn a_search_in_a_long_page_sees_each_visible_element() {
    on_each_desktop(&BOTH, ARTICLE, |browser| {
        let found = browser.complete(Browser::snapshot);
        let links = found.elements.iter();
        let links = links.filter(|(element, _)| element.role == "link").count();
        assert!(links > 5, "{found:?}");
        let found = browser.find("river 3");
        assert_eq!(found.elements.len(), 1);
    });
}

#[test]
fn chromium_gets_each_symbol_that_the_keyboard_lacks() {
    on_each_desktop(&[Engine::Chromium], FORM, |browser| {
        // More symbols than the extra keys of a keyboard, so each of these keys types one.
        let text: String = ('À'..='ÿ')
            .chain('ぁ'..='ん')
            .filter(|c| c.is_alphabetic())
            .collect();
        browser.fill("Customer", &text).unwrap();
        browser.expect(&format!("{text}|10|old comment|some old text|0"));
    });
}

#[test]
fn the_element_is_where_the_picture_shows_it() {
    const MARK: &str = r#"<!doctype html><title>Mark</title><body style="margin:0">
<button aria-label="river 0" style="position:absolute;left:100px;top:100px;width:80px;height:40px;background:#f00;border:0"></button>"#;
    on_desktops(&EACH_DESKTOP, &BOTH, MARK, |browser| {
        // A scaled edge can lie between two pixels.
        let blur = u32::from(browser.desktop == Desktop::ScaledX11);
        // A browser can still move its page directly after the start.
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            let bounds = browser.find("river 0").elements[0].0.bounds;
            let pixel = screenshot(browser.backend());
            let (left, top) = (bounds.x as u32, bounds.y as u32);
            let (right, bottom) = (left + bounds.width as u32, top + bounds.height as u32);
            let is_red = |x, y| pixel(x, y)[..3] == [255, 0, 0];
            let holds_the_mark =
                is_red(left + blur, top + blur) && is_red(right - 1 - blur, bottom - 1 - blur);
            let is_red_around = is_red(left - 1 - blur, top + blur)
                || is_red(left + blur, top - 1 - blur)
                || is_red(right + blur, top + blur)
                || is_red(left + blur, bottom + blur);
            if holds_the_mark && !is_red_around {
                return;
            }
            assert!(Instant::now() < deadline, "the mark is not at {bounds:?}");
            std::thread::sleep(Duration::from_millis(100));
        }
    });
}

#[test]
fn a_click_reaches_the_controls_and_the_page_of_a_scaled_browser() {
    const PAGE: &str = r#"<!doctype html><meta charset="utf-8"><title>Scaled</title>
<button onclick="clicks++">Count</button>
<select id="size" aria-label="Size"><option>Small<option>Large</select> <a href="\#talk">Talk</a>
<script>
let clicks = 0;
const start = performance.getEntriesByType("navigation")[0].type;
setInterval(() => document.title = [start, clicks, size.value].join("|"), 50);
</script>"#;
    on_desktops(&[Desktop::ScaledX11], &BOTH, PAGE, |browser| {
        browser.expect("navigate|0|Small");
        let count = browser.control("Count");
        browser.click_on(count).unwrap();
        browser.expect("navigate|1|Small");
        // Without a window manager, a list of Firefox on X11 takes only keys.
        if browser.engine == Engine::Chromium {
            let size = browser.control("Size");
            browser.click_on(size).unwrap();
            let mut large = None;
            browser.wait_for("an open list", |_, found| {
                let mut elements = found.elements.iter();
                large = elements
                    .find(|(element, _)| element.name == "Large")
                    .cloned();
                large.is_some()
            });
            browser.click_on(large.unwrap()).unwrap();
            browser.expect("navigate|1|Large");
        }
        let reload = browser.control("Reload");
        // Firefox shows Reload before it enables the button, so a click meant
        // for Stop cannot immediately reload the page.
        if browser.engine == Engine::Gecko {
            let bus = session(browser.backend()).accessibility_bus().unwrap();
            browser.wait_for("an enabled Reload button", |_, _| bus.enabled(&reload.1));
        }
        browser.click_on(reload).unwrap();
        browser.expect("reload|0|");
    });
}

#[test]
fn a_layer_of_the_page_prevents_no_fill_and_no_click() {
    on_each_desktop(&BOTH, LAYERS, |browser| {
        browser.expect("|old note||||false|0");
        // The list of the first field covers the second one until the first one loses the focus.
        let (note, save) = (browser.control("Note"), browser.control("Save"));
        browser.fill("Query", "down").unwrap();
        browser.fill_element(note, "new note").unwrap();
        browser.expect("down|new note||||false|0");
        // The button has another place and another number now.
        browser.click_on(save).unwrap();
        browser.expect("down|new note||||false|1");
        let agree = browser.control("Agree");
        browser.click_on(agree).unwrap();
        browser.expect("down|new note||||true|1");
        browser.fill("Code", "below a glass").unwrap();
        browser.expect("down|new note|||below a glass|true|1");
    });
}

#[test]
fn an_open_list_of_a_browser_prevents_no_fill() {
    on_each_desktop(&BOTH, LAYERS, |browser| {
        let (street, agree) = (browser.control("Street"), browser.control("Agree"));
        // The browser shows the cities with an "S" above the next field.
        browser.fill("City", "Se").unwrap();
        browser.fill_element(street, "Mapo-daero 1").unwrap();
        browser.expect("|old note|Se|Mapo-daero 1||false|0");
        browser.fill("City", "S").unwrap();
        // On Sway, the list is no window of its own, and the click only closes it.
        if browser.client.is_some() {
            browser.wait_for("an open list", |browser, _| {
                let windows = session(browser.backend()).windows().unwrap();
                windows
                    .iter()
                    .any(|window| !window.is_application && window.visible)
            });
            let error = browser.click_on(agree).unwrap_err();
            assert!(error.message.contains("Press Escape"), "{error:?}");
        }
        browser.expect("|old note|S|Mapo-daero 1||false|0");
    });
}

#[test]
fn a_window_of_another_application_above_an_element_prevents_the_action() {
    for engine in BOTH {
        let Some(mut browser) = Browser::open(engine, LAYERS, Desktop::X11) else {
            continue;
        };
        let (note, save) = (browser.control("Note"), browser.control("Save"));
        let client = browser.client.as_ref().unwrap();
        let area = (0, 0, 700, 300);
        let window = client.open(area, [9, 9, 9, 0], ("notes", "Notes"));
        client.set_text(window, "WM_NAME", "Shopping list");
        client.sync();
        let error = browser.fill_element(note, "text").unwrap_err();
        let message = &error.message;
        assert!(
            message.contains("\"Shopping list\"") && message.contains("covers"),
            "{message}"
        );
        // The rest of the page is free.
        browser.click_on(save).unwrap();
        browser.expect("|old note||||false|1");
    }
}

/// Waits until a file has the given text, and ignores a line break at its end.
fn wait_for_file(file: &Path, text: &str) {
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        let content = std::fs::read_to_string(file).unwrap_or_default();
        if content.trim_end() == text {
            return;
        }
        assert!(Instant::now() < deadline, "{content:?} instead of {text:?}");
        std::thread::sleep(Duration::from_millis(50));
    }
}

#[test]
fn the_editor_and_the_terminal_of_visual_studio_code_get_a_text_by_their_refs() {
    for desktop in [Desktop::X11, Desktop::Sway] {
        let file = ("notes.txt", "old text\nold line\n");
        let Some(mut browser) = Browser::start(Engine::Code, file, desktop) else {
            continue;
        };
        let wait_for_field = |browser: &mut Browser, name: &str| {
            let mut field = None;
            browser.wait_for(name, |_, found| {
                let is_field = |(element, _): &&Control| {
                    element.role == "entry" && element.name.contains(name)
                };
                field = found.elements.iter().find(is_field).cloned();
                field.is_some()
            });
            field.unwrap()
        };
        let press = |browser: &mut Browser, keys: &str| {
            act(browser.backend(), false, samples::chord("press", keys)).unwrap();
        };
        let editor = wait_for_field(&mut browser, "editor is not accessible");
        // The same ref is right again after the first text.
        for text in ["first\nsecond", "third"] {
            browser.fill_element(editor.clone(), text).unwrap();
            press(&mut browser, "Ctrl+s");
            wait_for_file(&browser.file, text);
        }

        press(&mut browser, "Ctrl+`");
        let terminal = wait_for_field(&mut browser, "Terminal");
        // The editor has the focus now.
        browser.click_on(editor).unwrap();
        let output = browser.file.with_file_name("output.txt");
        let command = format!("echo done > {}", output.display());
        browser.fill_element(terminal, &command).unwrap();
        press(&mut browser, "Enter");
        wait_for_file(&output, "done");
        wait_for_file(&browser.file, "third");
    }
}
