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

package undeployer

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// Stage is one teardown phase, in execution order.
type Stage string

const (
	// StagePreflight resolves teardown targets.
	StagePreflight Stage = "preflight"

	// StageInstance deletes the selected module custom resource.
	StageInstance Stage = "instance"

	// StageInstallation foreground-deletes the selected definition.
	StageInstallation Stage = "installation"

	// StageModuleCRD deletes the backing module custom resource
	// definition.
	StageModuleCRD Stage = "module-crd"
)

// Outcome is one reported action's result.
type Outcome string

const (
	// OutcomePlanned marks an action a dry-run would take.
	OutcomePlanned Outcome = "planned"

	// OutcomeDeleted marks an action that deleted its target.
	OutcomeDeleted Outcome = "deleted"

	// OutcomeAlreadyAbsent marks a target that was already gone.
	OutcomeAlreadyAbsent Outcome = "already absent"

	// OutcomePreserved marks a target deliberately not deleted.
	OutcomePreserved Outcome = "preserved"
)

// StageState reports one stage's progress.
type StageState string

const (
	// StageStatePlanned marks a stage a dry-run would run.
	StageStatePlanned StageState = "planned"

	// StageStateCompleted marks a stage whose targets are gone.
	StageStateCompleted StageState = "completed"

	// StageStateSkipped marks a stage that does not apply — no backing
	// CRD, a preserved CRD, or an absent owner.
	StageStateSkipped StageState = "skipped"
)

// Target identifies one direct teardown or protection target.
type Target struct {
	// GVK is the target's group/version/kind.
	GVK schema.GroupVersionKind

	// Namespace is the target's namespace; empty is cluster-scoped.
	Namespace string

	// Name is the target's object name.
	Name string

	// UID is the target's live server identity when known.
	UID types.UID
}

// Describe renders a safe target identity for messages.
func (t Target) Describe() string {
	if t.Namespace == "" {
		return t.GVK.Kind + " " + "\"" + t.Name + "\""
	}

	return t.GVK.Kind + " " + "\"" + t.Name + "\" in namespace \"" + t.Namespace + "\""
}

// Action is one ordered teardown action and its outcome. Outcomes are
// reported per direct target; foreground garbage collection of owned
// dependents is described by the owning action's message, never
// enumerated.
type Action struct {
	// Stage is the action's phase.
	Stage Stage

	// Target is the direct object the action addresses.
	Target Target

	// Outcome is what happened, or would happen under dry-run.
	Outcome Outcome

	// Message explains the outcome, including owned-cleanup semantics
	// for foreground deletions.
	Message string
}

// StageReport is one stage's progress in the ordered stage list.
type StageReport struct {
	// Stage is the reported phase.
	Stage Stage

	// State is the phase's progress.
	State StageState

	// Message explains a skip or the stage's completion boundary.
	Message string
}

// Result is one undeploy invocation's outcome: the selected identity,
// preserve policy, ordered stages and actions, and any notice. It is
// returned with failures so confirmed partial progress is never lost.
type Result struct {
	// DefinitionName is the selected PlatformModuleDefinition name.
	DefinitionName string

	// DefinitionUID is the live definition's server identity when
	// known.
	DefinitionUID types.UID

	// Instance is the selected module custom resource type.
	Instance schema.GroupVersionKind

	// InstanceName is the selected module custom resource name.
	InstanceName string

	// ModuleCRDName is the backing module custom resource definition
	// name when positively identified.
	ModuleCRDName string

	// ModuleCRDUID is the backing CRD's server identity when known.
	ModuleCRDUID types.UID

	// PreserveCRDs reports the preserve-crds policy.
	PreserveCRDs bool

	// DryRun reports whether any mutation was possible.
	DryRun bool

	// Stages are the attempted and completed phases, in order.
	Stages []StageReport

	// Actions are the direct actions in execution order with their
	// outcomes.
	Actions []Action

	// Notice describes a dry run or an already absent definition.
	Notice string
}

// record appends one action.
func (r *Result) record(stage Stage, target Target, outcome Outcome, message string) {
	r.Actions = append(r.Actions, Action{
		Stage:   stage,
		Target:  target,
		Outcome: outcome,
		Message: message,
	})
}

// stage appends one stage report.
func (r *Result) stage(stage Stage, state StageState, message string) {
	r.Stages = append(r.Stages, StageReport{
		Stage:   stage,
		State:   state,
		Message: message,
	})
}
