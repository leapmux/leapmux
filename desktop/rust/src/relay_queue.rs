//! Per-owner acknowledged delivery queues for the control, media, and user-events relays.

use std::{
    collections::{HashMap, HashSet, VecDeque},
    sync::{Arc, Mutex},
};

use prost::Message;

use crate::{check_response, proto, recover, shell_log, MAX_FRAME_SIZE_BYTES};

const RELAY_QUEUE_MAX_BYTES: usize = MAX_FRAME_SIZE_BYTES as usize * 2;
pub(crate) const MEDIA_BATCH_MAX_ITEMS: usize = 32;
pub(crate) const MEDIA_BATCH_MAX_BYTES: usize = 512 * 1024;

#[derive(Clone, Debug, PartialEq)]
enum RelayReadItem {
    /// Shared payload bytes so reading under `RelayChannelSlot.receivers`
    /// bumps a refcount instead of cloning the frame while holding the mutex.
    Data(Arc<Vec<u8>>),
    Close(proto::RelayClose),
    /// The relay shed this channel: it dropped the channel's queued frames
    /// because the renderer fell behind, and it drops the channel's later
    /// frames. The renderer closes the channel through the Hub.
    ChannelOverflow(String),
}

impl RelayReadItem {
    fn byte_len(&self) -> usize {
        match self {
            Self::Data(data) => data.len(),
            Self::Close(_) | Self::ChannelOverflow(_) => 0,
        }
    }

    /// The length of the encoded `RelayReadResponse` that `write_response` appends.
    fn response_len(&self, cursor: u64) -> usize {
        match self {
            Self::Data(data) => {
                prost::encoding::uint64::encoded_len(1, &cursor)
                    + prost::encoding::key_len(2)
                    + prost::encoding::encoded_len_varint(data.len() as u64)
                    + data.len()
            }
            Self::Close(close) => close_response(cursor, close).encoded_len(),
            Self::ChannelOverflow(channel_id) => {
                overflow_response(cursor, channel_id).encoded_len()
            }
        }
    }

    /// Appends the encoded `RelayReadResponse` of this item to `buf`.
    ///
    /// A Data item is encoded as `{ cursor: 1, item: Data(2) }` directly from the
    /// shared slice, so each frame is copied once instead of cloning into a
    /// `RelayReadResponse` and copying again during its encode.
    fn write_response(&self, cursor: u64, buf: &mut Vec<u8>) {
        match self {
            Self::Data(data) => {
                prost::encoding::uint64::encode(1, &cursor, buf);
                prost::encoding::encode_key(2, prost::encoding::WireType::LengthDelimited, buf);
                prost::encoding::encode_varint(data.len() as u64, buf);
                buf.extend_from_slice(data);
            }
            Self::Close(close) => close_response(cursor, close).encode_raw(buf),
            Self::ChannelOverflow(channel_id) => {
                overflow_response(cursor, channel_id).encode_raw(buf);
            }
        }
    }
}

fn close_response(cursor: u64, close: &proto::RelayClose) -> proto::RelayReadResponse {
    proto::RelayReadResponse {
        cursor,
        item: Some(proto::relay_read_response::Item::Close(close.clone())),
    }
}

fn overflow_response(cursor: u64, channel_id: &str) -> proto::RelayReadResponse {
    proto::RelayReadResponse {
        cursor,
        item: Some(proto::relay_read_response::Item::ChannelOverflow(
            channel_id.to_string(),
        )),
    }
}

/// Encodes `RelayReadBatchResponse { items: 1 }` in one buffer of the final size.
fn encode_batch(items: &[(u64, RelayReadItem)]) -> Vec<u8> {
    let lengths: Vec<usize> = items
        .iter()
        .map(|(cursor, item)| item.response_len(*cursor))
        .collect();
    let total = lengths
        .iter()
        .map(|len| {
            prost::encoding::key_len(1) + prost::encoding::encoded_len_varint(*len as u64) + len
        })
        .sum();
    let mut buf = Vec::with_capacity(total);
    for ((cursor, item), len) in items.iter().zip(lengths) {
        prost::encoding::encode_key(1, prost::encoding::WireType::LengthDelimited, &mut buf);
        prost::encoding::encode_varint(len as u64, &mut buf);
        item.write_response(*cursor, &mut buf);
    }
    buf
}

struct QueuedRelayRead {
    cursor: u64,
    /// The channel of a channeled Data item; None for an unchanneled Data frame
    /// and for every item that is not Data.
    channel_id: Option<String>,
    item: RelayReadItem,
}

impl QueuedRelayRead {
    fn bytes(&self) -> usize {
        self.item.byte_len()
    }
}

/// What a slot does when an owner's queue would go over its byte limit.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum RelayOverflow {
    /// Clear the queue and close the owner with 1006. The user-events relay
    /// carries one stream with no smaller unit to give up.
    CloseOwner,
    /// Shed the channel that holds the most queued bytes, the rule of the
    /// Hub's send queues (sendq's lanes). The channel relay carries every
    /// channel of the webview, to every Worker, so closing the owner would
    /// close all of them for one channel's backlog.
    ShedChannel,
}

#[derive(Default)]
struct RelayOwnerQueue {
    /// The cursor of the newest item. The first item has the cursor 1.
    next_cursor: u64,
    queued_bytes: usize,
    /// The queued bytes of frames that belong to no channel. Together with
    /// channel_bytes, they add up to queued_bytes.
    unchanneled_bytes: usize,
    /// The queued bytes of each non-empty channel id. A channel leaves the map
    /// when it holds nothing.
    channel_bytes: HashMap<String, usize>,
    /// The channels shed for the life of the owner. Their later frames are
    /// dropped with no second notice.
    shed_channels: HashSet<String>,
    /// The cursor of the newest item that a read returned. A repeated read
    /// of one cursor must return the same item, so no shed or overflow close
    /// removes an item at or below it.
    delivered_through: u64,
    closed: bool,
    items: VecDeque<QueuedRelayRead>,
}

impl RelayOwnerQueue {
    fn push(&mut self, item: RelayReadItem, channel_id: Option<String>) {
        let bytes = item.byte_len();
        self.next_cursor += 1;
        self.queued_bytes += bytes;
        if bytes > 0 {
            match &channel_id {
                Some(id) => *self.channel_bytes.entry(id.clone()).or_default() += bytes,
                None => self.unchanneled_bytes += bytes,
            }
        }
        self.items.push_back(QueuedRelayRead {
            cursor: self.next_cursor,
            channel_id,
            item,
        });
    }

    /// Takes bytes that left the queue off its totals.
    fn debit(&mut self, channel_id: Option<&str>, bytes: usize) {
        if bytes == 0 {
            return;
        }
        self.queued_bytes -= bytes;
        match channel_id {
            Some(id) => {
                let held = self
                    .channel_bytes
                    .get_mut(id)
                    .expect("a queued channel has a byte count");
                *held -= bytes;
                if *held == 0 {
                    self.channel_bytes.remove(id);
                }
            }
            None => {
                self.unchanneled_bytes -= bytes;
            }
        }
    }

    fn acknowledge(&mut self, cursor: u64) {
        while self.items.front().is_some_and(|item| item.cursor <= cursor) {
            let item = self.items.pop_front().expect("front item exists");
            let bytes = item.bytes();
            self.debit(item.channel_id.as_deref(), bytes);
        }
    }

    /// Ends the owner with close, after any items already queued.
    fn close(&mut self, close: proto::RelayClose) {
        self.closed = true;
        self.push(RelayReadItem::Close(close), None);
    }

    /// Drops the backlog and closes the owner with 1006 when the renderer
    /// falls behind. Keeps every item already returned by a single or batched
    /// read (`cursor <= delivered_through`), so the renderer can repeat that
    /// read until it acknowledges all delivered items.
    fn close_behind(&mut self) {
        let delivered_through = self.delivered_through;
        self.items.retain(|item| item.cursor <= delivered_through);
        self.channel_bytes.clear();
        self.unchanneled_bytes = 0;
        self.queued_bytes = 0;
        for item in &self.items {
            let bytes = item.bytes();
            if bytes > 0 {
                self.queued_bytes += bytes;
                match &item.channel_id {
                    Some(id) => {
                        *self.channel_bytes.entry(id.clone()).or_default() += bytes;
                    }
                    None => {
                        self.unchanneled_bytes += bytes;
                    }
                }
            }
        }
        self.close(proto::RelayClose {
            code: 1006,
            reason: "the renderer fell behind the native relay".to_string(),
            was_clean: false,
        });
    }

    /// Bytes currently queued for `channel_id` that can actually be freed by
    /// shedding (excluding all already-delivered items with `cursor <= delivered_through`).
    fn sheddable_channel_bytes(&self, channel_id: &str) -> usize {
        let total = self.channel_bytes.get(channel_id).copied().unwrap_or(0);
        let delivered: usize = self
            .items
            .iter()
            .take_while(|item| item.cursor <= self.delivered_through)
            .filter(|item| item.channel_id.as_deref() == Some(channel_id))
            .map(QueuedRelayRead::bytes)
            .sum();
        total - delivered
    }

    /// Bytes currently queued with no channel that are not already delivered.
    fn sheddable_unchanneled_bytes(&self) -> usize {
        let delivered: usize = self
            .items
            .iter()
            .take_while(|item| item.cursor <= self.delivered_through)
            .filter(|item| item.channel_id.is_none())
            .map(QueuedRelayRead::bytes)
            .sum();
        self.unchanneled_bytes - delivered
    }

    /// Queues a frame of channel_id, or answers the overflow that it causes
    /// as overflow says. Returns true if the queue was mutated (so waiters
    /// must be woken), and false if the frame was silently dropped for an
    /// already-shed channel.
    ///
    /// The shedding rule: rank channels by sheddable bytes (excluding every item
    /// that a read already returned, `cursor <= delivered_through`), counting the
    /// incoming frame toward its own channel, and select victims until the frame
    /// fits, then compact `items` in a single pass. Once the frame's own channel is
    /// shed, the frame is dropped with it. A frame with no channel id, or a queue
    /// whose sheddable frames with no channel hold the most, has no channel to
    /// blame and closes the owner with 1006.
    fn admit(
        &mut self,
        overflow: RelayOverflow,
        channel_id: &str,
        data: Vec<u8>,
        max_bytes: usize,
    ) -> bool {
        if !channel_id.is_empty() && self.shed_channels.contains(channel_id) {
            return false;
        }
        let bytes = data.len();
        let mut projected_bytes = self.queued_bytes;
        let mut victims_order: Vec<String> = Vec::new();
        let mut victims_set: HashSet<String> = HashSet::new();
        let mut incoming_shed = false;

        while projected_bytes + bytes > max_bytes {
            if overflow == RelayOverflow::CloseOwner || channel_id.is_empty() {
                self.close_behind();
                return true;
            }
            let Some(victim) = self.channel_to_shed(channel_id, bytes, &victims_set) else {
                self.close_behind();
                return true;
            };
            let freed = self.sheddable_channel_bytes(&victim);
            projected_bytes -= freed;
            let is_incoming = victim == channel_id;
            victims_set.insert(victim.clone());
            victims_order.push(victim);
            if is_incoming {
                incoming_shed = true;
                break;
            }
        }

        if !victims_order.is_empty() {
            self.shed_batch(&victims_order, &victims_set);
        }
        if !incoming_shed {
            let channel = (!channel_id.is_empty()).then(|| channel_id.to_string());
            self.push(RelayReadItem::Data(Arc::new(data)), channel);
        }
        true
    }

    /// The channel to shed when a frame of incoming, bytes long, does not fit:
    /// the channel that holds the most sheddable bytes (excluding every item that
    /// a read already returned, `cursor <= delivered_through`), counting the
    /// incoming frame toward its own channel.
    ///
    /// The incoming channel wins a tie, because the frame that did not fit is
    /// its own. Between two other channels, a channel wins a tie against the
    /// frames with no channel, and the smaller id wins between two channels,
    /// so the choice does not depend on map order. A shed or already-selected
    /// channel is not a candidate. None means the sheddable frames with no
    /// channel hold strictly more than every channel.
    fn channel_to_shed(
        &self,
        incoming: &str,
        bytes: usize,
        selected: &HashSet<String>,
    ) -> Option<String> {
        let mut victim: Option<&str> = Some(incoming);
        let mut most = self.sheddable_channel_bytes(incoming) + bytes;
        for channel_id in self.channel_bytes.keys() {
            if channel_id == incoming
                || self.shed_channels.contains(channel_id)
                || selected.contains(channel_id)
            {
                continue;
            }
            let sheddable = self.sheddable_channel_bytes(channel_id);
            if sheddable == 0 {
                continue;
            }
            let wins_tie = sheddable == most
                && victim.is_some_and(|v| v != incoming && channel_id.as_str() < v);
            if sheddable > most || wins_tie {
                victim = Some(channel_id.as_str());
                most = sheddable;
            }
        }
        if self.sheddable_unchanneled_bytes() > most {
            return None;
        }
        victim.map(str::to_string)
    }

    /// Removes the unread queued frames of all channels in `victims_set` in a
    /// single pass over `items`, marks each shed for the life of the owner,
    /// and queues one notice per victim at the tail in `victims_order`.
    ///
    /// The notice is charged nothing. An item that a read already returned
    /// stays, so a repeated read of its cursor returns it again; the other
    /// items keep their order and their cursors.
    ///
    /// The notice is never a close sentinel: the renderer retires a channel on
    /// a sentinel without telling the Hub, and the Hub and the Worker would
    /// keep it open.
    fn shed_batch(&mut self, victims_order: &[String], victims_set: &HashSet<String>) {
        let delivered_through = self.delivered_through;
        let mut freed_by_channel: HashMap<String, usize> = HashMap::new();
        self.items.retain(|item| {
            let removed = item.cursor > delivered_through
                && matches!(item.item, RelayReadItem::Data(_))
                && item
                    .channel_id
                    .as_deref()
                    .is_some_and(|id| victims_set.contains(id));
            if removed {
                let bytes = item.bytes();
                if bytes > 0 {
                    if let Some(id) = item.channel_id.as_deref() {
                        *freed_by_channel.entry(id.to_string()).or_default() += bytes;
                    }
                }
            }
            !removed
        });
        for (channel_id, freed) in freed_by_channel {
            self.debit(Some(&channel_id), freed);
        }
        for channel_id in victims_order {
            self.shed_channels.insert(channel_id.clone());
            self.push(RelayReadItem::ChannelOverflow(channel_id.clone()), None);
        }
    }
}

#[derive(Default)]
struct RelayReceivers {
    accepted: Option<u64>,
    closed_through: u64,
    owners: HashMap<u64, RelayOwnerQueue>,
}

/// The active receiver and pending candidates for one relay kind. Sidecar
/// events enqueue by exact owner. The renderer acknowledges one cursor per
/// read, so a failed invoke can repeat without losing or reordering an item.
pub(crate) struct RelayChannelSlot {
    receivers: Mutex<RelayReceivers>,
    changed: tokio::sync::Notify,
    max_bytes: usize,
    overflow: RelayOverflow,
}

impl RelayChannelSlot {
    fn new(overflow: RelayOverflow) -> Self {
        Self {
            receivers: Mutex::new(RelayReceivers::default()),
            changed: tokio::sync::Notify::new(),
            max_bytes: RELAY_QUEUE_MAX_BYTES,
            overflow,
        }
    }

    pub(crate) fn is_accepted(&self, relay_id: u64) -> bool {
        recover(&self.receivers).accepted == Some(relay_id)
    }

    /// Highest relay ID observed by this slot across closed, accepted, and
    /// in-flight owners. A reloaded webview must allocate strictly above this
    /// value after clearing its persisted sequence store.
    pub(crate) fn high_water_mark(&self) -> u64 {
        let receivers = recover(&self.receivers);
        receivers
            .closed_through
            .max(receivers.accepted.unwrap_or(0))
            .max(receivers.owners.keys().copied().max().unwrap_or(0))
    }

    fn register(&self, relay_id: u64) -> bool {
        let mut receivers = recover(&self.receivers);
        if relay_id == 0
            || relay_id <= receivers.closed_through
            || receivers.accepted.is_some_and(|active| active >= relay_id)
            || receivers.owners.contains_key(&relay_id)
        {
            return false;
        }
        receivers
            .owners
            .insert(relay_id, RelayOwnerQueue::default());
        true
    }

    fn accept(&self, relay_id: u64) -> bool {
        let mut receivers = recover(&self.receivers);
        if !receivers.owners.contains_key(&relay_id) {
            return false;
        }
        receivers.owners.retain(|id, _| *id >= relay_id);
        receivers.accepted = Some(relay_id);
        self.changed.notify_waiters();
        true
    }

    pub(crate) async fn open(
        &self,
        relay_id: u64,
        request: impl std::future::Future<Output = Result<proto::Response, String>>,
        repeat_close: impl std::future::Future<Output = Result<proto::Response, String>>,
    ) -> Result<(), String> {
        if !self.register(relay_id) {
            return Err("relay receiver could not be registered".to_string());
        }
        if let Err(error) = request.await.and_then(check_response) {
            self.close_if_owner(relay_id);
            return Err(error);
        }
        if self.accept(relay_id) {
            return Ok(());
        }
        if let Err(error) = repeat_close.await.and_then(check_response) {
            shell_log!("relay {relay_id} cleanup after open failed: {error}");
        }
        Err("relay receiver closed or superseded during open".to_string())
    }

    /// Queues a frame for its owner. channel_id is the frame's channel, which
    /// the sidecar reads; it is empty for a frame with no channel, and for
    /// every frame of the user-events relay. Over the byte limit, the slot's
    /// overflow policy decides what gives way; only the owner that received
    /// the frame is affected.
    pub(crate) fn send_raw(&self, relay_id: u64, channel_id: &str, data: Vec<u8>) {
        let mut receivers = recover(&self.receivers);
        let Some(owner) = receivers.owners.get_mut(&relay_id) else {
            return;
        };
        if owner.closed {
            return;
        }
        let mutated = owner.admit(self.overflow, channel_id, data, self.max_bytes);
        drop(receivers);
        if mutated {
            self.changed.notify_waiters();
        }
    }

    pub(crate) fn send_close(&self, relay_id: u64, code: u32, reason: String, was_clean: bool) {
        let mut receivers = recover(&self.receivers);
        let Some(owner) = receivers.owners.get_mut(&relay_id) else {
            return;
        };
        if owner.closed {
            return;
        }
        owner.close(proto::RelayClose {
            code,
            reason,
            was_clean,
        });
        drop(receivers);
        self.changed.notify_waiters();
    }

    /// Reads the front item alone. See `read_batch_items`.
    pub(crate) async fn read_encoded(
        &self,
        relay_id: u64,
        after_cursor: u64,
    ) -> Result<Vec<u8>, String> {
        let items = self.read_batch_items(relay_id, after_cursor, 1, 0).await?;
        let (cursor, item) = items.first().expect("a batch holds the front item");
        let mut buf = Vec::with_capacity(item.response_len(*cursor));
        item.write_response(*cursor, &mut buf);
        Ok(buf)
    }

    /// Acknowledges every item through `after_cursor`, waits until the owner has
    /// an item, and returns the items from the front within the limits. The front
    /// item comes always, so `max_items` 1 and `max_bytes` 0 return it alone.
    async fn read_batch_items(
        &self,
        relay_id: u64,
        after_cursor: u64,
        max_items: usize,
        max_bytes: usize,
    ) -> Result<Vec<(u64, RelayReadItem)>, String> {
        let limit_items = max_items.max(1);
        loop {
            let notified = self.changed.notified();
            {
                let mut receivers = recover(&self.receivers);
                let owner = receivers
                    .owners
                    .get_mut(&relay_id)
                    .ok_or_else(|| "relay receiver is closed or superseded".to_string())?;
                owner.acknowledge(after_cursor);
                if !owner.items.is_empty() {
                    let mut batch = Vec::new();
                    let mut total_bytes = 0usize;
                    let mut last_cursor = owner.delivered_through;
                    for queued in &owner.items {
                        let item_bytes = queued.bytes();
                        // Always include at least the front item even if its payload
                        // exceeds `max_bytes`, so a large frame never wedges the queue.
                        if !batch.is_empty()
                            && (batch.len() >= limit_items || total_bytes + item_bytes > max_bytes)
                        {
                            break;
                        }
                        total_bytes += item_bytes;
                        last_cursor = last_cursor.max(queued.cursor);
                        batch.push((queued.cursor, queued.item.clone()));
                    }
                    owner.delivered_through = owner.delivered_through.max(last_cursor);
                    return Ok(batch);
                }
            }
            notified.await;
        }
    }

    pub(crate) async fn read_batch_encoded(
        &self,
        relay_id: u64,
        after_cursor: u64,
        max_items: usize,
        max_bytes: usize,
    ) -> Result<Vec<u8>, String> {
        let items = self
            .read_batch_items(relay_id, after_cursor, max_items, max_bytes)
            .await?;
        Ok(encode_batch(&items))
    }

    #[cfg(test)]
    async fn read(
        &self,
        relay_id: u64,
        after_cursor: u64,
    ) -> Result<proto::RelayReadResponse, String> {
        let encoded = self.read_encoded(relay_id, after_cursor).await?;
        Ok(proto::RelayReadResponse::decode(encoded.as_slice()).expect("decode the relay read"))
    }

    #[cfg(test)]
    fn has_receiver(&self, relay_id: u64) -> bool {
        recover(&self.receivers).owners.contains_key(&relay_id)
    }

    #[cfg(test)]
    fn with_max_bytes(overflow: RelayOverflow, max_bytes: usize) -> Self {
        Self {
            max_bytes,
            ..Self::new(overflow)
        }
    }

    /// The items queued for relay_id, front first, with their cursors.
    #[cfg(test)]
    fn queued(&self, relay_id: u64) -> Vec<(u64, RelayReadItem)> {
        recover(&self.receivers).owners[&relay_id]
            .items
            .iter()
            .map(|item| (item.cursor, item.item.clone()))
            .collect()
    }

    /// relay_id's queued bytes, and the sum of its per-channel + unchanneled counts.
    #[cfg(test)]
    fn byte_counts(&self, relay_id: u64) -> (usize, usize) {
        let receivers = recover(&self.receivers);
        let owner = &receivers.owners[&relay_id];
        (
            owner.queued_bytes,
            owner.unchanneled_bytes + owner.channel_bytes.values().sum::<usize>(),
        )
    }

    pub(crate) fn close_if_owner(&self, relay_id: u64) -> bool {
        let mut receivers = recover(&self.receivers);
        receivers.closed_through = receivers.closed_through.max(relay_id);
        if receivers.accepted == Some(relay_id) {
            receivers.accepted = None;
        }
        let removed = receivers.owners.remove(&relay_id).is_some();
        drop(receivers);
        self.changed.notify_waiters();
        removed
    }

    /// Retires every owner of a page that is gone, and returns the accepted one,
    /// whose relay the caller must close at the sidecar. An open that still waits
    /// for the sidecar finds its owner gone, and closes its own relay.
    pub(crate) fn retire_page(&self) -> Option<u64> {
        let mut receivers = recover(&self.receivers);
        if let Some(newest) = receivers.owners.keys().copied().max() {
            receivers.closed_through = receivers.closed_through.max(newest);
        }
        receivers.owners.clear();
        let accepted = receivers.accepted.take();
        drop(receivers);
        self.changed.notify_waiters();
        accepted
    }
}

/// All relays' delivery slots: control channel, media channel, and user-events.
pub(crate) struct RelaySlots {
    pub(crate) channel: RelayChannelSlot,
    pub(crate) channel_media: RelayChannelSlot,
    pub(crate) user_events: RelayChannelSlot,
}

impl Default for RelaySlots {
    fn default() -> Self {
        Self {
            channel: RelayChannelSlot::new(RelayOverflow::ShedChannel),
            channel_media: RelayChannelSlot::new(RelayOverflow::ShedChannel),
            user_events: RelayChannelSlot::new(RelayOverflow::CloseOwner),
        }
    }
}

#[cfg(test)]
mod tests {
    use std::{
        sync::{
            atomic::{AtomicBool, Ordering},
            Arc,
        },
        time::Duration,
    };

    use prost::Message;

    use super::*;

    #[test]
    fn relay_close_before_registration_refuses_that_open() {
        let slot = RelayChannelSlot::new(RelayOverflow::ShedChannel);
        assert!(!slot.close_if_owner(7));
        assert!(!slot.register(7));
        assert!(slot.register(8));
    }

    #[tokio::test]
    async fn relay_open_retains_one_shot_bootstrap_before_the_reply() {
        let slots = RelaySlots::default();
        let slot = &slots.user_events;
        let one_shot = vec![0, 0, 0, 3, 9, 8, 7];

        slot.open(
            1,
            async {
                slot.send_raw(1, "", one_shot.clone());
                Ok(proto::Response::default())
            },
            async { panic!("a successful open needs no cleanup") },
        )
        .await
        .expect("the relay open should succeed");

        let delivery = slot.read(1, 0).await.expect("read bootstrap");
        assert_eq!(delivery.cursor, 1);
        assert_eq!(
            delivery.item,
            Some(proto::relay_read_response::Item::Data(one_shot))
        );
    }

    #[tokio::test]
    async fn relay_routes_frames_to_their_owner_while_a_new_open_is_pending() {
        let slots = RelaySlots::default();
        for (slot, channel_id) in [
            (&slots.channel, "ch"),
            (&slots.channel_media, "ch"),
            (&slots.user_events, ""),
        ] {
            assert!(slot.register(1));
            assert!(slot.accept(1));

            slot.open(
                2,
                async {
                    slot.send_raw(1, channel_id, vec![10]);
                    slot.send_raw(2, channel_id, vec![20]);
                    assert_eq!(
                        slot.read(1, 0).await.expect("read predecessor").item,
                        Some(proto::relay_read_response::Item::Data(vec![10]))
                    );
                    assert_eq!(
                        slot.read(2, 0).await.expect("read pending successor").item,
                        Some(proto::relay_read_response::Item::Data(vec![20]))
                    );
                    Ok(proto::Response::default())
                },
                async { panic!("a successful open needs no cleanup") },
            )
            .await
            .expect("the successor open should succeed");

            slot.send_raw(1, channel_id, vec![12]);
            slot.send_raw(2, channel_id, vec![22]);
            assert!(!slot.has_receiver(1));
            assert_eq!(
                slot.read(2, 1).await.expect("read successor").item,
                Some(proto::relay_read_response::Item::Data(vec![22]))
            );
        }
    }

    #[tokio::test]
    async fn relay_repeats_unacknowledged_data_then_delivers_close_in_order() {
        let slots = RelaySlots::default();
        for (slot, channel_id) in [
            (&slots.channel, "ch"),
            (&slots.channel_media, "ch"),
            (&slots.user_events, ""),
        ] {
            assert!(slot.register(2));
            assert!(slot.accept(2));

            let frame = vec![0xff; 1024];
            slot.send_raw(2, channel_id, frame.clone());
            slot.send_close(1, 1011, "stale close".to_string(), false);
            slot.send_close(2, 1000, "done".to_string(), true);

            let first = slot.read(2, 0).await.expect("read frame");
            let repeated = slot.read(2, 0).await.expect("repeat frame");
            assert_eq!(first, repeated);
            assert_eq!(
                first.item,
                Some(proto::relay_read_response::Item::Data(frame))
            );
            let close = slot.read(2, first.cursor).await.expect("read close");
            assert_eq!(
                close.item,
                Some(proto::relay_read_response::Item::Close(proto::RelayClose {
                    code: 1000,
                    reason: "done".to_string(),
                    was_clean: true,
                }))
            );
        }
    }

    #[tokio::test]
    async fn userevents_relay_overflow_closes_only_the_slow_owner() {
        let slot = RelayChannelSlot::with_max_bytes(RelayOverflow::CloseOwner, 4);
        assert!(slot.register(1));
        assert!(slot.accept(1));
        assert!(slot.register(2));
        slot.send_raw(1, "", vec![1, 2, 3]);
        slot.send_raw(2, "", vec![9]);
        slot.send_raw(1, "", vec![4, 5]);

        let overflow = slot.read(1, 0).await.expect("read overflow close");
        let Some(proto::relay_read_response::Item::Close(close)) = overflow.item else {
            panic!("overflow must close the slow owner")
        };
        assert_eq!(close.code, 1006);
        assert!(!close.was_clean);
        assert_eq!(
            slot.read(2, 0).await.expect("read other owner").item,
            Some(proto::relay_read_response::Item::Data(vec![9]))
        );
    }

    /// A channel slot with one accepted owner, relay 1, and a byte limit of
    /// max_bytes.
    fn shedding_slot(max_bytes: usize) -> RelayChannelSlot {
        let slot = RelayChannelSlot::with_max_bytes(RelayOverflow::ShedChannel, max_bytes);
        assert!(slot.register(1));
        assert!(slot.accept(1));
        slot
    }

    fn relay_data(len: usize, fill: u8) -> RelayReadItem {
        RelayReadItem::Data(Arc::new(vec![fill; len]))
    }

    fn relay_overflow(channel_id: &str) -> RelayReadItem {
        RelayReadItem::ChannelOverflow(channel_id.to_string())
    }

    /// The items queued for relay_id, front first.
    fn queued_items(slot: &RelayChannelSlot, relay_id: u64) -> Vec<RelayReadItem> {
        slot.queued(relay_id)
            .into_iter()
            .map(|(_, item)| item)
            .collect()
    }

    // One channel that floods the webview's relay closes alone. Closing the
    // owner with 1006 instead retired every channel of the webview, to every
    // Worker, for one channel's backlog.
    #[test]
    fn channel_relay_overflow_sheds_only_the_largest_channel() {
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 4]);
        slot.send_raw(1, "b", vec![2; 5]);
        slot.send_raw(1, "c", vec![3; 2]);

        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_data(4, 1), relay_overflow("b"), relay_data(2, 3)]
        );
        assert_eq!(slot.byte_counts(1), (6, 6));
    }

    // The channel of the frame that did not fit is the hog when it holds the
    // most, counting the frame; a tie also goes to it, because the frame that
    // did not fit is its own.
    #[test]
    fn channel_relay_overflow_sheds_the_incoming_channel_when_it_holds_the_most() {
        // b holds 6 bytes counting its frame, against a's 3.
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 3]);
        slot.send_raw(1, "b", vec![2; 6]);
        slot.send_raw(1, "b", vec![2; 2]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_data(3, 1), relay_overflow("b")]
        );
        assert_eq!(slot.byte_counts(1), (3, 3));

        // b holds 6 bytes counting its frame, exactly as many as a.
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 6]);
        slot.send_raw(1, "b", vec![2; 1]);
        slot.send_raw(1, "b", vec![2; 5]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_data(6, 1), relay_overflow("b")]
        );
        assert_eq!(slot.byte_counts(1), (6, 6));
    }

    // Between two other channels that hold the most, the smaller id goes, so
    // the choice does not depend on the iteration order of the byte map. Each
    // new map takes a new hash seed, so the rounds see both orders.
    #[test]
    fn channel_relay_overflow_breaks_a_tie_between_two_other_channels_by_the_smaller_id() {
        for (first, second) in [("a", "b"), ("b", "a")] {
            for _ in 0..32 {
                let slot = shedding_slot(10);
                slot.send_raw(1, first, vec![1; 4]);
                slot.send_raw(1, second, vec![2; 4]);
                slot.send_raw(1, "c", vec![3; 3]);

                // b keeps its frame, whichever of the two came first.
                let kept = if first == "b" {
                    relay_data(4, 1)
                } else {
                    relay_data(4, 2)
                };
                assert_eq!(
                    queued_items(&slot, 1),
                    vec![kept, relay_overflow("a"), relay_data(3, 3)]
                );
                assert_eq!(slot.byte_counts(1), (7, 7));
            }
        }
    }

    // A channel goes before the frames with no channel when the two hold the
    // same, because shedding the frames with no channel would close the owner
    // and every channel with it.
    #[test]
    fn channel_relay_overflow_sheds_a_channel_before_the_frames_without_one_in_a_tie() {
        for no_channel_first in [true, false] {
            for _ in 0..32 {
                let slot = shedding_slot(10);
                if no_channel_first {
                    slot.send_raw(1, "", vec![9; 4]);
                    slot.send_raw(1, "a", vec![1; 4]);
                } else {
                    slot.send_raw(1, "a", vec![1; 4]);
                    slot.send_raw(1, "", vec![9; 4]);
                }
                slot.send_raw(1, "c", vec![3; 3]);

                assert_eq!(
                    queued_items(&slot, 1),
                    vec![relay_data(4, 9), relay_overflow("a"), relay_data(3, 3)]
                );
                assert_eq!(slot.byte_counts(1), (7, 7));
            }
        }
    }

    // An empty frame is relayed and counts no bytes, so its channel may have
    // no byte count at all. A shed of the channel still removes the frame.
    #[test]
    fn channel_relay_sheds_an_empty_frame_with_its_channel() {
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", Vec::new());
        assert_eq!(queued_items(&slot, 1), vec![relay_data(0, 0)]);
        assert_eq!(slot.byte_counts(1), (0, 0));

        slot.send_raw(1, "a", vec![1; 6]);
        slot.send_raw(1, "b", vec![2; 5]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_overflow("a"), relay_data(5, 2)]
        );
        assert_eq!(slot.byte_counts(1), (5, 5));

        // The channel holds only the empty frame when its own frame is too
        // large for the whole queue.
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", Vec::new());
        slot.send_raw(1, "a", vec![1; 11]);
        assert_eq!(queued_items(&slot, 1), vec![relay_overflow("a")]);
        assert_eq!(slot.byte_counts(1), (0, 0));
    }

    // The channel relay and the media relay each carry several channels of the
    // webview, so they shed one channel. Otherwise one slow video would end every
    // video of the window. The user-events relay carries one stream with no
    // channel, so it closes its owner. All three take the same byte limit.
    #[test]
    fn relay_slots_give_each_relay_its_overflow_rule() {
        let slots = RelaySlots::default();
        assert_eq!(slots.channel.overflow, RelayOverflow::ShedChannel);
        assert_eq!(slots.channel_media.overflow, RelayOverflow::ShedChannel);
        assert_eq!(slots.user_events.overflow, RelayOverflow::CloseOwner);
        assert_eq!(slots.channel.max_bytes, RELAY_QUEUE_MAX_BYTES);
        assert_eq!(slots.channel_media.max_bytes, RELAY_QUEUE_MAX_BYTES);
        assert_eq!(slots.user_events.max_bytes, RELAY_QUEUE_MAX_BYTES);
    }

    // A delivered front item cannot be shed, so ranking counts only sheddable
    // (unread) bytes: when a holds a delivered 10-byte frame plus 5 unread bytes
    // and b holds 9 unread bytes, b is shed alone without killing healthy a;
    // when a's unread bytes (10) exceed b's (9), a is shed while keeping its
    // delivered front frame intact.
    #[tokio::test]
    async fn channel_relay_overflow_ranks_channels_by_sheddable_bytes() {
        let slot = shedding_slot(30);
        slot.send_raw(1, "a", vec![1; 10]);
        slot.send_raw(1, "a", vec![1; 5]);
        slot.send_raw(1, "b", vec![2; 9]);
        let delivered = slot.read(1, 0).await.expect("read a's front frame");

        // Total queued is 24; incoming d (8) overflows 30.
        // Sheddable: a = 5, b = 9, d = 8 -> b goes, a keeps both frames.
        slot.send_raw(1, "d", vec![4; 8]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![
                relay_data(10, 1),
                relay_data(5, 1),
                relay_overflow("b"),
                relay_data(8, 4),
            ]
        );
        assert_eq!(slot.byte_counts(1), (23, 23));
        assert_eq!(slot.read(1, 0).await.expect("repeat the read"), delivered);

        // Now a holds 4 delivered + 10 unread (10 sheddable), b holds 9 unread:
        // incoming d (8) sheds a, freeing 10 unread bytes while preserving a's delivered front.
        let slot = shedding_slot(30);
        slot.send_raw(1, "a", vec![1; 4]);
        slot.send_raw(1, "a", vec![1; 10]);
        slot.send_raw(1, "b", vec![2; 9]);
        let delivered = slot.read(1, 0).await.expect("read a's front frame");

        slot.send_raw(1, "d", vec![4; 8]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![
                relay_data(4, 1),
                relay_data(9, 2),
                relay_overflow("a"),
                relay_data(8, 4),
            ]
        );
        assert_eq!(slot.byte_counts(1), (21, 21));
        assert_eq!(slot.read(1, 0).await.expect("repeat the read"), delivered);
    }

    #[tokio::test(start_paused = true)]
    async fn channel_relay_overflow_skips_delivered_front_when_ranking_victim() {
        let slot = shedding_slot(30);
        slot.send_raw(1, "a", vec![1; 10]);
        slot.send_raw(1, "b", vec![2; 9]);
        slot.send_raw(1, "c", vec![3; 8]);
        let delivered = slot.read(1, 0).await.expect("read a's frame");

        // a's 10 bytes are already delivered and unsheddable (0 sheddable bytes),
        // so b (9 sheddable bytes) must be shed alone without killing healthy a.
        slot.send_raw(1, "d", vec![4; 8]);

        assert_eq!(
            queued_items(&slot, 1),
            vec![
                relay_data(10, 1),
                relay_data(8, 3),
                relay_overflow("b"),
                relay_data(8, 4),
            ]
        );
        assert_eq!(slot.byte_counts(1), (26, 26));
        assert_eq!(slot.read(1, 0).await.expect("repeat the read"), delivered);
    }

    #[tokio::test(start_paused = true)]
    async fn userevents_relay_overflow_preserves_a_returned_frame_until_acknowledgment() {
        let slot = RelayChannelSlot::with_max_bytes(RelayOverflow::CloseOwner, 10);
        assert!(slot.register(1));
        assert!(slot.accept(1));
        slot.send_raw(1, "", vec![1; 6]);
        slot.send_raw(1, "", vec![2; 2]);
        let first = read_queued_relay_item(&slot, 0).await;
        assert_eq!(first.cursor, 1);

        slot.send_raw(1, "", vec![3; 3]);

        assert_eq!(read_queued_relay_item(&slot, 0).await, first);
        assert_eq!(slot.byte_counts(1), (6, 6));
        let close = read_queued_relay_item(&slot, first.cursor).await;
        assert_eq!(close.cursor, 3);
        assert_eq!(
            close.item,
            Some(proto::relay_read_response::Item::Close(proto::RelayClose {
                code: 1006,
                reason: "the renderer fell behind the native relay".to_string(),
                was_clean: false,
            }))
        );
        assert_eq!(slot.byte_counts(1), (0, 0));
    }

    #[tokio::test(start_paused = true)]
    async fn channel_relay_does_not_wake_waiters_on_dropped_shed_frame() {
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 8]);
        slot.send_raw(1, "b", vec![2; 4]);
        let overflow = read_queued_relay_item(&slot, 0).await;
        let _data_b = read_queued_relay_item(&slot, overflow.cursor).await;

        let notified = slot.changed.notified();
        tokio::pin!(notified);
        notified.as_mut().enable();

        slot.send_raw(1, "a", vec![1; 2]);
        tokio::select! {
            biased;
            () = notified.as_mut() => panic!("dropping a frame of an already-shed channel must not wake waiters"),
            () = std::future::ready(()) => {}
        }

        // A frame for a live channel still wakes waiters.
        slot.send_raw(1, "b", vec![2; 1]);
        tokio::select! {
            biased;
            () = notified.as_mut() => {}
            () = std::future::ready(()) => panic!("admitting a live frame must wake waiters"),
        }
    }

    #[test]
    fn channel_relay_admits_a_frame_exactly_at_the_limit() {
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 6]);
        slot.send_raw(1, "b", vec![2; 4]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_data(6, 1), relay_data(4, 2)]
        );

        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 6]);
        slot.send_raw(1, "b", vec![2; 5]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_overflow("a"), relay_data(5, 2)]
        );
        assert_eq!(slot.byte_counts(1), (5, 5));
    }

    // The renderer closes a shed channel once, on its one notice. A frame of
    // that channel that the sidecar sent meanwhile belongs to a channel that
    // is gone, so it is dropped without a second notice.
    #[test]
    fn channel_relay_drops_later_frames_of_a_shed_channel_silently() {
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 8]);
        slot.send_raw(1, "b", vec![2; 4]);
        slot.send_raw(1, "a", vec![1; 1]);
        slot.send_raw(1, "a", vec![1; 1]);

        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_overflow("a"), relay_data(4, 2)]
        );
        assert_eq!(slot.byte_counts(1), (4, 4));
    }

    async fn read_queued_relay_item(
        slot: &RelayChannelSlot,
        after_cursor: u64,
    ) -> proto::RelayReadResponse {
        tokio::time::timeout(Duration::from_secs(1), slot.read(1, after_cursor))
            .await
            .unwrap_or_else(|_| panic!("no relay item after cursor {after_cursor}"))
            .expect("read the queued relay item")
    }

    // The renderer acknowledges by cursor and repeats a read whose invoke
    // failed. A shed that removes items in the middle of the queue must keep
    // both promises: cursors only increase, and a repeated read of one cursor
    // returns the same item.
    #[tokio::test(start_paused = true)]
    async fn channel_relay_shed_keeps_cursors_and_repeated_reads() {
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 2]);
        slot.send_raw(1, "b", vec![2; 3]);
        slot.send_raw(1, "a", vec![3; 2]);
        let first = read_queued_relay_item(&slot, 0).await;
        assert_eq!(first.cursor, 1);

        // b holds 7 bytes counting its frame, so b is shed from the middle.
        slot.send_raw(1, "b", vec![2; 4]);

        assert_eq!(read_queued_relay_item(&slot, 0).await, first);
        let second = read_queued_relay_item(&slot, first.cursor).await;
        assert_eq!(second.cursor, 3);
        assert_eq!(
            second.item,
            Some(proto::relay_read_response::Item::Data(vec![3; 2]))
        );
        let notice = read_queued_relay_item(&slot, second.cursor).await;
        assert_eq!(notice.cursor, 4);
        assert_eq!(
            notice.item,
            Some(proto::relay_read_response::Item::ChannelOverflow(
                "b".to_string()
            ))
        );
    }

    // A frame larger than the whole queue never fits, so its own channel is
    // shed and nothing else is.
    #[test]
    fn channel_relay_sheds_the_channel_of_a_frame_larger_than_the_limit() {
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 3]);
        slot.send_raw(1, "b", vec![2; 11]);

        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_data(3, 1), relay_overflow("b")]
        );
        assert_eq!(slot.byte_counts(1), (3, 3));
    }

    // A frame with no channel id has no channel to shed, and neither has a
    // queue whose frames with no channel hold the most: the owner closes with
    // 1006, as the user-events relay does on every overflow.
    #[test]
    fn channel_relay_overflow_without_a_channel_id_closes_the_owner() {
        let closed_behind = RelayReadItem::Close(proto::RelayClose {
            code: 1006,
            reason: "the renderer fell behind the native relay".to_string(),
            was_clean: false,
        });

        let slot = shedding_slot(10);
        slot.send_raw(1, "", vec![9; 2]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_data(2, 9)],
            "a frame with no channel id that fits is relayed"
        );
        slot.send_raw(1, "a", vec![1; 6]);
        slot.send_raw(1, "", vec![9; 3]);
        assert_eq!(queued_items(&slot, 1), vec![closed_behind.clone()]);
        assert_eq!(slot.byte_counts(1), (0, 0));

        let slot = shedding_slot(10);
        slot.send_raw(1, "", vec![9; 6]);
        slot.send_raw(1, "a", vec![1; 2]);
        slot.send_raw(1, "a", vec![1; 3]);
        assert_eq!(queued_items(&slot, 1), vec![closed_behind]);
    }

    #[tokio::test(start_paused = true)]
    async fn channel_relay_owner_overflow_preserves_a_returned_frame_until_acknowledgment() {
        // Case 1: incoming frame has no channel -> closes owner while keeping delivered front.
        let slot = shedding_slot(10);
        slot.send_raw(1, "a", vec![1; 6]);
        slot.send_raw(1, "b", vec![2; 2]);
        let first = read_queued_relay_item(&slot, 0).await;
        assert_eq!(first.cursor, 1);

        slot.send_raw(1, "", vec![3; 3]);

        assert_eq!(read_queued_relay_item(&slot, 0).await, first);
        assert_eq!(slot.byte_counts(1), (6, 6));
        assert_eq!(
            slot.queued(1).len(),
            2,
            "only the returned frame and close remain"
        );
        let close = read_queued_relay_item(&slot, first.cursor).await;
        assert_eq!(close.cursor, 3, "the unread frame was discarded");
        assert_eq!(
            close.item,
            Some(proto::relay_read_response::Item::Close(proto::RelayClose {
                code: 1006,
                reason: "the renderer fell behind the native relay".to_string(),
                was_clean: false,
            }))
        );
        assert_eq!(slot.byte_counts(1), (0, 0));
        assert_eq!(read_queued_relay_item(&slot, first.cursor).await, close);

        // Case 2: unread unchanneled frames hold more sheddable bytes than b -> closes owner
        // while keeping the delivered unchanneled front frame.
        let slot = shedding_slot(12);
        slot.send_raw(1, "", vec![1; 2]);
        slot.send_raw(1, "", vec![1; 6]);
        slot.send_raw(1, "b", vec![2; 2]);
        let first = read_queued_relay_item(&slot, 0).await;
        assert_eq!(first.cursor, 1);

        slot.send_raw(1, "b", vec![3; 3]);

        assert_eq!(read_queued_relay_item(&slot, 0).await, first);
        assert_eq!(slot.byte_counts(1), (2, 2));
        assert_eq!(
            slot.queued(1).len(),
            2,
            "only the returned frame and close remain"
        );
        let close = read_queued_relay_item(&slot, first.cursor).await;
        assert_eq!(close.cursor, 4, "the unread frames were discarded");
        assert_eq!(
            close.item,
            Some(proto::relay_read_response::Item::Close(proto::RelayClose {
                code: 1006,
                reason: "the renderer fell behind the native relay".to_string(),
                was_clean: false,
            }))
        );
        assert_eq!(slot.byte_counts(1), (0, 0));
        assert_eq!(read_queued_relay_item(&slot, first.cursor).await, close);

        // Case 3: unchanneled bytes are solely in the delivered front item (0 sheddable),
        // so b is shed instead of closing the whole owner.
        let slot = shedding_slot(10);
        slot.send_raw(1, "", vec![1; 6]);
        slot.send_raw(1, "b", vec![2; 2]);
        let first = read_queued_relay_item(&slot, 0).await;
        assert_eq!(first.cursor, 1);

        slot.send_raw(1, "b", vec![3; 3]);

        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_data(6, 1), relay_overflow("b")]
        );
        assert_eq!(slot.byte_counts(1), (6, 6));
        assert_eq!(read_queued_relay_item(&slot, 0).await, first);
    }

    #[test]
    fn channel_relay_overflow_sheds_only_in_the_receiving_owner() {
        let slot = shedding_slot(10);
        assert!(slot.register(2));
        slot.send_raw(1, "a", vec![1; 8]);
        slot.send_raw(2, "a", vec![1; 8]);

        slot.send_raw(1, "b", vec![2; 4]);
        slot.send_raw(2, "a", vec![1; 1]);

        assert_eq!(
            queued_items(&slot, 1),
            vec![relay_overflow("a"), relay_data(4, 2)]
        );
        assert_eq!(
            queued_items(&slot, 2),
            vec![relay_data(8, 1), relay_data(1, 1)],
            "another owner keeps every frame of the same channel"
        );
    }

    // The per-channel counts are a second ledger beside queued_bytes. Any
    // path that moved one and not the other would drift the shed decision
    // for the life of the owner.
    #[tokio::test]
    async fn channel_relay_byte_counts_stay_equal_under_repeated_overflows() {
        const LIMIT: usize = 1_000;
        let slot = shedding_slot(LIMIT);
        let mut cursor = 0;
        let mut overflows = 0;
        for i in 0..5_000usize {
            let channel_id = format!("ch-{}", (i * 7) % 100);
            slot.send_raw(1, &channel_id, vec![0; 1 + (i * 37) % 120]);
            let (queued, by_channel) = slot.byte_counts(1);
            assert_eq!(queued, by_channel, "after frame {i}");
            assert!(queued <= LIMIT, "after frame {i}");
            // read waits for an item, so read only when one is past the cursor.
            let unread = slot.queued(1).iter().any(|(queued, _)| *queued > cursor);
            if i % 13 == 0 && unread {
                // The renderer reads, and acknowledges what it read before.
                let delivery = slot.read(1, cursor).await.expect("read");
                if matches!(
                    delivery.item,
                    Some(proto::relay_read_response::Item::ChannelOverflow(_))
                ) {
                    overflows += 1;
                }
                cursor = delivery.cursor;
                let (queued, by_channel) = slot.byte_counts(1);
                assert_eq!(queued, by_channel, "after the read at frame {i}");
            }
        }
        assert!(
            overflows > 0,
            "precondition: the limit is small enough to shed"
        );
        assert!(
            !queued_items(&slot, 1)
                .iter()
                .any(|item| matches!(item, RelayReadItem::Close(_))),
            "a shedding owner never closes while every frame has a channel"
        );
    }

    #[tokio::test]
    async fn relay_channel_overflow_item_maps_to_the_read_response() {
        let slot = shedding_slot(4);
        slot.send_raw(1, "ch-1", vec![1; 3]);
        slot.send_raw(1, "ch-2", vec![2; 2]);
        let delivery = slot.read(1, 0).await.expect("read the notice");
        assert_eq!(
            delivery.item,
            Some(proto::relay_read_response::Item::ChannelOverflow(
                "ch-1".to_string()
            ))
        );
        let encoded = delivery.encode_to_vec();
        assert_eq!(
            proto::RelayReadResponse::decode(encoded.as_slice()).expect("decode"),
            delivery,
            "the notice survives the IPC encoding"
        );
    }

    #[tokio::test]
    async fn relay_read_encoded_matches_prost_encoding_for_all_item_variants() {
        let slot = RelayChannelSlot::with_max_bytes(RelayOverflow::ShedChannel, 128 * 1024);
        assert!(slot.register(1));
        assert!(slot.accept(1));

        let large_payload = vec![0xAB; 65_536];
        slot.send_raw(1, "ch-a", Vec::new());
        slot.send_raw(1, "ch-a", vec![1, 2, 3, 4]);
        slot.send_raw(1, "ch-a", large_payload.clone());
        slot.send_close(1, 1000, "done".to_string(), true);

        let mut cursor = 0;
        for expected_item in [
            proto::relay_read_response::Item::Data(Vec::new()),
            proto::relay_read_response::Item::Data(vec![1, 2, 3, 4]),
            proto::relay_read_response::Item::Data(large_payload),
            proto::relay_read_response::Item::Close(proto::RelayClose {
                code: 1000,
                reason: "done".to_string(),
                was_clean: true,
            }),
        ] {
            let encoded = slot.read_encoded(1, cursor).await.expect("read_encoded");
            let decoded =
                proto::RelayReadResponse::decode(encoded.as_slice()).expect("decode encoded");
            let expected = proto::RelayReadResponse {
                cursor: cursor + 1,
                item: Some(expected_item),
            };
            assert_eq!(decoded, expected);
            assert_eq!(encoded, expected.encode_to_vec());
            cursor = decoded.cursor;
        }

        let overflow_slot = shedding_slot(4);
        overflow_slot.send_raw(1, "ch-1", vec![1; 3]);
        overflow_slot.send_raw(1, "ch-2", vec![2; 2]);
        let encoded = overflow_slot
            .read_encoded(1, 0)
            .await
            .expect("read_encoded overflow");
        let expected = proto::RelayReadResponse {
            cursor: 2,
            item: Some(proto::relay_read_response::Item::ChannelOverflow(
                "ch-1".to_string(),
            )),
        };
        assert_eq!(
            proto::RelayReadResponse::decode(encoded.as_slice()).expect("decode overflow"),
            expected
        );
        assert_eq!(encoded, expected.encode_to_vec());
    }

    #[tokio::test]
    async fn relay_batch_encoding_matches_prost_encoding_for_all_item_variants() {
        // The limit holds the first two channels, and the last frame sheds ch-b.
        let slot = RelayChannelSlot::with_max_bytes(RelayOverflow::ShedChannel, 1_000);
        assert!(slot.register(1));
        assert!(slot.accept(1));
        slot.send_raw(1, "ch-a", Vec::new());
        slot.send_raw(1, "ch-a", vec![0xAB; 300]);
        slot.send_raw(1, "ch-b", vec![1; 600]);
        slot.send_raw(1, "ch-a", vec![2; 200]);
        slot.send_close(1, 1008, "forbidden".to_string(), true);

        let encoded = slot
            .read_batch_encoded(1, 0, MEDIA_BATCH_MAX_ITEMS, MEDIA_BATCH_MAX_BYTES)
            .await
            .expect("read the batch");

        let item = |cursor, item| proto::RelayReadResponse {
            cursor,
            item: Some(item),
        };
        let expected = proto::RelayReadBatchResponse {
            items: vec![
                item(1, proto::relay_read_response::Item::Data(Vec::new())),
                item(2, proto::relay_read_response::Item::Data(vec![0xAB; 300])),
                item(
                    4,
                    proto::relay_read_response::Item::ChannelOverflow("ch-b".to_string()),
                ),
                item(5, proto::relay_read_response::Item::Data(vec![2; 200])),
                item(
                    6,
                    proto::relay_read_response::Item::Close(proto::RelayClose {
                        code: 1008,
                        reason: "forbidden".to_string(),
                        was_clean: true,
                    }),
                ),
            ],
        };
        assert_eq!(
            proto::RelayReadBatchResponse::decode(encoded.as_slice()).expect("decode the batch"),
            expected
        );
        assert_eq!(encoded, expected.encode_to_vec());
        assert_eq!(
            encoded.capacity(),
            encoded.len(),
            "the buffer has the final size, so no growth copies a frame again"
        );
    }

    #[tokio::test]
    async fn retiring_the_page_ends_its_accepted_owner_and_every_read_of_it() {
        let slots = RelaySlots::default();
        let slot = &slots.channel_media;
        assert_eq!(slot.retire_page(), None, "no page opened a relay");
        assert!(slot.register(3));
        assert!(slot.accept(3));

        let read = slot.read_batch_encoded(3, 0, 1, 0);
        tokio::pin!(read);
        assert!(
            tokio::time::timeout(Duration::from_millis(10), &mut read)
                .await
                .is_err(),
            "precondition: the read of the old page waits for a frame"
        );

        assert_eq!(slot.retire_page(), Some(3));

        read.await.expect_err("the waiting read ends");
        assert!(!slot.is_accepted(3));
        assert_eq!(slot.high_water_mark(), 3);
        assert_eq!(slot.retire_page(), None, "the relay is closed once");
        assert!(!slot.register(3), "the old page cannot open it again");
        assert!(slot.register(4), "the new page opens its own relay");
    }

    #[tokio::test]
    async fn an_open_that_the_page_change_overtakes_closes_its_own_relay() {
        let slots = RelaySlots::default();
        let slot = &slots.channel_media;
        let closed = AtomicBool::new(false);

        slot.open(
            5,
            async {
                assert_eq!(slot.retire_page(), None, "no owner is accepted yet");
                Ok(proto::Response::default())
            },
            async {
                closed.store(true, Ordering::Relaxed);
                Ok(proto::Response::default())
            },
        )
        .await
        .expect_err("the page of this open is gone");

        assert!(closed.load(Ordering::Relaxed));
        assert!(!slot.is_accepted(5));
    }

    #[tokio::test]
    async fn relay_preserves_the_predecessor_when_a_new_open_fails() {
        let slot = RelayChannelSlot::new(RelayOverflow::ShedChannel);
        assert!(slot.register(1));
        assert!(slot.accept(1));

        assert_eq!(
            slot.open(2, async { Err("dial failed".to_string()) }, async {
                panic!("a rejected open needs no cleanup")
            },)
                .await,
            Err("dial failed".to_string())
        );
        assert!(!slot.has_receiver(2));
        slot.send_raw(2, "ch", vec![20]);
        slot.send_raw(1, "ch", vec![10]);
        assert_eq!(
            slot.read(1, 0).await.expect("read predecessor").item,
            Some(proto::relay_read_response::Item::Data(vec![10]))
        );
    }

    #[tokio::test]
    async fn relay_repeats_an_owner_close_that_raced_its_open() {
        let slot = RelayChannelSlot::new(RelayOverflow::ShedChannel);
        let repeated = AtomicBool::new(false);

        assert!(slot
            .open(
                1,
                async {
                    assert!(slot.close_if_owner(1));
                    assert!(!slot.has_receiver(1));
                    Ok(proto::Response::default())
                },
                async {
                    repeated.store(true, Ordering::Relaxed);
                    Ok(proto::Response::default())
                },
            )
            .await
            .is_err());
        assert!(repeated.load(Ordering::Relaxed));
        assert!(!slot.has_receiver(1));
    }

    #[tokio::test]
    async fn relay_keeps_the_newer_receiver_when_open_replies_arrive_out_of_order() {
        let slot = RelayChannelSlot::new(RelayOverflow::ShedChannel);
        let closed_older = AtomicBool::new(false);

        let result = slot
            .open(
                1,
                async {
                    slot.open(2, async { Ok(proto::Response::default()) }, async {
                        panic!("the newer open needs no cleanup")
                    })
                    .await
                    .expect("the newer open should succeed");
                    Ok(proto::Response::default())
                },
                async {
                    closed_older.store(true, Ordering::Relaxed);
                    Ok(proto::Response::default())
                },
            )
            .await;

        assert!(result.is_err());
        assert!(closed_older.load(Ordering::Relaxed));
        slot.send_raw(1, "ch", vec![10]);
        slot.send_raw(2, "ch", vec![20]);
        assert!(!slot.has_receiver(1));
        assert_eq!(
            slot.read(2, 0).await.expect("read newer owner").item,
            Some(proto::relay_read_response::Item::Data(vec![20]))
        );
    }

    #[tokio::test]
    async fn relay_slot_rejects_a_stale_open_and_close() {
        let slot = RelayChannelSlot::new(RelayOverflow::ShedChannel);
        assert!(slot.register(2));
        assert!(slot.accept(2));
        assert!(!slot.register(1));
        assert!(!slot.close_if_owner(1));
        slot.send_raw(1, "ch", vec![10]);
        slot.send_raw(2, "ch", vec![20]);
        let delivered = slot.read(2, 0).await.expect("read current owner");
        assert_eq!(
            delivered.item,
            Some(proto::relay_read_response::Item::Data(vec![20]))
        );

        assert!(slot.close_if_owner(2));
        slot.send_raw(2, "ch", vec![21]);
        assert!(!slot.has_receiver(2));
    }

    #[test]
    fn high_water_mark_tracks_pending_accepted_and_closed_owners() {
        let slot = RelayChannelSlot::new(RelayOverflow::ShedChannel);
        assert_eq!(slot.high_water_mark(), 0);

        assert!(slot.register(10));
        assert_eq!(slot.high_water_mark(), 10);

        assert!(slot.accept(10));
        assert_eq!(slot.high_water_mark(), 10);

        assert!(slot.register(25));
        assert_eq!(slot.high_water_mark(), 25);

        assert!(slot.close_if_owner(25));
        assert_eq!(slot.high_water_mark(), 25);

        assert!(slot.close_if_owner(10));
        assert_eq!(slot.high_water_mark(), 25);
    }

    #[tokio::test]
    async fn read_batch_drains_up_to_limits_and_always_includes_oversized_front() {
        let slot = RelayChannelSlot::with_max_bytes(RelayOverflow::ShedChannel, 4096);
        assert!(slot.register(1));
        assert!(slot.accept(1));

        // Front item larger than max_bytes must still be returned so the queue never wedges.
        slot.send_raw(1, "m1", vec![0xaa; 600]);
        slot.send_raw(1, "m1", vec![0xbb; 100]);
        slot.send_raw(1, "m1", vec![0xcc; 100]);
        slot.send_raw(1, "m1", vec![0xdd; 100]);

        let raw1 = slot
            .read_batch_encoded(1, 0, 10, 250)
            .await
            .expect("oversized front batch");
        let batch1 = proto::RelayReadBatchResponse::decode(raw1.as_slice()).expect("decode batch1");
        assert_eq!(batch1.items.len(), 1);
        assert_eq!(batch1.items[0].cursor, 1);

        // Next batch honors max_bytes (250) -> takes 2 items of 100 bytes each (cursors 2 and 3).
        let raw2 = slot
            .read_batch_encoded(1, 1, 10, 250)
            .await
            .expect("second batch");
        let batch2 = proto::RelayReadBatchResponse::decode(raw2.as_slice()).expect("decode batch2");
        assert_eq!(batch2.items.len(), 2);
        assert_eq!(batch2.items[0].cursor, 2);
        assert_eq!(batch2.items[1].cursor, 3);

        // Repeating the same after_cursor returns the exact same batch.
        let repeat2 = slot
            .read_batch_encoded(1, 1, 10, 250)
            .await
            .expect("repeat second batch");
        assert_eq!(raw2, repeat2);

        // Acknowledging cursor 3 delivers cursor 4.
        let raw3 = slot
            .read_batch_encoded(1, 3, 10, 250)
            .await
            .expect("third batch");
        let batch3 = proto::RelayReadBatchResponse::decode(raw3.as_slice()).expect("decode batch3");
        assert_eq!(batch3.items.len(), 1);
        assert_eq!(batch3.items[0].cursor, 4);
    }

    #[tokio::test]
    async fn batched_delivered_items_are_retained_by_close_behind_and_excluded_from_shedding() {
        // Test 1: close_behind retains ALL items in a delivered multi-item batch and keeps byte counts exact.
        let slot = RelayChannelSlot::with_max_bytes(RelayOverflow::CloseOwner, 20);
        assert!(slot.register(1));
        assert!(slot.accept(1));
        slot.send_raw(1, "", vec![1; 4]);
        slot.send_raw(1, "", vec![2; 5]);
        slot.send_raw(1, "", vec![3; 6]);
        // Deliver first two items in one batch (cursors 1 and 2, total 9 bytes).
        let raw = slot
            .read_batch_encoded(1, 0, 2, 100)
            .await
            .expect("batch read");
        let batch = proto::RelayReadBatchResponse::decode(raw.as_slice()).expect("decode");
        assert_eq!(batch.items.len(), 2);
        assert_eq!(batch.items[1].cursor, 2);

        // Overflow triggers close_behind: cursors 1 and 2 MUST stay, cursor 3 is dropped, Close is appended.
        slot.send_raw(1, "", vec![4; 10]);
        assert_eq!(
            queued_items(&slot, 1),
            vec![
                relay_data(4, 1),
                relay_data(5, 2),
                RelayReadItem::Close(proto::RelayClose {
                    code: 1006,
                    reason: "the renderer fell behind the native relay".to_string(),
                    was_clean: false,
                }),
            ]
        );
        assert_eq!(slot.byte_counts(1), (9, 9));

        // Test 2: ShedChannel excludes ALL delivered items in a multi-item batch from sheddable bytes.
        let shed = shedding_slot(16);
        shed.send_raw(1, "a", vec![1; 4]);
        shed.send_raw(1, "a", vec![1; 4]);
        shed.send_raw(1, "b", vec![2; 5]);
        // Deliver both frames of channel "a" (8 bytes delivered, 0 sheddable for "a").
        let raw_a = shed
            .read_batch_encoded(1, 0, 2, 100)
            .await
            .expect("deliver channel a batch");
        let batch_a = proto::RelayReadBatchResponse::decode(raw_a.as_slice()).expect("decode a");
        assert_eq!(batch_a.items.len(), 2);

        // Incoming frame on "c" (4 bytes) overflows 16 (8 + 5 + 4 = 17 > 16).
        // Channel "a" has 8 total bytes, all delivered (0 sheddable); "b" has 5 sheddable -> must shed "b", keeping both frames of "a"!
        shed.send_raw(1, "c", vec![3; 4]);
        assert_eq!(
            queued_items(&shed, 1),
            vec![
                relay_data(4, 1),
                relay_data(4, 1),
                relay_overflow("b"),
                relay_data(4, 3),
            ]
        );
        assert_eq!(shed.byte_counts(1), (12, 12));
    }
}
