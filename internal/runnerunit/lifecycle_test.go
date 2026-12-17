package runnerunit

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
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

// heartbeatWait configures service's interval and returns the pre-execution
// wait. The deadline case skips it: a slow write would spend its deadline.
func (tc ownerLifecycleCase) heartbeatWait(t *testing.T, service *Service) func() {
	t.Helper()
	service.heartbeat = tc.heartbeat()
	if tc.deadline {
		return func() {}
	}
	return journaledHeartbeat(t, service)
}

// journaledHeartbeat returns a wait that blocks until service journals a
// heartbeat, bounded so a missing heartbeat fails instead of hanging.
func journaledHeartbeat(t *testing.T, service *Service) func() {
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
	return func() {
		select {
		case <-heartbeat:
		case <-time.After(10 * time.Second):
			t.Error("no heartbeat was journaled before execution")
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
		{name: "native hard stop", mode: "canceled", cancel: true, native: true, state: "cancelled", cancellation: "forced", reason: "caller", retry: true, partial: true}, //nolint:misspell // wire value
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Only a hanging Shutdown should hit the bound; a prompt one keeps
			// the production bound so a slow runner cannot force a stop.
			runtimeShutdownBound = previous
			if tc.hang {
				runtimeShutdownBound = 20 * time.Millisecond
			}
			backend := submissionBackend(t)
			request := fixture(t)
			if tc.timeoutMS != 0 {
				request.TimeoutMS = tc.timeoutMS
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			service := NewService(nil)
			// Wait for a journaled heartbeat instead of assuming one lands
			// within a fixed sleep; Windows timer granularity broke that.
			awaitHeartbeat := tc.heartbeatWait(t, service)
			service.dispatch = func(ctx context.Context, report Report, input *admitted) Report {
				awaitHeartbeat()
				report.Mode = "mock"
				engine := tc.engine(&instrumented{AgentEngine: execution.NewMockEngine(input.spec.Config.ModelID), mode: tc.mode})
				if tc.cancel {
					cancel()
				}
				return execute(ctx, report, input, engine)
			}
			result, err := service.Submit(ctx, submissionWire(t, request, nil), backend, SubmissionHooks{})
			if err != nil || result.Status != "completed" || result.LifecycleError() != nil {
				t.Fatalf("submission failed: %+v %v %v", result, err, result.LifecycleError())
			}
			lifecycle := lineageAttempt(t, backend, result).Lifecycle
			if lifecycle.State != tc.state || lifecycle.Observation != "recorded" || lifecycle.Cancellation != tc.cancellation ||
				lifecycle.CancellationReason != tc.reason || lifecycle.Retry.Eligible != tc.retry || lifecycle.Partial != tc.partial || lifecycle.DeadlineExceeded != tc.deadline ||
				lifecycle.DeadlineAt == nil || lifecycle.HeartbeatIntervalMS != tc.heartbeat().Milliseconds() || lifecycle.Events < 3 {
				t.Fatalf("lifecycle %+v", lifecycle)
			}
		})
	}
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
	if err := recorder.close(executionlifecycle.DefaultWriteBound); err != nil {
		t.Fatal(err)
	}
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
	if waited > 200*time.Millisecond {
		t.Fatalf("lifecycle recording delayed execution by %s", waited)
	}
	if err := recorder.close(10 * time.Millisecond); !errors.Is(err, executionlifecycle.ErrWriteStalled) {
		t.Fatalf("stalled recording was not reported: %v", err)
	}
}
