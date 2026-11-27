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

package undeploy

import (
	"fmt"
	"io"
	"strings"

	jsonv2 "encoding/json/v2"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/undeployer"
)

// Report statuses of one undeploy invocation. "planned" is a
// successful dry run; "complete" never claims more than the confirmed
// stage completions and safe no-ops it reports.
const (
	StatusComplete   = "complete"
	StatusPlanned    = "planned"
	StatusIncomplete = "incomplete"
)

// Report is the CLI's undeploy result.
type Report struct {
	// Definition is the selected PlatformModuleDefinition name.
	Definition string `json:"definition"`

	// DefinitionUID is the selected definition's server identity when
	// known; empty in recovery mode.
	DefinitionUID string `json:"definitionUID,omitzero"`

	// Instance is the selected module custom resource type; empty
	// before the identity was resolved.
	Instance InstanceReport `json:"instance,omitzero"`

	// InstanceName is the selected module custom resource name.
	InstanceName string `json:"instanceName,omitzero"`

	// ModuleCRD is the backing module custom resource definition name
	// when positively identified.
	ModuleCRD string `json:"moduleCRD,omitzero"`

	// PreserveCRDs reports the preserve-crds policy.
	PreserveCRDs bool `json:"preserveCRDs"`

	// DryRun reports whether any mutation was possible.
	DryRun bool `json:"dryRun"`

	// Status is the invocation outcome: complete, planned, or
	// incomplete.
	Status string `json:"status"`

	// Stages are the attempted and completed phases, in order.
	Stages []StageReport `json:"stages"`

	// Actions are the direct actions in execution order with their
	// outcomes.
	Actions []ActionReport `json:"actions"`

	// Notice reports invocation-wide limits: unchecked leftovers of a
	// name-only no-op, or dry-run inventory limits.
	Notice string `json:"notice,omitzero"`

	// Failure is the classified execution failure of one undeploy
	// invocation.
	Failure *Failure `json:"failure,omitzero"`
}

// InstanceReport identifies the selected module custom resource type.
type InstanceReport struct {
	Group   string `json:"group,omitzero"`
	Version string `json:"version,omitzero"`
	Kind    string `json:"kind,omitzero"`
}

// StageReport is one teardown phase's progress.
type StageReport struct {
	Stage   string `json:"stage"`
	State   string `json:"state"`
	Message string `json:"message,omitzero"`
}

// ActionReport is one ordered teardown action and its outcome.
type ActionReport struct {
	Stage   string `json:"stage"`
	Target  string `json:"target"`
	Outcome string `json:"outcome"`
	Message string `json:"message,omitzero"`
}

// Failure is the classified execution failure of one undeploy
// invocation.
type Failure struct {
	Category string `json:"category"`
	Message  string `json:"message"`
}

// newReport projects one undeploy outcome. Stages and actions are
// always arrays, never null, even when nothing was attempted.
func newReport(
	identity string,
	result undeployer.Result,
	failure *Failure,
	status string,
) Report {
	report := Report{
		Definition:    identity,
		DefinitionUID: string(result.DefinitionUID),
		Instance: InstanceReport{
			Group:   result.Instance.Group,
			Version: result.Instance.Version,
			Kind:    result.Instance.Kind,
		},
		InstanceName: result.InstanceName,
		ModuleCRD:    result.ModuleCRDName,
		PreserveCRDs: result.PreserveCRDs,
		DryRun:       result.DryRun,
		Status:       status,
		Stages:       make([]StageReport, 0, len(result.Stages)),
		Actions:      make([]ActionReport, 0, len(result.Actions)),
		Notice:       result.Notice,
		Failure:      failure,
	}

	for i := range result.Stages {
		stage := result.Stages[i]
		report.Stages = append(report.Stages, StageReport{
			Stage:   string(stage.Stage),
			State:   string(stage.State),
			Message: stage.Message,
		})
	}

	for i := range result.Actions {
		action := result.Actions[i]
		report.Actions = append(report.Actions, ActionReport{
			Stage:   string(action.Stage),
			Target:  action.Target.Describe(),
			Outcome: string(action.Outcome),
			Message: action.Message,
		})
	}

	return report
}

// writeReport writes one report in the requested format.
func writeReport(w io.Writer, format string, report Report) error {
	switch format {
	case FormatText:
		return writeTextReport(w, report)
	case FormatJSON:
		return writeJSONReport(w, report)
	default:
		return fmt.Errorf("unsupported output format %q", format)
	}
}

func writeJSONReport(w io.Writer, report Report) error {
	encoded, err := jsonv2.Marshal(report)
	if err != nil {
		return fmt.Errorf("encode json report: %w", err)
	}

	if _, err := w.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write json report: %w", err)
	}

	return nil
}

// writeTextReport prints the selected identity and policy, every stage
// and action in order, the invocation notice, and the failure. Stage
// completion is described exactly as the service reported it — never
// more strongly than the confirmed deletion barrier.
func writeTextReport(w io.Writer, report Report) error {
	var builder strings.Builder

	fmt.Fprintf(&builder, "module undeploy %s: %s\n", report.Definition, report.Status)

	if report.DefinitionUID != "" {
		fmt.Fprintf(&builder, "definition uid: %s\n", report.DefinitionUID)
	}

	if report.Instance.Kind != "" {
		instance := report.Instance.Kind
		if report.Instance.Group != "" || report.Instance.Version != "" {
			instance = report.Instance.Group + "/" + report.Instance.Version + "/" + report.Instance.Kind
		}

		fmt.Fprintf(&builder, "instance: %s %s\n", instance, report.InstanceName)
	}

	if report.ModuleCRD != "" {
		fmt.Fprintf(&builder, "module CRD: %s\n", report.ModuleCRD)
	}

	if report.PreserveCRDs {
		fmt.Fprintf(&builder, "preserve-crds: true\n")
	}

	for i := range report.Stages {
		stage := report.Stages[i]

		fmt.Fprintf(&builder, "stage %s: %s", stage.Stage, stage.State)

		if stage.Message != "" {
			fmt.Fprintf(&builder, " - %s", stage.Message)
		}

		builder.WriteString("\n")
	}

	for i := range report.Actions {
		action := report.Actions[i]

		fmt.Fprintf(&builder, "%s: %s: %s", action.Stage, action.Target, action.Outcome)

		if action.Message != "" {
			fmt.Fprintf(&builder, " - %s", action.Message)
		}

		builder.WriteString("\n")
	}

	if report.Notice != "" {
		fmt.Fprintf(&builder, "notice: %s\n", report.Notice)
	}

	if report.Failure != nil {
		fmt.Fprintf(&builder, "%s: %s\n", report.Failure.Category, report.Failure.Message)
	}

	if _, err := io.WriteString(w, builder.String()); err != nil {
		return fmt.Errorf("write text report: %w", err)
	}

	return nil
}
