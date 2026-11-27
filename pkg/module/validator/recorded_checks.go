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
	"fmt"
	"strings"

	"github.com/lburgazzoli/odh-platform-tools/pkg/k8s"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
)

// ControllerObservation pairs one recorded controller placement with
// its live Deployment read outcome.
type ControllerObservation struct {
	// Target is the recorded placement this cycle validates.
	Target v1alpha1.DeploymentController

	// Observation is the live Deployment read outcome.
	Observation ObjectObservation
}

// RecordedSnapshot is one complete recorded-validation observation
// cycle: the live definition's selectors, its validated deployment
// record as the expectation, and the read outcomes of the module
// custom resource, every recorded controller placement, and the
// primary platform ConfigMap. It performs no Kubernetes calls of its
// own; a later polling layer populates a fresh snapshot per cycle.
type RecordedSnapshot struct {
	// Selectors identify the observed objects, derived from the live
	// definition.
	Selectors Selectors

	// Record is the installation's deployment record: the exact
	// expectation the controller and platform checks compare against.
	Record v1alpha1.DeploymentRecord

	// Namespace is the recorded primary namespace, which holds the
	// platform ConfigMap.
	Namespace string

	// Installation reports the attempt metadata of the cycle.
	Installation InstallationSummary

	// Discovery is the module group/version discovery outcome.
	Discovery APIDiscovery

	// Module is the module custom resource read outcome, populated
	// only when a usable cluster-scoped mapping exists.
	Module ObjectObservation

	// Controllers are the recorded controller placements with their
	// live Deployment read outcomes, sorted by namespace and name.
	Controllers []ControllerObservation

	// ConfigMap is the primary platform ConfigMap read outcome, in the
	// recorded namespace.
	ConfigMap ObjectObservation
}

// EvaluateRecorded judges one complete recorded-validation cycle. It
// performs no I/O and no mutation; every read outcome is already in
// the snapshot. The stable check order is the four module checks, the
// four controller checks per recorded target sorted by namespace and
// name, then the two platform checks; a single target still yields
// ten checks, and per-check namespace and name disambiguate repeated
// identifiers. The validator verifies the record before calling this evaluator.
func EvaluateRecorded(snapshot RecordedSnapshot) Result {
	result := Result{
		Namespace:    snapshot.Namespace,
		Installation: &snapshot.Installation,
	}

	checks := make([]CheckResult, 0, 10)

	var moduleFetched bool
	var status statusObservation

	checks, moduleFetched, status = appendModuleChecks(
		checks, snapshot.Selectors, snapshot.Discovery, snapshot.Module)

	for i := range snapshot.Controllers {
		controller := &snapshot.Controllers[i]

		checks = append(checks,
			evaluateDeployment(controller.Target.Namespace, snapshot.Selectors, controller.Observation),
			evaluateRecordedControllerImage(controller.Target, controller.Observation),
			evaluateRecordedInitContainer(controller.Target, controller.Observation),
			evaluateRecordedRelatedImages(controller.Target, controller.Observation))
	}

	configCheck, platformVersion, platformVersionValid := evaluatePlatformConfigVersion(
		snapshot.Namespace, snapshot.Selectors, snapshot.ConfigMap, snapshot.Record.PlatformVersion)
	checks = append(checks, configCheck)

	checks = append(checks, evaluatePlatformConsumed(
		snapshot.Selectors, moduleFetched, status,
		snapshot.Selectors.ConfigMapName, platformVersion, platformVersionValid))

	result.Checks = checks

	return result
}

// evaluateRecordedControllerImage proves the main container of one
// recorded placement runs exactly the recorded effective image: the
// record carries the deploy-time resolution, so the comparison is a
// literal equality, never a token check.
func evaluateRecordedControllerImage(
	target v1alpha1.DeploymentController,
	observation ObjectObservation,
) CheckResult {
	identity := CheckResult{
		ID:        CheckControllerImage,
		GVK:       k8s.Deployment,
		Namespace: target.Namespace,
		Name:      target.Name,
	}

	template, reason := deploymentTemplate(target.Namespace, observation)
	if reason != "" {
		return skipped(identity, "controller image validation "+reason)
	}

	findings := append([]violation{}, template.containerFindings...)

	container := findContainer(template.containers, target.Container.Name)
	if container == nil {
		findings = append(findings, violation{
			field: "spec.template.spec.containers",
			message: fmt.Sprintf("container %q was not found in Deployment %q; the deployment record selects it as the controller container",
				target.Container.Name, target.Name),
		})
	} else {
		findings = append(findings, recordedImageFindings(
			fmt.Sprintf("spec.template.spec.containers[%d].image", container.Index),
			"container", container.Name, container.Image, target.Container.Image)...)
	}

	if len(findings) == 0 {
		return passed(identity, fmt.Sprintf(
			"container %q runs the recorded image %s", container.Name, container.Image))
	}

	return failedFindings(identity, findings)
}

// evaluateRecordedInitContainer proves the recorded init container of
// one placement exists and runs exactly its recorded effective image.
// A placement that records no init container passes with a
// not-applicable explanation: the definition selects none, and record
// validation has proved the agreement.
func evaluateRecordedInitContainer(
	target v1alpha1.DeploymentController,
	observation ObjectObservation,
) CheckResult {
	identity := CheckResult{
		ID:        CheckInitContainer,
		GVK:       k8s.Deployment,
		Namespace: target.Namespace,
		Name:      target.Name,
	}

	if target.InitContainer == nil {
		return passed(identity, "not applicable: the deployment record selects no init container")
	}

	template, reason := deploymentTemplate(target.Namespace, observation)
	if reason != "" {
		return skipped(identity, "init container validation "+reason)
	}

	findings := append([]violation{}, template.initContainerFindings...)

	init := findContainer(template.initContainers, target.InitContainer.Name)
	if init == nil {
		findings = append(findings, violation{
			field: "spec.template.spec.initContainers",
			message: fmt.Sprintf("init container %q was not found in Deployment %q; the deployment record selects it as the controller init container",
				target.InitContainer.Name, target.Name),
		})
	} else {
		findings = append(findings, recordedImageFindings(
			fmt.Sprintf("spec.template.spec.initContainers[%d].image", init.Index),
			"init container", init.Name, init.Image, target.InitContainer.Image)...)
	}

	if len(findings) == 0 {
		return passed(identity, fmt.Sprintf(
			"init container %q runs the recorded image %s", init.Name, init.Image))
	}

	return failedFindings(identity, findings)
}

// evaluateRecordedRelatedImages proves every recorded related-image
// value is exactly what the live main container runs. A missing or
// explicitly empty recorded value fails even when the live container
// carries something: neither is a satisfied image requirement. A
// placement that records no related images passes with a
// not-applicable explanation.
func evaluateRecordedRelatedImages(
	target v1alpha1.DeploymentController,
	observation ObjectObservation,
) CheckResult {
	identity := CheckResult{
		ID:        CheckRelatedImages,
		GVK:       k8s.Deployment,
		Namespace: target.Namespace,
		Name:      target.Name,
	}

	if len(target.RelatedImages) == 0 {
		return passed(identity, "not applicable: the deployment record declares no related images")
	}

	template, reason := deploymentTemplate(target.Namespace, observation)
	if reason != "" {
		return skipped(identity, "related images validation "+reason)
	}

	findings := append([]violation{}, template.containerFindings...)

	container := findContainer(template.containers, target.Container.Name)
	if container == nil {
		findings = append(findings, violation{
			field: "spec.template.spec.containers",
			message: fmt.Sprintf("container %q was not found in Deployment %q; the deployment record selects it as the controller container",
				target.Container.Name, target.Name),
		})
	} else {
		for _, related := range target.RelatedImages {
			field := fmt.Sprintf("spec.template.spec.containers[%d].env", container.Index)

			switch {
			case related.Value == nil:
				findings = append(findings, violation{
					field: field,
					message: fmt.Sprintf(
						"related image %q has no recorded value; the deployer could not resolve it as a literal, so it is not a satisfied image requirement; redeploy the module with the image environment set",
						related.Name),
				})
			case *related.Value == "":
				findings = append(findings, violation{
					field: field,
					message: fmt.Sprintf(
						"related image %q is recorded with an explicitly empty value, which is not a satisfied image requirement",
						related.Name),
				})
			default:
				value, found := container.Env[related.Name]
				switch {
				case !found:
					findings = append(findings, violation{
						field: field,
						message: fmt.Sprintf("related image %q is not set on controller container %q",
							related.Name, container.Name),
					})
				case value != *related.Value:
					findings = append(findings, violation{
						field: field,
						message: fmt.Sprintf("related image %q is %q; want the recorded value %q",
							related.Name, value, *related.Value),
					})
				}
			}
		}
	}

	if len(findings) == 0 {
		names := make([]string, 0, len(target.RelatedImages))
		for _, related := range target.RelatedImages {
			names = append(names, related.Name)
		}

		return passed(identity, fmt.Sprintf(
			"controller container %q sets every recorded related image env var to its recorded value (%s)",
			container.Name, strings.Join(names, ", ")))
	}

	return failedFindings(identity, findings)
}

// recordedImageFindings judges one live container image against the
// recorded effective literal. The comparison is exact: the record
// carries the deploy-time resolution, so an equivalent-but-different
// reference is a finding, and there is no token case to weaken.
func recordedImageFindings(field string, role string, name string, live string, expected string) []violation {
	if live != expected {
		return []violation{{
			field:   field,
			message: fmt.Sprintf("%s %q image is %q; want the recorded image %q", role, name, live, expected),
		}}
	}

	return nil
}
