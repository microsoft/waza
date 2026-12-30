package usagetelemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/google/uuid"
	"github.com/microsoft/waza/internal/schemaloader"
	"github.com/microsoft/waza/schemas"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// MaxEventBytes is the contract limit for one serialized event.
	MaxEventBytes = 4096
	// ShutdownTimeout bounds delivery at process exit.
	ShutdownTimeout = time.Second

	maxQueuedEvents = 32
	requestTimeout  = 2 * time.Second
	flushInterval   = time.Second
	maxAttempts     = 2
	schemaID        = "https://microsoft.github.io/waza/schemas/usage-telemetry-1.0.schema.json"
)

// Approved feature values.
const (
	FeatureLLMJudge  = "llm_judge"
	FeatureHTTPAPI   = "http_api"
	FeatureDashboard = "dashboard"
	FeatureMCPServer = "mcp_server"
)

// Approved execution values.
const (
	SurfaceBenchmark  = "benchmark"
	SurfaceRunnerUnit = "runner_unit"

	ModeLive = "live"
	ModeMock = "mock"

	ExecutionPassed    = "passed"
	ExecutionFailed    = "failed"
	ExecutionError     = "error"
	ExecutionCancelled = "canceled"
)

// Approved command outcomes.
const (
	CommandSuccess      = "success"
	CommandTestFailed   = "test_failed"
	CommandSetupError   = "setup_error"
	CommandRuntimeError = "runtime_error"
	CommandCancelled    = "canceled"
)

type client struct {
	policy     Policy
	version    string
	httpClient *http.Client

	mu           sync.Mutex
	installID    string
	idReady      bool
	permissionAt time.Time
	queue        [][]byte
	replay       []spoolEvent
	inFlight     []byte
	inFlightAt   time.Time
	retry        []spoolEvent
	features     map[string]bool
	stopping     atomic.Bool
	claimMu      sync.Mutex

	// modelMu guards model presence state only and is never held during I/O,
	// so SDK callbacks never wait on installation-ID initialization.
	modelMu       sync.Mutex
	models        map[modelKey]bool
	modelsPending map[modelKey]bool
	modelsClosed  bool
	modelReq      chan modelObservation
	modelDone     chan struct{}

	stop   chan struct{}
	done   chan struct{}
	cancel context.CancelFunc
}

var (
	activeMu sync.Mutex
	active   *client

	testHTTPClient *http.Client
)

// Start activates the process client when the policy allows collection.
// When it does not, nothing is allocated and every Record call is a no-op.
func Start(p Policy, wazaVersion string) {
	activeMu.Lock()
	defer activeMu.Unlock()
	if active != nil {
		active.discard()
	}
	active = nil
	if !p.Enabled || p.endpoint == nil {
		return
	}
	httpClient := testHTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: requestTimeout}
	}
	redirectless := *httpClient
	redirectless.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithCancel(context.Background())
	active = &client{policy: p, version: normalizeVersion(wazaVersion), httpClient: &redirectless, permissionAt: time.Now(),
		features: map[string]bool{}, stop: make(chan struct{}), done: make(chan struct{}), cancel: cancel,
		models: map[modelKey]bool{}, modelsPending: map[modelKey]bool{},
		modelReq: make(chan modelObservation, maxQueuedEvents), modelDone: make(chan struct{})}
	go active.run(ctx)
	go active.modelWorker()
}

// Active reports whether a collecting client is running in this process.
func Active() bool {
	return current() != nil
}

func current() *client {
	activeMu.Lock()
	defer activeMu.Unlock()
	return active
}

func discardPending() {
	activeMu.Lock()
	c := active
	active = nil
	activeMu.Unlock()
	if c != nil {
		c.discard()
	}
}

func (c *client) discard() {
	c.closeModels()
	c.mu.Lock()
	c.stopping.Store(true)
	c.queue = nil
	c.replay = nil
	c.inFlight = nil
	c.retry = nil
	c.cancel()
	c.mu.Unlock()
}

// RecordCommand records one outer CLI invocation. Nested processes never
// report commands; their parent already does.
func RecordCommand(command, outcome string, elapsed time.Duration) {
	c := current()
	if c == nil || c.policy.Nested {
		return
	}
	c.enqueue(map[string]any{"event": "command_completed", "command": canonicalCommand(command),
		"outcome": outcome, "duration_bucket": DurationBucket(elapsed)})
}

// RecordExecution records one logical evaluation execution.
func RecordExecution(surface, mode, outcome string, tasks int, elapsed time.Duration) {
	c := current()
	if c == nil {
		return
	}
	c.enqueue(map[string]any{"event": "execution_completed", "surface": surface, "execution_mode": mode,
		"outcome": outcome, "task_count_bucket": CountBucket(tasks), "duration_bucket": DurationBucket(elapsed)})
}

// RecordFeature records that a feature was used, at most once per process.
func RecordFeature(feature string) {
	c := current()
	if c == nil {
		return
	}
	c.mu.Lock()
	seen := c.features[feature]
	c.features[feature] = true
	c.mu.Unlock()
	if !seen {
		c.enqueue(map[string]any{"event": "feature_used", "feature": feature})
	}
}

// ExecutionMode maps an engine type to the approved execution mode.
func ExecutionMode(engineType string) string {
	if strings.EqualFold(strings.TrimSpace(engineType), "mock") {
		return ModeMock
	}
	return ModeLive
}

// ExecutionOutcome classifies a finished execution without inspecting error text.
func ExecutionOutcome(ctx context.Context, err error, failed, errored int) string {
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		return ExecutionCancelled
	case err != nil || errored > 0:
		return ExecutionError
	case failed > 0:
		return ExecutionFailed
	}
	return ExecutionPassed
}

func (c *client) enqueue(fields map[string]any) {
	observedAt := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enqueueLocked(fields, observedAt)
}

func (c *client) enqueueLocked(fields map[string]any, observedAt time.Time) bool {
	if c.stopping.Load() || len(c.queue) >= maxQueuedEvents || !c.ensureInstallID(observedAt) {
		return false
	}
	if _, ok := fields["schema_version"]; !ok {
		fields["schema_version"] = "1.0"
	}
	fields["event_id"] = uuid.NewString()
	fields["waza_version"] = c.version
	fields["os"] = enumOr(runtime.GOOS, "other", "windows", "linux", "darwin")
	fields["arch"] = enumOr(runtime.GOARCH, "other", "amd64", "arm64")
	fields["distribution"] = c.policy.distribution
	if c.version == "dev" {
		fields["distribution"] = "dev"
	}
	fields["ci"] = c.policy.CI
	if !c.policy.CI {
		fields["installation_id"] = c.installID
	}
	body, err := json.Marshal(fields)
	if err != nil || ValidateEvent(body) != nil {
		return false
	}
	c.queue = append(c.queue, body)
	return true
}

// ensureInstallID loads or lazily creates the installation ID. CI clients
// never use one. Without a persisted ID nothing is sent, so failures cannot
// inflate active-installation counts.
func (c *client) ensureInstallID(observedAt time.Time) bool {
	if c.policy.CI {
		return true
	}
	if c.idReady {
		// An ID created after a reset must not carry an earlier observation.
		if c.permissionAt.Before(observedAt) {
			observedAt = c.permissionAt
		}
		return !revokedSince(c.policy.settingsPath, observedAt)
	}
	id, err := loadInstallID(c.policy.settingsPath, observedAt)
	if err != nil {
		return false
	}
	c.installID, c.idReady, c.permissionAt = id, true, observedAt
	return true
}

// loadInstallID loads or creates the persisted installation ID. It performs
// file I/O under the cross-process settings lock and touches no client state.
// An event observed before a recorded reset or disable is refused, so waiting
// for the lock cannot carry it across a revocation under a fresh ID.
func loadInstallID(path string, observedAt time.Time) (string, error) {
	var id string
	err := withSettingsLock(path, func() error {
		s, err := LoadSettings(path)
		if err != nil {
			return err
		}
		if s.Collection == CollectionDisabled {
			return errors.New("telemetry disabled")
		}
		revokedAt, err := readRevocation(path)
		if err != nil {
			return err
		}
		if !revokedAt.IsZero() && !revokedAt.Before(observedAt) {
			return errors.New("telemetry revoked after observation")
		}
		if s.InstallationID == "" {
			s.InstallationID = uuid.NewString()
			if err := SaveSettings(path, s); err != nil {
				return err
			}
		} else {
			revoked, err := installationIDRevoked(path, s.InstallationID)
			if err != nil {
				return err
			}
			if revoked {
				return errors.New("persisted telemetry installation ID was revoked")
			}
		}
		id = s.InstallationID
		return nil
	})
	return id, err
}

func (c *client) stillPermitted() bool {
	return permitted(c.policy, c.installID, c.permissionAt)
}

func permitted(p Policy, id string, since time.Time) bool {
	s, err := LoadSettings(p.settingsPath)
	if err != nil || s.Collection == CollectionDisabled || (!p.CI && s.InstallationID != id) {
		return false
	}
	// Reset and disable publish revocation before replacing settings. On
	// Windows an open settings file may prevent replacement.
	if revokedSince(p.settingsPath, since) {
		return false
	}
	revoked, err := installationIDRevoked(p.settingsPath, s.InstallationID)
	return err == nil && !revoked
}

// Shutdown delivers or spools queued events best-effort within timeout.
// It never writes output and never returns an error.
func Shutdown(timeout time.Duration) {
	activeMu.Lock()
	c := active
	active = nil
	activeMu.Unlock()
	if c == nil {
		return
	}
	deadline := time.Now().Add(timeout)
	delivery := time.NewTimer(timeout - min(timeout/4, 100*time.Millisecond))
	defer delivery.Stop()
	c.closeModels()
	select {
	case <-c.modelDone:
	case <-delivery.C:
		c.finishShutdown(deadline)
		return
	}
	c.stopping.Store(true)
	close(c.stop)
	select {
	case <-c.done:
	case <-delivery.C:
	}
	c.finishShutdown(deadline)
}

func (c *client) finishShutdown(deadline time.Time) {
	c.stopping.Store(true)
	c.cancel()
	if c.policy.CI || !spoolOnShutdown || !time.Now().Before(deadline) {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.savePending(deadline)
	}()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func (c *client) run(ctx context.Context) {
	defer close(c.done)
	defer c.cancel()
	c.claimSpool(ctx)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.stop:
			if !c.flush(ctx) && ctx.Err() == nil {
				c.discard()
			}
			return
		case <-ticker.C:
			if !c.flush(ctx) {
				if ctx.Err() == nil {
					c.discard()
				}
				return
			}
		}
	}
}

func (c *client) flush(ctx context.Context) bool {
	for ctx.Err() == nil {
		c.mu.Lock()
		next, ok := c.nextLocked()
		if !ok {
			c.mu.Unlock()
			return true
		}
		c.inFlight, c.inFlightAt = next.Body, next.At
		c.mu.Unlock()
		outcome := c.deliver(ctx, next.Body)
		c.mu.Lock()
		if outcome == retryDelivery && c.inFlight != nil && !c.policy.CI {
			c.retry = append(c.retry, next)
			if len(c.retry) > maxQueuedEvents {
				c.retry[0] = spoolEvent{}
				c.retry = c.retry[1:]
			}
		}
		c.inFlight = nil
		c.mu.Unlock()
		if outcome == deniedDelivery {
			return false
		}
	}
	return false
}

// nextLocked takes replayed events before newly queued ones.
func (c *client) nextLocked() (spoolEvent, bool) {
	if len(c.replay) > 0 {
		next := c.replay[0]
		c.replay[0] = spoolEvent{}
		c.replay = c.replay[1:]
		return next, true
	}
	if len(c.queue) == 0 {
		return spoolEvent{}, false
	}
	body := c.queue[0]
	c.queue[0] = nil
	c.queue = c.queue[1:]
	return spoolEvent{At: time.Now(), Body: body}, true
}

type deliveryOutcome int

const (
	terminalDelivery deliveryOutcome = iota
	retryDelivery
	deniedDelivery
)

// deliver retries once with the identical body, rechecking permission before each request.
func (c *client) deliver(ctx context.Context, body []byte) deliveryOutcome {
	for attempt := 0; attempt < maxAttempts && ctx.Err() == nil; attempt++ {
		requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, c.policy.endpoint.String(), bytes.NewReader(body))
		if err != nil {
			cancel()
			return terminalDelivery
		}
		req.Header.Set("Content-Type", "application/json")
		if !c.stillPermitted() {
			cancel()
			return deniedDelivery
		}
		resp, err := c.httpClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			cancel()
			if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode < 500 {
				return terminalDelivery
			}
		} else {
			cancel()
		}
	}
	return retryDelivery
}

var compiledSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileUsageSchema(schemaID, schemas.UsageTelemetrySchemaJSON)
})

var compiledModelSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileUsageSchema("https://microsoft.github.io/waza/schemas/usage-model-telemetry-1.1.schema.json",
		schemas.UsageModelTelemetrySchemaJSON)
})

func compileUsageSchema(id, raw string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(schemaloader.Offline{})
	if err := compiler.AddResource(id, doc); err != nil {
		return nil, err
	}
	return compiler.Compile(id)
}

// ValidateEvent checks a serialized event against its closed versioned contract.
func ValidateEvent(body []byte) error {
	if len(body) > MaxEventBytes {
		return fmt.Errorf("usage event exceeds %d bytes", MaxEventBytes)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return err
	}
	schema, err := compiledSchema()
	if fields, ok := doc.(map[string]any); ok {
		switch fields["schema_version"] {
		case "1.1":
			schema, err = compiledModelSchema()
		case "1.2":
			return schemas.ValidateUsageErrorTelemetryEvent(body)
		case "1.3":
			return schemas.ValidateUsageErrorTelemetry13Event(body)
		case "1.4":
			return schemas.ValidateUsageErrorTelemetry14Event(body)
		case "1.5":
			return schemas.ValidateUsageErrorTelemetry15Event(body)
		}
	}
	if err != nil {
		return err
	}
	return schema.Validate(doc)
}

var commandEnum = sync.OnceValue(func() map[string]bool {
	var doc struct {
		Defs struct {
			Command struct {
				Enum []string `json:"enum"`
			} `json:"command"`
		} `json:"$defs"`
	}
	allowed := map[string]bool{}
	if json.Unmarshal([]byte(schemas.UsageTelemetrySchemaJSON), &doc) == nil {
		for _, name := range doc.Defs.Command.Enum {
			allowed[name] = true
		}
	}
	return allowed
})

// CommandNames returns the approved command values from the contract.
func CommandNames() map[string]bool {
	out := map[string]bool{}
	for name := range commandEnum() {
		out[name] = true
	}
	return out
}

func canonicalCommand(command string) string {
	if command == "" {
		return "root"
	}
	if commandEnum()[command] {
		return command
	}
	return "unknown"
}

// DurationBucket maps a duration to an approved bucket.
func DurationBucket(d time.Duration) string {
	switch {
	case d < time.Second:
		return "lt_1s"
	case d < 10*time.Second:
		return "1s_10s"
	case d < time.Minute:
		return "10s_1m"
	case d < 10*time.Minute:
		return "1m_10m"
	case d < time.Hour:
		return "10m_1h"
	}
	return "ge_1h"
}

// CountBucket maps a count to an approved bucket.
func CountBucket(n int) string {
	switch {
	case n <= 0:
		return "0"
	case n == 1:
		return "1"
	case n <= 5:
		return "2_5"
	case n <= 20:
		return "6_20"
	case n <= 100:
		return "21_100"
	}
	return "gt_100"
}

func normalizeVersion(raw string) string {
	if raw == "" || raw == "dev" {
		return "dev"
	}
	v, err := semver.NewVersion(raw)
	if err != nil || v.Major() > 9999 || v.Minor() > 9999 || v.Patch() > 9999 {
		return "other"
	}
	return fmt.Sprintf("%d.%d.%d", v.Major(), v.Minor(), v.Patch())
}

func enumOr(value, fallback string, allowed ...string) string {
	for _, a := range allowed {
		if value == a {
			return value
		}
	}
	return fallback
}
