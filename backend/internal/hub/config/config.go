package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/koanf/v2"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/hub/listenset"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/memlimit"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/drain"
)

const (
	defaultListen   = ":4327"
	defaultLogLevel = "info"
	// hubMode names the Hub's configuration file and data directory in the
	// roots of the account (see accountpaths).
	hubMode = "hub"
)

// Queue memory sizing constants.
const (
	// The Hub's outbound queues are budgeted in FIVE pools rather than one shared
	// total: browser channel relays, worker Connect streams, user-event
	// subscribers, browser media relays, and worker media streams.
	//
	// Sharing would let one class's backlog reclaim memory from another, and the
	// failures are not interchangeable. Dropping a channel relay costs a
	// reconnect plus a Noise re-handshake per channel; dropping a worker takes
	// every user's channels on that machine with it and has no replay in the
	// frontend->worker direction; dropping a user-event subscriber costs a
	// reconnect and a delta resume, and before its bootstrap frame is even on
	// the wire it costs a snapshot instead of a delta, with no disconnect at
	// all. Dropping a media connection ends only its video streams, which must
	// never cost a terminal or an agent. A budget is the wrong place to make
	// those compete, so the blast radius is limited by construction instead.
	//
	// The *QueueMemoryShare constants are the shares of the process's memory
	// basis each pool auto-sizes to, in QueueMemoryShareDenominator-ths.
	// Together they come to 8/32 of the basis, which is 25%. On a small Hub, the
	// minimums of the pools (see queueClass.minimum) come to more than that.
	//
	// Relay gets the most because it carries the bulk direction -- terminal
	// output and agent events, one frame per PTY read -- where a Worker stream
	// carries keystrokes, RPCs and control frames.
	//
	// RelayMedia is a thirty-second that Relay gave up, because the video left
	// the connections of Relay. The worker-media pool has no share, so it gets
	// its minimum. Its streams carry no video, only the requests and the short
	// answers of the viewers, and a viewer answers only a picture that it got.
	// No setting changes the media pools.
	//
	// User events gets an equal share to Worker despite carrying the least
	// traffic, because throughput is not what binds it. Its steady-state frames
	// are small AND shared -- one buffer charged once however many subscribers
	// hold it -- but its worst case is the frame that OPENS a connection: an
	// account's whole visible state, unique per subscriber, up to
	// channelwire.UserEventsReadLimit and charged UserEventsResidentFactor times that
	// because the proto tree stays alive beside the marshaled buffer. At a
	// thirty-second of an 8 GiB basis that was eight such frames in flight, and
	// the moment they all arrive at once is a Hub restart -- the reconnect storm
	// this whole mechanism exists for. The shed is still the cheapest in the
	// Hub, but it is paid by retry backoff, and there is no eviction in that
	// pool to clear the condition any sooner.
	//
	// A numerator over a shared denominator rather than a float divisor: the
	// arithmetic on a byte count stays exact, and the startup log can name the
	// share as "2/32" beside "3/32". The denominator is 32 rather than 16
	// because user events and RelayMedia took their shares from Relay and left
	// Worker at the 1/16 it has always had; a coarser denominator would have
	// forced the shares to move together.
	QueueMemoryShareDenominator = 32
	RelayQueueMemoryShare       = 3
	WorkerQueueMemoryShare      = 2
	UserEventsQueueMemoryShare  = 2
	RelayMediaQueueMemoryShare  = 1

	// UserEventsResidentFactor scales a /ws/userevents frame's marshaled byte
	// length into the resident memory charged against the user-events sendq pool.
	UserEventsResidentFactor = 2

	// MinQueueMembersAtFloor is how many connections a budget must be able to
	// hold at their full guaranteed working set for the admission rule to mean
	// anything.
	//
	// Below it the pool is structurally degenerate rather than merely small:
	// floor() clamps up to sendq.DefaultMinFloor, so a budget at or under one
	// floor pins the threshold at that floor for EVERY occupancy, the dynamic
	// Capacity-minus-used branch never engages, and total resident becomes
	// members x floor with nothing bounding it -- the per-connection-times-
	// unbounded-connections shape these pools exist to remove. A 1 MiB relay
	// budget did exactly that and passed validation.
	MinQueueMembersAtFloor = 4
	// MaxQueueMemoryBudget caps each auto-sized pool on very large hosts, where
	// a bigger ceiling is more queue than any client population can fill and
	// only delays a reclaim that should already have happened. Operators who
	// genuinely want more set the key.
	MaxQueueMemoryBudget = 8 << 30 // 8 GiB
)

// Config holds the hub's bootstrap configuration: what the process needs
// before the database exists, plus per-process facts. Everything that
// describes the hub instance's behavior at runtime lives in the
// hub_settings table instead (internal/hub/settings) and changes through
// `leapmux control admin settings` without a restart (or on restart, for the
// keys marked restart-class).
type Config struct {
	// Listen is every address the hub accepts connections on. An entry is a
	// TCP address (`:4327`, `127.0.0.1:4327`) or a local IPC URL
	// (`unix:<path>`, `npipe:<name>`). The flag is repeatable and the
	// environment variable is comma-delimited. The list is the bind set, with
	// the platform's local IPC URL added when it names none; see ListenEntries.
	Listen  []string `koanf:"listen"`
	DataDir string   `koanf:"data_dir"`
	// defaultTCP is the address ListenEntries binds when Listen is empty. It
	// comes from the launcher (the hub and solo name different addresses), so
	// it is not a setting and no file, environment variable or flag writes it.
	defaultTCP string
	// resolvedPrimaryTCP is the assigned address of the primary TCP listener.
	// NewServer sets it on its private config copy after the listener binds.
	resolvedPrimaryTCP string
	DevFrontend        string        `koanf:"dev_frontend"`
	LogLevel           string        `koanf:"log_level"`
	EncryptionKeyPath  string        `koanf:"encryption_key_path"`
	Storage            StorageConfig `koanf:"storage"`
	SoloMode           bool
	// RuntimeLeaseWait is how long AcquireLease retries while another Hub
	// holds the singleton runtime lease. Zero means one attempt. It carries no
	// koanf tag on purpose: no flag or file sets it -- solo.Start fills it
	// from its own predecessor wait, and `leapmux hub` leaves it at zero,
	// because on a shared database a second Hub is a real misconfiguration.
	RuntimeLeaseWait time.Duration
	// ShutdownDeadline ends every wait of the Hub's shutdown; see
	// lifecycle.ShutdownDrainTimeout. Like RuntimeLeaseWait it carries no koanf
	// tag, because no flag or file sets it: solo.Start fills it with the one
	// deadline it shares between its Hub and its Worker. When it is nil,
	// NewServer creates a deadline of its own.
	ShutdownDeadline *drain.Deadline
	DevMode          bool           // Non-solo development mode. The first administrator completes setup.
	Extras           map[string]any // Typed extra flag values not in the hub Config struct
}

// ExtraString returns the string extra stored under key, or def when absent.
func (c *Config) ExtraString(key, def string) string {
	if c == nil {
		return def
	}
	if v, ok := c.Extras[key].(string); ok {
		return v
	}
	return def
}

// ExtraInt returns the int extra stored under key, or def when absent.
func (c *Config) ExtraInt(key string, def int) int {
	if c == nil {
		return def
	}
	if v, ok := c.Extras[key].(int); ok {
		return v
	}
	return def
}

// ExtraBool returns the bool extra stored under key, or def when absent.
func (c *Config) ExtraBool(key string, def bool) bool {
	if c == nil {
		return def
	}
	if v, ok := c.Extras[key].(bool); ok {
		return v
	}
	return def
}

// ExtraDuration returns the time.Duration extra stored under key, or def when absent.
func (c *Config) ExtraDuration(key string, def time.Duration) time.Duration {
	if c == nil {
		return def
	}
	if v, ok := c.Extras[key].(time.Duration); ok {
		return v
	}
	return def
}

// StorageType identifies a storage backend.
type StorageType string

// Storage type constants for StorageConfig.Type.
const (
	StorageTypeSQLite      StorageType = "sqlite"
	StorageTypePostgres    StorageType = "postgres"
	StorageTypeMySQL       StorageType = "mysql"
	StorageTypeCockroachDB StorageType = "cockroachdb"
	StorageTypeYugabyteDB  StorageType = "yugabytedb"
	StorageTypeTiDB        StorageType = "tidb"
)

// validStorageTypes is the display string for valid storage.type values.
const validStorageTypes = "sqlite, postgres, mysql, cockroachdb, yugabytedb, tidb"

// StorageConfig holds the storage backend configuration.
type StorageConfig struct {
	Type        StorageType    `koanf:"type"` // See StorageType* constants for valid values.
	SQLite      SQLiteConfig   `koanf:"sqlite"`
	Postgres    PostgresConfig `koanf:"postgres"`
	MySQL       MySQLConfig    `koanf:"mysql"`
	CockroachDB PostgresConfig `koanf:"cockroachdb"` // CockroachDB reuses the PostgreSQL provider.
	YugabyteDB  PostgresConfig `koanf:"yugabytedb"`  // YugabyteDB reuses the PostgreSQL provider.
	TiDB        MySQLConfig    `koanf:"tidb"`        // TiDB reuses the MySQL provider.
}

// SQLiteConfig holds SQLite-specific storage configuration.
type SQLiteConfig struct {
	Path      string `koanf:"path"`       // Database file path. Default: "{data_dir}/hub.db".
	MaxConns  int    `koanf:"max_conns"`  // Maximum open connections. Default: 4.
	CacheSize int    `koanf:"cache_size"` // Page cache size (negative = KiB, positive = pages). Default: SQLite default (-2000 = 2 MiB).
	MmapSize  int    `koanf:"mmap_size"`  // Memory-mapped I/O size in bytes. Default: 0 (disabled).
}

// PostgresConfig holds PostgreSQL-specific storage configuration.
// Also used by CockroachDB and YugabyteDB (wire-compatible).
type PostgresConfig struct {
	DSN      string `koanf:"dsn"`       // Connection string (required).
	MaxConns int    `koanf:"max_conns"` // Maximum open connections. Default: 25.
	MinConns int    `koanf:"min_conns"` // Minimum pool connections kept alive. Default: 5.
	// The pool durations keep their own meaning for zero -- leave the driver
	// default alone -- so applyDurationDefaults does not touch them.
	ConnMaxLifetime   time.Duration `koanf:"conn_max_lifetime"`   // Maximum connection lifetime. Default: 1h.
	MaxConnIdleTime   time.Duration `koanf:"max_conn_idle_time"`  // Maximum idle time per connection. Default: 5m.
	HealthCheckPeriod time.Duration `koanf:"health_check_period"` // Pool health check period. Default: 30s.
}

// MySQLConfig holds MySQL-specific storage configuration.
// Also used by TiDB (wire-compatible).
type MySQLConfig struct {
	DSN          string `koanf:"dsn"`            // Connection string (required).
	MaxConns     int    `koanf:"max_conns"`      // Maximum open connections. Default: 25.
	MaxIdleConns int    `koanf:"max_idle_conns"` // Maximum idle connections. Default: 5.
	// Zero leaves the driver default alone -- see PostgresConfig.
	ConnMaxLifetime time.Duration `koanf:"conn_max_lifetime"`  // Maximum connection lifetime. Default: 1h.
	ConnMaxIdleTime time.Duration `koanf:"conn_max_idle_time"` // Maximum idle time per connection. Default: 5m.
}

// applyDurationDefaults is gone with the timeout keys it served: those
// settings now live in hub_settings (settings.KeyTimeouts), where the
// key's declared default answers the "source left it unset" case and the
// storage pool durations keep their own zero-means-driver-default rule.

// The Resolve*QueueMemoryBudget accessors return the bytes each outbound queue
// pool may hold, plus a human-readable account of where the figure came from
// for the startup log.
//
// An explicit key wins outright. Otherwise the budget is derived from `basis`,
// the process's memory limit, because a byte constant is wrong at both ends of
// the hardware range: the same default has to be safe in a 512 MiB container
// and not needlessly stingy on a 256 GiB host. See internal/util/memlimit for
// the precedence between GOMEMLIMIT, cgroup limits and physical memory.
//
// The basis is a PARAMETER, and all of them take the same one. Shares of ONE
// number is the invariant the x/32 denominator exists to express, and as an
// accessor each call re-probed -- making them shares of independently observed
// bases, equal only because nothing moved between the reads. A memo
// made them equal again; a parameter makes re-probing inexpressible, and it
// keeps a configuration value object from reading /proc at all. The caller
// probes once (memlimit.Detect) and names the same figure in the startup log
// beside the budgets that divide it -- which is why QueueMemoryBudget.Source
// says "basis" rather than rendering it.
func ResolveRelayQueueMemoryBudget(configured int64, basis memlimit.Basis) QueueMemoryBudget {
	return relayQueueClass(configured).resolve(basis)
}

func ResolveWorkerQueueMemoryBudget(configured int64, basis memlimit.Basis) QueueMemoryBudget {
	return workerQueueClass(configured).resolve(basis)
}

func ResolveUserEventsQueueMemoryBudget(configured int64, basis memlimit.Basis) QueueMemoryBudget {
	return userEventsQueueClass(configured).resolve(basis)
}

func ResolveRelayMediaQueueMemoryBudget(configured int64, basis memlimit.Basis) QueueMemoryBudget {
	class := ciphertextQueueClass(QueuePoolRelayMedia, RelayMediaQueueMemoryShare, configured)
	class.maxBurst = channelwire.MaxStillPictureBytes
	return class.resolve(basis)
}

// ResolveWorkerMediaQueueMemoryBudget gives the pool its minimum, because the
// class has no share. See the *QueueMemoryShare constants.
func ResolveWorkerMediaQueueMemoryBudget(configured int64, basis memlimit.Basis) QueueMemoryBudget {
	return ciphertextQueueClass(QueuePoolWorkerMedia, 0, configured).resolve(basis)
}

// QueueBudgetFloor returns the smallest workable explicit budget for one
// queue class, keyed by the settings key's field name ("relay_bytes",
// "worker_bytes", "userevents_bytes"). This package owns the queue-class
// geometry, so the settings write path's validator calls here rather than
// restating the numbers: an explicit budget the resolver would degenerate
// on (or that sendq.NewPool would refuse outright) is rejected before it
// is stored, by the same expression that clamps the auto-sized arm.
func QueueBudgetFloor(field string) (int64, error) {
	switch field {
	case "relay_bytes":
		return relayQueueClass(0).minimum(), nil
	case "worker_bytes":
		return workerQueueClass(0).minimum(), nil
	case "userevents_bytes":
		return userEventsQueueClass(0).minimum(), nil
	}
	return 0, fmt.Errorf("unknown queue budget field %q", field)
}

// QueueMemoryBudget is one outbound queue pool's resolved sizing, plus a
// human-readable account of where the figure came from for the startup log.
//
// Capacity and MaxFrame travel together because the pool needs both and they
// answer different questions: Capacity is what every member shares, MaxFrame is
// what ONE of them must always be able to place. Returning only the total left
// the second number stranded in this package while the pool was built with
// sendq's generic defaults -- see PoolConfig.
type QueueMemoryBudget struct {
	// Name is the pool's identity, and the key this budget is logged under at
	// startup -- see queueClass.name.
	Name string
	// Capacity is the total resident bytes this pool's members may hold.
	Capacity int64
	// MaxFrame is the largest single frame this class can produce, measured the
	// way the pool CHARGES it rather than as a payload size.
	MaxFrame int64
	// Reclaim is what this class's pool does under pressure -- see the class.
	Reclaim sendq.ReclaimPolicy
	// Source explains the Capacity for the startup log: the figure, whether it
	// was configured or auto-sized, and for an auto-sized one which share of the
	// memory basis produced it and whether a clamp moved it.
	//
	// It NAMES the basis rather than rendering it, because the basis belongs to
	// the process and not to any one budget -- the line that carries these
	// carries the basis once beside them (hub.logQueueMemoryBudgets). Rendering
	// it here printed the same figure three times per startup, and, on a host
	// whose cgroup probe failed, the same diagnosis three times inside one log
	// line.
	Source string
}

// PoolConfig renders the budget as the pool's own configuration, so the class's
// frame size reaches sendq instead of stopping at this package.
//
// MaxFloor is raised to one largest frame because that is exactly what
// sendq.DefaultMaxFloor promises and cannot deliver for a class it was not
// sized against: the guaranteed working set is what a member may fill when
// `capacity - used` has gone to nothing, so a floor below one frame means an
// otherwise-idle member cannot place a single legitimate message once the pool
// is merely full. With the default 4 MiB floor that refused a 16 MiB
// /ws/userevents bootstrap outright.
//
// MinFloor is deliberately NOT raised to the class's frame. Under crowding the
// floor is what every member is guaranteed simultaneously, so pinning it at one
// largest frame would multiply the class's biggest message by an unbounded
// connection count -- the per-connection-times-connections shape this whole
// mechanism exists to remove. A crowded pool refusing a large frame is correct
// load shedding; an idle one refusing it is not.
//
// It IS stated rather than left to sendq's zero-value default, because
// queueClass.minimum sizes every budget to MinQueueMembersAtFloor of this same
// number. Those two are the reason NewPool's MinFloor > Capacity panic cannot be
// reached from a config file, and a floor that is named in one of them and
// implied in the other is a coupling nothing would catch on the way out.
func (b QueueMemoryBudget) PoolConfig() sendq.PoolConfig {
	return sendq.PoolConfig{
		Capacity: b.Capacity,
		MinFloor: sendq.DefaultMinFloor,
		MaxFloor: max(sendq.DefaultMaxFloor, b.MaxFrame),
		Reclaim:  b.Reclaim,
	}
}

// The names of the outbound queue pools.
const (
	QueuePoolRelay       = "relay"
	QueuePoolWorker      = "worker"
	QueuePoolUserEvents  = "userevents"
	QueuePoolRelayMedia  = "relay-media"
	QueuePoolWorkerMedia = "worker-media"
)

// queueClass is one pool's identity: the key an operator sets, the share it
// auto-sizes to, and the largest frame it must be able to carry.
//
// One value per class rather than three parallel lists (shares, frame bounds,
// validation table). The pool name, the config key, the share and the frame
// bound cannot disagree when they are fields of the same struct, and adding a
// pool is one constructor instead of edits in four places that a reader
// has to diff against each other.
type queueClass struct {
	// name is the pool's identity, which the startup log states. A field
	// rather than a literal at the composition root, so the class owns it.
	name       string
	share      int
	configured int64
	// reclaim is what this class's pool does under pressure. A field on the
	// class for the same reason name and share are: the answer belongs to the
	// class of connection, not to whichever member happens to ask.
	reclaim sendq.ReclaimPolicy
	// maxFrame is CHARGED bytes, not payload bytes: what the pool tests is
	// Config.Size plus Config.FrameOverhead, so a bound that covered only the
	// payload would still leave the frame unadmittable at any occupancy.
	maxFrame int64
	// maxBurst is the size of the largest message that a connection of this class
	// gets as many frames at once. It is 0 for a class whose data arrives frame by
	// frame.
	maxBurst int64
}

// queueFrameEnvelopeHeadroom covers what a payload gains on its way to being a
// charged frame: the protobuf field tags and length varints of the envelopes it
// travels in. Generous on purpose -- it is compared against budgets measured in
// tens of megabytes, and under-stating it reinstates the very off-by-overhead
// this constant exists to close.
const queueFrameEnvelopeHeadroom = 4 << 10 // 4 KiB

// ciphertextQueueClass is the class of a pool whose largest frame is a
// ChannelMessage with ciphertext that the Hub relays. Every pool except the
// user-events pool is one.
//
// The socket that such a frame came from limits it to WSReadLimit. The envelopes and
// the queue's own charge add to that. So does the private control allowance: charge
// tests `size > capacity - reserve`, so the reserve is headroom the data path never
// sees.
func ciphertextQueueClass(name string, share int, configured int64) queueClass {
	return queueClass{
		name:       name,
		share:      share,
		configured: configured,
		maxFrame: channelwire.WSReadLimit + queueFrameEnvelopeHeadroom +
			sendq.DefaultFrameOverhead + sendq.DefaultControlReserve,
	}
}

func relayQueueClass(configured int64) queueClass {
	return ciphertextQueueClass(QueuePoolRelay, RelayQueueMemoryShare, configured)
}

// workerQueueClass does NOT derive its largest frame from max_message_size. The Hub
// never holds a whole application payload for a worker: it is a relay, and the only
// large ConnectResponse it sends is a ChannelMessage carrying ciphertext read off
// /ws/channel, whose socket is capped at WSReadLimit (ws_channel_relay.go). The
// operator's max_message_size limits the REASSEMBLED message that the two endpoints
// rebuild from those chunks, which no Hub queue ever materializes -- every other
// variant (WorkerIdentity, ChannelOpen, Heartbeat, ReconcileNudge, and an empty
// WorkerTabInventoryResponse) is a small control frame.
//
// Deriving it from max_message_size would make a 64 MiB setting demand a 64.25 MiB
// worker budget and refuse a perfectly workable smaller one at startup, for a frame
// that cannot exist.
func workerQueueClass(configured int64) queueClass {
	return ciphertextQueueClass(QueuePoolWorker, WorkerQueueMemoryShare, configured)
}

func userEventsQueueClass(configured int64) queueClass {
	return queueClass{
		name: QueuePoolUserEvents,
		// This class refuses the asker rather than nominating a peer. A
		// subscriber's own shed is the cheapest outcome in the Hub -- it
		// reconnects and delta-resumes, and before its opening frame is on the
		// wire it is not even a disconnect -- where evicting a peer costs a
		// connection that was keeping up. Stated here so it holds for any member
		// type this pool ever gains, not just for the one that remembers.
		reclaim:    sendq.ReclaimRefuseAsker,
		share:      UserEventsQueueMemoryShare,
		configured: configured,
		// A bootstrap frame -- a whole filtered account snapshot -- is capped
		// only by what the socket will carry, and a user-event frame costs
		// UserEventsResidentFactor times its wire size to leave headroom for
		// marshaled buffers and frame overhead.
		maxFrame: (channelwire.UserEventsReadLimit + queueFrameEnvelopeHeadroom) * UserEventsResidentFactor,
	}
}

// minimum is the smallest budget this class can work at, and it is the SAME
// number whether the budget was auto-sized or set by hand.
//
// One expression, deliberately. Auto-sizing and validation used to clamp to
// different numbers -- a flat 64 MiB against one guaranteed floor -- while a
// comment claimed they agreed, so a budget auto-sizing would never produce was
// nonetheless accepted from the config file.
//
// Two things it must clear, and the larger wins:
//
//   - One largest frame of its class. Under that, the failure is not
//     backpressure that clears when load drops; it is that class of connection
//     never working on this deployment, because a frame bigger than the whole
//     budget is unfittable at ANY occupancy.
//   - MinQueueMembersAtFloor guaranteed working sets, so the dynamic branch of
//     the admission rule actually engages. See MinQueueMembersAtFloor. For a
//     class with bursts, a working set holds at least one burst. One connection
//     gets at most about half of its pool, so it can then hold two bursts. In a
//     smaller pool, a slow viewer would lose its stream at each large still.
//
// Note what is NOT here: a flat byte floor for every class. A fixed constant is
// the thing this whole mechanism replaced, and as an auto-size minimum it undid
// the shares on exactly the deployment memlimit exists to protect -- on a 512 MiB
// container a 64 MiB floor would raise all five pools and take 320 MiB, 62.5% of
// the limit, where the shares and these minimums take 148 MiB. The shares are the
// design; the minimum's job is only to keep a pool functional, not to
// second-guess them.
//
// The floor term reads sendq.DefaultMinFloor, and QueueMemoryBudget.PoolConfig
// hands NewPool that same constant. Keeping the two equal is what makes
// NewPool's MinFloor > Capacity panic unreachable from configuration: this is
// the check that refuses a budget too small to honour the floor before a pool is
// ever built with one — on the auto arm here, and on the explicit arm from the
// settings write path, whose validator asks QueueBudgetFloor for this same
// number.
func (q queueClass) minimum() int64 {
	return max(q.maxFrame, MinQueueMembersAtFloor*max(sendq.DefaultMinFloor, q.maxBurst))
}

// resolve turns the class into the budget the Hub runs with: the configured
// value when there is one, otherwise this class's share of the detected basis,
// clamped into range.
//
// The two arms decide only capacity and how it is described. The struct is
// built ONCE, after them, because name/reclaim/maxFrame are carried over
// identically either way -- and listing carried-over fields by hand per arm is
// exactly how int64Default came to be silently dropped in prefixFlags. A sixth
// field cannot now be added to one arm only.
//
// Both arms open with `source=`, so "why is this budget this number?" is
// answered by one token whichever way it was set. The auto arm says which
// share of the basis it took and refers to the basis by name -- see
// QueueMemoryBudget.Source for why it does not render it.
func (q queueClass) resolve(basis memlimit.Basis) QueueMemoryBudget {
	var (
		capacity int64
		source   string
	)
	if q.configured > 0 {
		capacity = q.configured
		source = fmt.Sprintf("%s (source=config)", memlimit.HumanBytes(capacity))
	} else {
		capacity = basis.Bytes / QueueMemoryShareDenominator * int64(q.share)
		clamped := ""
		if minimum := q.minimum(); capacity < minimum {
			capacity, clamped = minimum, ", clamped up to the minimum"
		} else if capacity > MaxQueueMemoryBudget {
			capacity, clamped = MaxQueueMemoryBudget, ", clamped down to the maximum"
		}
		source = fmt.Sprintf("%s (source=auto, %d/%d of basis%s)",
			memlimit.HumanBytes(capacity), q.share, QueueMemoryShareDenominator, clamped)
	}
	return QueueMemoryBudget{
		Name:     q.name,
		Reclaim:  q.reclaim,
		Capacity: capacity,
		MaxFrame: q.maxFrame,
		Source:   source,
	}
}

// flagDef is one CLI flag's definition: how it is spelled, where it lands in
// the config tree, and what it defaults to.
//
// The default is ONE field rather than a pointer per type. It used to be a union
// of four -- `strDefault, intDefault, int64Default, boolDefault` -- whose "exactly
// one of these is set" rule lived only in a comment, and every row had to spell
// the three it did not use as positional `nil`s. Adding the fourth arm for the
// int64 budgets rewrote 34 untouched rows to widen that padding, which is the
// cost this shape removes: a fifth kind is now one constructor, not an edit to
// every existing flag.
//
// At package scope because the dispatch below is a method, and Go has no methods
// on a function-local type.
type flagDef struct {
	name     string
	koanfKey string
	category string
	usage    string
	// value is the flag's default, and its type is the flag's type. Set through
	// one of the constructors below so it can only ever be a kind register
	// knows.
	value any
}

// The flag constructors. Typed rather than a bare `any` field so the default's
// type is checked at the call site: `intFlag(..., "8")` does not compile, where
// a struct literal taking any would have registered a string flag under an int
// key and only failed at unmarshal.
//
// int64 is its own kind rather than reusing int because the queue-memory budgets
// reach 8 GiB, which an int cannot hold on a 32-bit build -- registering those as
// flag.Int would put the wrap back at the CLI layer that Config's int64 fields
// just removed.
func strFlag(name, koanfKey, category, usage string, def string) flagDef {
	return flagDef{name: name, koanfKey: koanfKey, category: category, usage: usage, value: def}
}

// strSliceFlag registers a REPEATABLE string flag: each occurrence appends one
// value. The default is the whole list, so a caller that sets nothing gets
// every default entry and a caller that sets one gets only that one -- the
// list a user gives replaces the default list, it does not extend it.
func strSliceFlag(name, koanfKey, category, usage string, def []string) flagDef {
	return flagDef{name: name, koanfKey: koanfKey, category: category, usage: usage, value: def}
}

func intFlag(name, koanfKey, category, usage string, def int) flagDef {
	return flagDef{name: name, koanfKey: koanfKey, category: category, usage: usage, value: def}
}

func int64Flag(name, koanfKey, category, usage string, def int64) flagDef {
	return flagDef{name: name, koanfKey: koanfKey, category: category, usage: usage, value: def}
}

func boolFlag(name, koanfKey, category, usage string, def bool) flagDef {
	return flagDef{name: name, koanfKey: koanfKey, category: category, usage: usage, value: def}
}

// durationFlag registers a duration, not an int of seconds. The flag then takes
// the same spellings that the config file and the environment variable take,
// and the seconds count that the key carried before keeps working as the
// bare-number form. usage gains an example, so --help shows it at each flag.
func durationFlag(name, koanfKey, category, usage string, def time.Duration) flagDef {
	return flagDef{
		name:     name,
		koanfKey: koanfKey,
		category: category,
		usage:    usage + ", " + internalconfig.FlagExample,
		value:    def,
	}
}

// register defines this flag on fs. The default arm panics rather than skipping:
// a kind nothing handles used to mean the flag silently vanished from -help and
// from the defaults map, with no compile or test signal, which is exactly how
// int64Default came to be dropped in prefixFlags.
func (fd flagDef) register(fs *pflag.FlagSet) {
	switch v := fd.value.(type) {
	case string:
		fs.String(fd.name, v, fd.usage)
	case int:
		fs.Int(fd.name, v, fd.usage)
	case int64:
		fs.Int64(fd.name, v, fd.usage)
	case bool:
		fs.Bool(fd.name, v, fd.usage)
	case time.Duration:
		// The FlagProvider reads a set flag back through Value.String(), so the
		// destination only has to outlive this call, not be reachable from here.
		fs.Var(internalconfig.NewDurationFlag(new(time.Duration), v), fd.name, fd.usage)
	case []string:
		// Same: the destination only has to outlive this call. FlagProvider
		// reads the values back through Get() because a []string field cannot
		// unmarshal from the joined string.
		fs.Var(internalconfig.NewStringSliceFlag(new([]string), v), fd.name, fd.usage)
	default:
		panic(fmt.Sprintf("config: flag %q has an unsupported default type %T", fd.name, fd.value))
	}
	cli.SetFlagGroup(fs, fd.name, fd.category)
}

// ExtraFlagDef defines a CLI flag that is not part of the hub's own config
// but should be parsed alongside it (e.g. worker-specific flags in solo
// mode). Build one with StringExtraFlag, BoolExtraFlag, IntExtraFlag, or
// DurationExtraFlag, so the type of the default is the type of the flag, as
// it is for the same flag of `leapmux worker`.
//
// Every extra lands in Config.Extras, a map[string]any decoded via
// decodeExtraValue into the default's Go type (string, bool, int, or
// time.Duration), and read back with ExtraString, ExtraBool, ExtraInt, or
// ExtraDuration.
type ExtraFlagDef struct {
	def flagDef
}

// extraFlagCategory is the help section of an extra whose category is empty:
// the solo/dev launcher's own extras belong there.
const extraFlagCategory = "Server options"

func newExtraFlag(fd flagDef) ExtraFlagDef {
	if fd.category == "" {
		fd.category = extraFlagCategory
	}
	return ExtraFlagDef{def: fd}
}

// StringExtraFlag defines an extra string flag. An empty category puts it in
// the "Server options" section of the help.
func StringExtraFlag(name, koanfKey, category, usage, def string) ExtraFlagDef {
	return newExtraFlag(strFlag(name, koanfKey, category, usage, def))
}

// BoolExtraFlag defines an extra bool flag. An empty category puts it in the
// "Server options" section of the help.
func BoolExtraFlag(name, koanfKey, category, usage string, def bool) ExtraFlagDef {
	return newExtraFlag(boolFlag(name, koanfKey, category, usage, def))
}

// IntExtraFlag defines an extra int flag. An empty category puts it in the
// "Server options" section of the help.
func IntExtraFlag(name, koanfKey, category, usage string, def int) ExtraFlagDef {
	return newExtraFlag(intFlag(name, koanfKey, category, usage, def))
}

// DurationExtraFlag defines an extra duration flag parsed with
// internalconfig.ParseDuration. An empty category puts it in the "Server
// options" section of the help.
func DurationExtraFlag(name, koanfKey, category, usage string, def time.Duration) ExtraFlagDef {
	return newExtraFlag(durationFlag(name, koanfKey, category, usage, def))
}

// EnvironmentPrefix selects Hub settings from the process environment.
const EnvironmentPrefix = "LEAPMUX_HUB_"

// LoadOptions parameterizes differences between hub and solo/dev mode config loading.
type LoadOptions struct {
	DefaultListen     string         // default TCP listen address (hub: ":4327", solo: "127.0.0.1:4327")
	DefaultConfigFile string         // default config file path (default: the Hub's, in the configuration root of the account)
	DefaultDataDir    string         // default data_dir (default: the Hub's, in the data root of the account)
	CLIFlags          []string       // if non-nil, only register these flags (solo exposes a subset)
	ExtraFlags        []ExtraFlagDef // additional flags not in the hub's allFlags list
	SoloMode          bool           // set on resulting Config
	Environment       internalconfig.EnvironmentLayers
}

// Load parses hub configuration from defaults, config file, env vars, and CLI flags.
func Load(args []string) (*Config, error) {
	return LoadWithOptions(args, LoadOptions{})
}

// LoadWithOptions parses args as the flags of the hub and loads the
// configuration, for a caller that has no command tree to parse them. A
// command registers Flags on its own flag set instead, and calls Flags.Load
// after the parse.
func LoadWithOptions(args []string, opts LoadOptions) (*Config, error) {
	flags := NewFlags(opts)
	fs, err := internalconfig.ParseFlags("leapmux hub", args, func(fs *pflag.FlagSet) error {
		flags.Register(fs)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return flags.Load(fs)
}

// Flags declares the flags of the hub for one command: which flags the
// command takes, the configuration key of each, and the defaults. Register
// adds them to the command's flag set, and Load reads that set after the
// parse, so the help, the parse and the load read one declaration.
type Flags struct {
	opts   LoadOptions
	listen string
	// defaultDataDir is the data directory that an absent or empty data_dir
	// selects.
	defaultDataDir string
	// registered lists the flags that Register adds, in help order.
	registered []flagDef
	fieldMap   map[string]string
	defaults   map[string]any
}

// NewFlags declares the flags of the hub with opts. Zero-value LoadOptions
// fields fall back to hub defaults.
func NewFlags(opts LoadOptions) *Flags {
	listen := opts.DefaultListen
	if listen == "" {
		listen = defaultListen
	}
	// The defaults follow XDG_CONFIG_HOME and XDG_DATA_HOME in the environment
	// that the configuration reads.
	configFile := opts.DefaultConfigFile
	if configFile == "" {
		configFile = accountpaths.ConfigFile(opts.Environment.Getenv, hubMode)
	}
	dataDir := opts.DefaultDataDir
	if dataDir == "" {
		dataDir = accountpaths.DataDir(opts.Environment.Getenv, hubMode)
	}

	// prefixFlags creates flagDefs by prepending a CLI and koanf prefix to
	// a set of base definitions, replacing "{name}" in usage strings.
	prefixFlags := func(cliPrefix, koanfPrefix, displayName, category string, base []flagDef) []flagDef {
		out := make([]flagDef, len(base))
		for i, f := range base {
			// Copy the whole struct and override only what a prefix changes.
			// Listing the carried-over fields by hand is how int64Default came
			// to be silently dropped the moment flagDef grew it: the zero value
			// is a valid nil, so the flag simply vanished from -help with no
			// compile or test signal. Whole-struct assignment makes the next
			// field impossible to forget.
			out[i] = f
			out[i].name = cliPrefix + "-" + f.name
			out[i].koanfKey = koanfPrefix + "." + f.koanfKey
			out[i].category = category
			out[i].usage = strings.Replace(f.usage, "{name}", displayName, 1)
		}
		return out
	}

	// Base flag templates for PostgreSQL-compatible and MySQL-compatible backends.
	postgresBaseFlags := []flagDef{
		strFlag("dsn", "dsn", "", "{name} connection string", ""),
		intFlag("max-conns", "max_conns", "", "{name} maximum open connections", 25),
		intFlag("min-conns", "min_conns", "", "{name} minimum pool connections kept alive", 5),
		durationFlag("conn-max-lifetime", "conn_max_lifetime", "", "{name} connection max lifetime", time.Hour),
		durationFlag("max-conn-idle-time", "max_conn_idle_time", "", "{name} max idle time per connection", 5*time.Minute),
		durationFlag("health-check-period", "health_check_period", "", "{name} pool health check period", 30*time.Second),
	}
	mysqlBaseFlags := []flagDef{
		strFlag("dsn", "dsn", "", "{name} connection string", ""),
		intFlag("max-conns", "max_conns", "", "{name} maximum open connections", 25),
		intFlag("max-idle-conns", "max_idle_conns", "", "{name} maximum idle connections", 5),
		durationFlag("conn-max-lifetime", "conn_max_lifetime", "", "{name} connection max lifetime", time.Hour),
		durationFlag("conn-max-idle-time", "conn_max_idle_time", "", "{name} max idle time per connection", 5*time.Minute),
	}

	allFlags := []flagDef{
		strSliceFlag("listen", "listen", "Server options", "address that the Hub listens on, in place of the default: a TCP address (':4327', '127.0.0.1:4327') or a local socket ('unix:<path>', 'npipe:<name>'). Without a local socket in the list, the Hub also listens on its default one, which the leapmux command uses. LEAPMUX_HUB_LISTEN takes the same addresses, separated by commas", nil),
		strFlag("data-dir", "data_dir", "Server options", "data directory, which LEAPMUX_HUB_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file", dataDir),
		strFlag("encryption-key-path", "encryption_key_path", "Server options", "path to encryption key ring file (default: {data_dir}/encryption.key)", ""),
		strFlag("dev-frontend", "dev_frontend", "Server options", "frontend dev server URL for local development reverse proxy", ""),
		strFlag("log-level", "log_level", "Server options", "log level (debug, info, warn, error)", defaultLogLevel),
		// Storage configuration
		strFlag("storage-type", "storage.type", "Storage common options", "storage backend type ("+validStorageTypes+")", ""),
		// SQLite (default)
		strFlag("storage-sqlite-path", "storage.sqlite.path", "SQLite storage options", "SQLite database file path (default: {data_dir}/hub.db)", ""),
		intFlag("storage-sqlite-max-conns", "storage.sqlite.max_conns", "SQLite storage options", "SQLite maximum open connections", sqlitedb.DefaultMaxConns),
		intFlag("storage-sqlite-cache-size", "storage.sqlite.cache_size", "SQLite storage options", "SQLite page cache size (positive = pages, negative = KiB, e.g. -65536 = 64 MiB)", 0),
		intFlag("storage-sqlite-mmap-size", "storage.sqlite.mmap_size", "SQLite storage options", "SQLite memory-mapped I/O size in bytes (0 = disabled)", 0),
	}
	// PostgreSQL and PostgreSQL-compatible backends.
	allFlags = append(allFlags, prefixFlags("storage-postgres", "storage.postgres", "PostgreSQL", "PostgreSQL storage options", postgresBaseFlags)...)
	allFlags = append(allFlags, prefixFlags("storage-cockroachdb", "storage.cockroachdb", "CockroachDB", "CockroachDB storage options", postgresBaseFlags)...)
	allFlags = append(allFlags, prefixFlags("storage-yugabytedb", "storage.yugabytedb", "YugabyteDB", "YugabyteDB storage options", postgresBaseFlags)...)
	// MySQL and MySQL-compatible backends.
	allFlags = append(allFlags, prefixFlags("storage-mysql", "storage.mysql", "MySQL", "MySQL storage options", mysqlBaseFlags)...)
	allFlags = append(allFlags, prefixFlags("storage-tidb", "storage.tidb", "TiDB", "TiDB storage options", mysqlBaseFlags)...)

	// Build the set of allowed CLI flags.
	var allowedFlags map[string]bool
	if opts.CLIFlags != nil {
		allowedFlags = make(map[string]bool, len(opts.CLIFlags))
		for _, f := range opts.CLIFlags {
			allowedFlags[f] = true
		}
	}

	// Build fieldMap/defaults from the canonical list. The config file flag
	// comes first, so the help lists it first.
	f := &Flags{
		opts: opts, listen: listen, defaultDataDir: dataDir,
		registered: []flagDef{strFlag("config", "", "Common options", "path to config file", configFile)},
		fieldMap:   make(map[string]string, len(allFlags)),
		defaults:   make(map[string]any, len(allFlags)),
	}
	for _, fd := range allFlags {
		// Always add to defaults so env vars and config files reach every key.
		f.defaults[fd.koanfKey] = fd.value

		// Register CLI flag only if allowed.
		if allowedFlags != nil && !allowedFlags[fd.name] {
			continue
		}
		f.fieldMap[fd.name] = fd.koanfKey
		f.registered = append(f.registered, fd)
	}
	// Register extra flags (e.g. worker-specific flags in solo mode). Same
	// statements as the loop above, through the same flagDef, so a change to
	// how a flag is registered reaches extras too -- hand-rolling the fs.String
	// here is what let the two drift.
	//
	// One deliberate difference: no allowedFlags check. CLIFlags names the subset
	// of the HUB's own flags a launcher exposes, and an extra is by definition not
	// in that list, so honouring it here would drop every extra the caller asked
	// for.
	for _, ef := range opts.ExtraFlags {
		fd := ef.def
		f.defaults[fd.koanfKey] = fd.value
		f.fieldMap[fd.name] = fd.koanfKey
		f.registered = append(f.registered, fd)
	}
	return f
}

// Register adds the flags to fs. The help lists them in groups, in the order
// of the first flag of each group.
func (f *Flags) Register(fs *pflag.FlagSet) {
	for _, fd := range f.registered {
		fd.register(fs)
	}
}

// Load reads fs, which a parse filled after Register, and loads the
// configuration: the defaults, then the config file, then the environment,
// then the flags that the command line set.
func (f *Flags) Load(fs *pflag.FlagSet) (*Config, error) {
	k, configPath, err := f.loadSources(fs)
	if err != nil {
		return nil, err
	}
	opts := f.opts

	var cfg Config
	if err := internalconfig.Unmarshal(k, &cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	// Validate every --listen entry early: a malformed value should surface
	// at startup with a clear error rather than failing later inside Serve.
	// An entry is either a local IPC URL or a TCP address. An entry that
	// carries the local scheme with no target ("unix:", "npipe:") fails HERE:
	// falling through to the TCP parser would read "unix:" as a host named
	// "unix" on the port the operating system chooses.
	for i, entry := range cfg.Listen {
		_, _, localErr := locallisten.Parse(entry)
		if localErr == nil {
			continue
		}
		if errors.Is(localErr, locallisten.ErrMissingTarget) {
			return nil, fmt.Errorf("invalid listen[%d]: %w", i, localErr)
		}
		if _, err := listenset.Parse(entry); err != nil {
			return nil, fmt.Errorf("invalid listen[%d]: %w", i, err)
		}
	}

	// Resolve relative data_dir against config file directory.
	cfg.DataDir = internalconfig.ResolveDataDir(cfg.DataDir, configPath, f.defaultDataDir)
	cfg.defaultTCP = f.listen
	cfg.SoloMode = opts.SoloMode

	// Populate typed extra flag values.
	if len(opts.ExtraFlags) > 0 {
		cfg.Extras = make(map[string]any, len(opts.ExtraFlags))
		for _, ef := range opts.ExtraFlags {
			val, err := decodeExtraValue(ef.def.koanfKey, k.Get(ef.def.koanfKey), ef.def.value)
			if err != nil {
				return nil, err
			}
			cfg.Extras[ef.def.koanfKey] = val
		}
	}

	return &cfg, nil
}

// SelectDataDirectory resolves an instance without decoding its runtime settings.
func (f *Flags) SelectDataDirectory(fs *pflag.FlagSet) (string, error) {
	k, configPath, err := f.loadSources(fs)
	if err != nil {
		return "", err
	}
	return internalconfig.SelectDataDirectory(k, configPath, f.defaultDataDir)
}

// SelectStorage resolves the settings that select the database and the key file
// of an instance, without decoding its runtime settings. The result holds only
// DataDir, EncryptionKeyPath, and Storage, so an invalid value of another
// setting, such as listen, does not stop a caller that repairs the instance.
func (f *Flags) SelectStorage(fs *pflag.FlagSet) (*Config, error) {
	k, configPath, err := f.loadSources(fs)
	if err != nil {
		return nil, err
	}
	var selection struct {
		DataDir           string        `koanf:"data_dir"`
		EncryptionKeyPath string        `koanf:"encryption_key_path"`
		Storage           StorageConfig `koanf:"storage"`
	}
	if err := internalconfig.Unmarshal(k, &selection); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	return &Config{
		DataDir:           internalconfig.ResolveDataDir(selection.DataDir, configPath, f.defaultDataDir),
		EncryptionKeyPath: selection.EncryptionKeyPath,
		Storage:           selection.Storage,
	}, nil
}

// SelectExtraString resolves one extra launch option without decoding the
// unrelated Hub configuration.
func (f *Flags) SelectExtraString(fs *pflag.FlagSet, key, fallback string) (string, error) {
	k, _, err := f.loadSources(fs)
	if err != nil {
		return "", err
	}
	decoded, err := decodeExtraValue(key, k.Get(key), fallback)
	if err != nil {
		return "", err
	}
	value, ok := decoded.(string)
	if !ok {
		return "", fmt.Errorf("invalid string value for %s", key)
	}
	return value, nil
}

func (f *Flags) loadSources(fs *pflag.FlagSet) (*koanf.Koanf, string, error) {
	configFlag := fs.Lookup("config")
	if configFlag == nil {
		return nil, "", fmt.Errorf("load config: config flag is not registered; call Register before Load")
	}
	configPath := configFlag.Value.String()

	k := koanf.New(internalconfig.Delim)
	fp := internalconfig.NewFlagProvider(fs, f.fieldMap)

	// `listen` is the one environment variable that holds a delimited list:
	// LEAPMUX_HUB_LISTEN is the comma-delimited form of the repeatable flag.
	envListKeys := map[string]bool{"listen": true}

	if err := internalconfig.Load(k, f.defaults, configPath, EnvironmentPrefix, envListKeys, fp, f.opts.Environment); err != nil {
		return nil, "", fmt.Errorf("load config: %w", err)
	}
	return k, configPath, nil
}

func decodeExtraValue(key string, raw, def any) (any, error) {
	if raw == nil {
		return def, nil
	}
	switch def.(type) {
	case string:
		if s, ok := raw.(string); ok {
			return s, nil
		}
		return fmt.Sprint(raw), nil
	case int:
		switch v := raw.(type) {
		case int:
			return v, nil
		case int64:
			if v < math.MinInt || v > math.MaxInt {
				return nil, fmt.Errorf("invalid int value %d for %s: out of range", v, key)
			}
			return int(v), nil
		case uint64:
			if v > math.MaxInt {
				return nil, fmt.Errorf("invalid int value %d for %s: out of range", v, key)
			}
			return int(v), nil
		case string:
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("invalid int value %q for %s: %w", v, key, err)
			}
			return n, nil
		default:
			return nil, fmt.Errorf("invalid int value %v for %s", raw, key)
		}
	case bool:
		switch v := raw.(type) {
		case bool:
			return v, nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("invalid bool value %q for %s: %w", v, key, err)
			}
			return b, nil
		default:
			return nil, fmt.Errorf("invalid bool value %v for %s", raw, key)
		}
	case time.Duration:
		switch v := raw.(type) {
		case time.Duration:
			return v, nil
		case string:
			d, err := internalconfig.ParseDuration(v)
			if err != nil {
				return nil, fmt.Errorf("invalid duration value %q for %s: %w", v, key, err)
			}
			return d, nil
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			d, err := internalconfig.ParseDuration(fmt.Sprintf("%v", v))
			if err != nil {
				return nil, fmt.Errorf("invalid duration value %v for %s: %w", v, key, err)
			}
			return d, nil
		default:
			return nil, fmt.Errorf("invalid duration value %v for %s", raw, key)
		}
	default:
		return raw, nil
	}
}

// Validate checks the configuration values and ensures required directories exist.
func (c *Config) Validate() error {
	// Ensure data dir exists, durably: the directory that will hold the
	// hub's database must be published before anything writes into it.
	// Offline commands keep the same creation this validation always
	// performed for them.
	if err := atomicfile.MkdirAllDurable(c.DataDir); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	// Validate storage configuration.
	requireField := func(value, field string) error {
		if value == "" {
			return fmt.Errorf("%s is required when storage.type is %s", field, c.Storage.Type)
		}
		return nil
	}
	switch c.Storage.Type {
	case "", StorageTypeSQLite:
		// No additional validation needed.
	case StorageTypePostgres:
		if err := requireField(c.Storage.Postgres.DSN, "storage.postgres.dsn"); err != nil {
			return err
		}
	case StorageTypeMySQL:
		if err := requireField(c.Storage.MySQL.DSN, "storage.mysql.dsn"); err != nil {
			return err
		}
	case StorageTypeCockroachDB:
		if err := requireField(c.Storage.CockroachDB.DSN, "storage.cockroachdb.dsn"); err != nil {
			return err
		}
	case StorageTypeYugabyteDB:
		if err := requireField(c.Storage.YugabyteDB.DSN, "storage.yugabytedb.dsn"); err != nil {
			return err
		}
	case StorageTypeTiDB:
		if err := requireField(c.Storage.TiDB.DSN, "storage.tidb.dsn"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported storage.type: %q (valid: %s)", c.Storage.Type, validStorageTypes)
	}

	return nil
}

// DefaultHubDataDir returns the default hub data directory with ~ expanded.
func DefaultHubDataDir() string {
	return internalconfig.ExpandHome(DefaultHubDataDirHelp())
}

// DefaultHubDataDirHelp returns the default data directory of the Hub as a help
// text prints it: with "~" unless XDG_DATA_HOME moves it, so the text never
// holds the home directory of the machine that prints it.
func DefaultHubDataDirHelp() string {
	return accountpaths.DataDir(os.Getenv, hubMode)
}

// SQLiteDBPath returns the path to the SQLite database file.
// Uses Storage.SQLite.Path if set, otherwise defaults to {DataDir}/hub.db.
func (c *Config) SQLiteDBPath() string {
	if c.Storage.SQLite.Path != "" {
		return c.Storage.SQLite.Path
	}
	return filepath.Join(c.DataDir, "hub.db")
}

// SQLiteDBConfig returns the SQLite configuration for sqlitedb.Open.
func (c *Config) SQLiteDBConfig() sqlitedb.Config {
	return sqlitedb.Config{
		MaxConns:  c.Storage.SQLite.MaxConns,
		CacheSize: c.Storage.SQLite.CacheSize,
		MmapSize:  c.Storage.SQLite.MmapSize,
	}
}

// EncryptionKeyFilePath returns the path to the encryption key ring file.
func (c *Config) EncryptionKeyFilePath() string {
	if c.EncryptionKeyPath != "" {
		return c.EncryptionKeyPath
	}
	return filepath.Join(c.DataDir, "encryption.key")
}

// ListenEntries is every address the hub binds.
//
// INVARIANT: the result holds at least one local IPC address, whatever the
// caller gives. `leapmux control` reaches a hub without a login over local IPC
// alone -- SoloGate admits no other caller -- and a hub that bound no local
// socket would silently take that access away. So a list of TCP addresses
// alone still gains the platform's local IPC URL, and a list that names a
// local entry is already covered.
//
// Otherwise the list is the bind set: what the user gives is what binds. A
// list of local entries alone binds no TCP address, and a list that names a
// local entry replaces the platform default rather than adding to it. An
// empty Listen takes both platform defaults -- the launcher's TCP address and
// the local IPC URL.
func (c *Config) ListenEntries() ([]string, error) {
	if len(c.Listen) == 0 {
		local, err := defaultLocalListen(c.DataDir)
		if err != nil {
			return nil, err
		}
		return []string{c.defaultTCPAddr(), local}, nil
	}
	_, gotLocal := SplitListen(c.Listen)
	if len(gotLocal) > 0 {
		return c.Listen, nil
	}
	local, err := defaultLocalListen(c.DataDir)
	if err != nil {
		return nil, err
	}
	return append(append([]string{}, c.Listen...), local), nil
}

// defaultTCPAddr is the launcher's TCP address: the one an empty bind list
// takes. ListenEntries and PrimaryTCPListen both ask here, so the empty-list
// clause of the rule has one home.
func (c *Config) defaultTCPAddr() string {
	if c.defaultTCP != "" {
		return c.defaultTCP
	}
	return defaultListen
}

// PrimaryTCPListen is the TCP address a browser-facing URL should use. Once
// NewServer binds the first TCP listener, it returns the assigned address.
// Before that bind, it returns the configured address. A local-only bind set
// returns "". An empty list takes the launcher's TCP address.
//
// The first of several is the primary. It is the address the hub's own links
// (mail, OAuth redirect, passkey origin) name; the rest still answer, and
// every bound address is in the listener report.
//
// It never resolves the local IPC default, so unlike ListenEntries it cannot
// fail.
func (c *Config) PrimaryTCPListen() string {
	if c.resolvedPrimaryTCP != "" {
		return c.resolvedPrimaryTCP
	}
	tcp := c.ConfiguredTCPListenAddresses()
	if len(tcp) > 0 {
		return tcp[0]
	}
	return ""
}

// ConfiguredTCPListenAddresses is the configured TCP bind set in order.
// A local-only set returns none. An empty set takes the launcher's default.
func (c *Config) ConfiguredTCPListenAddresses() []string {
	tcp, _ := SplitListen(c.Listen)
	if len(tcp) > 0 {
		return append([]string(nil), tcp...)
	}
	if len(c.Listen) > 0 {
		return nil
	}
	return []string{c.defaultTCPAddr()}
}

// WithResolvedPrimaryTCPListen gives one running server its assigned address.
// The caller's config keeps the configured bind request, including port zero.
func (c *Config) WithResolvedPrimaryTCPListen(address string) *Config {
	copy := *c
	copy.resolvedPrimaryTCP = address
	return &copy
}

// LocalListenURLs returns every local IPC URL of the bind set, in
// configuration order. ListenEntries guarantees at least one; see its
// INVARIANT.
//
// The first of several is the one a co-located caller dials (the solo
// worker's HubURL, the desktop proxy); the rest still answer.
func (c *Config) LocalListenURLs() ([]string, error) {
	entries, err := c.ListenEntries()
	if err != nil {
		return nil, err
	}
	_, local := SplitListen(entries)
	return local, nil
}

// SplitListen splits the bind list the way the bind path does: which entries
// are TCP addresses and which are local IPC URLs. The schemes cannot collide
// -- a local entry carries a `unix:` or `npipe:` prefix and a TCP address does
// not -- so the split is a prefix test, and an entry that is neither fails the
// caller's validation before it reaches here.
func SplitListen(entries []string) (tcp []string, local []string) {
	for _, e := range entries {
		if locallisten.IsLocal(e) {
			local = append(local, e)
			continue
		}
		tcp = append(tcp, e)
	}
	return tcp, local
}
