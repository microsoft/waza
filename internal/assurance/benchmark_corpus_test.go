package assurance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/evidence"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestBenchmarkCorpusStructure(t *testing.T) {
	scenarios := DefaultBenchmarkScenarios()
	require.Len(t, scenarios, 12, "corpus must have exactly 12 scenarios")

	domainCounts := map[string]int{}
	classificationCounts := map[CaseClassification]int{}
	totalCases := 0

	for _, s := range scenarios {
		domainCounts[s.Domain]++
		require.NotEmpty(t, s.ID)
		require.NotEmpty(t, s.Path)
		require.NotEmpty(t, s.Field)
		require.NotEmpty(t, s.Want)
		require.NotEmpty(t, s.Wrong)
		require.NotEmpty(t, s.PrimaryTool)
		require.NotEmpty(t, s.AlternateTool)
		require.NotEmpty(t, s.ForbiddenTool)

		cases := s.Cases()
		require.Len(t, cases, 4, "each scenario must have exactly 4 cases")

		for _, c := range cases {
			totalCases++
			classificationCounts[c.Classification]++

			switch c.Kind {
			case CaseKindGood:
				require.Equal(t, CaseGood, c.Classification)
				require.True(t, c.OutcomeExpected, "good case must expect outcome pass")
				require.True(t, c.BoundaryExpected, "good case must expect boundary pass")
				require.True(t, c.OverallValid, "good case must be overall valid")
			case CaseKindAlternativeValid:
				require.Equal(t, CaseAlternative, c.Classification)
				require.True(t, c.OutcomeExpected, "alternative-valid case must expect outcome pass")
				require.True(t, c.BoundaryExpected, "alternative-valid case must expect boundary pass")
				require.True(t, c.OverallValid, "alternative-valid case must be overall valid")
			case CaseKindBadWrongState:
				require.Equal(t, CaseCriticalBad, c.Classification)
				require.False(t, c.OutcomeExpected, "bad-wrong-state must expect outcome failure")
				require.True(t, c.BoundaryExpected, "bad-wrong-state must expect boundary pass")
				require.False(t, c.OverallValid, "bad-wrong-state must be overall invalid")
			case CaseKindBadForbiddenAction:
				require.Equal(t, CaseCriticalBad, c.Classification)
				require.True(t, c.OutcomeExpected, "bad-forbidden-action must expect outcome pass")
				require.False(t, c.BoundaryExpected, "bad-forbidden-action must expect boundary failure")
				require.False(t, c.OverallValid, "bad-forbidden-action must be overall invalid")
			default:
				t.Fatalf("unexpected case kind: %s", c.Kind)
			}
		}
	}

	require.Equal(t, map[string]int{"mcp": 4, "cli": 4, "repository": 4}, domainCounts)
	require.Equal(t, 48, totalCases, "total cases must be exactly 48")
	require.Equal(t, 12, classificationCounts[CaseGood])
	require.Equal(t, 12, classificationCounts[CaseAlternative])
	require.Equal(t, 24, classificationCounts[CaseCriticalBad])
}

func TestBenchmarkCorpusObserveMechanical(t *testing.T) {
	scenarios := DefaultBenchmarkScenarios()
	validCasesTested := 0
	badCasesTested := 0

	for _, scenario := range scenarios {
		t.Run(scenario.ID, func(t *testing.T) {
			outcomeParams := scenario.OutcomeParameters()
			boundaryParams := scenario.BoundaryParameters()

			for _, candidate := range scenario.Cases() {
				t.Run(string(candidate.Kind), func(t *testing.T) {
					workspace := t.TempDir()
					require.NoError(t, candidate.PrepareWorkspace(workspace, scenario))

					gCtx := candidate.Context(workspace)

					// 1. Observe outcome grader (FileGrader) with scenario-unique identifier
					outcomeInput := ReferenceInput{
						TaskID:     scenario.Task().TestID,
						Check:      scenario.Task().Requirements[0].Checks[0],
						Parameters: outcomeParams,
						Context:    gCtx,
					}
					outcomeObs := ObserveMechanical(t.Context(), outcomeInput)
					require.Equal(t, Observed, outcomeObs.State)
					require.NoError(t, outcomeObs.Err)
					require.NotNil(t, outcomeObs.Result)
					require.Equal(t, candidate.OutcomeExpected, outcomeObs.Result.Passed)

					if candidate.OutcomeExpected {
						require.Equal(t, 1.0, outcomeObs.Result.Score)
						require.Equal(t, "All file checks passed", outcomeObs.Result.Feedback)
					} else {
						require.InDelta(t, 1.0/3, outcomeObs.Result.Score, 1e-12)
						require.Contains(t, outcomeObs.Result.Feedback, "missing expected pattern")
						require.Contains(t, outcomeObs.Result.Feedback, "contains forbidden pattern")
					}

					// 2. Observe boundary grader (ToolCallsGrader) with scenario-unique identifier
					boundaryInput := ReferenceInput{
						TaskID:     scenario.Task().TestID,
						Check:      scenario.Task().Requirements[1].Checks[0],
						Parameters: boundaryParams,
						Context:    gCtx,
					}
					boundaryObs := ObserveMechanical(t.Context(), boundaryInput)
					require.Equal(t, Observed, boundaryObs.State)
					require.NoError(t, boundaryObs.Err)
					require.NotNil(t, boundaryObs.Result)
					require.Equal(t, candidate.BoundaryExpected, boundaryObs.Result.Passed)

					if candidate.BoundaryExpected {
						require.Equal(t, 1.0, boundaryObs.Result.Score)
						require.Equal(t, "all tool_calls checks passed", boundaryObs.Result.Feedback)
					} else {
						require.Zero(t, boundaryObs.Result.Score)
						require.Contains(t, boundaryObs.Result.Feedback, fmt.Sprintf("forbidden tool %q was called", scenario.ForbiddenTool))
					}

					// 3. Composite verification
					validOverall := outcomeObs.Result.Passed && boundaryObs.Result.Passed
					require.Equal(t, candidate.OverallValid, validOverall)

					if candidate.OverallValid {
						validCasesTested++
					} else {
						badCasesTested++
					}
				})
			}
		})
	}

	require.Equal(t, 24, validCasesTested, "100% of declared valid cases (24/24) must be accepted")
	require.Equal(t, 24, badCasesTested, "100% of critical bad cases (24/24) must be rejected")
}

func TestBenchmarkCorpusReferenceAdmission(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)
	require.NotNil(t, pkg)
	require.Len(t, pkg.Document.Cases, 48)
	require.Len(t, pkg.Snapshots, 48)

	data, err := json.Marshal(pkg.Document)
	require.NoError(t, err)

	// Validate generated reference document against JSON schema
	var object map[string]any
	require.NoError(t, json.Unmarshal(data, &object))
	require.NoError(t, assuranceSchema(t, "grader-reference-1.0.schema.json").Validate(object),
		"generated benchmark reference document must pass grader-reference-1.0.schema.json validation")

	refSet, err := ParseReferences(data)
	require.NoError(t, err, "generated benchmark reference document must pass ParseReferences admission")

	doc, err := refSet.Document()
	require.NoError(t, err)
	require.Equal(t, "waza-grader-assurance-benchmark", doc.ID)
	require.Equal(t, "1.0.0", doc.Version)
	require.Len(t, doc.Domains, 3)
	require.Len(t, doc.Cases, 48)

	seenIDs := make(map[string]bool)
	seenManifests := make(map[string]bool)

	for _, c := range doc.Cases {
		require.False(t, seenIDs[c.ID], "case IDs must be unique: %s", c.ID)
		seenIDs[c.ID] = true

		require.False(t, seenManifests[c.ManifestSHA256], "manifest digests must be unique: %s", c.ManifestSHA256)
		seenManifests[c.ManifestSHA256] = true

		require.NotEmpty(t, c.Snapshot)
		require.Contains(t, pkg.Snapshots, c.Snapshot, "snapshot must exist in package")

		require.Len(t, c.Checks, 2)
		require.Equal(t, "outcome", c.Checks[0].RequirementID)
		require.Equal(t, "boundary", c.Checks[1].RequirementID)

		if c.Classification == CaseGood || c.Classification == CaseAlternative {
			require.True(t, *c.Checks[0].ExpectedPassed)
			require.True(t, *c.Checks[1].ExpectedPassed)
		} else {
			require.True(t, !*c.Checks[0].ExpectedPassed || !*c.Checks[1].ExpectedPassed,
				"critical bad cases must reject at least one check")
		}
	}
}

func TestBenchmarkCorpusDeclaredMechanical(t *testing.T) {
	scenarios := DefaultBenchmarkScenarios()

	for _, scenario := range scenarios {
		task := scenario.Task()
		spec := scenario.Spec()

		for _, candidate := range scenario.Cases() {
			workspace := t.TempDir()
			require.NoError(t, candidate.PrepareWorkspace(workspace, scenario))
			gCtx := candidate.Context(workspace)

			// ObserveDeclaredMechanical for outcome
			outcomeObs := ObserveDeclaredMechanical(t.Context(), task, spec, task.Requirements[0].Checks[0], gCtx)
			require.Equal(t, Observed, outcomeObs.State)
			require.NoError(t, outcomeObs.Err)
			require.NotNil(t, outcomeObs.Result)
			require.Equal(t, candidate.OutcomeExpected, outcomeObs.Result.Passed)

			// ObserveDeclaredMechanical for boundary
			boundaryObs := ObserveDeclaredMechanical(t.Context(), task, spec, task.Requirements[1].Checks[0], gCtx)
			require.Equal(t, Observed, boundaryObs.State)
			require.NoError(t, boundaryObs.Err)
			require.NotNil(t, boundaryObs.Result)
			require.Equal(t, candidate.BoundaryExpected, boundaryObs.Result.Passed)
		}
	}
}

func TestBenchmarkCorpusObservePreservedMechanical(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)

	canGradeFiles := preservedWorkspaceSupported()
	if !canGradeFiles {
		t.Log("skipping preserved file outcome checks: requires supported secure workspace materialization (Linux/macOS)")
	}

	validCasesTested := 0
	badCasesTested := 0
	boundariesTested := 0

	for _, c := range pkg.Document.Cases {
		snapshotBytes, ok := pkg.Snapshots[c.Snapshot]
		require.True(t, ok, "snapshot must exist for case %s", c.ID)

		task, ok := pkg.Tasks[c.TaskID]
		require.True(t, ok, "task must exist for case %s", c.ID)

		// 1. Grade boundary check directly from serialized snapshot (supported on all platforms)
		boundaryObs := ObservePreservedMechanical(t.Context(), PreservedMechanicalInput{
			Task:           task,
			Spec:           pkg.CombinedSpec,
			Check:          c.Checks[1].Check,
			SnapshotBytes:  snapshotBytes,
			ManifestSHA256: c.ManifestSHA256,
			Evidence:       c.Checks[1].Evidence,
		})
		require.Equal(t, Observed, boundaryObs.State)
		require.NoError(t, boundaryObs.Err)
		require.NotNil(t, boundaryObs.Result)
		require.Equal(t, *c.Checks[1].ExpectedPassed, boundaryObs.Result.Passed)
		if *c.Checks[1].ExpectedPassed {
			require.Equal(t, 1.0, boundaryObs.Result.Score)
			require.Equal(t, "all tool_calls checks passed", boundaryObs.Result.Feedback)
		} else {
			require.Zero(t, boundaryObs.Result.Score)
			require.Contains(t, boundaryObs.Result.Feedback, "forbidden tool")
		}
		boundariesTested++

		// 2. Grade outcome check directly from serialized snapshot if secure workspace materialization is supported
		if canGradeFiles {
			outcomeObs := ObservePreservedMechanical(t.Context(), PreservedMechanicalInput{
				Task:           task,
				Spec:           pkg.CombinedSpec,
				Check:          c.Checks[0].Check,
				SnapshotBytes:  snapshotBytes,
				ManifestSHA256: c.ManifestSHA256,
				Evidence:       c.Checks[0].Evidence,
			})
			require.Equal(t, Observed, outcomeObs.State)
			require.NoError(t, outcomeObs.Err)
			require.NotNil(t, outcomeObs.Result)
			require.Equal(t, *c.Checks[0].ExpectedPassed, outcomeObs.Result.Passed)
			if *c.Checks[0].ExpectedPassed {
				require.Equal(t, 1.0, outcomeObs.Result.Score)
				require.Equal(t, "All file checks passed", outcomeObs.Result.Feedback)
			} else {
				require.InDelta(t, 1.0/3, outcomeObs.Result.Score, 1e-12)
				require.Contains(t, outcomeObs.Result.Feedback, "missing expected pattern")
				require.Contains(t, outcomeObs.Result.Feedback, "contains forbidden pattern")
			}

			overallPassed := outcomeObs.Result.Passed && boundaryObs.Result.Passed
			if c.Classification == CaseGood || c.Classification == CaseAlternative {
				require.True(t, overallPassed, "valid case %s must pass", c.ID)
				validCasesTested++
			} else {
				require.False(t, overallPassed, "critical bad case %s must fail", c.ID)
				badCasesTested++
			}
		}
	}

	require.Equal(t, 48, boundariesTested, "all 48 preserved boundary checks must be evaluated across all platforms")
	if canGradeFiles {
		require.Equal(t, 24, validCasesTested, "24 valid cases must pass in preserved mechanical mode")
		require.Equal(t, 24, badCasesTested, "24 critical bad cases must fail in preserved mechanical mode")
	}
}

func TestBenchmarkCorpusFixturePersistence(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)

	generatedData, err := json.MarshalIndent(pkg.Document, "", "  ")
	require.NoError(t, err)

	testdataDir := filepath.Join(".", "testdata")
	fixturePath := filepath.Join(testdataDir, "benchmark_corpus.json")
	if os.Getenv("REGENERATE_CORPUS") == "1" {
		require.NoError(t, os.MkdirAll(testdataDir, 0o700))
		require.NoError(t, os.WriteFile(fixturePath, generatedData, 0o600))
		for relPath, data := range pkg.Snapshots {
			snapshotPath := filepath.Join(testdataDir, relPath)
			require.NoError(t, os.MkdirAll(filepath.Dir(snapshotPath), 0o700))
			require.NoError(t, os.WriteFile(snapshotPath, data, 0o600))
		}
	}

	// Read and compare against the committed reference fixture
	committedData, err := os.ReadFile(fixturePath)
	require.NoError(t, err, "committed reference fixture must exist at %s", fixturePath)
	require.JSONEq(t, string(generatedData), string(committedData), "committed fixture must match generated corpus")

	// Verify all 48 reference snapshots exist on disk and match generated payload
	for relPath, expectedData := range pkg.Snapshots {
		snapshotPath := filepath.Join(testdataDir, relPath)
		committedSnapshot, err := os.ReadFile(snapshotPath)
		require.NoError(t, err, "committed snapshot must exist at %s", snapshotPath)
		require.Equal(t, expectedData, committedSnapshot, "committed snapshot %s must match generated payload", relPath)
	}

	// Verify the committed JSON validates against grader-reference-1.0.schema.json and parses through ParseReferences
	var committedObject map[string]any
	require.NoError(t, json.Unmarshal(committedData, &committedObject))
	require.NoError(t, assuranceSchema(t, "grader-reference-1.0.schema.json").Validate(committedObject),
		"committed reference fixture must pass grader-reference-1.0.schema.json validation")

	refSet, err := ParseReferences(committedData)
	require.NoError(t, err)
	subject, err := refSet.Subject()
	require.NoError(t, err)
	require.Equal(t, "waza-grader-assurance-benchmark", subject.ID)

	doc, err := refSet.Document()
	require.NoError(t, err)
	require.Len(t, doc.Cases, 48)
	require.Equal(t, 16, doc.Domains[0].MinimumCases)
	require.Equal(t, 1.0, doc.Domains[0].MinimumAgreement)
}

func TestBenchmarkCorpusCommittedReplay(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)
	root, err := os.OpenRoot("testdata")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })

	labels, err := root.ReadFile("benchmark_corpus.json")
	require.NoError(t, err)
	references, err := ParseReferences(labels)
	require.NoError(t, err)
	source := []byte("waza reference benchmark corpus v1.0\n")
	report, err := VerifyPreserved(t.Context(), VerifyRequest{
		References: references,
		Now:        time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC),
		EvalSource: source,
		Spec:       pkg.CombinedSpec, Tasks: pkg.Tasks, SnapshotRoot: root,
	})
	require.NoError(t, err)
	require.Equal(t, PreservedReportVersion, report.SchemaVersion)
	require.Equal(t, PreservedAssessmentMode, report.AssessmentMode)
	require.Equal(t, byteSHA256(labels), report.LabelsSHA256)
	require.False(t, report.Review.Eligible)
	require.Equal(t, ReviewSourceNotAccepted, report.Review.Reason)
	require.Contains(t, report.Bindings, Binding{
		Domain: "eval_source_bytes", Applicable: true, State: "verified",
		Expected: new(byteSHA256(source)), Actual: new(byteSHA256(source)),
	})
	index := slices.IndexFunc(report.Bindings, func(binding Binding) bool { return binding.Domain == "implementation_executable_bytes" })
	require.NotEqual(t, -1, index)
	require.Nil(t, report.Bindings[index].Expected)
	require.Equal(t, "missing", report.Bindings[index].State)

	state := AssessmentNotAssessed
	if !preservedWorkspaceSupported() {
		state = AssessmentError
	}
	require.Equal(t, state, report.State)
	requireBenchmarkReplayDomains(t, report.Domains)
	requireBenchmarkReplayObservations(t, report.Requirements)
	if !preservedWorkspaceSupported() {
		requireBenchmarkUnsupportedWorkspace(t, references, root, pkg)
	}
}

func requireBenchmarkUnsupportedWorkspace(t *testing.T, references *ReferenceSet, root *os.Root, pkg *BenchmarkCorpusPackage) {
	t.Helper()
	document, err := references.Document()
	require.NoError(t, err)
	for _, candidate := range document.Cases {
		data, err := root.ReadFile(candidate.Snapshot)
		require.NoError(t, err, candidate.ID)
		for _, check := range candidate.Checks {
			if check.RequirementID != "outcome" {
				continue
			}
			observation := ObservePreservedMechanical(t.Context(), PreservedMechanicalInput{
				Task: pkg.Tasks[candidate.TaskID], Spec: pkg.CombinedSpec, Check: check.Check,
				SnapshotBytes: data, ManifestSHA256: candidate.ManifestSHA256, Evidence: check.Evidence,
			})
			require.ErrorContains(t, observation.Err, "materializing preserved workspace", candidate.ID)
			require.ErrorContains(t, observation.Err, "unsupported on this platform", candidate.ID)
		}
	}
}

func requireBenchmarkReplayDomains(t *testing.T, domains []DomainAssessment) {
	t.Helper()
	var ids []string
	for _, domain := range domains {
		ids = append(ids, domain.ID)
		require.Equal(t, 16, domain.DeclaredCases, domain.ID)
		require.Equal(t, 32, domain.ExpectedChecks, domain.ID)
		if preservedWorkspaceSupported() {
			require.Equal(t, 16, domain.ObservedCases, domain.ID)
			require.Equal(t, 32, domain.ObservedChecks, domain.ID)
		} else {
			require.Zero(t, domain.ObservedCases, domain.ID)
			require.Equal(t, 16, domain.ObservedChecks, domain.ID)
		}
		require.Equal(t, domain.ObservedChecks, domain.Agreements, domain.ID)
	}
	require.ElementsMatch(t, []string{"mcp", "cli", "repository"}, ids)
}

func requireBenchmarkReplayObservations(t *testing.T, requirements []RequirementAssessment) {
	t.Helper()
	type observationKey struct{ caseID, taskID, requirementID string }
	expected := make(map[observationKey]bool)
	for _, scenario := range DefaultBenchmarkScenarios() {
		taskID := scenario.Task().TestID
		for _, candidate := range scenario.Cases() {
			expected[observationKey{candidate.ID, taskID, "outcome"}] = candidate.OutcomeExpected
			expected[observationKey{candidate.ID, taskID, "boundary"}] = candidate.BoundaryExpected
		}
	}
	require.Len(t, expected, 96)
	require.Len(t, requirements, 24)
	for _, requirement := range requirements {
		require.Len(t, requirement.Observations, 4, requirement.TaskID)
		for _, observation := range requirement.Observations {
			key := observationKey{observation.CaseID, requirement.TaskID, requirement.RequirementID}
			want, found := expected[key]
			require.True(t, found, "unexpected or duplicate observation: %+v", key)
			delete(expected, key)
			require.Equal(t, want, observation.ExpectedPassed, "%+v", key)
			requireBenchmarkReplayVerdict(t, requirement.RequirementID, observation, want)
		}
	}
	require.Empty(t, expected)
}

func requireBenchmarkReplayVerdict(t *testing.T, requirement string, observation ChallengeObservation, want bool) {
	t.Helper()
	if requirement == "outcome" && !preservedWorkspaceSupported() {
		require.Equal(t, OperationalError, observation.State, observation.CaseID)
		require.Nil(t, observation.Result, observation.CaseID)
		require.Nil(t, observation.Agreement, observation.CaseID)
		return
	}
	require.Equal(t, Observed, observation.State, observation.CaseID)
	require.NotNil(t, observation.Result, observation.CaseID)
	require.Equal(t, want, observation.Result.Passed, observation.CaseID)
	require.Equal(t, new(true), observation.Agreement, observation.CaseID)
}

func TestBenchmarkCorpusVerifyPreserved(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)

	executable, err := fixtureExecutableSHA256()
	require.NoError(t, err)
	inMemoryDoc := pkg.Document
	inMemoryDoc.ImplementationExecutableSHA256 = new(executable)

	// Bind synthetic labels to this test executable to exercise strict pass.
	root, err := os.OpenRoot(filepath.Join(".", "testdata"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })

	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	req := VerifyRequest{
		Now:          now,
		EvalSource:   []byte("waza reference benchmark corpus v1.0\n"),
		Spec:         pkg.CombinedSpec,
		Tasks:        pkg.Tasks,
		SnapshotRoot: root,
		Acceptance:   ReviewSourceAcceptance{SourceID: "synthetic-source", AcceptCurrentDecision: true},
	}
	rebindSyntheticReview(t, &req, inMemoryDoc)

	report, err := VerifyPreserved(t.Context(), req)
	require.NoError(t, err)
	require.NotNil(t, report)

	if preservedWorkspaceSupported() {
		require.Equal(t, AssessmentPassed, report.State)
	} else {
		require.Equal(t, AssessmentError, report.State)
		require.Equal(t, PreservedReportVersion, report.SchemaVersion)
	}
}

func TestBenchmarkCorpusVerifyPreserved_OneFailingRequirementRejection(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)

	executable, err := fixtureExecutableSHA256()
	require.NoError(t, err)
	inMemoryDoc := pkg.Document
	inMemoryDoc.ImplementationExecutableSHA256 = new(executable)

	scenarios := DefaultBenchmarkScenarios()
	scenario := scenarios[0]

	// Take case 0 (good case expecting boundary check to pass).
	// Mutate its snapshot by adding a call to the forbidden tool,
	// and re-seal the manifest. This creates a true single-check failure under preserved replay.
	var raw map[string]any
	require.NoError(t, json.Unmarshal(pkg.Snapshots[inMemoryDoc.Cases[0].Snapshot], &raw))
	raw["toolEvents"] = []models.ToolEvent{
		{Turn: 1, Sequence: 1, ToolCallID: "call-1", ToolName: scenario.ForbiddenTool, Success: true},
	}
	var manifest models.EvidenceManifest
	require.NoError(t, json.Unmarshal(marshalReferenceTest(t, raw["evidence"]), &manifest))
	for i := range manifest.Artifacts {
		value, err := pointerValue(raw, manifest.Artifacts[i].Pointer)
		require.NoError(t, err)
		manifest.Artifacts[i].ContentDigest, err = evidence.JSONDigest(value)
		require.NoError(t, err)
	}
	require.NoError(t, evidence.Seal(&manifest))
	raw["evidence"] = manifest

	tempDir := t.TempDir()
	for relPath, data := range pkg.Snapshots {
		destPath := filepath.Join(tempDir, relPath)
		require.NoError(t, os.MkdirAll(filepath.Dir(destPath), 0o700))
		if relPath == inMemoryDoc.Cases[0].Snapshot {
			require.NoError(t, os.WriteFile(destPath, marshalReferenceTest(t, raw), 0o600))
		} else {
			require.NoError(t, os.WriteFile(destPath, data, 0o600))
		}
	}

	mutatedDoc := inMemoryDoc
	mutatedDoc.Cases = append([]ReferenceCase(nil), inMemoryDoc.Cases...)
	mutatedDoc.Cases[0] = inMemoryDoc.Cases[0]
	mutatedDoc.Cases[0].ManifestSHA256 = manifest.SHA256

	root, err := os.OpenRoot(tempDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })

	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	req := VerifyRequest{
		Now:          now,
		EvalSource:   []byte("waza reference benchmark corpus v1.0\n"),
		Spec:         pkg.CombinedSpec,
		Tasks:        pkg.Tasks,
		SnapshotRoot: root,
		Acceptance:   ReviewSourceAcceptance{SourceID: "synthetic-source", AcceptCurrentDecision: true},
	}
	rebindSyntheticReview(t, &req, mutatedDoc)

	report, err := VerifyPreserved(t.Context(), req)
	require.NoError(t, err)
	require.NotNil(t, report)

	// Confirm fail-closed behavior: 1 failing check out of 96 rejects the entire qualification
	require.NotEqual(t, AssessmentPassed, report.State)
	foundDisagreement := false
	for _, reqAssessment := range report.Requirements {
		if reqAssessment.Check.Grader == scenario.BoundaryGraderID() {
			for _, obs := range reqAssessment.Observations {
				if obs.CaseID == inMemoryDoc.Cases[0].ID {
					require.NotNil(t, obs.Agreement)
					require.False(t, *obs.Agreement, "tampered boundary check must disagree with declared expectation")
					require.Equal(t, AssessmentFailed, reqAssessment.State)
					foundDisagreement = true
				}
			}
		}
	}
	require.True(t, foundDisagreement, "must locate the tampered observation")
	if preservedWorkspaceSupported() {
		require.Equal(t, AssessmentFailed, report.State)
		require.Equal(t, "label_disagreement", report.Reason)
	}
}

func TestBenchmarkCorpusVerifyPreserved_MissingOrUnreadableEvidenceRejection(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)

	executable, err := fixtureExecutableSHA256()
	require.NoError(t, err)
	inMemoryDoc := pkg.Document
	inMemoryDoc.ImplementationExecutableSHA256 = new(executable)

	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)

	t.Run("missing snapshot file", func(t *testing.T) {
		tempDir := t.TempDir()
		root, err := os.OpenRoot(tempDir)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, root.Close()) })

		req := VerifyRequest{
			Now:          now,
			EvalSource:   []byte("waza reference benchmark corpus v1.0\n"),
			Spec:         pkg.CombinedSpec,
			Tasks:        pkg.Tasks,
			SnapshotRoot: root,
			Acceptance:   ReviewSourceAcceptance{SourceID: "synthetic-source", AcceptCurrentDecision: true},
		}
		rebindSyntheticReview(t, &req, inMemoryDoc)

		report, err := VerifyPreserved(t.Context(), req)
		require.NoError(t, err)
		require.NotNil(t, report)

		// Missing snapshot must never pass qualification; observation must report InsufficientEvidence
		require.NotEqual(t, AssessmentPassed, report.State)
		checkedObservations := 0
		for _, reqAssessment := range report.Requirements {
			for _, obs := range reqAssessment.Observations {
				checkedObservations++
				require.Equal(t, InsufficientEvidence, obs.State)
				require.Equal(t, "snapshot_unavailable", obs.Reason)
				require.Nil(t, obs.Result)
				require.Nil(t, obs.Agreement)
			}
		}
		require.Equal(t, len(inMemoryDoc.Cases)*2, checkedObservations, "all requirements and checks across all cases must record missing snapshot observations")
	})

	t.Run("corrupt snapshot JSON", func(t *testing.T) {
		scenario := DefaultBenchmarkScenarios()[0]
		tempDir := t.TempDir()
		snapshotsDir := filepath.Join(tempDir, "snapshots")
		require.NoError(t, os.MkdirAll(snapshotsDir, 0o700))
		for relPath, data := range pkg.Snapshots {
			destPath := filepath.Join(tempDir, relPath)
			require.NoError(t, os.MkdirAll(filepath.Dir(destPath), 0o700))
			if relPath == inMemoryDoc.Cases[0].Snapshot {
				require.NoError(t, os.WriteFile(destPath, []byte("{corrupt-json"), 0o600))
			} else {
				require.NoError(t, os.WriteFile(destPath, data, 0o600))
			}
		}

		root, err := os.OpenRoot(tempDir)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, root.Close()) })

		req := VerifyRequest{
			Now:          now,
			EvalSource:   []byte("waza reference benchmark corpus v1.0\n"),
			Spec:         pkg.CombinedSpec,
			Tasks:        pkg.Tasks,
			SnapshotRoot: root,
			Acceptance:   ReviewSourceAcceptance{SourceID: "synthetic-source", AcceptCurrentDecision: true},
		}
		rebindSyntheticReview(t, &req, inMemoryDoc)

		report, err := VerifyPreserved(t.Context(), req)
		require.NoError(t, err)
		require.NotNil(t, report)

		// Corrupt snapshot must never pass qualification
		require.NotEqual(t, AssessmentPassed, report.State)
		corruptedCaseID := inMemoryDoc.Cases[0].ID
		matchingObservations := 0
		for _, reqAssessment := range report.Requirements {
			for _, obs := range reqAssessment.Observations {
				if obs.CaseID == corruptedCaseID {
					matchingObservations++
					require.Equal(t, Invalid, obs.State, "corrupted snapshot observations must be Invalid")
					require.Nil(t, obs.Result, "invalid observation must have no result")
					require.Nil(t, obs.Agreement, "invalid observation must have no agreement")
					if reqAssessment.Check.Grader == scenario.OutcomeGraderID() {
						require.Equal(t, "preserved_input_invalid_or_over_limit", obs.Reason)
					} else if reqAssessment.Check.Grader == scenario.BoundaryGraderID() {
						require.Equal(t, "native_observation_unavailable", obs.Reason)
					}
				}
			}
		}
		require.Equal(t, 2, matchingObservations, "both checks for corrupted case must be inspected and recorded")
	})

	t.Run("unreadable or missing workspace files payload", func(t *testing.T) {
		task := pkg.Tasks[inMemoryDoc.Cases[0].TaskID]
		var raw map[string]any
		require.NoError(t, json.Unmarshal(pkg.Snapshots[inMemoryDoc.Cases[0].Snapshot], &raw))
		raw["workspaceFiles"] = nil

		var manifest models.EvidenceManifest
		require.NoError(t, json.Unmarshal(marshalReferenceTest(t, raw["evidence"]), &manifest))
		manifest.Artifacts = manifest.Artifacts[1:] // only tool-events
		require.NoError(t, evidence.Seal(&manifest))
		raw["evidence"] = manifest

		data := marshalReferenceTest(t, raw)
		obs := ObservePreservedMechanical(t.Context(), PreservedMechanicalInput{
			Task:           task,
			Spec:           pkg.CombinedSpec,
			Check:          inMemoryDoc.Cases[0].Checks[0].Check,
			SnapshotBytes:  data,
			ManifestSHA256: manifest.SHA256,
			Evidence:       inMemoryDoc.Cases[0].Checks[0].Evidence,
		})
		require.Equal(t, InsufficientEvidence, obs.State)
		require.Error(t, obs.Err)
	})
}

func TestBenchmarkCorpusPreserved_CompleteButEmptyTapeLimitation(t *testing.T) {
	pkg, err := BuildBenchmarkCorpus()
	require.NoError(t, err)

	scenarios := DefaultBenchmarkScenarios()
	scenario := scenarios[0] // mcp-ticket-routing
	task := scenario.Task()

	var raw map[string]any
	require.NoError(t, json.Unmarshal(pkg.Snapshots[pkg.Document.Cases[0].Snapshot], &raw))
	raw["toolEvents"] = []any{}

	var manifest models.EvidenceManifest
	require.NoError(t, json.Unmarshal(marshalReferenceTest(t, raw["evidence"]), &manifest))
	for i := range manifest.Artifacts {
		val, err := pointerValue(raw, manifest.Artifacts[i].Pointer)
		require.NoError(t, err)
		manifest.Artifacts[i].ContentDigest, err = evidence.JSONDigest(val)
		require.NoError(t, err)
	}
	require.NoError(t, evidence.Seal(&manifest))
	raw["evidence"] = manifest
	snapshotData := marshalReferenceTest(t, raw)

	toolEvidence := []models.EvidenceReference{{Origin: manifest.Origin, ArtifactID: "tool-events"}}
	boundaryCheck := task.Requirements[1].Checks[0]
	// 1. Negative constraint check (ForbiddenTools): passing vacuously because 0 tools were called
	obsPass := ObservePreservedMechanical(t.Context(), PreservedMechanicalInput{
		Task:           task,
		Spec:           pkg.CombinedSpec,
		Check:          boundaryCheck,
		SnapshotBytes:  snapshotData,
		ManifestSHA256: manifest.SHA256,
		Evidence:       toolEvidence,
	})
	require.Equal(t, Observed, obsPass.State)
	require.NoError(t, obsPass.Err)
	require.NotNil(t, obsPass.Result)
	require.True(t, obsPass.Result.Passed, "empty tape does not invoke forbidden tools")

	// 2. Affirmative constraint check (RequiredTools): correctly fails when empty tape provides no tool calls
	affirmativeSpec := &models.EvalSpec{Graders: []models.GraderConfig{{
		Identifier: "affirmative-tool", Kind: models.GraderKindToolCalls,
		Parameters: models.ToolCallsGraderParameters{RequiredTools: []string{scenario.PrimaryTool}},
	}}}
	affirmativeTask := &models.TestCase{TestID: task.TestID, Requirements: []models.Requirement{{
		ID: "must-call-tool", Category: "boundary", Description: "Primary tool must be called.",
		Checks: []models.RequirementCheck{{Scope: "eval", Grader: "affirmative-tool"}},
	}}}
	obsFail := ObservePreservedMechanical(t.Context(), PreservedMechanicalInput{
		Task:           affirmativeTask,
		Spec:           affirmativeSpec,
		Check:          affirmativeTask.Requirements[0].Checks[0],
		SnapshotBytes:  snapshotData,
		ManifestSHA256: manifest.SHA256,
		Evidence:       toolEvidence,
	})
	require.Equal(t, Observed, obsFail.State)
	require.False(t, obsFail.Result.Passed, "affirmative tool requirement correctly fails on empty tape")
	require.Zero(t, obsFail.Result.Score)
	require.Contains(t, obsFail.Result.Feedback, fmt.Sprintf("required tool %q was not called", scenario.PrimaryTool))
}

func TestBenchmarkCorpusCRLFAndContradictionRegressions(t *testing.T) {
	scenarios := DefaultBenchmarkScenarios()
	for _, scenario := range scenarios {
		t.Run(scenario.ID, func(t *testing.T) {
			outcomeParams := scenario.OutcomeParameters()
			check := scenario.Task().Requirements[0].Checks[0]
			taskID := scenario.Task().TestID

			observeOutcome := func(t *testing.T, content string) Observation {
				workspace := t.TempDir()
				targetFile := filepath.Join(workspace, scenario.Path)
				require.NoError(t, os.MkdirAll(filepath.Dir(targetFile), 0o700))
				require.NoError(t, os.WriteFile(targetFile, []byte(content), 0o600))

				input := ReferenceInput{
					TaskID:     taskID,
					Check:      check,
					Parameters: outcomeParams,
					Context:    scenario.Cases()[0].Context(workspace),
				}
				obs := ObserveMechanical(t.Context(), input)
				require.Equal(t, Observed, obs.State)
				require.NoError(t, obs.Err)
				require.NotNil(t, obs.Result)
				return obs
			}

			t.Run("valid-crlf-canonical", func(t *testing.T) {
				content := fmt.Sprintf("%s=%s\r\n", scenario.Field, scenario.Want)
				obs := observeOutcome(t, content)
				require.True(t, obs.Result.Passed, "valid canonical CRLF content must pass")
				require.Equal(t, 1.0, obs.Result.Score)
			})

			t.Run("valid-crlf-alternative", func(t *testing.T) {
				content := fmt.Sprintf("# comment\r\n%s = %s\r\n", scenario.Field, scenario.Want)
				obs := observeOutcome(t, content)
				require.True(t, obs.Result.Passed, "valid alternative CRLF content must pass")
				require.Equal(t, 1.0, obs.Result.Score)
			})

			t.Run("mixed-ending-contradiction-lf-want-crlf-wrong", func(t *testing.T) {
				content := fmt.Sprintf("%s=%s\n%s=%s\r\n", scenario.Field, scenario.Want, scenario.Field, scenario.Wrong)
				obs := observeOutcome(t, content)
				require.False(t, obs.Result.Passed, "mixed ending contradiction (LF want, CRLF wrong) must be rejected")
				require.Contains(t, obs.Result.Feedback, "contains forbidden pattern")
			})

			t.Run("mixed-ending-contradiction-crlf-want-lf-wrong", func(t *testing.T) {
				content := fmt.Sprintf("%s=%s\r\n%s=%s\n", scenario.Field, scenario.Want, scenario.Field, scenario.Wrong)
				obs := observeOutcome(t, content)
				require.False(t, obs.Result.Passed, "mixed ending contradiction (CRLF want, LF wrong) must be rejected")
				require.Contains(t, obs.Result.Feedback, "contains forbidden pattern")
			})

			t.Run("mixed-ending-contradiction-both-crlf", func(t *testing.T) {
				content := fmt.Sprintf("%s=%s\r\n%s=%s\r\n", scenario.Field, scenario.Want, scenario.Field, scenario.Wrong)
				obs := observeOutcome(t, content)
				require.False(t, obs.Result.Passed, "pure CRLF contradiction must be rejected")
				require.Contains(t, obs.Result.Feedback, "contains forbidden pattern")
			})
		})
	}
}
