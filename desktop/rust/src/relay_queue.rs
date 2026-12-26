//! Per-owner acknowledged delivery queues for the channel and user-events relays.

use std::{
    collections::{HashMap, HashSet, VecDeque},
    sync::{Arc, Mutex},
};

use prost::Message;

use crate::{check_response, proto, recover, shell_log, MAX_FRAME_SIZE_BYTES};

const RELAY_QUEUE_MAX_BYTES: usize = MAX_FRAME_SIZE_BYTES as usize * 2;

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

    fn encode_response(&self, cursor: u64) -> Vec<u8> {
        match self {
            Self::Data(data) => {
                // Encode `RelayReadResponse { cursor: 1, item: Data(2) }`
                // directly from the shared slice so each frame allocates and
                // copies once instead of cloning into a `RelayReadResponse`
                // and copying again during `encode_to_vec`.
                let len = data.len();
                let mut buf = Vec::with_capacity(
                    prost::encoding::uint64::encoded_len(1, &cursor)
                        + prost::encoding::key_len(2)
                        + prost::encoding::encoded_len_varint(len as u64)
                        + len,
                );
                if cursor != 0 {
                    prost::encoding::uint64::encode(1, &cursor, &mut buf);
                }
                prost::encoding::encode_key(
                    2,
                    prost::encoding::WireType::LengthDelimited,
                    &mut buf,
                );
                prost::encoding::encode_varint(len as u64, &mut buf);
                buf.extend_from_slice(data);
                buf
            }
            Self::Close(close) => proto::RelayReadResponse {
                cursor,
                item: Some(proto::relay_read_response::Item::Close(close.clone())),
            }
            .encode_to_vec(),
            Self::ChannelOverflow(channel_id) => proto::RelayReadResponse {
                cursor,
                item: Some(proto::relay_read_response::Item::ChannelOverflow(
                    channel_id.clone(),
                )),
            }
            .encode_to_vec(),
        }
    }

    #[cfg(test)]
    fn to_proto(&self) -> proto::relay_read_response::Item {
        match self {
            Self::Data(data) => proto::relay_read_response::Item::Data(data.as_ref().clone()),
            Self::Close(close) => proto::relay_read_response::Item::Close(close.clone()),
            Self::ChannelOverflow(channel_id) => {
                proto::relay_read_response::Item::ChannelOverflow(channel_id.clone())
            }
        }
    }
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
    /// falls behind. Keeps the front item if a read already returned it, so
    /// the renderer can repeat that read until it acknowledges the item.
    fn close_behind(&mut self) {
        let keep_front = self
            .items
            .front()
            .is_some_and(|item| item.cursor <= self.delivered_through);
        self.items.truncate(usize::from(keep_front));
        self.channel_bytes.clear();
        self.unchanneled_bytes = 0;
        self.queued_bytes = 0;
        if let Some(item) = self.items.front() {
            let bytes = item.bytes();
            if bytes > 0 {
                self.queued_bytes = bytes;
                match &item.channel_id {
                    Some(id) => {
                        self.channel_bytes.insert(id.clone(), bytes);
                    }
                    None => {
                        self.unchanneled_bytes = bytes;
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

    /// The delivered front item's channel id and byte count, if the front item
    /// has already been returned by a read and cannot be shed.
    fn delivered_front_bytes(&self) -> (Option<&str>, usize) {
        match self.items.front() {
            Some(front) if front.cursor <= self.delivered_through => {
                (front.channel_id.as_deref(), front.bytes())
            }
            _ => (None, 0),
        }
    }

    /// Bytes currently queued for `channel_id` that can actually be freed by
    /// shedding (excluding an already-delivered front item).
    fn sheddable_channel_bytes(&self, channel_id: &str) -> usize {
        let total = self.channel_bytes.get(channel_id).copied().unwrap_or(0);
        let (front_channel, front_bytes) = self.delivered_front_bytes();
        if front_channel == Some(channel_id) {
            total - front_bytes
        } else {
            total
        }
    }

    /// Bytes currently queued with no channel that are not already delivered.
    fn sheddable_unchanneled_bytes(&self) -> usize {
        let (front_channel, front_bytes) = self.delivered_front_bytes();
        if front_channel.is_none() {
            self.unchanneled_bytes - front_bytes
        } else {
            self.unchanneled_bytes
        }
    }

    /// Queues a frame of channel_id, or answers the overflow that it causes
    /// as overflow says. Returns true if the queue was mutated (so waiters
    /// must be woken), and false if the frame was silently dropped for an
    /// already-shed channel.
    ///
    /// The shedding rule: rank channels by sheddable bytes (excluding an
    /// already-delivered front item), counting the incoming frame toward its
    /// own channel, and select victims until the frame fits, then compact
    /// `items` in a single pass. Once the frame's own channel is shed, the
    /// frame is dropped with it. A frame with no channel id, or a queue whose
    /// sheddable frames with no channel hold the most, has no channel to blame
    /// and closes the owner with 1006.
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
    /// the channel that holds the most sheddable bytes (skipping any delivered
    /// front item), counting the incoming frame toward its own channel.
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

    async fn read_item(
        &self,
        relay_id: u64,
        after_cursor: u64,
    ) -> Result<(u64, RelayReadItem), String> {
        loop {
            let notified = self.changed.notified();
            {
                let mut receivers = recover(&self.receivers);
                let owner = receivers
                    .owners
                    .get_mut(&relay_id)
                    .ok_or_else(|| "relay receiver is closed or superseded".to_string())?;
                owner.acknowledge(after_cursor);
                if let Some(front) = owner.items.front() {
                    let cursor = front.cursor;
                    let item = front.item.clone();
                    owner.delivered_through = owner.delivered_through.max(cursor);
                    return Ok((cursor, item));
                }
            }
            notified.await;
        }
    }

    pub(crate) async fn read_encoded(
        &self,
        relay_id: u64,
        after_cursor: u64,
    ) -> Result<Vec<u8>, String> {
        let (cursor, item) = self.read_item(relay_id, after_cursor).await?;
        Ok(item.encode_response(cursor))
    }

    #[cfg(test)]
    async fn read(
        &self,
        relay_id: u64,
        after_cursor: u64,
    ) -> Result<proto::RelayReadResponse, String> {
        let (cursor, item) = self.read_item(relay_id, after_cursor).await?;
        Ok(proto::RelayReadResponse {
            cursor,
            item: Some(item.to_proto()),
        })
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
}

/// Both relays' delivery slots: the channel relay and the user-events relay.
pub(crate) struct RelaySlots {
    pub(crate) channel: RelayChannelSlot,
    pub(crate) user_events: RelayChannelSlot,
}

impl Default for RelaySlots {
    fn default() -> Self {
        Self {
            channel: RelayChannelSlot::new(RelayOverflow::ShedChannel),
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
        for (slot, channel_id) in [(&slots.channel, "ch"), (&slots.user_events, "")] {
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
        for (slot, channel_id) in [(&slots.channel, "ch"), (&slots.user_events, "")] {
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

    // The channel relay carries every channel of the webview, so it sheds one
    // channel; the user-events relay carries one stream with no channel, so it
    // closes its owner. Both take the same byte limit.
    #[test]
    fn relay_slots_give_each_relay_its_overflow_rule() {
        let slots = RelaySlots::default();
        assert_eq!(slots.channel.overflow, RelayOverflow::ShedChannel);
        assert_eq!(slots.user_events.overflow, RelayOverflow::CloseOwner);
        assert_eq!(slots.channel.max_bytes, RELAY_QUEUE_MAX_BYTES);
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
        assert_eq!(
            relay_overflow("ch-1").to_proto(),
            proto::relay_read_response::Item::ChannelOverflow("ch-1".to_string())
        );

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
}
