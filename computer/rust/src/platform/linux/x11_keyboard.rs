//! The keyboard of an X11 desktop: its layout, single keys, and text.
//!
//! A character without a key on the present layout gets a key code that the layout leaves free.
//! An application asks the server for the symbol of a key only when it handles the event, which
//! can be much later. So an added key keeps its symbol until each application read its events.

use std::collections::BTreeMap;

/// A key of the present keyboard layout.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct Key {
    pub(super) code: u8,
    pub(super) needs_shift: bool,
}

/// The symbols that each key gives. 0 means no symbol.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub(super) struct KeyboardLayout {
    /// The lowest key code.
    pub(super) first: u8,
    /// The number of the symbols of each key. The later ones belong to AltGr and to the other
    /// layouts of the keyboard, so one key is not enough for them.
    pub(super) columns: usize,
    /// The symbols of all keys, in the order of their codes.
    pub(super) symbols: Vec<u32>,
}

impl KeyboardLayout {
    fn keys(&self) -> impl Iterator<Item = (u8, &[u32])> {
        let codes = self.first..=u8::MAX;
        codes.zip(self.symbols.chunks_exact(self.columns.max(1)))
    }

    /// Finds the first key that gives `symbol` without a modifier, or else with Shift.
    pub(super) fn find(&self, symbol: u32) -> Option<Key> {
        [false, true].into_iter().find_map(|needs_shift| {
            self.keys()
                .find(|(_, symbols)| symbols.get(usize::from(needs_shift)) == Some(&symbol))
                .map(|(code, _)| Key { code, needs_shift })
        })
    }

    /// The symbols of a key without a modifier and with Shift.
    fn symbols_of(&self, code: u8) -> [u32; 2] {
        let found = self.keys().find(|(known, _)| *known == code);
        found.map_or([0; 2], |(_, symbols)| {
            [0, 1].map(|column| symbols.get(column).copied().unwrap_or(0))
        })
    }

    /// The codes of the keys without a symbol.
    fn free_codes(&self) -> impl Iterator<Item = u8> + '_ {
        self.keys()
            .filter(|(_, symbols)| symbols.iter().all(|symbol| *symbol == 0))
            .map(|(code, _)| code)
    }

    /// Hides the symbols of a key. The key does not become free.
    fn hide(&mut self, code: u8) {
        /// `XK_VoidSymbol`, which no text holds.
        const NO_CHARACTER: u32 = 0xff_ffff;
        let mut keys = self.symbols.chunks_exact_mut(self.columns.max(1));
        let index = code.checked_sub(self.first).map(usize::from);
        if let Some(symbols) = index.and_then(|index| keys.nth(index)) {
            symbols.fill(NO_CHARACTER);
        }
    }
}

/// An added key in the record of a desktop. The record has the keys of each companion that uses the
/// desktop, such as the ones of two Workers.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct RecordedKey {
    /// The window of the companion that added the key.
    owner: u32,
    code: u8,
    symbols: [u32; 2],
}

impl RecordedKey {
    /// Reads the numbers of a record.
    fn read(numbers: &[u32]) -> Vec<Self> {
        let key = |&[owner, code, plain, shifted]: &[u32; 4]| {
            Some(Self {
                owner,
                code: u8::try_from(code).ok()?,
                symbols: [plain, shifted],
            })
        };
        let (keys, _) = numbers.as_chunks();
        keys.iter().filter_map(key).collect()
    }

    fn numbers(self) -> [u32; 4] {
        let [plain, shifted] = self.symbols;
        [self.owner, self.code.into(), plain, shifted]
    }
}

/// The symbols that LeapMux gave to free key codes, without a modifier and with Shift.
///
/// A key with one symbol has it twice. The server would otherwise add the other case of a letter,
/// and the key of `Ü` would give `ü`.
#[derive(Debug, Default)]
struct AddedKeys(BTreeMap<u8, [u32; 2]>);

impl AddedKeys {
    /// Takes the keys of a companion that ended without their removal.
    fn take_over(&mut self, keys: &[RecordedKey]) {
        for key in keys {
            self.0.entry(key.code).or_insert(key.symbols);
        }
    }

    /// The keys for the record.
    fn recorded(&self, owner: u32) -> impl Iterator<Item = RecordedKey> + '_ {
        self.0.iter().map(move |(code, symbols)| RecordedKey {
            owner,
            code: *code,
            symbols: *symbols,
        })
    }

    /// Forgets each key that another program changed, such as for another layout.
    fn forget_changed(&mut self, layout: &KeyboardLayout) {
        self.0
            .retain(|code, symbols| layout.symbols_of(*code) == *symbols);
    }

    /// Returns the symbols of a text that have no key of the layout itself, each one once. There
    /// are at most as many as the free keys can hold.
    fn wanted(&self, layout: &KeyboardLayout, symbols: impl IntoIterator<Item = u32>) -> Vec<u32> {
        let room = 2 * (self.0.len() + layout.free_codes().count());
        let mut wanted = Vec::new();
        for symbol in symbols {
            if wanted.len() == room {
                break;
            }
            let has_key = layout
                .find(symbol)
                .is_some_and(|key| !self.0.contains_key(&key.code));
            if !has_key && !wanted.contains(&symbol) {
                wanted.push(symbol);
            }
        }
        wanted
    }

    /// Gives each symbol of `wanted` a place, in this order, and returns the changed keys.
    ///
    /// It uses the free places. With `replaces`, it also uses the places of the symbols that are
    /// not in `wanted`.
    fn add(
        &mut self,
        layout: &KeyboardLayout,
        wanted: &[u32],
        replaces: bool,
    ) -> Vec<(u8, [u32; 2])> {
        let is_known =
            |keys: &Self, symbol| keys.0.values().flatten().any(|known| *known == symbol);
        let missing: Vec<_> = wanted
            .iter()
            .copied()
            .filter(|symbol| !is_known(self, *symbol))
            .collect();
        let is_open = |symbol: u32| symbol == 0 || replaces && !wanted.contains(&symbol);
        // The places of the added keys come before a new key.
        let mut places = Vec::new();
        for (code, [plain, shifted]) in &self.0 {
            let is_open_plain = is_open(*plain);
            if is_open_plain {
                places.push((*code, 0));
            }
            if shifted == plain || is_open(*shifted) {
                places.push((*code, 1));
            }
        }
        for code in layout
            .free_codes()
            .filter(|code| !self.0.contains_key(code))
        {
            places.extend([(code, 0), (code, 1)]);
        }
        let mut changed = BTreeMap::new();
        for (symbol, (code, level)) in missing.into_iter().zip(places) {
            let symbols = self.0.entry(code).or_insert([0; 2]);
            if level == 0 {
                // Also in the second place, until another symbol needs it.
                let is_single = symbols[0] == symbols[1];
                symbols[0] = symbol;
                if is_single {
                    symbols[1] = symbol;
                }
            } else {
                symbols[1] = symbol;
            }
            changed.insert(code, *symbols);
        }
        changed.into_iter().collect()
    }
}

/// Returns the presses and the releases of a text. `held` holds the modifiers that are down. They
/// do not apply to the text, and they are down again after it.
fn text_events(keys: &[Key], shift: u8, held: &[u8]) -> Vec<(u8, bool)> {
    let mut events: Vec<_> = held.iter().map(|code| (*code, false)).collect();
    for group in keys.chunk_by(|key, next| key.needs_shift == next.needs_shift) {
        let is_shifted = group[0].needs_shift;
        events.extend(is_shifted.then_some((shift, true)));
        for key in group {
            events.extend([(key.code, true), (key.code, false)]);
        }
        events.extend(is_shifted.then_some((shift, false)));
    }
    events.extend(held.iter().map(|code| (*code, true)));
    events
}

#[cfg(target_os = "linux")]
pub(super) use native::{
    FoundReader, Reader, Typist, X11Keyboard, DOES_NOT_READ, READ_LIMIT, READ_TIME,
};

#[cfg(target_os = "linux")]
mod native {
    use std::collections::BTreeMap;
    use std::time::{Duration, Instant};

    use super::{text_events, AddedKeys, Key, KeyboardLayout, RecordedKey};
    use crate::held_inputs::SharedInput;
    use crate::platform::action::Modifier;
    use crate::platform::linux::input_method::{status_of, KeyPath, UnansweredKeys};
    use crate::platform::linux::keys::{self, KeyCode};
    use crate::platform::linux::x11_extensions::{X11Input, X11KeyboardLocks};
    use crate::platform::linux::xcb::{X11Connection, X11Cookie};
    use crate::session::InputPermit;

    /// The number of the characters in one part of a text.
    const PART: usize = 50;

    /// Pause after each part, so that the events of a long text do not wait in the application for
    /// much longer than LeapMux types. Behind an input method, the wait for the application replaces
    /// it.
    const TEXT_PAUSE: Duration = Duration::from_millis(10);

    /// The number of the characters after a part whose symbols also get a key at once, because
    /// each change of the keys costs each application some milliseconds.
    const PREVIEW: usize = 1000;

    /// How long an added key keeps its symbol for an application that does not tell when it read
    /// its events.
    pub(in crate::platform::linux) const READ_TIME: Duration = Duration::from_millis(500);

    /// Time limit for an application that can tell it: see `Reader::has_read`. The companion waits for
    /// it.
    pub(in crate::platform::linux) const READ_LIMIT: Duration = Duration::from_secs(2);

    /// Time limit of each step of the proof that an application handled the keys that an input
    /// method returned.
    const PROOF_LIMIT: Duration = Duration::from_millis(250);

    /// The pause in place of that proof.
    const PROOF_PAUSE: Duration = Duration::from_millis(100);

    /// How long the result of the search for an input method is valid.
    const SEARCH_INTERVAL: Duration = Duration::from_secs(1);

    pub(in crate::platform::linux) struct X11Keyboard {
        display_name: String,
        cookie: Option<X11Cookie>,
        input: X11Input,
        locks: Option<X11KeyboardLocks>,
        added: AddedKeys,
        /// The property of the root window with the added keys of each companion. It stays after the
        /// end of the companion, as the keys do. Otherwise the next session would take them for keys
        /// of the user, and find no free key.
        record: u32,
        /// The window that marks the keys of this companion in the record. It ends with the
        /// connection, and the keys then belong to nobody.
        owner: u32,
        /// The keys of the other companions, at the last look.
        others: Vec<RecordedKey>,
        unread: Unread,
        /// The path through the input method, with the time of the search for it.
        key_path: Option<(Instant, Option<KeyPath>)>,
        unanswered: UnansweredKeys,
        has_unconfirmed_order: bool,
    }

    /// What typed keys need beside the keyboard: the permit of their action, and the keys that the
    /// session holds down.
    #[derive(Clone, Copy)]
    pub(in crate::platform::linux) struct Typist<'a> {
        pub(in crate::platform::linux) permit: &'a InputPermit,
        pub(in crate::platform::linux) held: &'a SharedInput<KeyCode>,
    }

    /// The use of the added keys that an application possibly did not read yet.
    #[derive(Default)]
    struct Unread {
        /// The windows that got the keys.
        windows: Vec<u32>,
        last: Option<Instant>,
    }

    impl X11Keyboard {
        pub(in crate::platform::linux) fn new(
            display_name: &str,
            cookie: Option<&X11Cookie>,
            connection: &X11Connection,
            input: X11Input,
        ) -> Self {
            let record = connection.atom("_LEAPMUX_ADDED_KEYS").value();
            let owner = connection.create_hidden_window();
            // See `runs`.
            connection.set_numbers(owner, record, &[owner]);
            Self {
                display_name: display_name.into(),
                cookie: cookie.cloned(),
                input,
                locks: X11KeyboardLocks::open(connection),
                added: AddedKeys::default(),
                record,
                owner,
                others: Vec::new(),
                unread: Unread::default(),
                key_path: None,
                unanswered: UnansweredKeys::default(),
                has_unconfirmed_order: false,
            }
        }

        /// Reports once whether LeapMux typed a text without a proof that the application got its
        /// characters in their order.
        pub(in crate::platform::linux) fn take_unconfirmed_order(&mut self) -> bool {
            std::mem::take(&mut self.has_unconfirmed_order)
        }

        /// Presses or releases a key.
        pub(in crate::platform::linux) fn key(
            &mut self,
            connection: &X11Connection,
            key: KeyCode,
            down: bool,
        ) -> bool {
            if down {
                self.unanswered.add(key.x11, key.symbol);
            }
            self.input.keys(connection, &[(key.x11, down)])
        }

        /// Presses and releases the key of a symbol, and adds the key when the layout has none. The
        /// held modifiers apply to it. Caps Lock and a second layout do not, as for a text. Returns
        /// false after the stop shortcut.
        ///
        /// # Errors
        /// As `type_part`.
        pub(in crate::platform::linux) fn press_symbol(
            &mut self,
            connection: &X11Connection,
            typist: Typist<'_>,
            symbol: u32,
        ) -> Result<bool, String> {
            let layout = self.layout_with(connection, &[symbol], std::iter::empty())?;
            let key = layout.find(symbol).ok_or(NO_FREE_KEY)?;
            self.wait_for_turn(connection, &[key], &[symbol])?;
            // The two symbols of an added key have nothing in common, so a held Shift must not
            // select the other one.
            let is_added = self.added.0.contains_key(&key.code);
            let lifts = |modifier| is_added && modifier == Modifier::Shift;
            self.without_locks(connection, |keyboard| {
                keyboard.send(connection, &layout, &[key], typist, lifts)
            })
        }

        /// Types the first characters of `text`, and returns their length in bytes. The caller types
        /// a long text in parts, and makes its checks between two of them. The length is 0 after the
        /// stop shortcut.
        ///
        /// # Errors
        /// Returns the reason for the user when no character of this part arrives completely.
        pub(in crate::platform::linux) fn type_part(
            &mut self,
            connection: &X11Connection,
            typist: Typist<'_>,
            text: &str,
        ) -> Result<usize, String> {
            let symbols: Vec<_> = text
                .chars()
                .take(PART)
                .map_while(keys::character_symbol)
                .collect();
            if symbols.is_empty() {
                return Err("The text holds a control character that no key gives".into());
            }
            let later = text
                .chars()
                .skip(symbols.len())
                .take(PREVIEW)
                .filter_map(keys::character_symbol);
            let layout = self.layout_with(connection, &symbols, later)?;
            let found: Vec<_> = symbols
                .iter()
                .map_while(|symbol| layout.find(*symbol))
                .collect();
            if found.is_empty() {
                return Err(NO_FREE_KEY.into());
            }
            let count = self.without_locks(connection, |keyboard| {
                let count = keyboard.wait_for_turn(connection, &found, &symbols)?;
                let keys = &found[..count];
                let is_sent = keyboard.send(connection, &layout, keys, typist, |_| true)?;
                Ok::<_, String>(if is_sent { count } else { 0 })
            })?;
            if count == found.len() {
                std::thread::sleep(TEXT_PAUSE);
            }
            let end = text.char_indices().nth(count);
            Ok(end.map_or(text.len(), |(end, _)| end))
        }

        /// Ends Caps Lock and the choice of a second layout for the time of `send`, because they
        /// would change the characters. Each key event holds the state of the keyboard, so an
        /// application can read it later.
        fn without_locks<T>(
            &mut self,
            connection: &X11Connection,
            send: impl FnOnce(&mut Self) -> T,
        ) -> T {
            let keyboard = self.locks.as_ref();
            let locks = keyboard.and_then(|keyboard| keyboard.clear(connection));
            let result = send(self);
            if let (Some(keyboard), Some(locks)) = (&self.locks, locks) {
                keyboard.set(connection, locks);
            }
            result
        }

        /// Reads the layout, and updates the record of the added keys.
        ///
        /// It takes the keys of each companion that ended without their removal. The keys of a
        /// companion that runs look occupied here, and give no symbol, because it can change them at
        /// each moment.
        fn read_layout(&mut self, connection: &X11Connection) -> Option<KeyboardLayout> {
            /// More keys than a keyboard has.
            const MAX_NUMBERS: u32 = 4 * 256;
            let record = connection.property(connection.root(), self.record, MAX_NUMBERS);
            let mut layout = connection.keyboard_layout()?;
            let record = record.wait();
            let keys = RecordedKey::read(record.as_ref().map_or(&[], |record| record.values()));
            let mut is_other = BTreeMap::from([(self.owner, false)]);
            let (others, left): (Vec<_>, Vec<_>) = keys.into_iter().partition(|key| {
                let is_other = is_other.entry(key.owner);
                *is_other.or_insert_with(|| self.runs(connection, key.owner))
            });
            self.added.take_over(&left);
            self.added.forget_changed(&layout);
            self.others = others;
            self.others
                .retain(|key| layout.symbols_of(key.code) == key.symbols);
            for key in &self.others {
                layout.hide(key.code);
            }
            if left.iter().any(|key| key.owner != self.owner) {
                // At once, so that no other companion takes them also.
                self.write_record(connection);
            }
            Some(layout)
        }

        /// Reports whether the companion of an owner window runs. Another program can get the number of
        /// the window after the end of the companion, so the window of a companion has a mark.
        fn runs(&self, connection: &X11Connection, owner: u32) -> bool {
            let mark = connection.property(owner, self.record, 1).wait();
            mark.is_some_and(|mark| !mark.values().is_empty())
        }

        /// Reads the layout, and adds a key for each symbol of `part` that has none. The symbols of
        /// `later` also get a key as long as there is room.
        fn layout_with(
            &mut self,
            connection: &X11Connection,
            part: &[u32],
            later: impl Iterator<Item = u32>,
        ) -> Result<KeyboardLayout, String> {
            let has_keys =
                |layout: &KeyboardLayout| part.iter().all(|symbol| layout.find(*symbol).is_some());
            let mut layout = self.read_layout(connection).ok_or(NO_LAYOUT)?;
            if has_keys(&layout) {
                return Ok(layout);
            }
            let symbols = part.iter().copied().chain(later);
            let wanted = self.added.wanted(&layout, symbols);
            for replaces in [false, true] {
                if replaces {
                    self.wait_for_readers()?;
                    // Another companion can add keys during the wait.
                    layout = self.read_layout(connection).ok_or(NO_LAYOUT)?;
                }
                let changed = self.added.add(&layout, &wanted, replaces);
                // Before the keys, so that a crash leaves no key without a record.
                self.write_record(connection);
                if !connection.set_symbols(&changed) {
                    return Err("The X server refuses a new symbol for a free key".into());
                }
                layout = self.read_layout(connection).ok_or(NO_LAYOUT)?;
                if has_keys(&layout) {
                    break;
                }
            }
            Ok(layout)
        }

        fn write_record(&self, connection: &X11Connection) {
            let others = self.others.iter().copied();
            let keys = others.chain(self.added.recorded(self.owner));
            let numbers: Vec<_> = keys.flat_map(RecordedKey::numbers).collect();
            connection.set_numbers(connection.root(), self.record, &numbers);
        }

        /// Waits until the first of `keys` may follow the keys before it, and returns the number of
        /// the keys that may go at once: see `input_method`. Each key has the symbol at its place in
        /// `symbols`.
        ///
        /// # Errors
        /// Returns an error when the application does not read its events.
        fn wait_for_turn(
            &mut self,
            connection: &X11Connection,
            keys: &[Key],
            symbols: &[u32],
        ) -> Result<usize, String> {
            let is_valid = |search: &(Instant, _)| search.0.elapsed() < SEARCH_INTERVAL;
            let (time, mut path) = match self.key_path.take().filter(is_valid) {
                Some(search) => search,
                None => (Instant::now(), KeyPath::find()),
            };
            let Some(known_path) = &mut path else {
                self.key_path = Some((time, None));
                self.unanswered = UnansweredKeys::default();
                return Ok(keys.len());
            };
            let codes = || keys.iter().map(|key| key.code).zip(symbols.iter().copied());
            let mut count = self.unanswered.add_next(codes());
            if count == 0 {
                let changes_order = self.unanswered.can_be_passed_by(symbols[0]);
                self.wait_for_input_method(connection, known_path, changes_order)?;
                self.unanswered = UnansweredKeys::default();
                count = self.unanswered.add_next(codes());
            }
            self.key_path = Some((time, path));
            Ok(count)
        }

        /// Waits until the application handled each key that the input method returns to it.
        ///
        /// The proof: the application read its keys, and then the input method answered each of them.
        /// The answers wait in the application then, and it handles them before or together with the
        /// events of that time. It puts the keys back into its queue, and answers each later question
        /// after them. An application can have two queues, so three questions follow.
        ///
        /// Without a proof in time, a pause takes its place, and the order counts as unconfirmed. An
        /// application without an answer has a pause only when `changes_order` is set.
        ///
        /// # Errors
        /// Returns an error when the application does not read its events.
        fn wait_for_input_method(
            &mut self,
            connection: &X11Connection,
            path: &mut KeyPath,
            changes_order: bool,
        ) -> Result<(), String> {
            const QUESTIONS: usize = 3;
            // A connection of its own, as in `wait_for_readers`.
            let questions = X11Connection::open(&self.display_name, self.cookie.as_ref())?;
            let receiver = connection.key_receiver();
            let reader = receiver.map_or(FoundReader::None, |receiver| {
                Reader::find(&questions, receiver)
            });
            let is_proven = match reader {
                FoundReader::Reader(reader) => {
                    let is_known = reader
                        .process
                        .is_some_and(|process| path.select_application(process));
                    let synchronize = || {
                        let _ = questions.input_focus().wait();
                    };
                    if !reader.has_read(READ_LIMIT) {
                        return Err(DOES_NOT_READ.into());
                    }
                    let is_answered = is_known && path.wait_until_idle(PROOF_LIMIT, synchronize);
                    is_answered && (0..QUESTIONS).all(|_| reader.has_read(PROOF_LIMIT))
                }
                FoundReader::None => !changes_order,
                FoundReader::Closed => true,
            };
            if !is_proven {
                std::thread::sleep(PROOF_PAUSE);
                self.has_unconfirmed_order = true;
            }
            Ok(())
        }

        /// Sends the events of `keys`, which the held modifiers that `lifts` selects do not affect.
        /// Returns false without an event after the stop shortcut.
        fn send(
            &mut self,
            connection: &X11Connection,
            layout: &KeyboardLayout,
            keys: &[Key],
            Typist { permit, held }: Typist<'_>,
            lifts: impl Fn(Modifier) -> bool,
        ) -> Result<bool, String> {
            let shift = layout.find(keys::SHIFT).ok_or(NO_LAYOUT)?.code;
            let uses_added_key = keys.iter().any(|key| self.added.0.contains_key(&key.code));
            if uses_added_key {
                let receiver = connection.key_receiver();
                let windows = &mut self.unread.windows;
                windows.extend(receiver.filter(|window| !windows.contains(window)));
            }
            // The events press the held modifiers again. Without the lock, the release after the stop
            // shortcut could come before that press.
            let held = held.lock();
            if permit.is_ended() {
                return Ok(false);
            }
            let lifted: Vec<_> = held
                .modifier_codes()
                .filter(|(modifier, _)| lifts(*modifier))
                .map(|(_, key)| key.x11)
                .collect();
            let sent = self
                .input
                .keys(connection, &text_events(keys, shift, &lifted));
            if uses_added_key {
                self.unread.last = Some(Instant::now());
            }
            sent.then_some(true)
                .ok_or_else(|| "The X server refused the input".into())
        }

        /// Waits until each application read the added keys that it received. Another symbol then
        /// changes no character that LeapMux typed already.
        ///
        /// # Errors
        /// Returns an error when an application does not read its events.
        fn wait_for_readers(&mut self) -> Result<(), String> {
            let Some(last) = self.unread.last else {
                return Ok(());
            };
            let mut needs_time = self.unread.windows.is_empty();
            if !needs_time {
                // A connection of its own, because another part reads the events of the first one.
                let connection = X11Connection::open(&self.display_name, self.cookie.as_ref())?;
                for window in &self.unread.windows {
                    match Reader::find(&connection, *window) {
                        FoundReader::Reader(reader) if !reader.has_read(READ_LIMIT) => {
                            return Err(DOES_NOT_READ.into());
                        }
                        FoundReader::None => needs_time = true,
                        FoundReader::Reader(_) | FoundReader::Closed => {}
                    }
                }
            }
            if needs_time {
                std::thread::sleep(READ_TIME.saturating_sub(last.elapsed()));
            }
            self.unread = Unread::default();
            Ok(())
        }

        /// Takes the symbols back from the added keys, after the applications read them. The keys
        /// stay when an application does not read its events, because its text would be lost. The
        /// next session then takes them.
        pub(in crate::platform::linux) fn remove_added_keys(&mut self, connection: &X11Connection) {
            if self.wait_for_readers().is_err()
                || self.read_layout(connection).is_none()
                || self.added.0.is_empty()
            {
                return;
            }
            let keys = std::mem::take(&mut self.added.0);
            let free: Vec<_> = keys.into_keys().map(|code| (code, [0; 2])).collect();
            connection.set_symbols(&free);
            self.write_record(connection);
            connection.flush();
        }
    }

    const NO_FREE_KEY: &str = "The keyboard of this desktop has no free key for a character";
    const NO_LAYOUT: &str = "The X server does not report its keyboard";
    pub(in crate::platform::linux) const DOES_NOT_READ: &str =
        "The application does not read its input now";

    /// A window whose application can tell that it read its events.
    ///
    /// A window manager uses the same question to find an application that hangs. Each large
    /// toolkit answers it.
    pub(in crate::platform::linux) struct Reader<'a> {
        connection: &'a X11Connection,
        window: u32,
        /// The process of the application.
        process: Option<u32>,
        /// The atoms of the question.
        protocols: u32,
        ping: u32,
    }

    /// The result of the search for a `Reader`.
    pub(in crate::platform::linux) enum FoundReader<'a> {
        Reader(Reader<'a>),
        /// The application cannot tell it.
        None,
        /// The window is closed, so nothing waits in it.
        Closed,
    }

    impl<'a> Reader<'a> {
        /// Finds the window that answers for the one that gets the keys. `connection` must belong
        /// to these questions alone, because each answer is one of its events.
        pub(in crate::platform::linux) fn find(
            connection: &'a X11Connection,
            receiver: u32,
        ) -> FoundReader<'a> {
            /// The events of the root window and of its children. Qt sends its answer to the clients
            /// that select the first ones, and GTK to those that select the second ones.
            const ROOT_EVENTS: u32 = 1 << 17 | 1 << 19;
            /// No window has more protocols.
            const MAX_PROTOCOLS: u32 = 32;
            let [protocols, ping] =
                ["WM_PROTOCOLS", "_NET_WM_PING"].map(|name| connection.atom(name).value());
            // The receiver can be a child of the window that answers.
            let mut window = receiver;
            loop {
                let list = connection.property(window, protocols, MAX_PROTOCOLS).wait();
                if list.is_some_and(|list| list.values().contains(&ping)) {
                    connection.select_events(connection.root(), ROOT_EVENTS);
                    let process = connection.atom("_NET_WM_PID").value();
                    let process = connection.property(window, process, 1).wait();
                    return FoundReader::Reader(Self {
                        connection,
                        window,
                        process: process.and_then(|reply| reply.values().first().copied()),
                        protocols,
                        ping,
                    });
                }
                match connection.query_tree(window).wait() {
                    Some(tree) if tree.parent() != 0 => window = tree.parent(),
                    Some(_) => return FoundReader::None,
                    None => return FoundReader::Closed,
                }
            }
        }

        /// Waits until the application read all events that it received before this call.
        ///
        /// Returns false when it slept for `limit` without an answer. An application that works can
        /// still answer, so it has three times as long.
        pub(in crate::platform::linux) fn has_read(&self, limit: Duration) -> bool {
            /// Marks the answer to this question. A window manager uses a time in its place.
            const QUESTION: u32 = 0x4c4d_5558;
            let question = [self.ping, QUESTION, self.window, 0, 0];
            // The answer goes to the root window.
            self.connection
                .send_message(self.window, self.protocols, question);
            let started = Instant::now();
            let mut last_work = started;
            let mut earlier = None;
            while last_work.elapsed() < limit
                && started.elapsed() < limit * 3
                && !self.connection.is_lost()
            {
                while let Some(event) = self.connection.poll_event() {
                    let answer = event
                        .message()
                        .filter(|answer| answer.kind == self.protocols);
                    if answer.is_some_and(|answer| answer.values[..3] == question[..3]) {
                        return true;
                    }
                }
                let status = self.process.and_then(status_of);
                if status.is_some_and(|status| status.works_since(earlier)) {
                    last_work = Instant::now();
                }
                earlier = status;
                std::thread::sleep(Duration::from_micros(200));
            }
            false
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const A: u32 = b'a' as u32;
    const PLUS: u32 = b'+' as u32;

    /// A layout with the keys 8 to 15 and three symbols for each one. The keys 9, 11 and 13 have
    /// no symbol, and the key 14 has one only with AltGr.
    fn layout() -> KeyboardLayout {
        let mut symbols = vec![0; 8 * 3];
        symbols[0..3].copy_from_slice(&[A, b'A'.into(), 0x20ac]);
        symbols[2 * 3..3 * 3].copy_from_slice(&[b'='.into(), PLUS, 0]);
        symbols[4 * 3..5 * 3].copy_from_slice(&[PLUS, 0, 0]);
        symbols[6 * 3 + 2] = 0xe9;
        symbols[7 * 3] = 0xffe1;
        KeyboardLayout {
            first: 8,
            columns: 3,
            symbols,
        }
    }

    /// Changes the keys as the server does.
    fn apply(layout: &mut KeyboardLayout, changed: &[(u8, [u32; 2])]) {
        for (code, symbols) in changed {
            let start = usize::from(code - layout.first) * layout.columns;
            layout.symbols[start..start + 2].copy_from_slice(symbols);
        }
    }

    #[test]
    fn a_symbol_has_the_key_without_a_modifier_before_the_one_with_shift() {
        let key = |code, needs_shift| Some(Key { code, needs_shift });
        let layout = layout();
        assert_eq!(layout.find(A), key(8, false));
        assert_eq!(layout.find(b'A'.into()), key(8, true));
        assert_eq!(layout.find(PLUS), key(12, false));
        // One key is not enough for a symbol with AltGr.
        assert_eq!(layout.find(0x20ac), None);
        assert_eq!(layout.free_codes().collect::<Vec<_>>(), [9, 11, 13]);
        assert_eq!(KeyboardLayout::default().find(A), None);
    }

    #[test]
    fn the_symbols_without_a_key_share_the_free_keys() {
        let mut layout = layout();
        let mut added = AddedKeys::default();
        let text = [A, 1001, 1002, 1001, PLUS, 1003];
        let wanted = added.wanted(&layout, text);
        assert_eq!(wanted, [1001, 1002, 1003]);
        let changed = added.add(&layout, &wanted, false);
        // A lone symbol fills both places.
        assert_eq!(changed, [(9, [1001, 1002]), (11, [1003, 1003])]);
        apply(&mut layout, &changed);
        let found: Vec<_> = wanted.iter().map(|symbol| layout.find(*symbol)).collect();
        let key = |code, needs_shift| Some(Key { code, needs_shift });
        assert_eq!(found, [key(9, false), key(9, true), key(11, false)]);

        // The next text keeps the keys, and fills the rest first.
        let wanted = added.wanted(&layout, [1004, 1002, 1005]);
        assert_eq!(wanted, [1004, 1002, 1005]);
        let changed = added.add(&layout, &wanted, false);
        assert_eq!(changed, [(11, [1003, 1004]), (13, [1005, 1005])]);
        apply(&mut layout, &changed);
        assert_eq!(added.add(&layout, &wanted, false), []);
    }

    #[test]
    fn a_full_keyboard_replaces_only_the_symbols_that_the_text_does_not_need() {
        let mut layout = layout();
        let mut added = AddedKeys::default();
        let first: Vec<_> = (1001..=1006).collect();
        let changed = added.add(&layout, &first, false);
        apply(&mut layout, &changed);
        // The text has more symbols than the three keys can hold.
        let wanted = added.wanted(&layout, [1003, 1006].into_iter().chain(2001..=2100));
        assert_eq!(wanted, [1003, 1006, 2001, 2002, 2003, 2004]);
        assert_eq!(added.add(&layout, &wanted, false), [], "no place is free");
        let changed = added.add(&layout, &wanted, true);
        assert_eq!(
            changed,
            [(9, [2001, 2002]), (11, [1003, 2003]), (13, [2004, 1006]),]
        );
        apply(&mut layout, &changed);
        assert!(wanted.iter().all(|symbol| layout.find(*symbol).is_some()));
    }

    #[test]
    fn a_lone_symbol_that_goes_away_leaves_no_old_symbol_behind() {
        let mut layout = layout();
        let mut added = AddedKeys::default();
        for (symbol, replaces) in [(1001, false), (1002, true)] {
            let wanted = added.wanted(&layout, [symbol]);
            // Only the first key is in use.
            let changed = added.add(&layout, &wanted, replaces);
            apply(&mut layout, &changed);
            assert_eq!(changed, [(9, [symbol, symbol])], "{symbol}");
        }
    }

    #[test]
    fn a_new_layout_of_the_user_takes_the_added_keys_away() {
        let mut layout = layout();
        let mut added = AddedKeys::default();
        let changed = added.add(&layout, &[1001, 1002, 1003], false);
        apply(&mut layout, &changed);
        // The new layout uses one of the keys itself.
        apply(&mut layout, &[(9, [0x6f0, 0x6d0])]);
        added.forget_changed(&layout);
        assert_eq!(added.0.keys().collect::<Vec<_>>(), [&11]);
        assert_eq!(added.wanted(&layout, [0x6f0, 1003]), [1003]);
    }

    #[test]
    fn a_key_of_another_companion_is_neither_free_nor_used() {
        let mut layout = layout();
        apply(&mut layout, &[(9, [1001, 1002])]);
        layout.hide(9);
        // Outside of the keyboard.
        layout.hide(7);
        layout.hide(16);
        assert_eq!(layout.find(1001), None);
        assert_eq!(layout.free_codes().collect::<Vec<_>>(), [11, 13]);
        let changed = AddedKeys::default().add(&layout, &[1001], true);
        assert_eq!(changed, [(11, [1001, 1001])]);
    }

    #[test]
    fn the_record_gives_the_keys_back() {
        let mut added = AddedKeys::default();
        let changed = added.add(&layout(), &[1001, 1002, 1003], false);
        let keys: Vec<_> = added.recorded(77).collect();
        let mut numbers: Vec<_> = keys.iter().flat_map(|key| key.numbers()).collect();
        assert_eq!(numbers, [77, 9, 1001, 1002, 77, 11, 1003, 1003]);
        // A number that is no key code, and an incomplete key.
        numbers.extend([77, 256, 1, 1, 77, 13]);
        assert_eq!(RecordedKey::read(&numbers), keys);
        let mut next = AddedKeys(BTreeMap::from([(9, [5, 6])]));
        next.take_over(&keys);
        // The own key stays.
        assert_eq!(next.0, BTreeMap::from([(9, [5, 6]), changed[1]]));
    }

    #[test]
    fn a_keyboard_without_a_free_key_gets_no_symbol() {
        let full = KeyboardLayout {
            first: 8,
            columns: 2,
            symbols: vec![A; 16],
        };
        let mut added = AddedKeys::default();
        let wanted = added.wanted(&full, [1001]);
        assert_eq!(wanted, [] as [u32; 0]);
        assert_eq!(added.add(&full, &[1001], true), []);
    }

    #[test]
    fn the_held_modifiers_are_up_during_a_text_and_down_after_it() {
        let key = |code, needs_shift| Key { code, needs_shift };
        // One press of Shift is enough for two keys.
        let keys = [key(8, true), key(10, true), key(9, false)];
        assert_eq!(
            text_events(&keys, 15, &[37, 15]),
            [
                (37, false),
                (15, false),
                (15, true),
                (8, true),
                (8, false),
                (10, true),
                (10, false),
                (15, false),
                (9, true),
                (9, false),
                (37, true),
                (15, true),
            ]
        );
    }
}
