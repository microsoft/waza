package scripts

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type admissionWorkflow struct {
	On struct {
		Call struct {
			Inputs map[string]struct {
				Description string `yaml:"description"`
				Type        string `yaml:"type"`
				Default     string `yaml:"default"`
				Required    bool   `yaml:"required"`
			} `yaml:"inputs"`
			Outputs map[string]struct {
				Value string `yaml:"value"`
			} `yaml:"outputs"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Jobs        map[string]struct {
		Name       string            `yaml:"name"`
		If         string            `yaml:"if"`
		RunsOn     string            `yaml:"runs-on"`
		Timeout    int               `yaml:"timeout-minutes"`
		Outputs    map[string]string `yaml:"outputs"`
		ContinueOn yaml.Node         `yaml:"continue-on-error"`
		Steps      []struct {
			Name       string            `yaml:"name"`
			ID         string            `yaml:"id"`
			If         string            `yaml:"if"`
			Uses       string            `yaml:"uses"`
			Run        string            `yaml:"run"`
			Shell      string            `yaml:"shell"`
			With       map[string]string `yaml:"with"`
			Env        map[string]string `yaml:"env"`
			ContinueOn yaml.Node         `yaml:"continue-on-error"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

func decodeAdmissionWorkflow(source []byte) (admissionWorkflow, error) {
	var workflow admissionWorkflow
	// The workflow name is descriptive, not an admission input.
	var document yaml.Node
	if err := yaml.Unmarshal(source, &document); err != nil {
		return workflow, err
	}
	mapping := document.Content[0]
	filtered := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != "name" {
			filtered.Content = append(filtered.Content, mapping.Content[i], mapping.Content[i+1])
		}
	}
	encoded, err := yaml.Marshal(filtered)
	if err != nil {
		return workflow, err
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(encoded)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&workflow); err != nil {
		return workflow, err
	}
	return workflow, nil
}

func checkPlanOutputs(jobOutputs map[string]string, callOutput func(string) string) error {
	for _, output := range []string{"plan_artifact", "go", "dashboard", "site", "examples", "assurance", "container", "tools", "runtime"} {
		if jobOutputs[output] != "${{ steps.plan.outputs."+output+" }}" ||
			callOutput(output) != "${{ jobs.plan.outputs."+output+" }}" {
			return fmt.Errorf("source-bound plan output %s is missing or remapped", output)
		}
	}
	return nil
}

// callInputs summarizes each reusable-workflow input as type|default|required.
func callInputs(workflow admissionWorkflow) map[string]string {
	inputs := map[string]string{}
	for name, input := range workflow.On.Call.Inputs {
		inputs[name] = fmt.Sprintf("%s|%s|%t", input.Type, input.Default, input.Required)
	}
	return inputs
}

func checkAdmissionWorkflow(source []byte, mode string) error {
	workflow, err := decodeAdmissionWorkflow(source)
	if err != nil {
		return err
	}
	expectedPermissions := map[string]string{"contents": "read"}
	if mode == "admission" {
		expectedPermissions["pull-requests"] = "read"
		expectedPermissions["actions"] = "read"
	}
	if !reflect.DeepEqual(workflow.Permissions, expectedPermissions) || len(workflow.Jobs) != 1 {
		return fmt.Errorf("admission boundary requires exact read-only permissions and one job")
	}
	job, ok := workflow.Jobs[mode]
	if !ok || job.If != "" || job.ContinueOn.Kind != 0 || job.RunsOn != "ubuntu-latest" ||
		job.Timeout <= 0 || job.Timeout > 10 {
		return fmt.Errorf("required %s job can skip, tolerate failure, or lacks bounded native execution", mode)
	}
	if mode == "admission" {
		if job.Name != "${{ inputs.check_name }}" {
			return fmt.Errorf("admission context must come only from the caller's check name")
		}
		if !reflect.DeepEqual(callInputs(workflow), map[string]string{
			"pr_completeness_plan": "string||true", "dependency_results": "string||true",
			"check_name": "string|PR completeness|false",
		}) {
			return fmt.Errorf("admission needs required opaque artifact and dependency inputs and an optional check name")
		}
	} else {
		if !reflect.DeepEqual(callInputs(workflow), map[string]string{"tier": "string|full|false"}) {
			return fmt.Errorf("plan takes only an optional tier input that defaults to the full suite")
		}
		if err := checkPlanOutputs(job.Outputs, func(output string) string {
			return workflow.On.Call.Outputs[output].Value
		}); err != nil {
			return err
		}
	}
	var checkout, node, caller, planDownload, receiptSelection, receiptDownload, upload bool
	for _, step := range job.Steps {
		if step.ContinueOn.Kind != 0 || (step.If != "" && step.Name != "Retain admission result including rejected evidence") {
			return fmt.Errorf("required boundary step %s can skip or tolerate failure", step.Name)
		}
		switch step.Name {
		case "Checkout tested merge and both parents":
			checkout = strings.HasPrefix(step.Uses, "actions/checkout@") &&
				reflect.DeepEqual(step.With, map[string]string{"fetch-depth": "2", "persist-credentials": "false"})
		case "Setup Node":
			node = strings.HasPrefix(step.Uses, "actions/setup-node@") &&
				reflect.DeepEqual(step.With, map[string]string{"node-version": "24"})
		case "Discover complete tested-merge applicability":
			caller = mode == "plan" && step.ID == "plan" && step.Shell == "bash" &&
				step.Run == `node .github/scripts/pr-completeness-admission.cjs plan "$RUNNER_TEMP/pr-completeness-plan"` &&
				reflect.DeepEqual(step.Env, map[string]string{"WAZA_COMPLETENESS_TIER": "${{ inputs.tier }}"})
		case "Download exact plan from this run":
			planDownload = strings.HasPrefix(step.Uses, "actions/download-artifact@") &&
				reflect.DeepEqual(step.With, map[string]string{
					"name": "${{ inputs.pr_completeness_plan }}", "path": "${{ runner.temp }}/pr-completeness-plan",
				})
		case "Select newest receipt artifact for each unit":
			receiptSelection = step.ID == "receipts" && step.Shell == "bash" &&
				step.Run == `node .github/scripts/pr-completeness-admission.cjs select-receipts "$RUNNER_TEMP/pr-completeness-plan"` &&
				reflect.DeepEqual(step.Env, map[string]string{
					"GH_TOKEN": "${{ github.token }}", "WAZA_COMPLETENESS_PLAN": "${{ inputs.pr_completeness_plan }}",
				})
		case "Download selected receipt artifacts":
			receiptDownload = strings.HasPrefix(step.Uses, "actions/download-artifact@") &&
				reflect.DeepEqual(step.With, map[string]string{
					"artifact-ids":   "${{ steps.receipts.outputs.artifact_ids }}",
					"merge-multiple": "false", "path": "${{ runner.temp }}/pr-completeness-receipts",
				})
		case "Admit current source and all applicable evidence":
			caller = mode == "admission" && step.ID == "admit" && step.Shell == "bash" &&
				strings.TrimSpace(step.Run) == `node .github/scripts/pr-completeness-admission.cjs admit \
  "$RUNNER_TEMP/pr-completeness-plan" "$RUNNER_TEMP/pr-completeness-receipts" \
  "$RUNNER_TEMP/pr-completeness-result"` &&
				reflect.DeepEqual(step.Env, map[string]string{
					"GH_TOKEN":                "${{ github.token }}",
					"WAZA_COMPLETENESS_PLAN":  "${{ inputs.pr_completeness_plan }}",
					"WAZA_COMPLETENESS_NEEDS": "${{ inputs.dependency_results }}",
				})
		case "Upload source-bound plan":
			upload = mode == "plan" && strings.HasPrefix(step.Uses, "actions/upload-artifact@") &&
				reflect.DeepEqual(step.With, map[string]string{
					"name": "${{ steps.plan.outputs.plan_artifact }}", "path": "${{ runner.temp }}/pr-completeness-plan/plan.json",
					"if-no-files-found": "error",
				})
		case "Retain admission result including rejected evidence":
			upload = mode == "admission" && strings.HasPrefix(step.Uses, "actions/upload-artifact@") &&
				step.If == "always() && steps.admit.outcome != 'skipped' && steps.admit.outcome != ''" &&
				reflect.DeepEqual(step.With, map[string]string{
					"name": "pr-completeness-result-${{ github.run_id }}-${{ github.run_attempt }}",
					"path": "${{ runner.temp }}/pr-completeness-result/result.json", "if-no-files-found": "error",
				})
		default:
			return fmt.Errorf("unreviewed boundary step: %s", step.Name)
		}
	}
	if !checkout || !node || !caller || !upload || (mode == "admission" && (!planDownload || !receiptSelection || !receiptDownload)) {
		return fmt.Errorf("missing or invalid source/transport/caller/result step")
	}
	return nil
}

func TestCompletenessAdmissionWorkflowSource(t *testing.T) {
	mutationSeen := make(map[int]bool)
	mutationCount := 0
	for _, mode := range []string{"plan", "admission"} {
		source, err := os.ReadFile("../workflows/pr-completeness-" + mode + ".yml")
		if err != nil {
			t.Fatal(err)
		}
		source = normalizeWorkflowLineEndings(source)
		if err := checkAdmissionWorkflow(source, mode); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		mutations := []struct{ old, replacement string }{
			{"fetch-depth: 2", "fetch-depth: 1"},
			{"fetch-depth: 2", "fetch-depth: 2\n          ref: main"},
			{"persist-credentials: false", "persist-credentials: true"},
			{"persist-credentials: false", "# credential persistence guard removed"},
			{"timeout-minutes:", "if: false\n    timeout-minutes:"},
			{"shell: bash", "shell: pwsh"},
			{"shell: bash", "if: false\n        shell: bash"},
			{"shell: bash", "continue-on-error: true\n        shell: bash"},
			{"run: node .github/scripts/pr-completeness-admission.cjs plan", "run: echo node .github/scripts/pr-completeness-admission.cjs plan"},
			{"admission.cjs admit", "admission.cjs plan"},
			{"contents: read", "contents: write"},
			{"if-no-files-found: error", "if-no-files-found: ignore"},
			{"plan.json", "steps.json"},
			{"steps.plan.outputs.dashboard", "steps.plan.outputs.tools"},
			{"merge-multiple: false", "merge-multiple: true"},
			{"actions: read", "actions: none"},
			{"admission.cjs select-receipts", "admission.cjs plan"},
			{"artifact-ids: ${{ steps.receipts.outputs.artifact_ids }}", "pattern: pr-completeness-receipt-*"},
			{"github.run_attempt", "github.run_number"},
			{"name: ${{ inputs.pr_completeness_plan }}", "name: unrelated-plan"},
			{"name: ${{ inputs.pr_completeness_plan }}", "run-id: 123\n          name: ${{ inputs.pr_completeness_plan }}"},
			{"${{ inputs.dependency_results }}", "'{}'"},
			{"pull-requests: read", "pull-requests: none"},
			{"if: always() &&", "if:"},
			{"default: full", "default: fast"},
			{"WAZA_COMPLETENESS_TIER: ${{ inputs.tier }}", "WAZA_COMPLETENESS_TIER: fast"},
			{"name: ${{ inputs.check_name }}", "name: PR completeness"},
			{"default: PR completeness", "default: PR completeness (fast)"},
		}
		mutationCount = len(mutations)
		for i, mutation := range mutations {
			if !strings.Contains(string(source), mutation.old) {
				continue
			}
			mutationSeen[i] = true
			mutated := strings.Replace(string(source), mutation.old, mutation.replacement, 1)
			if mutated == string(source) {
				t.Fatal("mutation did not change production workflow")
			}
			if err := checkAdmissionWorkflow([]byte(mutated), mode); err == nil {
				t.Errorf("%s accepted mutation %q -> %q", mode, mutation.old, mutation.replacement)
			}
		}
		alternative := strings.Replace(string(source), "fetch-depth: 2", "fetch-depth: '2'", 1)
		if err := checkAdmissionWorkflow([]byte(alternative), mode); err != nil {
			t.Fatalf("alternative-valid quoted checkout depth: %v", err)
		}
	}
	for i := 0; i < mutationCount; i++ {
		if !mutationSeen[i] {
			t.Errorf("mutation %d did not match either production workflow", i)
		}
	}
}

func TestCompletenessAdmissionProductionCallers(t *testing.T) {
	output := runCompletenessNode(t, "--test", "--test-reporter=tap", "pr-completeness-admission.test.cjs")
	for _, metric := range []string{"# tests 13", "# pass 13", "# fail 0", "# cancelled 0", "# skipped 0"} { //nolint:misspell // Node TAP field name.
		if !strings.Contains(string(output), metric+"\n") && !strings.Contains(string(output), metric+"\r\n") {
			t.Fatalf("production admission callers lack %s evidence:\n%s", metric, output)
		}
	}
}

func TestCompletenessAdmissionCallerPermissions(t *testing.T) {
	files, err := os.ReadDir("../workflows")
	if err != nil {
		t.Fatal(err)
	}
	callers := 0
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".yml") {
			continue
		}
		source, err := os.ReadFile("../workflows/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			Permissions map[string]string
			Jobs        map[string]struct {
				Uses        string
				Permissions map[string]string
			}
		}
		if err := yaml.Unmarshal(source, &workflow); err != nil {
			t.Fatal(err)
		}
		for name, job := range workflow.Jobs {
			if job.Uses != "./.github/workflows/pr-completeness-admission.yml" {
				continue
			}
			callers++
			expected := map[string]string{"contents": "read", "pull-requests": "read", "actions": "read"}
			if !reflect.DeepEqual(job.Permissions, expected) {
				t.Errorf("%s/%s must grant exactly admission's three read scopes, got %v", file.Name(), name, job.Permissions)
			}
			if workflow.Permissions["actions"] != "" {
				t.Errorf("%s must scope artifact permission to the admission job", file.Name())
			}
		}
	}
	if callers == 0 {
		t.Fatal("no production admission callers checked")
	}
}
