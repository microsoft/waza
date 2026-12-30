package runnerunit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/microsoft/waza/internal/artifactmanifest"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/executionattempt"
	"github.com/microsoft/waza/internal/executionledger"
	"github.com/microsoft/waza/internal/executionlifecycle"
	"github.com/microsoft/waza/internal/runnercontract"
	"github.com/microsoft/waza/internal/runnerterminal"
	"github.com/stretchr/testify/require"
)

type hangingShutdown struct{ *instrumented }

// nativePending models the admitted native runtime with an RPC that is still
// pending when cancellation hard-stops its transport; shutdown then returns
// promptly.
type nativePending struct {
	*instrumented
	stops atomic.Int32
}

func (e *nativePending) ForceStopRunnerText() bool {
	e.stops.Add(1)
	return true
}

func (e *hangingShutdown) Shutdown(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func lineageAttempt(t *testing.T, backend artifactmanifest.Backend, result Submission) executionledger.LineageAttempt {
	t.Helper()
	ledger, err := executionledger.New(backend)
	if err != nil {
		t.Fatal(err)
	}
	lineage, err := ledger.Lineage(context.Background(), result.Reservation.Logical, executionledger.LineageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range lineage.Attempts {
		if attempt.ExecutionID == result.Reservation.ExecutionID {
			return attempt
		}
	}
	t.Fatalf("attempt %s missing from lineage", result.Reservation.ExecutionID)
	return executionledger.LineageAttempt{}
}

type ownerLifecycleCase struct {
	name         string
	mode         string
	timeoutMS    int
	cancel       bool
	hang         bool
	native       bool
	state        string
	cancellation string
	reason       string
	retry        bool
	partial      bool
	deadline     bool
	stall        bool
}

func (tc ownerLifecycleCase) engine(base *instrumented) execution.AgentEngine {
	switch {
	case tc.hang:
		return &hangingShutdown{base}
	case tc.native:
		return &nativePending{instrumented: base}
	}
	return base
}

// heartbeat outlasts one journal commit plus execution, so exactly one
// heartbeat lands before execution and none queue behind the terminal events
// while submission publishes. The deadline case's interval exceeds its
// deadline, so it can pass only by never waiting for a heartbeat.
func (tc ownerLifecycleCase) heartbeat() time.Duration {
	if tc.deadline {
		return time.Minute
	}
	return time.Second
}

func (tc ownerLifecycleCase) heartbeatWait(t *testing.T, service *Service, store *lifecycleSubmissionStore) func(context.Context) {
	t.Helper()
	service.heartbeat = tc.heartbeat()
	if tc.deadline {
		return func(context.Context) {}
	}
	if tc.stall {
		// Exercise forced shutdown with the heartbeat write in flight, not
		// after a commit that the journal cannot report.
		return func(ctx context.Context) {
			select {
			case <-store.entered:
			case <-ctx.Done():
				t.Errorf("heartbeat write never entered its stall: %v", ctx.Err())
			}
		}
	}
	return journaledHeartbeat(t, service)
}

// journaledHeartbeat returns a wait that blocks until service journals a
// heartbeat, bounded so a missing heartbeat fails instead of hanging.
func journaledHeartbeat(t *testing.T, service *Service) func(context.Context) {
	t.Helper()
	heartbeat := make(chan struct{}, 1)
	service.lifecycleAppended = func(event executionlifecycle.Event) {
		if event.Event != executionlifecycle.Heartbeat {
			return
		}
		select {
		case heartbeat <- struct{}{}:
		default:
		}
	}
	return func(ctx context.Context) {
		select {
		case <-heartbeat:
		case <-ctx.Done():
			t.Errorf("no heartbeat was journaled before execution: %v", ctx.Err())
		}
	}
}

func TestSubmitRecordsOwnerLifecycle(t *testing.T) {
	previous := runtimeShutdownBound
	t.Cleanup(func() { runtimeShutdownBound = previous })
	cases := []ownerLifecycleCase{
		{name: "completed", state: "succeeded", cancellation: "none"},
		{name: "caller cancellation", mode: "canceled", cancel: true, state: "cancelled", cancellation: "acknowledged", reason: "caller", retry: true, partial: true}, //nolint:misspell // wire value
		// The request deadline also bounds reservation, so it must outlast
		// slow storage; the engine then blocks until the deadline fires.
		// Its heartbeat outlasts the deadline, so it also controls that the
		// case never waits for one.
		{name: "deadline", mode: "timeout", timeoutMS: 2000, state: "timed_out", cancellation: "acknowledged", reason: "deadline", retry: true, partial: true, deadline: true},
		// The shutdown bound surfaces as a timeout terminal before the
		// execution deadline; the journal keeps only the forced stop.
		{name: "forced without request", hang: true, state: "timed_out", cancellation: "forced", retry: true, partial: true},
		{name: "forced", mode: "canceled", cancel: true, hang: true, state: "timed_out", cancellation: "forced", reason: "caller", retry: true, partial: true},
		{name: "forced with stalled heartbeat", mode: "canceled", cancel: true, hang: true, stall: true},
		{name: "native hard stop", mode: "canceled", cancel: true, native: true, state: "cancelled", cancellation: "forced", reason: "caller", retry: true, partial: true}, //nolint:misspell // wire value
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Only a hanging Shutdown should hit the bound; a prompt one keeps
				// the production bound so a slow runner cannot force a stop.
				runtimeShutdownBound = previous
				if tc.hang {
					runtimeShutdownBound = 20 * time.Millisecond
				}
				backend, store := newLifecycleSubmissionBackend(t, tc.stall)
				defer close(store.release)
				request := fixture(t)
				if tc.timeoutMS != 0 {
					request.TimeoutMS = tc.timeoutMS
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				service := NewService(nil)
				awaitHeartbeat := tc.heartbeatWait(t, service, store)
				service.dispatch = func(ctx context.Context, report Report, input *admitted) Report {
					awaitHeartbeat(ctx)
					report.Mode = "mock"
					engine := tc.engine(&instrumented{AgentEngine: execution.NewMockEngine(input.spec.Config.ModelID), mode: tc.mode})
					if tc.cancel {
						cancel()
					}
					return execute(ctx, report, input, engine)
				}
				result, err := service.Submit(ctx, submissionWire(t, request, nil), backend, SubmissionHooks{})
				if err != nil || result.Status != "completed" {
					t.Fatalf("submission failed: %+v %v %v", result, err, result.LifecycleError())
				}
				lifecycle := lineageAttempt(t, backend, result).Lifecycle
				if tc.stall {
					assertStalledHeartbeat(t, result, lifecycle)
					return
				}
				require.NoError(t, result.LifecycleError())
				if lifecycle.State != tc.state || lifecycle.Observation != "recorded" || lifecycle.Cancellation != tc.cancellation ||
					lifecycle.CancellationReason != tc.reason || lifecycle.Retry.Eligible != tc.retry || lifecycle.Partial != tc.partial || lifecycle.DeadlineExceeded != tc.deadline ||
					lifecycle.DeadlineAt == nil || lifecycle.HeartbeatIntervalMS != tc.heartbeat().Milliseconds() || lifecycle.Events < 3 {
					t.Fatalf("lifecycle %+v", lifecycle)
				}
			})
		})
	}
}

func TestSubmissionShutdownBoundCoversFinalization(t *testing.T) {
	minimum := defaultRuntimeShutdownBound +
		lifecycleShutdownWrites*executionlifecycle.DefaultWriteBound +
		publicationShutdownBound + terminalDeliveryBound
	if SubmissionShutdownBound < minimum {
		t.Fatalf("submission shutdown bound %s is shorter than finalization budget %s",
			SubmissionShutdownBound, minimum)
	}
}

func assertStalledHeartbeat(t *testing.T, result Submission, lifecycle executionlifecycle.Lifecycle) {
	t.Helper()
	if result.Terminal == nil || result.Terminal.Outcome != runnerterminal.Timeout ||
		result.ExitCode != 4 || result.EngineCalls != 1 || result.Completion == nil {
		t.Fatalf("stalled heartbeat changed the published terminal: %+v", result)
	}
	err := result.LifecycleError()
	if !errors.Is(err, executionlifecycle.ErrWriteStalled) ||
		!strings.HasPrefix(err.Error(), "recording lifecycle heartbeat event:") {
		t.Fatalf("heartbeat did not exceed its journal write bound: %v", err)
	}
	if lifecycle.Events != 1 || lifecycle.Observation != "recorded" || lifecycle.State != "timed_out" ||
		lifecycle.Cancellation != "acknowledged" || !lifecycle.Retry.Eligible || !lifecycle.Partial {
		t.Fatalf("stalled heartbeat lineage did not fall back to the published terminal: %+v", lifecycle)
	}
}

type lifecycleSubmissionStore struct {
	mu      sync.Mutex
	blobs   map[string][]byte
	stall   bool
	delay   time.Duration
	entered chan struct{}
	release chan struct{}
}

func newLifecycleSubmissionBackend(t *testing.T, stall bool) (*artifactmanifest.Azure, *lifecycleSubmissionStore) {
	t.Helper()
	store := &lifecycleSubmissionStore{blobs: make(map[string][]byte), stall: stall,
		entered: make(chan struct{}), release: make(chan struct{})}
	backend, err := artifactmanifest.NewAzure("https://offline.invalid/container", recorderCredential{}, &container.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: store, Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return backend, store
}

func (s *lifecycleSubmissionStore) Do(request *http.Request) (*http.Response, error) {
	key := strings.TrimPrefix(request.URL.Path, "/container/")
	header := http.Header{"Etag": {`"test"`}}
	respond := func(status int, data []byte) (*http.Response, error) {
		header.Set("Content-Length", strconv.Itoa(len(data)))
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(bytes.NewReader(data)),
			ContentLength: int64(len(data)), Request: request}, nil
	}
	switch request.Method {
	case http.MethodPut:
		if request.Header.Get("If-None-Match") != "*" {
			return nil, errors.New("test blob write omitted the no-replace condition")
		}
		data, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(key, artifactmanifest.DiagnosticsNamespaceV1+"-") {
			if err := s.beforeJournalWrite(request.Context(), data); err != nil {
				return nil, err
			}
		}

		s.mu.Lock()
		defer s.mu.Unlock()
		if _, exists := s.blobs[key]; exists {
			header.Set("X-Ms-Error-Code", "ConditionNotMet")
			return respond(http.StatusPreconditionFailed, nil)
		}
		s.blobs[key] = data
		return respond(http.StatusCreated, nil)
	case http.MethodGet:
		s.mu.Lock()
		defer s.mu.Unlock()
		if query := request.URL.Query(); query.Get("comp") == "list" {
			var listing strings.Builder
			listing.WriteString("<EnumerationResults><Blobs>")
			for name := range s.blobs {
				if strings.HasPrefix(name, query.Get("prefix")) {
					fmt.Fprintf(&listing, "<Blob><Name>%s</Name></Blob>", name)
				}
			}
			listing.WriteString("</Blobs><NextMarker></NextMarker></EnumerationResults>")
			return respond(http.StatusOK, []byte(listing.String()))
		}
		if data, ok := s.blobs[key]; ok {
			header.Set("X-Ms-Blob-Type", "BlockBlob")
			return respond(http.StatusOK, data)
		}
		header.Set("X-Ms-Error-Code", "BlobNotFound")
		return respond(http.StatusNotFound, nil)
	default:
		return nil, fmt.Errorf("unexpected Azure request: %s %s", request.Method, request.URL.Path)
	}
}

func (s *lifecycleSubmissionStore) beforeJournalWrite(ctx context.Context, data []byte) error {
	if s.stall && bytes.Contains(data, []byte(`"event":"heartbeat"`)) {
		close(s.entered)
		<-s.release
		return context.DeadlineExceeded
	}
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func TestLifecycleJournalFailureKeepsOutcome(t *testing.T) {
	backend, err := artifactmanifest.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	execID, _ := executionattempt.NewExecutionID()
	decisionID, _ := executionattempt.NewDecisionID()
	scope, err := executionlifecycle.Scope(execID, artifactmanifest.Hash([]byte("reservation")), decisionID)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := executionlifecycle.Open(backend, scope, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := Report{Status: "completed", Calls: 1, Diagnostics: []runnercontract.Diagnostic{}}
	recorder := newLifecycleRecorder(ctx, journal)
	got := trackLifecycle(ctx, recorder, time.Millisecond, func(context.Context) Report {
		return want
	})
	finishLifecycle(recorder, runnerterminal.Success)
	recorder.close()
	// The provider write itself must fail; an admission rejection would hide
	// a broken journal behind an invalid-input error.
	failure := journal.Err()
	if got.Status != want.Status || got.Calls != want.Calls || failure == nil ||
		errors.Is(failure, artifactmanifest.ErrInvalid) || errors.Is(failure, executionlifecycle.ErrUnauthorized) ||
		!strings.Contains(failure.Error(), "recording lifecycle started event") {
		t.Fatalf("journal failure changed outcome or was not a write failure: %+v %v", got, failure)
	}
}

// A nil Append result is not a commit: a nil journal, like a heartbeat
// skipped near capacity, returns nil without writing.
func TestLifecycleObserverSeesOnlyCommittedEvents(t *testing.T) {
	observed := 0
	recorder := &lifecycleRecorder{ctx: context.Background(), appended: func(executionlifecycle.Event) { observed++ }}
	recorder.append(executionlifecycle.Event{Event: executionlifecycle.Heartbeat, At: time.Now()})
	if observed != 0 {
		t.Fatalf("observer reported %d uncommitted events", observed)
	}
}

// heldAfterFuncs closes Done on cancel but runs AfterFunc callbacks only on
// release, like the budget attempt context, which runs them after unlocking.
type heldAfterFuncs struct {
	context.Context
	mu   sync.Mutex
	held []func()
}

func (c *heldAfterFuncs) AfterFunc(f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = append(c.held, f)
	return func() bool { return false }
}

// Value hides the embedded cancel context, so stdlib AfterFunc uses the
// AfterFunc method above rather than registering with it directly.
func (c *heldAfterFuncs) Value(any) any { return nil }

func (c *heldAfterFuncs) release() {
	c.mu.Lock()
	held := c.held
	c.held = nil
	c.mu.Unlock()
	for _, f := range held {
		f()
	}
}

// stopsAtDisarm is canceled the moment its AfterFunc registration is
// disarmed, so the stop lands after the callback can no longer run.
type stopsAtDisarm struct {
	context.Context
	disarmed atomic.Bool
}

func (c *stopsAtDisarm) AfterFunc(func()) func() bool {
	return func() bool { return !c.disarmed.Swap(true) }
}

func (c *stopsAtDisarm) Value(any) any { return nil }

func (c *stopsAtDisarm) Err() error {
	if c.disarmed.Load() {
		return context.Canceled
	}
	return nil
}

func TestLifecycleRecordsStopObservedBeforeItsCallback(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	ctx := &heldAfterFuncs{Context: parent}
	// Late callbacks must not record the request a second time.
	committed := trackCommitted(t, ctx, cancel, ctx.release)
	want := []string{"started:", "cancel_requested:caller", "cancel_acknowledged:", "finished:"}
	if !slices.Equal(committed, want) {
		t.Fatalf("journal committed %v, want %v", committed, want)
	}
}

func TestLifecycleIgnoresStopAfterDisarm(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	ctx := &stopsAtDisarm{Context: parent}
	committed := trackCommitted(t, ctx, func() {}, func() {})
	want := []string{"started:", "finished:"}
	if !slices.Equal(committed, want) {
		t.Fatalf("journal committed %v, want %v", committed, want)
	}
}

// trackCommitted tracks one run on ctx, calling during inside it and after
// once tracking returns, and returns the events the journal committed.
func trackCommitted(t *testing.T, ctx context.Context, during, after func()) []string {
	t.Helper()
	backend, err := artifactmanifest.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.Close() })
	execID, _ := executionattempt.NewExecutionID()
	decisionID, _ := executionattempt.NewDecisionID()
	scope, err := executionlifecycle.Scope(execID, artifactmanifest.Hash([]byte("reservation")), decisionID)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := executionlifecycle.Open(backend, scope, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	var committed []string
	recorder := newLifecycleRecorder(ctx, journal)
	recorder.appended = func(event executionlifecycle.Event) {
		committed = append(committed, string(event.Event)+":"+event.Reason)
	}
	trackLifecycle(ctx, recorder, time.Minute, func(context.Context) Report {
		during()
		return Report{Status: "completed"}
	})
	after()
	finishLifecycle(recorder, runnerterminal.Canceled)
	recorder.close()
	if err := journal.Err(); err != nil {
		t.Fatal(err)
	}
	return committed
}

type recorderCredential struct{}

func (recorderCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "offline", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

// stalledWrites is an Azure container whose creates ignore their context and
// block until release is closed; reads find nothing.
type stalledWrites struct{ release chan struct{} }

func (b stalledWrites) Do(request *http.Request) (*http.Response, error) {
	header := http.Header{"Etag": {`"test"`}, "Content-Length": {"0"}}
	status := http.StatusNotFound
	if request.Method == http.MethodPut {
		<-b.release
		status = http.StatusCreated
	} else {
		header.Set("X-Ms-Error-Code", "BlobNotFound")
	}
	return &http.Response{StatusCode: status, Header: header, Body: http.NoBody, Request: request}, nil
}

func TestLifecycleRecordingDoesNotConsumeExecutionDeadline(t *testing.T) {
	synctest.Test(t, testLifecycleRecordingDoesNotConsumeExecutionDeadline)
}

func testLifecycleRecordingDoesNotConsumeExecutionDeadline(t *testing.T) {
	t.Helper()
	fake := stalledWrites{release: make(chan struct{})}
	backend, err := artifactmanifest.NewAzure("https://offline.invalid/container", recorderCredential{}, &container.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: fake, Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	execID, _ := executionattempt.NewExecutionID()
	decisionID, _ := executionattempt.NewDecisionID()
	scope, err := executionlifecycle.Scope(execID, artifactmanifest.Hash([]byte("reservation")), decisionID)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := executionlifecycle.Open(backend, scope, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(fake.release)
		if err := journal.Wait(executionlifecycle.DefaultWriteBound); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	begin := time.Now()
	var waited time.Duration
	recorder := newLifecycleRecorder(ctx, journal)
	trackLifecycle(ctx, recorder, time.Millisecond, func(ctx context.Context) Report {
		waited = time.Since(begin)
		if err := ctx.Err(); err != nil {
			t.Errorf("execution started without its deadline: %v", err)
		}
		return Report{Status: "completed"}
	})
	finishLifecycle(recorder, runnerterminal.Success)
	if waited != 0 {
		t.Fatalf("lifecycle recording delayed execution by %s", waited)
	}
	recorder.close()
	if err := journal.Err(); !errors.Is(err, executionlifecycle.ErrWriteStalled) {
		t.Fatalf("stalled recording was not reported: %v", err)
	}
}
