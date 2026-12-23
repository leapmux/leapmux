package modelcatalog

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/util/periodic"
	"github.com/leapmux/leapmux/util/atomicfile"
)

//go:embed generated/model_catalog.json.gz
var embedded []byte

// embeddedCatalog is the catalog of the build. The build writes the file and a test parses it, so an unreadable one is a
// defect of the program.
var embeddedCatalog = sync.OnceValue(func() *Catalog {
	catalog, err := Parse(embedded)
	if err != nil {
		panic(fmt.Sprintf("the embedded model catalog is unreadable: %v", err))
	}
	return catalog
})

const (
	// DefaultURL is the catalog that .github/workflows/publish-site.yaml publishes once a day.
	DefaultURL = "https://leapmux.dev/models/model-catalog.json.gz"

	// RefreshInterval is the time between two checks for a newer catalog.
	RefreshInterval = 24 * time.Hour
	// RetryInterval is the time before the next check after one that failed.
	RetryInterval = time.Hour
	// ForceCooldown is the shortest time between two checks that a person asks for. The quota refresh of the Usage View
	// uses the same time.
	ForceCooldown = 60 * time.Second

	// The loop looks at the clock more often than RefreshInterval, because a timer stands still while a computer sleeps.
	// The first look comes one pollInterval after the start, so a Worker that lives for a moment contacts no server.
	pollInterval = 5 * time.Minute
	pollJitter   = time.Minute

	downloadTimeout = 2 * time.Minute

	catalogFile = "model-catalog.json.gz"
	stateFile   = "state.json"
)

// Settings are the options of the operator.
type Settings struct {
	// Refresh permits the downloads. Without it, the Service never contacts the server.
	Refresh bool
	// URL is the address of the compressed catalog.
	URL string
}

// DefaultSettings returns the settings of a Worker without options.
func DefaultSettings() Settings { return Settings{Refresh: true, URL: DefaultURL} }

// Validate refuses an address that the Service cannot download from.
func (s Settings) Validate() error {
	if !s.Refresh {
		return nil
	}
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("model_catalog_url must be an http or https address, got %q", s.URL)
	}
	return nil
}

// Config configures a Service.
type Config struct {
	Settings
	// Dir holds the downloaded catalog. The Service creates it.
	Dir string
	// Clock is the real clock when it is nil.
	Clock quartz.Clock
}

// Status describes the catalog that the Worker uses.
type Status struct {
	Version   string
	UpdatedAt time.Time
	// CheckedAt is the last time that the server answered. It is zero before the first answer.
	CheckedAt time.Time
	// RefreshEnabled is false when the configuration forbids the downloads.
	RefreshEnabled bool
	// RetryAt is the time from which Refresh checks again. It is zero when Refresh can check now.
	RetryAt time.Time
	// LastError is the failure of the last check, or empty.
	LastError string
}

// state is what the Service remembers about the server between two runs of the Worker.
type state struct {
	URL       string    `json:"url"`
	ETag      string    `json:"etag"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Service gives the newest catalog that the Worker has, and it downloads a newer one once a day.
type Service struct {
	cfg Config
	// checking holds one value while a check runs, so a second caller waits for the first one.
	checking chan struct{}

	mu          sync.Mutex
	current     *Catalog // Nil until the first use.
	state       state
	attemptedAt time.Time
	lastError   string
}

// NewService returns a Service. It reads no file and starts no download before the first use.
func NewService(cfg Config) *Service {
	if cfg.Clock == nil {
		cfg.Clock = quartz.NewReal()
	}
	return &Service{cfg: cfg, checking: make(chan struct{}, 1)}
}

// Catalog returns the current catalog. The first call reads and unpacks it.
func (s *Service) Catalog() *Catalog {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// loadLocked reads the newer one of the downloaded catalog and the embedded one. After an update of LeapMux, the
// embedded catalog can be the newer one.
func (s *Service) loadLocked() *Catalog {
	if s.current != nil {
		return s.current
	}
	downloaded, saved, err := s.readDownloaded()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("The Worker ignores its downloaded model catalog.", "error", err)
	}
	s.state = saved
	s.current = downloaded
	if s.current == nil {
		s.current = embeddedCatalog()
	}
	return s.current
}

// readDownloaded returns a nil Catalog when the downloaded one is not newer than the embedded one. The state then still
// applies: the server has nothing newer than its ETag.
func (s *Service) readDownloaded() (*Catalog, state, error) {
	var saved state
	raw, err := os.ReadFile(filepath.Join(s.cfg.Dir, stateFile))
	if err != nil {
		return nil, state{}, err
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return nil, state{}, fmt.Errorf("parse the state of the model catalog: %w", err)
	}
	if saved.URL != s.cfg.URL {
		// The time and the ETag belong to another server. The catalog itself is still good.
		saved = state{}
	}
	data, err := os.ReadFile(filepath.Join(s.cfg.Dir, catalogFile))
	if err != nil {
		return nil, state{}, err
	}
	at, err := updateTime(data)
	if err != nil {
		return nil, state{}, err
	}
	builtAt, err := updateTime(embedded)
	if err != nil {
		return nil, state{}, err
	}
	if !at.After(builtAt) {
		return nil, saved, nil
	}
	catalog, err := Parse(data)
	if err != nil {
		return nil, state{}, err
	}
	return catalog, saved, nil
}

// Current returns the current catalog and its status.
func (s *Service) Current() (*Catalog, Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(), s.statusLocked()
}

func (s *Service) statusLocked() Status {
	catalog := s.loadLocked()
	status := Status{
		Version:        catalog.Version(),
		UpdatedAt:      catalog.UpdatedAt(),
		CheckedAt:      s.state.CheckedAt,
		RefreshEnabled: s.cfg.Refresh,
		LastError:      s.lastError,
	}
	if retryAt := s.attemptedAt.Add(ForceCooldown); !s.attemptedAt.IsZero() && s.cfg.Clock.Now().Before(retryAt) {
		status.RetryAt = retryAt
	}
	return status
}

// Refresh checks for a newer catalog now, unless the last check is younger than ForceCooldown. A caller that arrives
// during a check waits for it and gets its result. A failed check leaves the current catalog in use, and
// Status.LastError reports it. Refresh returns an error only when ctx ends.
func (s *Service) Refresh(ctx context.Context) (Status, error) {
	select {
	case s.checking <- struct{}{}:
		defer func() { <-s.checking }()
	case <-ctx.Done():
		return Status{}, ctx.Err()
	}

	s.mu.Lock()
	status := s.statusLocked()
	saved := s.state
	s.mu.Unlock()
	if !s.cfg.Refresh || !status.RetryAt.IsZero() {
		return status, nil
	}

	startedAt := s.cfg.Clock.Now()
	downloaded, next, err := s.download(ctx, saved)
	if ctx.Err() != nil {
		// The caller left, so this check says nothing about the server.
		return Status{}, ctx.Err()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.attemptedAt = startedAt
	if err != nil {
		s.lastError = err.Error()
		return s.statusLocked(), nil
	}
	s.lastError = ""
	s.state = next
	if downloaded != nil && downloaded.UpdatedAt().After(s.current.UpdatedAt()) {
		s.current = downloaded
		slog.Info("The Worker downloaded a newer model catalog.", "version", downloaded.Version())
	}
	return s.statusLocked(), nil
}

// due reports whether the daily check must run.
func (s *Service) due() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	now := s.cfg.Clock.Now()
	if s.lastError != "" {
		return !now.Before(s.attemptedAt.Add(RetryInterval))
	}
	// A person can set the clock back. The checks must not stop until it passes the old time again.
	return now.Before(s.state.CheckedAt) || !now.Before(s.state.CheckedAt.Add(RefreshInterval))
}

// download asks the server for a catalog that is newer than the saved one, and stores it. It returns nil when the server
// has no newer one.
func (s *Service) download(ctx context.Context, saved state) (*Catalog, state, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.URL, nil)
	if err != nil {
		return nil, state{}, err
	}
	// The file is compressed already. Without this header, Go asks for a compressed transfer also and unpacks it.
	req.Header.Set("Accept-Encoding", "identity")
	if saved.ETag != "" {
		req.Header.Set("If-None-Match", saved.ETag)
	}
	resp, err := (&http.Client{Timeout: downloadTimeout}).Do(req)
	if err != nil {
		return nil, state{}, fmt.Errorf("download the model catalog: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	next := state{URL: s.cfg.URL, ETag: saved.ETag, CheckedAt: s.cfg.Clock.Now().UTC()}
	if resp.StatusCode == http.StatusNotModified && saved.ETag != "" {
		return nil, next, s.writeState(next)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, state{}, fmt.Errorf("download the model catalog: %s answered %s", req.URL.Host, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCompressedBytes+1))
	if err != nil {
		return nil, state{}, fmt.Errorf("download the model catalog: %w", err)
	}
	if len(data) > maxCompressedBytes {
		return nil, state{}, fmt.Errorf("the model catalog of %s is larger than %d MB", req.URL.Host, maxCompressedBytes>>20)
	}
	catalog, err := Parse(data)
	if err != nil {
		return nil, state{}, err
	}
	next.ETag = resp.Header.Get("ETag")
	if err := atomicfile.MkdirAllPrivate(s.cfg.Dir); err != nil {
		return nil, state{}, fmt.Errorf("create the directory of the model catalog: %w", err)
	}
	// The catalog comes first. A crash between the two writes then only causes one more download.
	if err := atomicfile.WriteFile(filepath.Join(s.cfg.Dir, catalogFile), data, 0o600); err != nil {
		return nil, state{}, fmt.Errorf("store the model catalog: %w", err)
	}
	return catalog, next, s.writeState(next)
}

func (s *Service) writeState(next state) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteFile(filepath.Join(s.cfg.Dir, stateFile), raw, 0o600); err != nil {
		return fmt.Errorf("store the state of the model catalog: %w", err)
	}
	return nil
}

// Start checks for a newer catalog once a day until ctx ends. The returned channel closes after the loop stopped.
func (s *Service) Start(ctx context.Context) <-chan struct{} {
	if !s.cfg.Refresh {
		done := make(chan struct{})
		close(done)
		return done
	}
	return periodic.Start(ctx, periodic.Schedule{
		Clock:        s.cfg.Clock,
		Interval:     pollInterval,
		Jitter:       pollJitter,
		SkipFirstRun: true,
	}, func(ctx context.Context) {
		if !s.due() {
			return
		}
		if status, err := s.Refresh(ctx); err == nil && status.LastError != "" {
			slog.Warn("The check for a newer model catalog failed.", "error", status.LastError)
		}
	})
}
