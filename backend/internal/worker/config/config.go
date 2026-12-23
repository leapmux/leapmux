package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/knadh/koanf/v2"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/useronly"
)

const (
	defaultLogLevel = "info"
	// workerMode names the Worker's configuration file and data directory in
	// the roots of the account (see accountpaths).
	workerMode = "worker"

	// DefaultAgentStartupTimeout is the default timeout for the agent startup
	// handshake. Must match the hub's default. Sized for agents that initialize
	// slow MCP servers during the handshake (e.g. Claude Code loading a
	// workspace .mcp.json with multiple servers).
	DefaultAgentStartupTimeout = 5 * time.Minute

	// DefaultAPITimeout is the default timeout for JSON-RPC requests to agent
	// processes (e.g. turn/start, session/new).
	DefaultAPITimeout = 10 * time.Second

	// DefaultMaxStartupConcurrency caps the DEFAULT number of agent startups the
	// boot-time resume sweep runs at once. Agent startup is CPU-bound on this
	// side (a login shell, the CLI's own boot, JSON parsing), so four concurrent
	// handshakes already saturate a laptop while it serves the user's own tab. A
	// machine with more cores gets no more by default, because the extra
	// parallelism buys the sweep little; an operator who wants more asks for it
	// by name.
	DefaultMaxStartupConcurrency = 4

	// DefaultBrowserIdleTimeout stops the browser of the BROWSER tabs when no
	// tab used it for this long.
	DefaultBrowserIdleTimeout = 15 * time.Minute

	// DefaultBrowserMaxSessions caps the BROWSER tabs that run at once: 16
	// sessions take about 1.3 GB.
	DefaultBrowserMaxSessions = 16
)

// BrowserWindow is --browser-window: whether the browser gives each page a
// window on this machine's display, hidden until the user shows it.
type BrowserWindow string

const (
	// BrowserWindowAuto gives windows on a Worker that runs on the user's own
	// machine: the Solo and Dev Worker, and the Desktop's local Worker. A
	// standalone Worker runs headless.
	BrowserWindowAuto BrowserWindow = "auto"
	BrowserWindowOn   BrowserWindow = "on"
	BrowserWindowOff  BrowserWindow = "off"
)

// ParseBrowserWindow reads a value of browser_window. An empty value is auto.
func ParseBrowserWindow(raw string) (BrowserWindow, error) {
	switch w := BrowserWindow(strings.ToLower(strings.TrimSpace(raw))); w {
	case "":
		return BrowserWindowAuto, nil
	case BrowserWindowAuto, BrowserWindowOn, BrowserWindowOff:
		return w, nil
	default:
		return "", fmt.Errorf("browser_window must be auto, on, or off, got %q", raw)
	}
}

// Enabled resolves the setting for a Worker; onUsersMachine is true for the
// Solo and Dev Worker and the Desktop's local Worker. The browser still runs
// headless where the window mode cannot run (browser.ManagerConfig.Window).
func (w BrowserWindow) Enabled(onUsersMachine bool) bool {
	switch w {
	case BrowserWindowOn:
		return true
	case BrowserWindowOff:
		return false
	default:
		return onUsersMachine
	}
}

// ResolveStartupConcurrency answers how many agent processes the resume sweep
// may have inside their startup handshake at once. n <= 0 selects the default.
//
// The default is DefaultMaxStartupConcurrency, lowered to this machine's CPU
// budget when that is smaller: a two-core container must not run four
// handshakes at once.
//
// The budget comes from runtime.GOMAXPROCS(0), not runtime.NumCPU(). NumCPU
// reports the logical CPUs the process may run on -- the affinity mask -- and a
// cgroup CPU quota does not change it, so a container limited to half a core on
// a 32-core host still reports 32. GOMAXPROCS derives its default from the quota
// as well as the affinity mask, which is the number this cap wants.
//
// It lives in this package, and not beside the permit pool it sizes, so that the
// two flag-help strings that print the default can read it. agent imports config
// (agent/start_options.go, for the two timeouts above), so the reverse edge is a
// cycle and a constant in agent is unreachable from here or from solo.
func ResolveStartupConcurrency(n int) int {
	if n > 0 {
		return n
	}
	return min(runtime.GOMAXPROCS(0), DefaultMaxStartupConcurrency)
}

// AcceptWorkerCallsUsage describes accept_worker_calls. The solo and dev modes
// declare the same option for their own Worker.
const AcceptWorkerCallsUsage = "let the agents and terminals on your other Workers use this Worker"

// Config holds the worker's runtime configuration.
//
// It holds no Hub URL and no registration key. The Hub URL belongs to the
// registration: `leapmux worker register` takes it with the key, both as flags
// only, and saves the URL in State, which execution and deregistration read.
type Config struct {
	Name                 string `koanf:"name" json:"name"`
	DataDir              string `koanf:"data_dir" json:"data_dir"`
	DBMaxConns           int    `koanf:"db_max_conns" json:"db_max_conns"`
	DBCacheSize          int    `koanf:"db_cache_size" json:"db_cache_size"`
	DBMmapSize           int    `koanf:"db_mmap_size" json:"db_mmap_size"`
	MaxIncompleteChunked int    `koanf:"max_incomplete_chunked" json:"max_incomplete_chunked"`
	MaxMessageSize       int    `koanf:"max_message_size" json:"max_message_size"`
	// Both durations accept a unit suffix and read a bare number as seconds --
	// see internalconfig.ParseDuration. Load resolves a zero to the matching
	// Default* constant.
	AgentStartupTimeout time.Duration `koanf:"agent_startup_timeout" json:"agent_startup_timeout"`
	APITimeout          time.Duration `koanf:"api_timeout" json:"api_timeout"`
	// AgentStartupConcurrency caps how many agent processes may be inside their
	// startup handshake at once. It does NOT cap how many agents this machine
	// runs -- a started agent holds nothing.
	//
	// Zero is kept as zero here, unlike the two timeouts above: the default
	// follows this machine's CPU budget, which is a runtime property rather than
	// a loaded one, so ResolveStartupConcurrency resolves it at the point of use.
	// That is also why the flag's default below is the literal 0.
	AgentStartupConcurrency int    `koanf:"agent_startup_concurrency" json:"agent_startup_concurrency"`
	LogLevel                string `koanf:"log_level" json:"log_level"`
	EncryptionMode          string `koanf:"encryption_mode" json:"encryption_mode"`
	UseLoginShell           bool   `koanf:"use_login_shell" json:"use_login_shell"`
	SshEnabled              bool   `koanf:"ssh_enabled" json:"ssh_enabled"`
	AcceptWorkerCalls       bool   `koanf:"accept_worker_calls" json:"accept_worker_calls"`

	// The daily download of the model catalog.
	ModelCatalogRefresh bool   `koanf:"model_catalog_refresh" json:"model_catalog_refresh"`
	ModelCatalogURL     string `koanf:"model_catalog_url" json:"model_catalog_url"`

	// The browser of the Worker's BROWSER tabs.
	BrowserEnabled     bool          `koanf:"browser_enabled" json:"browser_enabled"`
	BrowserExecutable  string        `koanf:"browser_executable" json:"browser_executable"`
	BrowserDownload    bool          `koanf:"browser_download" json:"browser_download"`
	BrowserIdleTimeout time.Duration `koanf:"browser_idle_timeout" json:"browser_idle_timeout"`
	BrowserMaxSessions int           `koanf:"browser_max_sessions" json:"browser_max_sessions"`
	BrowserNoSandbox   bool          `koanf:"browser_no_sandbox" json:"browser_no_sandbox"`
	// BrowserWindow is auto, on, or off; auto means off for a standalone
	// Worker. Validate and ValidateRuntime refuse any other value.
	BrowserWindow string `koanf:"browser_window" json:"browser_window"`
}

// BrowserWindowEnabled resolves browser_window for a standalone Worker, whose
// auto is off. It refuses a value other than auto, on, or off.
func (c *Config) BrowserWindowEnabled() (bool, error) {
	window, err := ParseBrowserWindow(c.BrowserWindow)
	if err != nil {
		return false, err
	}
	return window.Enabled(false), nil
}

// DefaultEncryptionMode is the canonical configuration value of the default suite.
const DefaultEncryptionMode = "post-quantum"

// EncryptionModeProto resolves the configured mode or returns a validation error.
func (c *Config) EncryptionModeProto() (leapmuxv1.EncryptionMode, error) {
	return ParseEncryptionMode(c.EncryptionMode)
}

// ParseEncryptionMode resolves configuration values and their supported aliases.
func ParseEncryptionMode(s string) (leapmuxv1.EncryptionMode, error) {
	if s == "" {
		s = DefaultEncryptionMode
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case DefaultEncryptionMode, "post_quantum", "pq":
		return leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, nil
	default:
		return 0, fmt.Errorf("unsupported encryption mode %q", s)
	}
}

// EncryptionModeName returns the canonical configuration value for a wire mode.
func EncryptionModeName(mode leapmuxv1.EncryptionMode) (string, error) {
	switch mode {
	case leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM:
		return DefaultEncryptionMode, nil
	default:
		return "", fmt.Errorf("unsupported encryption mode %d", mode)
	}
}

// applyDurationDefaults restores the default for each timeout that a source
// left at zero, so every reader of a loaded Config finds a usable value and
// none of them repeats the fallback.
func (c *Config) applyDurationDefaults() {
	if c.AgentStartupTimeout == 0 {
		c.AgentStartupTimeout = DefaultAgentStartupTimeout
	}
	if c.APITimeout == 0 {
		c.APITimeout = DefaultAPITimeout
	}
	if c.BrowserIdleTimeout == 0 {
		c.BrowserIdleTimeout = DefaultBrowserIdleTimeout
	}
}

// ErrUnusableRegisteredKeypair reports a saved state that holds credentials but
// no usable keypair. Its message states only the fact: reregistrationAdvice is
// the one source of the remedy.
var ErrUnusableRegisteredKeypair = errors.New(
	"the Worker state is registered, but its keypair is missing or unusable")

// KeyMaterial is the Worker's static key material as it is persisted: the three
// PRIVATE halves, base64-encoded.
//
// Each public half is derivable (see noise.RestoreCompositeKeypair), so storing
// it would be a second copy that can drift from the private half it belongs to
// -- and a drifted copy is permanent once the Hub pins it.
type KeyMaterial struct {
	// P521PrivateKey is the fixed-width 66-byte P-521 scalar.
	P521PrivateKey string `json:"p521_private_key,omitempty"`
	// MlkemPrivateKey is the 64-byte ML-KEM-1024 decapsulation seed.
	MlkemPrivateKey string `json:"mlkem_private_key,omitempty"`
	// SlhdsaPrivateKey is the SLH-DSA private key, which embeds its public key.
	SlhdsaPrivateKey string `json:"slhdsa_private_key,omitempty"`
}

// HasKeypair reports whether all three private halves are present.
func (k KeyMaterial) HasKeypair() bool {
	return k.P521PrivateKey != "" && k.MlkemPrivateKey != "" && k.SlhdsaPrivateKey != ""
}

// GenerateKeypair generates a fresh composite keypair and stores its private
// halves. It returns the keypair, so a caller that just generated one can use
// it without a restore round trip.
func (k *KeyMaterial) GenerateKeypair() (*noiseutil.CompositeKeypair, error) {
	ck, err := noiseutil.GenerateCompositeKeypair()
	if err != nil {
		return nil, fmt.Errorf("generate composite keypair: %w", err)
	}
	slhdsaPriv, err := ck.SlhdsaPrivateKey.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("marshal slhdsa private key: %w", err)
	}
	defer clear(slhdsaPriv)
	p521Priv := ck.P521PrivateKeyBytes()
	defer clear(p521Priv)
	mlkemSeed := ck.MlkemDecapsulationKey.Bytes()
	defer clear(mlkemSeed)
	k.P521PrivateKey = base64.StdEncoding.EncodeToString(p521Priv)
	k.MlkemPrivateKey = base64.StdEncoding.EncodeToString(mlkemSeed)
	k.SlhdsaPrivateKey = base64.StdEncoding.EncodeToString(slhdsaPriv)
	return ck, nil
}

// CompositeKeypair decodes the saved private halves and restores the keypair,
// public halves included.
func (k KeyMaterial) CompositeKeypair() (*noiseutil.CompositeKeypair, error) {
	p521Priv, err := decode64("p521_private_key", k.P521PrivateKey)
	if err != nil {
		return nil, err
	}
	defer clear(p521Priv)
	mlkemSeed, err := decode64("mlkem_private_key", k.MlkemPrivateKey)
	if err != nil {
		return nil, err
	}
	defer clear(mlkemSeed)
	slhdsaPriv, err := decode64("slhdsa_private_key", k.SlhdsaPrivateKey)
	if err != nil {
		return nil, err
	}
	defer clear(slhdsaPriv)
	return noiseutil.RestoreCompositeKeypair(p521Priv, mlkemSeed, slhdsaPriv)
}

// decode64 decodes one base64 field of the saved key material and states the
// field in its error.
func decode64(field, s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", field, err)
	}
	return b, nil
}

// State holds the worker's persistent credentials. The register command
// writes them; runtime execution reads them.
//
// hub_url is the Hub endpoint the registration succeeded against, and
// the only endpoint execution and deregistration use: a runtime command
// must never silently redirect saved credentials to another Hub.
//
// No PID and no registered_by: a process identifier in a credentials
// file is never evidence of a running worker, and the Hub delivers the
// worker's owner on every connect (leapmuxv1.WorkerIdentity), so a
// persisted copy would be a second source of truth for the fact every
// machine-scoped gate keys on.
type State struct {
	HubURL         string `json:"hub_url"`
	WorkerID       string `json:"worker_id"`
	AuthToken      string `json:"auth_token"`
	HubAuthorityID string `json:"hub_authority_id"`
	KeyMaterial
}

// EnsureCompositeKeypair returns the state's keypair, generating one when it has
// none. The bool reports whether it generated one, so the caller knows to save.
//
// A REGISTERED state (a token is present) whose keypair is missing or fails to
// restore is an error: the Hub has already pinned keys this Worker cannot
// reproduce, and nothing here may silently replace them. An UNREGISTERED state
// with a broken or missing keypair regenerates, because nothing is pinned yet.
func (s *State) EnsureCompositeKeypair() (*noiseutil.CompositeKeypair, bool, error) {
	if s.HasKeypair() {
		ck, err := s.CompositeKeypair()
		if err == nil {
			return ck, false, nil
		}
		if s.AuthToken != "" {
			return nil, false, fmt.Errorf("%w: %w", ErrUnusableRegisteredKeypair, err)
		}
		// No token: nothing is pinned, so a broken keypair is replaced below.
	} else if s.AuthToken != "" {
		return nil, false, fmt.Errorf("%w: %w", ErrUnusableRegisteredKeypair,
			errors.New("the keypair is missing"))
	}

	ck, err := s.GenerateKeypair()
	if err != nil {
		return nil, false, err
	}
	return ck, true, nil
}

// EnvironmentPrefix selects Worker settings from the process environment.
const EnvironmentPrefix = "LEAPMUX_WORKER_"

// LoadOptions selects the flags of a command.
type LoadOptions struct {
	// CLIFlags, when non-nil, lists the only worker flags the command accepts
	// and shows; config is always registered. The config file and
	// LEAPMUX_WORKER_* variables still reach every key.
	CLIFlags    []string
	Environment internalconfig.EnvironmentLayers
}

// Load parses worker configuration from defaults, config file, env vars, and CLI flags.
func Load(args []string) (*Config, error) {
	return LoadWithOptions(args, LoadOptions{})
}

// LoadWithOptions parses args as the flags of the worker and loads the
// configuration, for a caller that has no command tree to parse them. A
// command registers Flags on its own flag set instead, and calls Flags.Load
// after the parse.
func LoadWithOptions(args []string, opts LoadOptions) (*Config, error) {
	flags := NewFlags(opts)
	fs, err := internalconfig.ParseFlags("leapmux worker", args, func(fs *pflag.FlagSet) error {
		flags.Register(fs)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return flags.Load(fs)
}

// Flags declares the flags of the worker for one command. Register adds them
// to the command's flag set, and Load reads that set after the parse, so the
// help, the parse and the load read one declaration.
type Flags struct {
	opts LoadOptions
}

// NewFlags declares the flags of the worker with opts.
func NewFlags(opts LoadOptions) *Flags {
	return &Flags{opts: opts}
}

// flagDef is one worker CLI flag, its koanf config key, its help group, its
// usage text, and its typed default value.
type flagDef struct {
	name     string
	koanfKey string
	group    string
	usage    string
	value    any
}

func (fd flagDef) register(fs *pflag.FlagSet) {
	switch v := fd.value.(type) {
	case string:
		fs.String(fd.name, v, fd.usage)
	case int:
		fs.Int(fd.name, v, fd.usage)
	case bool:
		fs.Bool(fd.name, v, fd.usage)
	case time.Duration:
		fs.Var(internalconfig.NewDurationFlag(new(time.Duration), v), fd.name, fd.usage)
	default:
		panic(fmt.Sprintf("config: flag %q has an unsupported default type %T", fd.name, fd.value))
	}
	cli.SetFlagGroup(fs, fd.name, fd.group)
}

// workerFlagDefs returns the single definition table for worker flags, in help
// order. An empty koanfKey marks CLI-only flags (such as --config). getenv
// selects the defaults of the config file and the data directory, which follow
// XDG_CONFIG_HOME and XDG_DATA_HOME.
func workerFlagDefs(getenv func(string) string) []flagDef {
	defs := []flagDef{
		{name: "config", group: "Common options", usage: "path to config file", value: accountpaths.ConfigFile(getenv, workerMode)},
		{name: "name", koanfKey: "name", group: "Worker options", usage: "Worker display name (default: hostname)", value: ""},
		{name: "data-dir", koanfKey: "data_dir", group: "Worker options", usage: "data directory, which LEAPMUX_WORKER_DATA_DIR and data_dir of the config file also set; a relative path is relative to the directory of the config file", value: accountpaths.DataDir(getenv, workerMode)},
		{name: "log-level", koanfKey: "log_level", group: "Worker options", usage: "log level (debug, info, warn, error)", value: defaultLogLevel},
		{name: "encryption-mode", koanfKey: "encryption_mode", group: "Worker options", usage: "encryption mode (post-quantum)", value: DefaultEncryptionMode},
		{name: "use-login-shell", koanfKey: "use_login_shell", group: "Worker options", usage: "wrap each agent invocation in the user's login shell", value: true},
		{name: "ssh-enabled", koanfKey: "ssh_enabled", group: "Worker options", usage: "allow this Worker to supervise remote SSH hosts", value: true},
		{name: "accept-worker-calls", koanfKey: "accept_worker_calls", group: "Worker options", usage: AcceptWorkerCallsUsage, value: true},
	}
	for _, spec := range SharedFlagSpecs(false) {
		usage := spec.Usage
		if spec.Kind == FlagDuration {
			usage += ", " + internalconfig.FlagExample
		}
		defs = append(defs, flagDef{
			name:     spec.Name,
			koanfKey: spec.KoanfKey,
			group:    spec.Group,
			usage:    usage,
			value:    spec.Default,
		})
	}
	return append(defs,
		flagDef{name: "max-incomplete-chunked", koanfKey: "max_incomplete_chunked", group: "Timeout and limit options", usage: fmt.Sprintf("maximum in-flight chunked sequences per channel (0 = %d)", contracts.DefaultMaxIncompleteChunked), value: 0},
		flagDef{name: "max-message-size", koanfKey: "max_message_size", group: "Timeout and limit options", usage: "maximum application payload size in bytes (0 = 16 MiB default); reassembled ceiling is this plus 64 KiB headroom", value: 0},
		flagDef{name: "agent-startup-timeout", koanfKey: "agent_startup_timeout", group: "Timeout and limit options", usage: "longest time that the start of an agent can take, " + internalconfig.FlagExample, value: DefaultAgentStartupTimeout},
		flagDef{name: "api-timeout", koanfKey: "api_timeout", group: "Timeout and limit options", usage: "longest wait for the answer of an agent to one request, " + internalconfig.FlagExample, value: DefaultAPITimeout},
		// 0 means "resolve from this machine's core count" -- see Config.AgentStartupConcurrency.
		flagDef{name: "agent-startup-concurrency", koanfKey: "agent_startup_concurrency", group: "Timeout and limit options", usage: fmt.Sprintf("how many agents to bring back at once after a restart (0 = %d, or the CPU count when that is lower); it never delays an agent you start yourself", DefaultMaxStartupConcurrency), value: 0},
		flagDef{name: "db-max-conns", koanfKey: "db_max_conns", group: "SQLite database options", usage: "maximum number of open database connections", value: sqlitedb.DefaultMaxConns},
		flagDef{name: "db-cache-size", koanfKey: "db_cache_size", group: "SQLite database options", usage: "SQLite page cache size (positive = pages, negative = KiB, e.g. -65536 = 64 MiB; 0 = default)", value: 0},
		flagDef{name: "db-mmap-size", koanfKey: "db_mmap_size", group: "SQLite database options", usage: "SQLite memory-mapped I/O size in bytes (0 = disabled)", value: 0},
	)
}

// Register adds the flags to fs, in the groups that the help prints.
func (f *Flags) Register(fs *pflag.FlagSet) {
	for _, fd := range workerFlagDefs(f.opts.Environment.Getenv) {
		if f.opts.CLIFlags != nil && fd.name != "config" && !slices.Contains(f.opts.CLIFlags, fd.name) {
			continue
		}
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

	var cfg Config
	if err := internalconfig.Unmarshal(k, &cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	// Resolve the timeouts before anything reads one.
	cfg.applyDurationDefaults()

	// Resolve relative data_dir against config file directory.
	cfg.DataDir = internalconfig.ResolveDataDir(cfg.DataDir, configPath, accountpaths.DataDir(f.opts.Environment.Getenv, workerMode))

	return &cfg, nil
}

// SelectDataDirectory resolves an instance without decoding its runtime settings.
func (f *Flags) SelectDataDirectory(fs *pflag.FlagSet) (string, error) {
	k, configPath, err := f.loadSources(fs)
	if err != nil {
		return "", err
	}
	return internalconfig.SelectDataDirectory(k, configPath, accountpaths.DataDir(f.opts.Environment.Getenv, workerMode))
}

// SelectEncryptionMode resolves only the launch mode for native preflight.
func (f *Flags) SelectEncryptionMode(fs *pflag.FlagSet) (leapmuxv1.EncryptionMode, error) {
	k, _, err := f.loadSources(fs)
	if err != nil {
		return leapmuxv1.EncryptionMode_ENCRYPTION_MODE_UNSPECIFIED, err
	}
	var selection struct {
		EncryptionMode string `koanf:"encryption_mode"`
	}
	if err := internalconfig.Unmarshal(k, &selection); err != nil {
		return leapmuxv1.EncryptionMode_ENCRYPTION_MODE_UNSPECIFIED, fmt.Errorf("unmarshal config: %w", err)
	}
	return ParseEncryptionMode(selection.EncryptionMode)
}

func (f *Flags) loadSources(fs *pflag.FlagSet) (*koanf.Koanf, string, error) {
	configPath := fs.Lookup("config").Value.String()

	flagDefs := workerFlagDefs(f.opts.Environment.Getenv)
	fieldMap := make(map[string]string, len(flagDefs))
	defaults := make(map[string]any, len(flagDefs))
	for _, fd := range flagDefs {
		if fd.koanfKey == "" {
			continue
		}
		fieldMap[fd.name] = fd.koanfKey
		defaults[fd.koanfKey] = fd.value
	}

	k := koanf.New(internalconfig.Delim)
	fp := internalconfig.NewFlagProvider(fs, fieldMap)

	// The worker has no list-typed environment variable: every key it reads
	// holds one value.
	if err := internalconfig.Load(k, defaults, configPath, EnvironmentPrefix, nil, fp, f.opts.Environment); err != nil {
		return nil, "", fmt.Errorf("load config: %w", err)
	}
	return k, configPath, nil
}

// Validate checks the configuration and ensures required directories exist.
func (c *Config) Validate() error {
	if err := c.ValidateRuntime(); err != nil {
		return err
	}
	// Default name to hostname if not explicitly set.
	if c.Name == "" {
		hostname, _ := os.Hostname()
		c.Name = hostname
	}

	// Ensure data dir exists, durably: the directory that will hold
	// registration credentials must be published before any write below
	// identifies a file inside it.
	if err := atomicfile.MkdirAllDurable(c.DataDir); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	return nil
}

// ValidateRuntime checks execution settings without reading credentials or
// creating directories.
func (c *Config) ValidateRuntime() error {
	if _, err := c.EncryptionModeProto(); err != nil {
		return err
	}
	if err := channelwire.ValidateConfiguredMaxMessageSize(c.MaxMessageSize); err != nil {
		return err
	}
	if _, err := c.BrowserWindowEnabled(); err != nil {
		return fmt.Errorf("%w (LEAPMUX_WORKER_BROWSER_WINDOW, --browser-window)", err)
	}
	if err := c.ModelCatalogSettings().Validate(); err != nil {
		return fmt.Errorf("%w (LEAPMUX_WORKER_MODEL_CATALOG_URL, --model-catalog-url)", err)
	}
	return nil
}

// ModelCatalogSettings returns the settings of the model catalog.
func (c *Config) ModelCatalogSettings() modelcatalog.Settings {
	return modelcatalog.Settings{Refresh: c.ModelCatalogRefresh, URL: c.ModelCatalogURL}
}

// StatePath returns the path to the Worker's persisted credentials and private
// E2EE keypair file (<DataDir>/credentials.json).
func (c *Config) StatePath() string {
	return filepath.Join(c.DataDir, "credentials.json")
}

// DBPath returns the path to the worker database file.
func (c *Config) DBPath() string {
	return filepath.Join(c.DataDir, "worker.db")
}

// LoadState loads persisted state from disk. Returns nil if no state file exists.
func (c *Config) LoadState() (*State, error) {
	data, err := useronly.ReadFile(c.StatePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// RemoveSensitiveRecord removes a credentials file and every temporary
// copy an interrupted write left beside it. It always attempts both
// removals -- even when one fails -- joins their failures, and succeeds
// for files that are already gone, so a retry finishes a partial
// cleanup without knowing which half failed.
//
// These operations remove accessible files; they do not promise physical
// secure erasure.
func RemoveSensitiveRecord(path string) error {
	return removeSensitiveRecord(path, os.Remove, atomicfile.RemoveTempFiles, atomicfile.SyncDirectory)
}

func removeSensitiveRecord(path string, remove func(string) error, removeCopies func(string) error, syncDirectory func(string) error) error {
	removeErr := remove(path)
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		removeErr = fmt.Errorf("remove %s: %w", path, removeErr)
	} else if removeErr != nil {
		removeErr = nil
	}
	copiesErr := removeCopies(path)
	syncErr := syncDirectory(filepath.Dir(path))
	if errors.Is(syncErr, os.ErrNotExist) {
		syncErr = nil
	}
	if syncErr != nil {
		syncErr = fmt.Errorf("confirm removal of %s: %w", path, syncErr)
	}
	return errors.Join(removeErr, copiesErr, syncErr)
}

// ClearRegistration removes recovery material before credentials. Keeping the
// token until recovery cleanup succeeds permits an authenticated deletion retry.
func ClearRegistration(files interface {
	RemovePendingRegistration() error
	ClearState() error
}) error {
	if err := files.RemovePendingRegistration(); err != nil {
		return fmt.Errorf("clear the pending registration: %w", err)
	}
	if err := files.ClearState(); err != nil {
		return fmt.Errorf("clear the Worker credentials: %w", err)
	}
	return nil
}

// ClearState removes the persisted credentials and every interrupted
// copy beside them.
func (c *Config) ClearState() error {
	return RemoveSensitiveRecord(c.StatePath())
}

// SaveState durably persists the credentials: a reader never sees a
// half-written file, the mode 0600 survives the replacement, and the
// directory entry that identifies the file is published before success is
// reported.
func (c *Config) SaveState(s *State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFileDurable(c.StatePath(), data, 0o600)
}
