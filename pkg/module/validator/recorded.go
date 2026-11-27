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
	"cmp"
	"context"
	stderrors "errors"
	"fmt"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/installation"
)

// ValidateRecorded repeatedly observes the live installation named by
// the definition name until every check passes in one cycle, the
// caller's deadline expires, or an execution failure occurs. It
// returns the latest cycle's result and, on execution failure, an
// error classified with ErrValidateRuntime; context cancellation and
// deadline errors keep their identity, and classified installation
// failures — absence, an unusable record, a changed installation —
// keep theirs. It never returns success after the caller's deadline.
func (s *Service) ValidateRecorded(ctx context.Context, name string) (Result, error) {
	if strings.TrimSpace(name) == "" {
		return Result{}, moduleerrors.New(
			moduleerrors.ErrInvalidValidateOptions,
			"recorded validation requires exactly one module definition name",
		)
	}

	if s.installations == nil {
		return Result{}, moduleerrors.New(
			moduleerrors.ErrValidateRuntime,
			"recorded validation requires an installation lookup service",
		)
	}

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	// The first lookup classifies absent installations and unusable
	// records without polling: neither heals inside one validation,
	// and a record that appears later belongs to a different attempt.
	current, err := s.lookupInstallation(ctx, name)
	if err != nil {
		return Result{}, err
	}

	return s.validateRecorded(ctx, current)
}

// validateRecorded runs the recorded poll loop over one established
// installation: the record must be usable, the baseline comes from
// that installation, and every cycle re-reads and compares the live
// definition against it.
func (s *Service) validateRecorded(
	ctx context.Context,
	current installation.Installation,
) (Result, error) {
	if err := installation.ValidateRecord(current); err != nil {
		return Result{}, err
	}

	name := current.Definition.Name
	baseline := current.Baseline()

	var latest Result

	for {
		result, err := s.observeRecorded(ctx, name, baseline)
		if err != nil {
			// A changed installation still returns the partial
			// findings of the last complete cycle.
			if len(latest.Checks) > 0 {
				return latest, err
			}

			return result, err
		}

		latest = result

		if result.Passed() {
			// Success is only reported while the budget is still live;
			// the deadline outcome takes precedence.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return result, ctxErr
			}

			return result, nil
		}

		if err := s.awaitNextCycle(ctx); err != nil {
			return result, err
		}
	}
}

// observeRecorded performs one complete recorded-validation cycle:
// the authoritative definition is re-read and compared against the
// baseline, then discovery, the module CR read, every recorded
// controller target's read, and the primary ConfigMap read feed a
// fresh snapshot. Execution failures still evaluate and return the
// partial cycle; independent reads are collected while the context
// permits.
func (s *Service) observeRecorded(
	ctx context.Context,
	name string,
	baseline installation.Baseline,
) (Result, error) {
	current, err := s.lookupInstallation(ctx, name)
	if err != nil {
		return Result{}, err
	}

	// A changed UID, generation, or attempt never yields a result
	// against a mixed baseline.
	if err := installation.CompareBaselines(baseline, current.Baseline()); err != nil {
		return Result{}, err
	}

	if err := installation.ValidateRecord(current); err != nil {
		return Result{}, err
	}

	record := *current.Record

	selectors := SelectorsFromDefinition(current.Definition)
	if err := ValidateSelectors(selectors, record.Namespace); err != nil {
		return Result{}, err
	}

	snapshot := RecordedSnapshot{
		Selectors: selectors,
		Record:    record,
		Namespace: record.Namespace,
		Installation: InstallationSummary{
			DefinitionName:     current.Definition.Name,
			UID:                current.UID,
			AttemptID:          record.AttemptID,
			RecordedGeneration: record.ObservedGeneration,
			Phase:              record.Phase,
		},
	}

	failures := &cycleError{}

	// Discovery runs every cycle so a previously missing API is
	// rediscovered.
	resources, err := s.discovery(ctx, selectors.Module.GroupVersion().String())
	err = downgradeRequestDeadline(ctx, err)
	failures.record(err, fmt.Sprintf("discover API %s", selectors.Module.GroupVersion()))

	switch {
	case err != nil && apierrors.IsNotFound(err):
		snapshot.Discovery = APIDiscovery{NotFound: true}
	case err != nil:
		snapshot.Discovery = APIDiscovery{Err: err}
	default:
		snapshot.Discovery = APIDiscovery{Resources: resources.APIResources}
	}

	// The module CR is read only through a usable cluster-scoped mapping;
	// a namespaced mapping is never used as a substitute. The plural comes
	// from discovery, never English pluralization.
	if resource, found := ModuleMapping(selectors.Module, snapshot.Discovery.Resources); found && !resource.Namespaced {
		gvr := selectors.Module.GroupVersion().WithResource(resource.Name)

		object, readErr := s.reader(ctx, gvr, "", selectors.ModuleName)
		readErr = downgradeRequestDeadline(ctx, readErr)
		snapshot.Module = failures.observation(object, readErr, fmt.Sprintf(
			"read module %s %q", selectors.Module.Kind, selectors.ModuleName))
	}

	// Independent checks are collected while the context permits; reads
	// against a dead context fail fast anyway.
	if ctx.Err() == nil {
		snapshot.Controllers = make([]ControllerObservation, 0, len(record.Controllers))

		// Every recorded controller placement is observed each cycle,
		// in the stable namespace/name order; no namespace is searched.
		for _, target := range sortedTargets(record.Controllers) {
			object, readErr := s.reader(ctx, deploymentGVR, target.Namespace, target.Name)
			readErr = downgradeRequestDeadline(ctx, readErr)
			observation := failures.observation(object, readErr, fmt.Sprintf(
				"read Deployment %q in namespace %q", target.Name, target.Namespace))

			snapshot.Controllers = append(snapshot.Controllers, ControllerObservation{
				Target:      target,
				Observation: observation,
			})
		}

		object, readErr := s.reader(ctx, configMapGVR, record.Namespace, selectors.ConfigMapName)
		readErr = downgradeRequestDeadline(ctx, readErr)
		snapshot.ConfigMap = failures.observation(object, readErr, fmt.Sprintf(
			"read ConfigMap %q in namespace %q", selectors.ConfigMapName, record.Namespace))
	}

	result := EvaluateRecorded(snapshot)

	return result, failures.err()
}

// sortedTargets returns the recorded controller placements in the
// stable namespace/name check order.
func sortedTargets(targets []v1alpha1.DeploymentController) []v1alpha1.DeploymentController {
	ordered := append([]v1alpha1.DeploymentController(nil), targets...)
	slices.SortStableFunc(ordered, func(a, b v1alpha1.DeploymentController) int {
		return cmp.Or(
			cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Name, b.Name),
		)
	})

	return ordered
}

// lookupInstallation reads one live definition, classifying the
// installation package's failures the way observation cycles classify
// reads: classified module errors and context causes keep their
// identity, and every other failure becomes a validator runtime
// error with the raw cause preserved.
func (s *Service) lookupInstallation(ctx context.Context, name string) (installation.Installation, error) {
	current, err := s.installations.Lookup(ctx, name)
	if err == nil {
		return current, nil
	}

	var moduleErr *moduleerrors.ModuleError

	switch {
	case isContextCause(err):
		return installation.Installation{}, err
	case stderrors.As(err, &moduleErr):
		return installation.Installation{}, err
	default:
		operation := fmt.Sprintf("read module definition %q", name)

		return installation.Installation{}, moduleerrors.New(
			moduleerrors.ErrValidateRuntime,
			"module validation failed to observe the cluster: "+operation+": "+err.Error(),
			moduleerrors.WithCause(fmt.Errorf("%s: %w", operation, err)),
		)
	}
}
