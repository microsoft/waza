package executioncheckpoint

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/microsoft/waza/internal/artifactmanifest"
	"github.com/microsoft/waza/internal/executionledger"
)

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
	select {
	case got := <-contended:
		if got != operation {
			t.Fatalf("creator gate contended by %s, want %s", got, operation)
		}
	case err := <-mutated:
		t.Fatalf("creator mutation escaped blocked publication gate: %v", err)
	case <-ctx.Done():
		t.Fatalf("creator %s contender never reached the blocked mutation gate: %v", operation, ctx.Err())
	}
	return mutated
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
			// Waits are event-driven with no per-wait deadline, so scheduler delay
			// cannot fail the test; a stuck wait is caught by go test -timeout.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			fault := &checkpointFaultBackend{Backend: backend, afterRead: func() {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
				}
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
