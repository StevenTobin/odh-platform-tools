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

package validator

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/installation"
)

// recordedUID and recordedAttempt pin the scripted installation's
// identity; recordedGeneration reuses the healthy CR's generation.
const (
	recordedUID        = types.UID("uid-recorded")
	recordedAttempt    = "attempt-recorded-1"
	recordedOtherNs    = "other-ns"
	recordedDefinition = "platformmoduledefinitions//mock"
)

// neverList fails any list request: recorded validation is name-based
// and must never list.
func neverList(
	context.Context,
	schema.GroupVersionResource,
	metav1.ListOptions,
) (*unstructured.UnstructuredList, error) {
	return nil, errors.New("recorded validation must not list")
}

// recordedRecord builds the complete record of the mock definition's
// healthy deployment, optionally mutated.
func recordedRecord(mutate func(*v1alpha1.DeploymentRecord)) *v1alpha1.DeploymentRecord {
	value := testRelatedImageValue

	record := &v1alpha1.DeploymentRecord{
		AttemptID:          recordedAttempt,
		ObservedGeneration: testGeneration,
		Phase:              v1alpha1.DeploymentPhaseApplied,
		Namespace:          testNamespace,
		PlatformVersion:    testPlatform,
		Controllers: []v1alpha1.DeploymentController{{
			Namespace: testNamespace,
			Name:      "mock-controller",
			Container: v1alpha1.DeploymentContainerImage{
				Name:  v1alpha1.DefaultMainContainerName,
				Image: testControllerImage,
			},
			InitContainer: &v1alpha1.DeploymentContainerImage{
				Name:  testInitContainerName,
				Image: testControllerImage,
			},
			RelatedImages: []v1alpha1.DeploymentRelatedImage{
				{Name: testRelatedImageName, Value: &value},
			},
		}},
	}

	if mutate != nil {
		mutate(record)
	}

	return record
}

// recordedInstallation builds the mock definition's live installation.
func recordedInstallation(record *v1alpha1.DeploymentRecord) installation.Installation {
	definition := testDefinition()
	definition.TypeMeta = metav1.TypeMeta{
		APIVersion: v1alpha1.APIVersion,
		Kind:       v1alpha1.Kind,
	}

	// The lookup service re-parses the record from status.deployment;
	// the typed installation carries both views.
	definition.Status.Deployment = record

	return installation.Installation{
		Definition:      definition,
		UID:             recordedUID,
		Generation:      testGeneration,
		ResourceVersion: "10",
		Record:          record,
	}
}

// definitionObject converts one scripted installation into the live
// unstructured definition the lookup service reads.
func definitionObject(current installation.Installation) *unstructured.Unstructured {
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&current.Definition)
	if err != nil {
		panic(err)
	}

	object := &unstructured.Unstructured{Object: content}
	object.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "config.opendatahub.io",
		Version: "v1alpha1",
		Kind:    "PlatformModuleDefinition",
	})
	object.SetName(current.Definition.Name)
	object.SetUID(current.UID)
	object.SetGeneration(current.Generation)
	object.SetResourceVersion(current.ResourceVersion)

	return object
}

// deploymentIn returns the healthy controller Deployment placed in
// another namespace.
func deploymentIn(namespace string) *unstructured.Unstructured {
	deployment := healthyDeployment()
	deployment.SetNamespace(namespace)

	return deployment
}

// recordedService wires the recorded validator over the scripted
// cluster: the installation lookup, discovery, and every object read
// go through the same fake. The poll interval is one millisecond so
// convergence scenarios cycle quickly.
func recordedService(cluster *fakeCluster) *Service {
	return NewRecordedService(
		cluster.discover,
		cluster.read,
		installation.NewService(installation.ObjectReader(cluster.read), neverList),
		WithPollInterval(time.Millisecond),
	)
}

// recordedCluster scripts an all-pass first cycle around the recorded
// installation.
func recordedCluster(current installation.Installation) *fakeCluster {
	return &fakeCluster{
		discoverySteps: []discoveryStep{
			{list: &metav1.APIResourceList{APIResources: testDiscovery(false, true).Resources}},
		},
		definitionSteps: []readStep{{object: definitionObject(current)}},
		moduleSteps:     []readStep{{object: healthyModuleCR()}},
		deploymentSteps: []readStep{{object: healthyDeployment()}},
		configMapSteps:  []readStep{{object: healthyConfigMap()}},
	}
}

// healthyRecordedSnapshot builds one all-pass recorded snapshot.
func healthyRecordedSnapshot() RecordedSnapshot {
	record := recordedRecord(nil)

	return RecordedSnapshot{
		Selectors: testSelectors(),
		Record:    *record,
		Namespace: testNamespace,
		Installation: InstallationSummary{
			DefinitionName:     "mock",
			UID:                recordedUID,
			AttemptID:          record.AttemptID,
			RecordedGeneration: record.ObservedGeneration,
			Phase:              record.Phase,
		},
		Discovery: testDiscovery(false, true),
		Module:    ObjectObservation{Object: healthyModuleCR()},
		Controllers: []ControllerObservation{{
			Target:      record.Controllers[0],
			Observation: ObjectObservation{Object: healthyDeployment()},
		}},
		ConfigMap: ObjectObservation{Object: healthyConfigMap()},
	}
}

// checkAt returns the check with the identifier and target identity,
// or a placeholder whose status fails every assertion when missing.
func checkAt(result Result, id string, namespace string, name string) CheckResult {
	for i := range result.Checks {
		if result.Checks[i].ID == id &&
			result.Checks[i].Namespace == namespace &&
			result.Checks[i].Name == name {
			return result.Checks[i]
		}
	}

	return CheckResult{ID: id, Status: testCheckMissing}
}

// checkIDs renders the cycle's check identifier sequence.
func checkIDs(result Result) []string {
	ids := make([]string, 0, len(result.Checks))
	for i := range result.Checks {
		ids = append(ids, result.Checks[i].ID+
			"/"+result.Checks[i].Namespace+
			"/"+result.Checks[i].Name)
	}

	return ids
}

// TestEvaluateRecordedHealthyCycle proves one healthy cycle yields
// the ten stable checks, all passing, with the attempt metadata
// reported — and that the apply phase is metadata, never a readiness
// verdict: a Failed record passes the same healthy cycle.
func TestEvaluateRecordedHealthyCycle(t *testing.T) {
	t.Parallel()

	for _, phase := range []v1alpha1.DeploymentPhase{
		v1alpha1.DeploymentPhaseApplying,
		v1alpha1.DeploymentPhaseApplied,
		v1alpha1.DeploymentPhaseFailed,
	} {
		t.Run("phase "+string(phase), func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			snapshot := healthyRecordedSnapshot()
			snapshot.Record.Phase = phase
			snapshot.Installation.Phase = phase

			result := EvaluateRecorded(snapshot)

			g.Expect(result.Passed()).To(BeTrue())
			g.Expect(result.Namespace).To(Equal(testNamespace))
			g.Expect(result.Installation).NotTo(BeNil())
			g.Expect(result.Installation.DefinitionName).To(Equal("mock"))
			g.Expect(result.Installation.UID).To(Equal(recordedUID))
			g.Expect(result.Installation.AttemptID).To(Equal(recordedAttempt))
			g.Expect(result.Installation.RecordedGeneration).To(Equal(testGeneration))
			g.Expect(result.Installation.Phase).To(Equal(phase))

			g.Expect(checkIDs(result)).To(Equal([]string{
				"MODULE_API//",
				"MODULE_EXISTS//mock",
				"MODULE_CONTRACT//mock",
				"MODULE_READY//mock",
				"DEPLOYMENT/" + testNamespace + "/mock-controller",
				"CONTROLLER_IMAGE/" + testNamespace + "/mock-controller",
				"INIT_CONTAINER/" + testNamespace + "/mock-controller",
				"RELATED_IMAGES/" + testNamespace + "/mock-controller",
				"PLATFORM_CONFIG/" + testNamespace + "/odh-mock-config",
				"PLATFORM_CONSUMED//mock",
			}))
		})
	}
}

// TestEvaluateRecordedMultiTargetOrder proves every recorded placement
// is checked each cycle in stable namespace/name order, with per-check
// namespace and name disambiguating repeated identifiers.
func TestEvaluateRecordedMultiTargetOrder(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	snapshot := healthyRecordedSnapshot()

	primary := snapshot.Record.Controllers[0]
	second := primary
	second.Namespace = recordedOtherNs
	second.RelatedImages = nil

	// The scripted record arrives out of order; the snapshot's
	// controller observations follow the sorted order the service
	// builds.
	snapshot.Record.Controllers = []v1alpha1.DeploymentController{second, primary}
	snapshot.Controllers = []ControllerObservation{
		{Target: second, Observation: ObjectObservation{Object: deploymentIn(recordedOtherNs)}},
		{Target: primary, Observation: ObjectObservation{Object: healthyDeployment()}},
	}

	result := EvaluateRecorded(snapshot)

	g.Expect(result.Passed()).To(BeTrue())
	g.Expect(checkIDs(result)).To(Equal([]string{
		"MODULE_API//",
		"MODULE_EXISTS//mock",
		"MODULE_CONTRACT//mock",
		"MODULE_READY//mock",
		// The auxiliary namespace sorts first.
		"DEPLOYMENT/" + recordedOtherNs + "/mock-controller",
		"CONTROLLER_IMAGE/" + recordedOtherNs + "/mock-controller",
		"INIT_CONTAINER/" + recordedOtherNs + "/mock-controller",
		"RELATED_IMAGES/" + recordedOtherNs + "/mock-controller",
		"DEPLOYMENT/" + testNamespace + "/mock-controller",
		"CONTROLLER_IMAGE/" + testNamespace + "/mock-controller",
		"INIT_CONTAINER/" + testNamespace + "/mock-controller",
		"RELATED_IMAGES/" + testNamespace + "/mock-controller",
		"PLATFORM_CONFIG/" + testNamespace + "/odh-mock-config",
		"PLATFORM_CONSUMED//mock",
	}))

	// A placement without related declarations reports the
	// not-applicable explanation as a pass, not a skip.
	g.Expect(checkAt(result, CheckRelatedImages, recordedOtherNs, "mock-controller").Status).
		To(Equal(StatusPass))
	g.Expect(checkAt(result, CheckRelatedImages, recordedOtherNs, "mock-controller").Message).
		To(ContainSubstring("declares no related images"))
}

// TestEvaluateRecordedMultiTargetPartialFailure proves one unhealthy
// placement fails only its own checks; the healthy placement and the
// module and platform checks still report their observations.
func TestEvaluateRecordedMultiTargetPartialFailure(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	snapshot := healthyRecordedSnapshot()

	second := recordedRecord(nil).Controllers[0]
	second.Namespace = recordedOtherNs

	broken := deploymentIn(recordedOtherNs)
	broken.Object["status"] = map[string]any{
		"observedGeneration": int64(2),
		"replicas":           int64(1),
		"readyReplicas":      int64(0),
	}

	snapshot.Record.Controllers = append(snapshot.Record.Controllers, second)
	snapshot.Controllers = append(snapshot.Controllers, ControllerObservation{
		Target:      second,
		Observation: ObjectObservation{Object: broken},
	})

	result := EvaluateRecorded(snapshot)

	g.Expect(result.Passed()).To(BeFalse())

	g.Expect(checkAt(result, CheckDeployment, recordedOtherNs, "mock-controller").Status).
		To(Equal(StatusFail))
	g.Expect(checkAt(result, CheckDeployment, testNamespace, "mock-controller").Status).
		To(Equal(StatusPass))
	g.Expect(checkAt(result, CheckModuleReady, "", "mock").Status).To(Equal(StatusPass))
	g.Expect(checkAt(result, CheckPlatformConfig, testNamespace, "odh-mock-config").Status).
		To(Equal(StatusPass))
}

// setContainerField mutates one pod-template container entry field in
// place: list selects "containers" or "initContainers".
func setContainerField(
	deployment *unstructured.Unstructured,
	list string,
	field string,
	value any,
) {
	template := deployment.Object["spec"].(map[string]any)["template"].(map[string]any)
	entries := template["spec"].(map[string]any)[list].([]any)
	entries[0].(map[string]any)[field] = value
}

// setContainerEnv mutates the first container's first env entry value.
func setContainerEnv(deployment *unstructured.Unstructured, value any) {
	template := deployment.Object["spec"].(map[string]any)["template"].(map[string]any)
	container := template["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	container["env"].([]any)[0].(map[string]any)["value"] = value
}

// clearContainerEnv removes the first container's env list.
func clearContainerEnv(deployment *unstructured.Unstructured) {
	template := deployment.Object["spec"].(map[string]any)["template"].(map[string]any)
	container := template["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	container["env"] = nil
}

// TestEvaluateRecordedExactImages proves the main and init images must
// match the recorded effective literals exactly, and a placement
// without a recorded init container reports the not-applicable
// explanation.
func TestEvaluateRecordedExactImages(t *testing.T) {
	t.Parallel()

	t.Run("main image drift", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		snapshot := healthyRecordedSnapshot()
		deployment := healthyDeployment()
		setContainerField(deployment, "containers", "image", "registry.example.com/mock/other:v2")

		snapshot.Controllers[0].Observation = ObjectObservation{Object: deployment}

		check := checkAt(EvaluateRecorded(snapshot), CheckControllerImage, testNamespace, "mock-controller")
		g.Expect(check.Status).To(Equal(StatusFail))
		g.Expect(check.Message).To(ContainSubstring(
			`image is "registry.example.com/mock/other:v2"; want the recorded image "` + testControllerImage + `"`))
	})

	t.Run("init image drift", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		snapshot := healthyRecordedSnapshot()
		deployment := healthyDeployment()
		setContainerField(deployment, "initContainers", "image", "registry.example.com/mock/other:v2")

		snapshot.Controllers[0].Observation = ObjectObservation{Object: deployment}

		check := checkAt(EvaluateRecorded(snapshot), CheckInitContainer, testNamespace, "mock-controller")
		g.Expect(check.Status).To(Equal(StatusFail))
		g.Expect(check.Message).To(ContainSubstring("want the recorded image"))
	})

	t.Run("no recorded init container", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		snapshot := healthyRecordedSnapshot()
		snapshot.Record.Controllers[0].InitContainer = nil
		snapshot.Controllers[0].Target.InitContainer = nil

		check := checkAt(EvaluateRecorded(snapshot), CheckInitContainer, testNamespace, "mock-controller")
		g.Expect(check.Status).To(Equal(StatusPass))
		g.Expect(check.Message).To(ContainSubstring("selects no init container"))
	})
}

// TestEvaluateRecordedRelatedValues proves related-image values match
// the exact recorded literals: a wrong nonempty value fails, a missing
// recorded value fails even when the live container carries one, and
// an explicitly empty recorded value fails.
func TestEvaluateRecordedRelatedValues(t *testing.T) {
	t.Parallel()

	t.Run("wrong nonempty value", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		snapshot := healthyRecordedSnapshot()
		deployment := healthyDeployment()
		setContainerEnv(deployment, "registry.example.com/mock/wrong:v9")

		snapshot.Controllers[0].Observation = ObjectObservation{Object: deployment}

		check := checkAt(EvaluateRecorded(snapshot), CheckRelatedImages, testNamespace, "mock-controller")
		g.Expect(check.Status).To(Equal(StatusFail))
		g.Expect(check.Message).To(ContainSubstring("want the recorded value"))
	})

	t.Run("missing recorded value", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		snapshot := healthyRecordedSnapshot()
		snapshot.Record.Controllers[0].RelatedImages[0].Value = nil
		snapshot.Controllers[0].Target.RelatedImages[0].Value = nil

		// The live container still carries a value; the missing
		// recorded requirement fails regardless.
		check := checkAt(EvaluateRecorded(snapshot), CheckRelatedImages, testNamespace, "mock-controller")
		g.Expect(check.Status).To(Equal(StatusFail))
		g.Expect(check.Message).To(ContainSubstring("has no recorded value"))
		g.Expect(check.Message).To(ContainSubstring("redeploy the module"))
	})

	t.Run("empty recorded value", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		snapshot := healthyRecordedSnapshot()
		empty := ""
		snapshot.Record.Controllers[0].RelatedImages[0].Value = &empty
		snapshot.Controllers[0].Target.RelatedImages[0].Value = &empty

		check := checkAt(EvaluateRecorded(snapshot), CheckRelatedImages, testNamespace, "mock-controller")
		g.Expect(check.Status).To(Equal(StatusFail))
		g.Expect(check.Message).To(ContainSubstring("explicitly empty value"))
	})

	t.Run("absent live env", func(t *testing.T) {
		t.Parallel()

		g := NewWithT(t)

		snapshot := healthyRecordedSnapshot()
		deployment := healthyDeployment()
		clearContainerEnv(deployment)

		snapshot.Controllers[0].Observation = ObjectObservation{Object: deployment}

		check := checkAt(EvaluateRecorded(snapshot), CheckRelatedImages, testNamespace, "mock-controller")
		g.Expect(check.Status).To(Equal(StatusFail))
		g.Expect(check.Message).To(ContainSubstring("is not set on controller container"))
	})
}

// TestEvaluateRecordedPlatformVersionDrift proves the ConfigMap's
// platform version must match the recorded canonical version, and the
// consumption check skips while the ConfigMap version is unusable.
func TestEvaluateRecordedPlatformVersionDrift(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	snapshot := healthyRecordedSnapshot()
	snapshot.ConfigMap = ObjectObservation{Object: mismatchedConfigMap()}

	result := EvaluateRecorded(snapshot)

	g.Expect(result.Passed()).To(BeFalse())

	config := checkAt(result, CheckPlatformConfig, testNamespace, "odh-mock-config")
	g.Expect(config.Status).To(Equal(StatusFail))
	g.Expect(config.Message).To(ContainSubstring("want the recorded platform version " + testPlatform))

	g.Expect(checkAt(result, CheckPlatformConsumed, "", "mock").Status).To(Equal(StatusSkipped))
}

// TestEvaluateRecordedModuleFindingsSurvive proves the module checks
// keep their existing semantics inside a recorded cycle: an unready
// module fails readiness without affecting the recorded controller
// checks.
func TestEvaluateRecordedModuleFindingsSurvive(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	snapshot := healthyRecordedSnapshot()
	snapshot.Module = ObjectObservation{Object: unreadyModuleCR()}

	result := EvaluateRecorded(snapshot)

	g.Expect(result.Passed()).To(BeFalse())
	g.Expect(checkAt(result, CheckModuleReady, "", "mock").Status).To(Equal(StatusFail))
	g.Expect(checkAt(result, CheckControllerImage, testNamespace, "mock-controller").Status).
		To(Equal(StatusPass))
}

// TestValidateRecordedImmediateSuccess proves an all-pass first cycle
// returns without waiting, reads the authoritative definition at each
// observation boundary, and routes the module, controller, and
// ConfigMap reads to exactly the recorded namespaces.
func TestValidateRecordedImmediateSuccess(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := recordedCluster(recordedInstallation(recordedRecord(nil)))
	service := recordedService(cluster)

	result, err := service.ValidateRecorded(t.Context(), "mock")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Passed()).To(BeTrue())
	g.Expect(result.Installation).NotTo(BeNil())
	g.Expect(result.Installation.AttemptID).To(Equal(recordedAttempt))
	g.Expect(result.Installation.UID).To(Equal(recordedUID))

	// The initial classification lookup plus one observation cycle; the
	// lookup reads only the definition, then the cycle re-reads it
	// before every object read. Every read is routed by the record and
	// the live definition, never a namespace search.
	g.Expect(cluster.definitionCalls).To(Equal(2))
	g.Expect(cluster.reads).To(Equal([]string{
		recordedDefinition,
		recordedDefinition,
		"mockmodules//mock",
		"deployments/" + testNamespace + "/mock-controller",
		"configmaps/" + testNamespace + "/odh-mock-config",
	}))
}

// TestValidateRecordedConvergence proves a cycle with findings polls
// and re-observes until one complete cycle passes.
func TestValidateRecordedConvergence(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := recordedCluster(recordedInstallation(recordedRecord(nil)))
	cluster.moduleSteps = []readStep{
		{object: unreadyModuleCR()},
		{object: healthyModuleCR()},
	}

	service := recordedService(cluster)

	result, err := service.ValidateRecorded(t.Context(), "mock")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(result.Passed()).To(BeTrue())
	g.Expect(cluster.moduleCalls).To(Equal(2))
}

// TestValidateRecordedNoRecord proves an installation without a
// usable deployment record fails immediately with redeploy guidance,
// before any cluster observation.
func TestValidateRecordedNoRecord(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := recordedCluster(recordedInstallation(nil))
	service := recordedService(cluster)

	result, err := service.ValidateRecorded(t.Context(), "mock")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrDeploymentRecordUnavailable)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("redeploy the module"))

	g.Expect(result.Checks).To(BeEmpty())
	g.Expect(cluster.discoveryCalls).To(Equal(0))
	g.Expect(cluster.deploymentCalls).To(Equal(0))
	g.Expect(cluster.configMapCalls).To(Equal(0))
}

// TestValidateRecordedInstallationNotFound proves a name that selects
// no live definition fails with the absent-installation category.
func TestValidateRecordedInstallationNotFound(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := &fakeCluster{}
	service := recordedService(cluster)

	result, err := service.ValidateRecorded(t.Context(), "mock")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInstallationNotFound)).To(BeTrue())
	g.Expect(result.Checks).To(BeEmpty())
}

// TestValidateRecordedBaselineChange proves a changed UID, generation,
// or attempt never yields success against a mixed baseline: the
// failure returns the last cycle's partial findings.
func TestValidateRecordedBaselineChange(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name   string
		mutate func(record *v1alpha1.DeploymentRecord)
	}{
		{
			name: "new attempt",
			mutate: func(record *v1alpha1.DeploymentRecord) {
				record.AttemptID = "attempt-recorded-2"
			},
		},
		{
			name: "changed generation",
			mutate: func(record *v1alpha1.DeploymentRecord) {
				record.ObservedGeneration = testGeneration + 1
			},
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			g := NewWithT(t)

			first := recordedInstallation(recordedRecord(nil))
			replaced := recordedInstallation(recordedRecord(scenario.mutate))
			replaced.Generation = first.Generation + 1

			cluster := recordedCluster(first)

			// The first cycle carries a finding so the service polls;
			// the second cycle observes the replaced installation.
			// The scripted definitions cover the classification
			// lookup, the first cycle's re-read, and the second
			// cycle's replacement, in order.
			cluster.moduleSteps = []readStep{{object: unreadyModuleCR()}}
			cluster.definitionSteps = []readStep{
				{object: definitionObject(first)},
				{object: definitionObject(first)},
				{object: definitionObject(replaced)},
			}

			service := recordedService(cluster)

			result, err := service.ValidateRecorded(t.Context(), "mock")
			g.Expect(err).To(HaveOccurred())
			g.Expect(errors.Is(err, moduleerrors.ErrInstallationChanged)).To(BeTrue())

			// The partial findings of the last complete cycle come
			// back with the classified failure.
			g.Expect(result.Checks).NotTo(BeEmpty())
			g.Expect(checkAt(result, CheckModuleReady, "", "mock").Status).To(Equal(StatusFail))
			g.Expect(result.Passed()).To(BeFalse())
		})
	}
}

// TestValidateRecordedReplacedOwner proves a replaced definition UID
// fails the baseline the same way.
func TestValidateRecordedReplacedOwner(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	first := recordedInstallation(recordedRecord(nil))
	replaced := recordedInstallation(recordedRecord(nil))
	replaced.UID = "uid-replaced"

	cluster := recordedCluster(first)
	cluster.moduleSteps = []readStep{{object: unreadyModuleCR()}}
	cluster.definitionSteps = []readStep{
		{object: definitionObject(first)},
		{object: definitionObject(first)},
		{object: definitionObject(replaced)},
	}

	service := recordedService(cluster)

	_, err := service.ValidateRecorded(t.Context(), "mock")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInstallationChanged)).To(BeTrue())
}

// TestValidateRecordedDefinitionReadError proves a definition read
// failure is a validator runtime failure with the cause preserved.
func TestValidateRecordedDefinitionReadError(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := &fakeCluster{
		definitionSteps: []readStep{{err: readTargetError()}},
	}

	service := recordedService(cluster)

	_, err := service.ValidateRecorded(t.Context(), "mock")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrValidateRuntime)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("read module definition"))
}

// TestValidateRecordedCancellation proves a cancelled context keeps
// its identity and never yields success.
func TestValidateRecordedCancellation(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := recordedCluster(recordedInstallation(recordedRecord(nil)))
	cluster.moduleSteps = []readStep{{object: unreadyModuleCR()}}

	service := recordedService(cluster)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := service.ValidateRecorded(ctx, "mock")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
	g.Expect(result.Passed()).To(BeFalse())
}

// TestValidateRecordedDeadline proves a deadline that expires with
// findings outstanding returns the last cycle and the deadline error.
func TestValidateRecordedDeadline(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := recordedCluster(recordedInstallation(recordedRecord(nil)))
	cluster.moduleSteps = []readStep{{object: unreadyModuleCR()}}

	service := recordedService(cluster)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	result, err := service.ValidateRecorded(ctx, "mock")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
	g.Expect(result.Checks).NotTo(BeEmpty())
	g.Expect(result.Passed()).To(BeFalse())
}

// TestValidateRecordedControllerReadRouting proves a missing
// controller Deployment is a finding against its recorded placement,
// never an execution failure or a namespace search; the service keeps
// polling it until the caller's deadline expires.
func TestValidateRecordedControllerReadRouting(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	installation := recordedInstallation(recordedRecord(func(record *v1alpha1.DeploymentRecord) {
		record.Controllers[0].Namespace = recordedOtherNs
	}))

	cluster := recordedCluster(installation)
	cluster.deploymentSteps = []readStep{
		{err: notFound(deploymentGVR, "mock-controller")},
	}

	service := recordedService(cluster)

	// Cancelling from the first controller read leaves exactly one
	// complete cycle — with the finding — before the poll loop
	// reports the caller's expired context.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cluster.deploymentSteps[0].hook = cancel

	result, err := service.ValidateRecorded(ctx, "mock")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
	g.Expect(result.Passed()).To(BeFalse())

	g.Expect(checkAt(result, CheckDeployment, recordedOtherNs, "mock-controller").Status).
		To(Equal(StatusFail))
	g.Expect(checkAt(result, CheckDeployment, recordedOtherNs, "mock-controller").Message).
		To(ContainSubstring(recordedOtherNs))

	// The ConfigMap stays in the recorded primary namespace.
	g.Expect(cluster.reads).To(ContainElement("configmaps/" + testNamespace + "/odh-mock-config"))
	g.Expect(cluster.reads).To(ContainElement("deployments/" + recordedOtherNs + "/mock-controller"))
}

// TestValidateRecordedInputValidation proves the recorded entrypoint
// requires exactly one name and an installation lookup service.
func TestValidateRecordedInputValidation(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	cluster := recordedCluster(recordedInstallation(recordedRecord(nil)))

	t.Run("blank name", func(t *testing.T) {
		t.Parallel()

		service := recordedService(cluster)

		_, err := service.ValidateRecorded(t.Context(), "  ")
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrInvalidValidateOptions)).To(BeTrue())
	})

	t.Run("file-based service", func(t *testing.T) {
		t.Parallel()

		service := NewRecordedService(cluster.discover, cluster.read, nil)

		_, err := service.ValidateRecorded(t.Context(), "mock")
		g.Expect(err).To(HaveOccurred())
		g.Expect(errors.Is(err, moduleerrors.ErrValidateRuntime)).To(BeTrue())
		g.Expect(err.Error()).To(ContainSubstring("installation lookup service"))
	})
}
