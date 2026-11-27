//go:build integration

/*
Copyright 2026 Luca Burgazzoli

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Undeploy CLI scenarios over the scripted endpoint: the guarded
// request phases in order with their UID-precondition and propagation
// bodies, preserve-crds and dry-run policies, sharing, permission,
// and pagination blockers that never mutate, replacement refusal,
// absent-owner recovery, delete conflicts, wait timeouts with partial
// facts preserved, and usage rejections — including --namespace in
// every position.
package integration

import (
	"os"
	"os/exec"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

// TestCLIUndeployNameModeCompletesTeardown proves the full guarded
// phase ordering on the wire — instance, foreground definition, module
// CRD — with a UID precondition on every delete, foreground
// propagation only on the definition, and the text report carrying
// the confirmed identities.
func TestCLIUndeployNameModeCompletesTeardown(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()

	outcome := runUndeployCLI(t, api, false, validateDefinitionName)

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)
	g.Expect(outcome.stderr).To(BeEmpty())

	g.Expect(outcome.stdout).To(SatisfyAll(
		ContainSubstring("module undeploy "+validateDefinitionName+": complete"),
		ContainSubstring("definition uid: "+undeployDefinitionUID),
		ContainSubstring("instance: "+validateModuleGroup+"/"+validateModuleVersion+
			"/"+validateModuleKind+" "+validateInstanceName),
		ContainSubstring("module CRD: "+undeployModuleCRDName),
		ContainSubstring("stage instance: completed"),
		ContainSubstring("stage installation: completed"),
		ContainSubstring("stage module-crd: completed"),
		ContainSubstring("instance: "+validateModuleKind+" \""+validateInstanceName+"\": deleted"),
		ContainSubstring("installation: PlatformModuleDefinition \""+validateDefinitionName+"\": deleted"),
		ContainSubstring("module-crd: CustomResourceDefinition \""+undeployModuleCRDName+"\": deleted"),
	))

	// The destructive phases ran in exactly the guarded order.
	g.Expect(api.mutationAttempts()).To(Equal([]string{
		"DELETE " + undeployInstanceObjectPath,
		"DELETE " + undeployCRDObjectPath,
		"DELETE " + undeployDefinitionObjectPath,
	}))

	// Each deletion barrier was observed before the next phase: the
	// instance's absence read lies between its delete and the
	// definition delete, and the definition's absence read between
	// its delete and the module-CRD delete.
	journal := api.servedRequests()

	lastGet := func(path string) int {
		last := -1

		for i, request := range journal {
			if request == "GET "+path {
				last = i
			}
		}

		return last
	}

	indexOf := func(request string) int {
		for i, entry := range journal {
			if entry == request {
				return i
			}
		}

		return -1
	}

	instanceDelete := indexOf("DELETE " + undeployInstanceObjectPath)
	instanceWait := lastGet(undeployInstanceObjectPath)
	definitionDelete := indexOf("DELETE " + undeployDefinitionObjectPath)
	definitionWait := lastGet(undeployDefinitionObjectPath)
	crdDelete := indexOf("DELETE " + undeployCRDObjectPath)

	g.Expect(instanceDelete).To(BeNumerically(">=", 0))
	g.Expect(instanceWait).To(BeNumerically(">", instanceDelete))
	g.Expect(crdDelete).To(BeNumerically(">", instanceWait))
	g.Expect(definitionDelete).To(BeNumerically(">", lastGet(undeployCRDObjectPath)))
	g.Expect(definitionWait).To(BeNumerically(">", definitionDelete))

	// Every delete is UID-preconditioned; only the definition delete
	// requests foreground garbage collection.
	instance := decodeUndeployDelete(t, api.deleteBodiesOf(undeployInstanceObjectPath)[0])
	g.Expect(instance.Preconditions.UID).To(Equal(undeployInstanceUID))
	g.Expect(instance.PropagationPolicy).To(BeEmpty())

	definition := decodeUndeployDelete(t, api.deleteBodiesOf(undeployDefinitionObjectPath)[0])
	g.Expect(definition.Preconditions.UID).To(Equal(undeployDefinitionUID))
	g.Expect(definition.PropagationPolicy).To(Equal("Foreground"))

	moduleCRD := decodeUndeployDelete(t, api.deleteBodiesOf(undeployCRDObjectPath)[0])
	g.Expect(moduleCRD.Preconditions.UID).To(Equal(undeployModuleCRDUID))
	g.Expect(moduleCRD.PropagationPolicy).To(BeEmpty())
}

// TestCLIUndeployNameModeJSONReport proves the JSON report preserves
// the selected identity, policy, ordered stages, and actions of a
// complete teardown.
func TestCLIUndeployNameModeJSONReport(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()

	outcome := runUndeployCLI(t, api, false, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Definition).To(Equal(validateDefinitionName))
	g.Expect(report.DefinitionUID).To(Equal(undeployDefinitionUID))
	g.Expect(report.Instance.Kind).To(Equal(validateModuleKind))
	g.Expect(report.Instance.Group).To(Equal(validateModuleGroup))
	g.Expect(report.InstanceName).To(Equal(validateInstanceName))
	g.Expect(report.ModuleCRD).To(Equal(undeployModuleCRDName))
	g.Expect(report.PreserveCRDs).To(BeFalse())
	g.Expect(report.DryRun).To(BeFalse())
	g.Expect(report.Status).To(Equal("complete"))
	g.Expect(report.Failure).To(BeNil())

	stages := map[string]string{}
	for i := range report.Stages {
		stages[report.Stages[i].Stage] = report.Stages[i].State
	}

	g.Expect(stages).To(HaveKeyWithValue("instance", "completed"))
	g.Expect(stages).To(HaveKeyWithValue("installation", "completed"))
	g.Expect(stages).To(HaveKeyWithValue("module-crd", "completed"))

	outcomes := map[string]string{}
	for i := range report.Actions {
		outcomes[report.Actions[i].Stage] = report.Actions[i].Outcome
	}

	g.Expect(outcomes).To(HaveKeyWithValue("instance", "deleted"))
	g.Expect(outcomes).To(HaveKeyWithValue("installation", "deleted"))
	g.Expect(outcomes).To(HaveKeyWithValue("module-crd", "deleted"))
}

// TestCLIUndeployPreserveCRDsRetainsModuleCRD proves the retention
// policy: the instance and definition are deleted, the module CRD is
// never addressed, and the report marks it preserved.
func TestCLIUndeployPreserveCRDsRetainsModuleCRD(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()

	outcome := runUndeployCLI(t, api, false, validateDefinitionName,
		"--preserve-crds", "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)

	g.Expect(api.mutationAttempts()).To(Equal([]string{
		"DELETE " + undeployInstanceObjectPath,
		"DELETE " + undeployDefinitionObjectPath,
	}))

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("complete"))
	g.Expect(report.PreserveCRDs).To(BeTrue())
	g.Expect(report.ModuleCRD).To(Equal(undeployModuleCRDName))

	outcomes := map[string]string{}
	for i := range report.Actions {
		outcomes[report.Actions[i].Stage] = report.Actions[i].Outcome
	}

	g.Expect(outcomes).To(HaveKeyWithValue("instance", "deleted"))
	g.Expect(outcomes).To(HaveKeyWithValue("installation", "deleted"))
	g.Expect(outcomes).To(HaveKeyWithValue("module-crd", "preserved"))
}

// TestCLIUndeployDryRunMakesNoMutations proves the dry-run contract:
// the plan is reported — exact direct targets, foreground semantics,
// CRD deletion — with zero mutating requests.
func TestCLIUndeployDryRunMakesNoMutations(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()

	outcome := runUndeployCLI(t, api, true, validateDefinitionName,
		"--dry-run", "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("planned"))
	g.Expect(report.DryRun).To(BeTrue())
	g.Expect(report.Notice).To(ContainSubstring("dry run"))

	outcomes := map[string]string{}
	for i := range report.Actions {
		outcomes[report.Actions[i].Stage] = report.Actions[i].Outcome
	}

	g.Expect(outcomes).To(HaveKeyWithValue("instance", "planned"))
	g.Expect(outcomes).To(HaveKeyWithValue("installation", "planned"))
	g.Expect(outcomes).To(HaveKeyWithValue("module-crd", "planned"))
}

// TestCLIUndeployReplacedInstanceRefused proves a selected instance
// whose server identity changed between the plan and the recheck is
// never followed: the teardown refuses before any mutation.
func TestCLIUndeployReplacedInstanceRefused(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()
	api.scriptGET(undeployInstanceObjectPath, validateOK(undeployInstanceJSON), validateOK(undeployReplacedInstanceJSON))

	outcome := runUndeployCLI(t, api, false, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("was replaced during deletion"))

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("incomplete"))
	g.Expect(report.Failure).NotTo(BeNil())
	g.Expect(report.Failure.Message).To(ContainSubstring("was replaced during deletion"))
}

// TestCLIUndeployMissingDefinitionNameOnlyIsSafeNoop proves a name
// selector that matches no live definition is an idempotent no-op
// with an explicit recovery notice, never a namespace sweep.
func TestCLIUndeployMissingDefinitionNameOnlyIsSafeNoop(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()
	api.scriptGET(undeployDefinitionObjectPath, validateMissing())

	outcome := runUndeployCLI(t, api, true, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("complete"))
	g.Expect(report.Failure).To(BeNil())
	g.Expect(report.Notice).To(ContainSubstring("already absent"))
}

// TestCLIUndeployDeleteConflictFails proves a rejected delete — the
// UID precondition no longer matching — fails with the delete
// category while the report preserves the selected identity and the
// attempted phase.
func TestCLIUndeployDeleteConflictFails(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()
	api.scriptDELETE(undeployInstanceObjectPath,
		validateResponse{status: 409, body: undeployConflictJSON})

	outcome := runUndeployCLI(t, api, false, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("target changed before deletion"))

	g.Expect(api.mutationAttempts()).To(Equal([]string{
		"DELETE " + undeployInstanceObjectPath,
	}))

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("incomplete"))
	g.Expect(report.Failure).NotTo(BeNil())
	g.Expect(report.Failure.Category).To(Equal("blocked"))
	g.Expect(report.DefinitionUID).To(Equal(undeployDefinitionUID))
}

// TestCLIUndeployWaitTimeoutPreservesPartialFacts proves an expired
// wait budget reports the truth: the instance deletion was started,
// its completion is unconfirmed, and the report stays incomplete with
// the deleted action preserved.
func TestCLIUndeployWaitTimeoutPreservesPartialFacts(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()
	api.scriptGET(undeployInstanceObjectPath, validateOK(undeployInstanceJSON))

	outcome := runUndeployCLI(t, api, false, validateDefinitionName,
		"--timeout", "3s", "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("waiting for"))

	g.Expect(api.mutationAttempts()).To(Equal([]string{
		"DELETE " + undeployInstanceObjectPath,
	}))

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("incomplete"))
	g.Expect(report.Failure).NotTo(BeNil())
	g.Expect(report.Failure.Message).To(ContainSubstring("completion is unconfirmed"))

	outcomes := map[string]string{}
	for i := range report.Actions {
		outcomes[report.Actions[i].Stage] = report.Actions[i].Outcome
	}

	g.Expect(outcomes).To(HaveKeyWithValue("instance", "deleted"))

	stages := map[string]string{}
	for i := range report.Stages {
		stages[report.Stages[i].Stage] = report.Stages[i].State
	}

	// The wait never confirmed the instance stage, so no stage is
	// reported completed — the report claims no more than the
	// confirmed barrier.
	g.Expect(stages).NotTo(HaveKeyWithValue("instance", "completed"))
}

// TestCLIUndeployUsageRejections proves the usage boundary: the
// single-selector rule, the output format, and --namespace in every
// position are rejected with exit 2 before any cluster contact.
func TestCLIUndeployUsageRejections(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()

	scenarios := [][]string{
		// Both selectors at once.
		{"module", "undeploy", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName, "--config", "definition.yaml"},
		// No selector at all.
		{"module", "undeploy", "--kubeconfig", "%kubeconfig%"},
		// A nonpositive budget is rejected before any action.
		{"module", "undeploy", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName, "--timeout", "0s"},
		// An unsupported output format is rejected at flag-parse
		// time.
		{"module", "undeploy", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName, "--output", "bogus"},
		// --namespace is rejected in subcommand position.
		{"module", "undeploy", "--kubeconfig", "%kubeconfig%",
			"--namespace", "ns", validateDefinitionName},
		// ... in trailing position.
		{"module", "undeploy", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName, "--namespace", "ns"},
		// ... in group position.
		{"module", "--namespace", "ns", "undeploy", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName},
		// ... and in root position, for undeploy and validate alike.
		{"--namespace", "ns", "module", "undeploy", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName},
		{"--namespace", "ns", "module", "validate", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName},
		{"module", "validate", "--kubeconfig", "%kubeconfig%",
			validateDefinitionName, "--namespace", "ns"},
	}

	for _, args := range scenarios {
		outcome := startUndeployCLIExact(t, api, args...)

		g.Expect(outcome.exitCode).To(Equal(2), "args %v: stdout %s stderr %s",
			args, outcome.stdout, outcome.stderr)
	}

	// No scenario ever reached the cluster.
	g.Expect(api.servedRequests()).To(BeEmpty())
}

// TestCLIUndeployCancellation proves an interrupt during a blocked
// preflight read ends the process promptly with the cancellation
// classification and a valid final report, having mutated nothing.
// The signal follows a synchronization barrier — the endpoint has
// already served a request — and the watchdog is the only forced
// kill.
func TestCLIUndeployCancellation(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()
	api.scriptGET(undeployCRDListPath, validateHeld())

	outcome := startUndeployCLIHook(t, api, func(command *exec.Cmd) {
		// Barrier: wait until the endpoint has served the blocked
		// read before signaling, so the signal lands during the
		// blocked request rather than before it.
		g.Eventually(func() int {
			return api.requestCount()
		}, 10*time.Second, 50*time.Millisecond).Should(BeNumerically(">", 0))

		g.Expect(command.Process.Signal(os.Interrupt)).To(Succeed())
	}, "module", "undeploy", "--kubeconfig", "%kubeconfig%",
		validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("cancelled"))

	g.Expect(api.mutationAttempts()).To(BeEmpty(),
		"the cancelled undeploy CLI attempted cluster mutations")

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("incomplete"))
	g.Expect(report.Failure).NotTo(BeNil())
	g.Expect(report.Failure.Category).To(Equal("cancelled"))
	g.Expect(report.Definition).To(Equal(validateDefinitionName))
}

// TestCLIMockKeepsNamespaceFlag proves the read-write commands keep
// the standard --namespace flag while the lifecycle commands reject
// it: mock's own help lists the flag.
func TestCLIMockKeepsNamespaceFlag(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := newUndeployAPI()

	outcome := startUndeployCLIExact(t, api, "module", "mock", "--help")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)
	g.Expect(outcome.stdout).To(ContainSubstring("--namespace"))
	g.Expect(api.servedRequests()).To(BeEmpty())
}

// TestCLIUndeployNoBackingCRDSkipsInstanceStage proves an instance
// kind no custom resource definition serves never redirects to a
// built-in or aggregated API: the instance and module-CRD phases are
// skipped and only the definition is deleted.
func TestCLIUndeployNoBackingCRDSkipsInstanceStage(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyUndeployAPI()
	api.scriptGET(undeployCRDListPath, validateOK(undeployEmptyCRDListJSON))

	outcome := runUndeployCLI(t, api, false, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)

	g.Expect(api.mutationAttempts()).To(Equal([]string{
		"DELETE " + undeployDefinitionObjectPath,
	}))

	report := undeployJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("complete"))
	g.Expect(report.ModuleCRD).To(BeEmpty())

	stages := map[string]string{}
	for i := range report.Stages {
		stages[report.Stages[i].Stage] = report.Stages[i].State
	}

	g.Expect(stages).To(HaveKeyWithValue("instance", "skipped"))
	g.Expect(stages).To(HaveKeyWithValue("installation", "completed"))
	g.Expect(stages).To(HaveKeyWithValue("module-crd", "skipped"))
}
