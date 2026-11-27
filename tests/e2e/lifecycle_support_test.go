//go:build e2e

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

// Support for the live lifecycle scenarios: name-mode validate and
// undeploy invocations of the real CLI, test-owned finalizers and
// owner references patched under exact UID guards, foreign fixtures
// for the sharing and ancestry blockers, and the awaits that observe
// real Kubernetes garbage collection.
package e2e

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	deploycli "github.com/lburgazzoli/odh-platform-tools/cmd/module/deploy"
	undeploycli "github.com/lburgazzoli/odh-platform-tools/cmd/module/undeploy"
	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
)

// undeployCLIOutcome is one live undeploy invocation's observable
// result: the decoded JSON report, stderr, and the exit code.
type undeployCLIOutcome struct {
	report   undeploycli.Report
	stderr   string
	exitCode int
}

// undeployProcess is one started undeploy invocation whose result is
// collected later, so scenarios can observe cluster state while the
// invocation is still waiting through a held deletion barrier.
type undeployProcess struct {
	command *exec.Cmd
	stdout  bytes.Buffer
	stderr  bytes.Buffer
}

// startUndeployCLI starts the real CLI's undeploy command against the
// engine's cluster through the standard inherited client flags, with
// JSON output. The selector — a definition name or --config — and any
// additional flags come from extra. The command dies with the test
// context; wait collects its result.
func (s *scenario) startUndeployCLI(t *testing.T, extra ...string) *undeployProcess {
	t.Helper()

	live := engine(t)

	args := []string{
		"module", "undeploy",
		"--kubeconfig", live.KubeconfigPath(),
		"--context", live.ContextName(),
		"--output", "json",
	}
	args = append(args, extra...)

	process := &undeployProcess{
		command: exec.CommandContext(t.Context(), cliBinary, args...),
	}
	process.command.Stdout = &process.stdout
	process.command.Stderr = &process.stderr

	if err := process.command.Start(); err != nil {
		t.Fatalf("starting module undeploy: %v", err)
	}

	return process
}

// wait collects the started invocation's result and decodes its
// report.
func (p *undeployProcess) wait(t *testing.T) undeployCLIOutcome {
	t.Helper()

	exitCode := undeploycli.ExitSuccess

	if err := p.command.Wait(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = undeploycli.ExitFailure
		}
	}

	outcome := undeployCLIOutcome{
		stderr:   p.stderr.String(),
		exitCode: exitCode,
	}

	if p.stdout.Len() > 0 {
		if err := json.Unmarshal(p.stdout.Bytes(), &outcome.report); err != nil {
			t.Fatalf("decoding the undeploy report: %v\nstdout: %s\nstderr: %s",
				err, p.stdout.String(), outcome.stderr)
		}
	}

	return outcome
}

// runUndeployCLI executes one complete live undeploy invocation.
func (s *scenario) runUndeployCLI(t *testing.T, extra ...string) undeployCLIOutcome {
	t.Helper()

	return s.startUndeployCLI(t, extra...).wait(t)
}

// startNameValidateCLI starts the real CLI's validate command in name
// mode — no local module inputs — against the engine's cluster, with
// JSON output, an optional working directory, and optional extra
// environment entries that replace the ambient related-image sources.
func (s *scenario) startNameValidateCLI(
	t *testing.T,
	dir string,
	env []string,
	extra ...string,
) *validateProcess {
	t.Helper()

	live := engine(t)

	args := []string{
		"module", "validate", s.name,
		"--kubeconfig", live.KubeconfigPath(),
		"--context", live.ContextName(),
		"--output", "json",
	}
	args = append(args, extra...)

	process := &validateProcess{
		command: exec.CommandContext(t.Context(), cliBinary, args...),
	}
	process.command.Dir = dir
	process.command.Stdout = &process.stdout
	process.command.Stderr = &process.stderr

	if env != nil {
		inherited := slices.DeleteFunc(os.Environ(), func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return key == "RELATED_IMAGE_MOCK_CONTROLLER" || key == "RELATED_IMAGE_ALPHA"
		})
		process.command.Env = slices.Concat(inherited, env)
	}

	if err := process.command.Start(); err != nil {
		t.Fatalf("starting module validate: %v", err)
	}

	return process
}

// runNameValidateCLI executes one complete live name-mode validate
// invocation from the ambient environment.
func (s *scenario) runNameValidateCLI(t *testing.T, extra ...string) validateCLIOutcome {
	t.Helper()

	return s.startNameValidateCLI(t, "", nil, extra...).wait(t)
}

// lifecycleHeldFinalizer is the only finalizer the lifecycle scenarios
// own. It is added and removed by the test alone, under exact UID
// guards, on objects the scenario tracks — never by production code.
const lifecycleHeldFinalizer = "e2e.platform.opendatahub.io/held"

// holdFinalizer adds the test-owned finalizer to one tracked object
// under its exact UID and registers the matching release, so cleanup
// never leaves a held object behind.
func (s *scenario) holdFinalizer(
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
	uid types.UID,
) {
	t.Helper()

	s.patchHeldFinalizer(t.Context(), t, gvk, key, uid, true)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()

		s.patchHeldFinalizer(ctx, t, gvk, key, uid, false)
	})
}

// releaseFinalizer removes the test-owned finalizer under the exact
// UID: the deliberate release of one test-owned fixture, never a
// production finalizer-removal capability.
func (s *scenario) releaseFinalizer(
	ctx context.Context,
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
	uid types.UID,
) {
	t.Helper()

	s.patchHeldFinalizer(ctx, t, gvk, key, uid, false)
}

// patchHeldFinalizer adds or removes the test-owned finalizer with an
// optimistic-lock patch; an object that is already gone, or whose UID
// was replaced, is never touched.
func (s *scenario) patchHeldFinalizer(
	ctx context.Context,
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
	uid types.UID,
	hold bool,
) {
	t.Helper()

	kube := engine(t).Client()

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(gvk)

		if err := kube.Get(ctx, key, current); err != nil {
			return err
		}

		if current.GetUID() != uid {
			return fmt.Errorf("%s %s has unexpected UID %s (tracked %s)",
				gvk.Kind, key, current.GetUID(), uid)
		}

		finalizers := current.GetFinalizers()
		held := slices.Contains(finalizers, lifecycleHeldFinalizer)

		if hold == held {
			return nil
		}

		before := current.DeepCopy()

		if hold {
			current.SetFinalizers(append(finalizers, lifecycleHeldFinalizer))
		} else {
			current.SetFinalizers(slices.DeleteFunc(slices.Clone(finalizers),
				func(name string) bool { return name == lifecycleHeldFinalizer }))
		}

		return kube.Patch(ctx, current,
			crclient.MergeFromWithOptions(before, crclient.MergeFromWithOptimisticLock{}))
	})

	switch {
	case err == nil:
		return
	case apierrors.IsNotFound(err):
		return
	}

	t.Errorf("patching the held finalizer of %s %s (uid %s): %v", gvk.Kind, key, uid, err)
}

// setOwnerReferences replaces one tracked object's owner references
// under its exact UID; no arguments clear them. The references are
// plain metadata the ancestry walks observe — the scenario never
// relies on the control plane maintaining them.
func (s *scenario) setOwnerReferences(
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
	uid types.UID,
	owners ...metav1.OwnerReference,
) {
	t.Helper()

	g := NewWithT(t)

	kube := engine(t).Client()

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(gvk)

		if err := kube.Get(t.Context(), key, current); err != nil {
			return err
		}

		if current.GetUID() != uid {
			return fmt.Errorf("%s %s has unexpected UID %s (tracked %s)",
				gvk.Kind, key, current.GetUID(), uid)
		}

		before := current.DeepCopy()
		current.SetOwnerReferences(owners)

		return kube.Patch(t.Context(), current,
			crclient.MergeFromWithOptions(before, crclient.MergeFromWithOptimisticLock{}))
	})
	g.Expect(err).To(Succeed())
}

// ownerReferenceTo builds one plain owner reference — never a
// controller, blocking only when asked. The ancestry walks follow
// every reference regardless of its flags.
func ownerReferenceTo(
	gvk schema.GroupVersionKind,
	name string,
	uid types.UID,
	block bool,
) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion:         gvk.GroupVersion().String(),
		Kind:               gvk.Kind,
		Name:               name,
		UID:                uid,
		Controller:         ptr.To(false),
		BlockOwnerDeletion: ptr.To(block),
	}
}

// awaitObjectGone proves the identified object no longer exists. A
// replacement under the same key is a loud failure, never evidence of
// removal.
func (s *scenario) awaitObjectGone(
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
	uid types.UID,
) {
	t.Helper()

	kube := engine(t).Client()

	NewWithT(t).Eventually(func() error {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(gvk)

		err := kube.Get(t.Context(), key, current)
		switch {
		case isAbsent(err):
			return nil
		case err != nil:
			return err
		case current.GetUID() != uid:
			return fmt.Errorf("%s %s was replaced: UID %s replaced tracked %s",
				gvk.Kind, key, current.GetUID(), uid)
		default:
			return fmt.Errorf("%s %s (uid %s) is still present", gvk.Kind, key, uid)
		}
	}).WithContext(t.Context()).WithTimeout(3 * time.Minute).
		WithPolling(250 * time.Millisecond).Should(Succeed())
}

// awaitTerminating proves the identified object carries a deletion
// timestamp while keeping its exact UID — observed garbage collection
// in progress, blocked by the test-owned finalizer.
func (s *scenario) awaitTerminating(
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
	uid types.UID,
) {
	t.Helper()

	kube := engine(t).Client()

	NewWithT(t).Eventually(func() error {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(gvk)

		if err := kube.Get(t.Context(), key, current); err != nil {
			return err
		}

		if current.GetUID() != uid {
			return fmt.Errorf("%s %s was replaced: UID %s replaced tracked %s",
				gvk.Kind, key, current.GetUID(), uid)
		}

		if current.GetDeletionTimestamp() == nil {
			return fmt.Errorf("%s %s (uid %s) is not terminating", gvk.Kind, key, uid)
		}

		return nil
	}).WithContext(t.Context()).WithTimeout(time.Minute).
		WithPolling(100 * time.Millisecond).Should(Succeed())
}

// assertIntact proves the identified object is still present under
// its exact UID with no deletion timestamp — direct evidence a
// blocked or dry-run undeploy mutated nothing.
func (s *scenario) assertIntact(
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
	uid types.UID,
) {
	t.Helper()

	g := NewWithT(t)

	current := &unstructured.Unstructured{}
	current.SetGroupVersionKind(gvk)

	g.Expect(engine(t).Client().Get(t.Context(), key, current)).To(Succeed(),
		"%s %s (uid %s) was expected intact", gvk.Kind, key, uid)
	g.Expect(current.GetUID()).To(Equal(uid),
		"%s %s was replaced: UID %s replaced tracked %s", gvk.Kind, key, current.GetUID(), uid)
	g.Expect(current.GetDeletionTimestamp()).To(BeNil(),
		"%s %s (uid %s) is terminating", gvk.Kind, key, uid)
}

// deleteTracked deletes one tracked object under its exact UID and
// waits for it to be gone.
func (s *scenario) deleteTracked(
	t *testing.T,
	gvk schema.GroupVersionKind,
	key crclient.ObjectKey,
) {
	t.Helper()

	g := NewWithT(t)

	uid := s.trackedUID(gvk, key)
	g.Expect(uid).NotTo(BeEmpty(), "expected %s %s to be tracked", gvk.Kind, key)

	victim := &unstructured.Unstructured{}
	victim.SetGroupVersionKind(gvk)
	victim.SetNamespace(key.Namespace)
	victim.SetName(key.Name)

	err := engine(t).Client().Delete(t.Context(), victim, &crclient.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	})
	g.Expect(err).To(SatisfyAny(Succeed(), MatchError(apierrors.IsNotFound)))

	s.awaitObjectGone(t, gvk, key, uid)
}

// deployReadyModule deploys the scenario's module in its configured
// format, creates the singleton instance, and waits for the mock
// controller to report it ready against the deployed platform
// version. An empty imagesFile leaves the declared related image
// unresolved: the deployer records the null value.
func (s *scenario) deployReadyModule(t *testing.T, imagesFile string) *unstructured.Unstructured {
	t.Helper()

	g := NewWithT(t)

	s.failClosed(t)
	s.createNamespace(t, s.targetNS)

	if s.format == toolApi.FormatKustomize {
		s.writeKustomizeModule(t, controllerImage(t))
	} else {
		s.writeHelmModule(t, controllerImage(t), nil)
	}

	args := []string{}
	if imagesFile != "" {
		args = append(args, "--related-images-file", imagesFile)
	}

	report, stderr, exit := s.runCLI(t, args...)
	g.Expect(exit).To(Equal(deploycli.ExitSuccess), "%+v\n%s", report, stderr)

	instance := s.createModuleInstance(t, nil)
	awaitMockStatus(t, instance, readyMock("True", platformDeployVersion))

	return instance
}

// heldPayloadName is the scenario's owned blocking dependent.
func (s *scenario) heldPayloadName() string { return "held-payload-" + s.suffix }

// createHeldBlockingPayload creates one ConfigMap in the run namespace
// owned by the definition — controller false, blockOwnerDeletion true
// — carrying the test-held finalizer: the definition's foreground
// deletion barrier cannot complete while it is held.
func (s *scenario) createHeldBlockingPayload(t *testing.T, owner metav1.OwnerReference) {
	t.Helper()

	g := NewWithT(t)

	payload := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       s.runNS,
			Name:            s.heldPayloadName(),
			OwnerReferences: []metav1.OwnerReference{owner},
		},
		Data: map[string]string{"held": "true"},
	}

	g.Expect(engine(t).Client().Create(t.Context(), payload)).To(Succeed())
	g.Expect(s.record(t, configMapGVK, payload)).To(BeTrue())

	key := crclient.ObjectKey{Namespace: s.runNS, Name: s.heldPayloadName()}
	s.holdFinalizer(t, configMapGVK, key, payload.UID)
}

// createForeignDefinition creates one tracked definition referencing
// the scenario's module kind — the same-API sharing blocker — without
// deploying anything.
func (s *scenario) createForeignDefinition(t *testing.T) {
	t.Helper()

	g := NewWithT(t)

	foreign := &toolApi.PlatformModuleDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "other-" + s.suffix},
		Spec: toolApi.PlatformModuleDefinitionSpec{
			Instance: toolApi.Instance{
				Name: "default-other-" + s.suffix,
				Type: toolApi.ModuleType{
					Group:   s.group,
					Version: "v1alpha1",
					Kind:    s.moduleGVK().Kind,
				},
			},
			Controller: toolApi.Controller{
				Deployment: toolApi.ControllerDeployment{
					Container: &toolApi.ContainerDefinition{
						Image: "quay.io/example/controller:v1",
					},
				},
			},
			Manifests: toolApi.Manifests{
				Format: toolApi.FormatHelm,
				Helm:   &toolApi.HelmManifests{Path: "./manifests/chart"},
			},
		},
	}

	g.Expect(engine(t).Client().Create(t.Context(), foreign)).To(Succeed())
	g.Expect(s.record(t, definitionGVK, foreign)).To(BeTrue())
}

// createSecondModuleInstance creates one additional instance of the
// scenario's module kind under a fresh name — the sharing blocker the
// packaged singleton rule would reject.
func (s *scenario) createSecondModuleInstance(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()

	g := NewWithT(t)

	instance := &unstructured.Unstructured{}
	instance.SetGroupVersionKind(s.moduleGVK())
	instance.SetName(name)

	g.Expect(engine(t).Client().Create(t.Context(), instance)).To(Succeed())
	g.Expect(s.record(t, s.moduleGVK(), instance)).To(BeTrue())

	return instance
}

// createOwnedNamespace creates one tracked namespace carrying the
// given owner references: a protected object for the ancestry
// scenarios.
func (s *scenario) createOwnedNamespace(
	t *testing.T,
	name string,
	owners ...metav1.OwnerReference,
) *corev1.Namespace {
	t.Helper()

	g := NewWithT(t)

	namespace := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: name, OwnerReferences: owners},
	}

	g.Expect(engine(t).Client().Create(t.Context(), namespace)).To(Succeed())
	g.Expect(s.record(t, namespaceGVK, namespace)).To(BeTrue())

	return namespace
}

// createChainClusterRole creates one tracked cluster-scoped
// intermediate for the indirect ownership chains.
func (s *scenario) createChainClusterRole(
	t *testing.T,
	name string,
	owners ...metav1.OwnerReference,
) *rbacv1.ClusterRole {
	t.Helper()

	g := NewWithT(t)

	role := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: name, OwnerReferences: owners},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{""},
			Resources: []string{"configmaps"},
			Verbs:     []string{"get"},
		}},
	}

	g.Expect(engine(t).Client().Create(t.Context(), role)).To(Succeed())
	g.Expect(s.record(t, clusterRoleGVK, role)).To(BeTrue())

	return role
}

// setControllerRelatedImage rewrites one injected related-image env
// literal on the tracked controller Deployment, under its exact UID —
// the target drift the recorded validation must catch.
func (s *scenario) setControllerRelatedImage(t *testing.T, name string, value string) {
	t.Helper()

	g := NewWithT(t)

	kube := engine(t).Client()

	key := crclient.ObjectKey{Namespace: s.targetNS, Name: mockControllerName}
	uid := s.trackedUID(deploymentGVK, key)
	g.Expect(uid).NotTo(BeEmpty(), "expected the controller Deployment %s to be tracked", key)

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &appsv1.Deployment{}
		if err := kube.Get(t.Context(), key, current); err != nil {
			return err
		}

		if current.UID != uid {
			return fmt.Errorf("controller Deployment %s has unexpected UID %s", key, current.UID)
		}

		before := current.DeepCopy()

		for i := range current.Spec.Template.Spec.Containers {
			container := &current.Spec.Template.Spec.Containers[i]
			if container.Name != "manager" {
				continue
			}

			for j := range container.Env {
				if container.Env[j].Name == name {
					container.Env[j].Value = value

					break
				}
			}
		}

		return kube.Patch(t.Context(), current,
			crclient.MergeFromWithOptions(before, crclient.MergeFromWithOptimisticLock{}))
	})
	g.Expect(err).To(Succeed())
}
