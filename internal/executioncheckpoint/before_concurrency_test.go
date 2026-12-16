package executioncheckpoint

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/artifactmanifest"
	"github.com/microsoft/waza/internal/executionledger"
)

// packageDeadlineContext reserves half the remaining package test budget so
// the CI job can report a stall before its outer timeout. Without -timeout
// the waits are bounded only by t.Context.
func packageDeadlineContext(t *testing.T) (context.Context, context.CancelFunc) {
	deadline, ok := t.Deadline()
	if !ok {
		return context.WithCancel(t.Context())
	}
	return context.WithDeadline(t.Context(), creatorWaitDeadline(time.Now(), deadline))
}

func creatorWaitDeadline(now, packageDeadline time.Time) time.Time {
	return packageDeadline.Add(-max(0, packageDeadline.Sub(now)/2))
}

func TestCreatorWaitDeadlineReservesCIHeadroom(t *testing.T) {
	now := time.Unix(0, 0)
	for _, tt := range []struct {
		name        string
		budget      time.Duration
		wantReserve time.Duration
	}{
		{"Windows shard", 30 * time.Minute, 15 * time.Minute},
		{"Go integration job", 40 * time.Minute, 20 * time.Minute},
		{"near package timeout", time.Minute, 30 * time.Second},
		{"expired package deadline", -time.Minute, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			packageDeadline := now.Add(tt.budget)
			if got := packageDeadline.Sub(creatorWaitDeadline(now, packageDeadline)); got != tt.wantReserve {
				t.Fatalf("reserved %v, want %v", got, tt.wantReserve)
			}
		})
	}
}

// startContendedCreatorMutation runs mutate concurrently and returns once the
// ledger reports that operation's creator-gate acquisition failed because the
// gate is held, just before it falls back to a blocking lock. The returned
// channel yields mutate's result after the gate is released.
func startContendedCreatorMutation(ctx context.Context, t *testing.T, ledger *executionledger.Ledger,
	operation string, mutate func() error,
) <-chan error {
	t.Helper()
	contended, mutated := make(chan string, 1), make(chan error, 1)
	ledger.SetCreatorGateContendedHookForTesting(func(got string) {
		select {
		case contended <- got:
		default:
		}
	})
	go func() { mutated <- mutate() }()
	if err := waitForCreatorContention(ctx, operation, contended, mutated); err != nil {
		t.Fatalf("%s: %v", t.Name(), err)
	}
	return mutated
}

func waitForCreatorContention(ctx context.Context, operation string, contended <-chan string, mutated <-chan error) error {
	var result error
	select {
	case got := <-contended:
		if got != operation {
			result = fmt.Errorf("creator gate contended by %s, want %s", got, operation)
		}
	case err := <-mutated:
		if err == nil {
			result = errors.New("creator mutation escaped blocked publication gate")
		} else {
			result = fmt.Errorf("creator mutation escaped blocked publication gate: %w", err)
		}
	case <-ctx.Done():
	}
	// A ready contender channel must not mask cancellation. Keep this
	// diagnostic distinct from the retired polling signature in CI Doctor.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("creator %s contender did not report the contended mutation gate before the package deadline: %w",
			operation, err)
	}
	return result
}

func TestWaitForCreatorContentionDeadlineTakesPrecedence(t *testing.T) {
	const operation = "Distinct"
	for _, ready := range []string{"none", "contention", "mutation"} {
		t.Run(ready, func(t *testing.T) {
			contended, mutated := make(chan string, 1), make(chan error, 1)
			switch ready {
			case "contention":
				contended <- operation
			case "mutation":
				mutated <- nil
			}
			ctx, cancel := context.WithDeadline(t.Context(), time.Time{})
			defer cancel()
			err := waitForCreatorContention(ctx, operation, contended, mutated)
			const want = "creator Distinct contender did not report the contended mutation gate before the package deadline: context deadline exceeded"
			if !errors.Is(err, context.DeadlineExceeded) || err.Error() != want {
				t.Fatalf("got %v, want %q wrapping context.DeadlineExceeded", err, want)
			}
		})
	}
}

type cancelOnError context.CancelFunc

func (cancel cancelOnError) Error() string {
	cancel()
	return "mutation failed"
}

func TestWaitForCreatorContentionCancellationAfterMutationIsReady(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mutated := make(chan error, 1)
	mutated <- cancelOnError(cancel)
	// Only mutated is ready at selection time; formatting its error cancels ctx.
	if err := waitForCreatorContention(ctx, "Complete", nil, mutated); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled rather than an escaped mutation", err)
	}
}

func TestBeforePublicationSerializesConcurrentCreatorMutations(t *testing.T) {
	for _, operation := range []string{"dispatch", "complete"} {
		t.Run(operation, func(t *testing.T) {
			checkpoint, backend, ledger, creator, manifest, terminal := beforeCheckpointSource(t)
			publishCheckpointSource(t, backend, manifest, terminal)
			digest := artifactmanifest.Hash(manifest)
			if _, err := artifactmanifest.NewStore(backend).Finalize(t.Context(), digest); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := packageDeadlineContext(t)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			fault := &checkpointFaultBackend{Backend: backend, afterRead: func() {
				close(entered)
				<-release
			}}
			publication := make(chan error, 1)
			request := readFixture(t, "../../examples/runner/unit.json")
			go func() {
				_, err := PublishBefore(ctx, fault, ledger, creator,
					request, checkpoint.Compatibility.RunnerRevision)
				publication <- err
			}()
			select {
			case <-entered:
			case err := <-publication:
				t.Fatalf("publication did not enter immutable Put: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			copy := creator
			mutated := startContendedCreatorMutation(ctx, t, ledger, map[string]string{
				"dispatch": "Distinct", "complete": "Complete",
			}[operation], func() error {
				if operation == "dispatch" {
					_, err := ledger.Distinct(ctx, copy)
					return err
				}
				_, err := ledger.Complete(ctx, copy, digest)
				return err
			})
			if operation == "dispatch" {
				if started, err := ledger.HasDistinctDecision(ctx, checkpoint.ExecutionID); err != nil || started {
					t.Fatalf("dispatch became visible while Put was blocked: started=%v %v", started, err)
				}
			} else if _, err := ledger.ReadCompletion(ctx, checkpoint.ExecutionID); !errors.Is(err, artifactmanifest.ErrMissing) {
				t.Fatalf("completion became visible while Put was blocked: %v", err)
			}
			select {
			case err := <-mutated:
				t.Fatalf("creator mutation escaped blocked publication gate: %v", err)
			default:
			}
			once.Do(func() { close(release) })
			for _, done := range []<-chan error{publication, mutated} {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if stored, err := PublishBefore(ctx, backend, ledger, creator,
				readFixture(t, "../../examples/runner/unit.json"), checkpoint.Compatibility.RunnerRevision); stored != "" || err == nil {
				t.Fatalf("mutation permitted subsequent before publication: %s %v", stored, err)
			}
		})
	}
}
