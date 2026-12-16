package runnerunit

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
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

// observeHeartbeat returns a wait that blocks until the service's journal has
// committed a heartbeat. Timer granularity makes any fixed sleep insufficient,
// notably on Windows. When not required, the wait returns immediately.
func observeHeartbeat(t *testing.T, service *Service, required bool) func() {
	t.Helper()
	if !required {
		return func() {}
	}
	heartbeat := make(chan struct{})
	var observed sync.Once
	service.lifecycleAppended = func(event executionlifecycle.Event) {
		if event.Event == executionlifecycle.Heartbeat {
			observed.Do(func() { close(heartbeat) })
		}
	}
	return func() {
		select {
		case <-heartbeat:
		case <-time.After(10 * time.Second):
			t.Error("no heartbeat was committed before execution")
		}
	}
}

func TestSubmitRecordsOwnerLifecycle(t *testing.T) {
	previous := runtimeShutdownBound
	runtimeShutdownBound = 20 * time.Millisecond
	t.Cleanup(func() { runtimeShutdownBound = previous })
	cases := []struct {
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
	}{
		{name: "completed", state: "succeeded", cancellation: "none"},
		{name: "caller cancellation", mode: "canceled", cancel: true, state: "cancelled", cancellation: "acknowledged", reason: "caller", retry: true, partial: true}, //nolint:misspell // wire value
		{name: "deadline", mode: "timeout", timeoutMS: 30, state: "timed_out", cancellation: "acknowledged", reason: "deadline", retry: true, partial: true, deadline: true},
		// The shutdown bound surfaces as a timeout terminal before the
		// execution deadline; the journal keeps only the forced stop.
		{name: "forced without request", hang: true, state: "timed_out", cancellation: "forced", retry: true, partial: true},
		{name: "forced", mode: "canceled", cancel: true, hang: true, state: "timed_out", cancellation: "forced", reason: "caller", retry: true, partial: true},
		{name: "native hard stop", mode: "canceled", cancel: true, native: true, state: "cancelled", cancellation: "forced", reason: "caller", retry: true, partial: true}, //nolint:misspell // wire value
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := submissionBackend(t)
			request := fixture(t)
			if tc.timeoutMS != 0 {
				request.TimeoutMS = tc.timeoutMS
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			service := NewService(nil)
			service.heartbeat = 2 * time.Millisecond
			// Deadline cancellation journals its own events; waiting for a
			// heartbeat there would race the 30ms deadline.
			awaitHeartbeat := observeHeartbeat(t, service, !tc.deadline)
			service.dispatch = func(ctx context.Context, report Report, input *admitted) Report {
				awaitHeartbeat()
				report.Mode = "mock"
				base := &instrumented{AgentEngine: execution.NewMockEngine(input.spec.Config.ModelID), mode: tc.mode}
				var engine execution.AgentEngine = base
				if tc.hang {
					engine = &hangingShutdown{base}
				}
				if tc.native {
					engine = &nativePending{instrumented: base}
				}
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
				lifecycle.DeadlineAt == nil || lifecycle.HeartbeatIntervalMS != 2 || lifecycle.Events < 3 {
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
