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
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/undeployer"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/exit"
)

// recordingUndeploy is a fake undeploy action boundary recording every
// invocation.
type recordingUndeploy struct {
	calls    int
	contexts []context.Context
	getters  []genericclioptions.RESTClientGetter
	options  []Options

	result undeployer.Result
	err    error
}

// undeploy records one invocation and returns the scripted outcome.
func (r *recordingUndeploy) undeploy(
	ctx context.Context,
	getter genericclioptions.RESTClientGetter,
	options Options,
) (undeployer.Result, error) {
	r.calls++
	r.contexts = append(r.contexts, ctx)
	r.getters = append(r.getters, getter)
	r.options = append(r.options, options)

	return r.result, r.err
}

// executeUndeploy runs one undeploy command execution with captured
// streams.
func executeUndeploy(
	ctx context.Context,
	t *testing.T,
	action Run,
	args ...string,
) (string, string, error) {
	t.Helper()

	command := NewUndeployCommand(action, genericclioptions.NewConfigFlags(true))

	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.SetArgs(args)

	// The execution runs first: its captured streams are read only
	// after it returns.
	err := command.ExecuteContext(ctx)

	return stdout.String(), stderr.String(), err
}

// TestOptionsValidate checks the invocation-settings boundary: exactly
// one selector, no blank names, and a positive budget.
func TestOptionsValidate(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	valid := Options{Name: "odh-kueue", Timeout: DefaultTimeout}
	g.Expect(valid.Validate()).To(Succeed())

	neither := Options{Timeout: time.Second}
	g.Expect(errors.Is(neither.Validate(), moduleerrors.ErrInvalidUndeployOptions)).To(BeTrue())

	blank := Options{Name: "  ", Timeout: time.Second}
	g.Expect(errors.Is(blank.Validate(), moduleerrors.ErrInvalidUndeployOptions)).To(BeTrue())

	budget := Options{Name: "odh-kueue"}
	g.Expect(errors.Is(budget.Validate(), moduleerrors.ErrInvalidUndeployOptions)).To(BeTrue())
}

// TestClassify checks the classified failure categories and exit codes.
func TestClassify(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tests := []struct {
		err      error
		category string
		code     int
	}{
		{nil, "", ExitSuccess},
		{context.Canceled, FailureCancelled, ExitFailure},
		{context.DeadlineExceeded, FailureTimeout, ExitFailure},
		{moduleerrors.New(moduleerrors.ErrInvalidUndeployOptions, "x"), FailureInvalidOptions, ExitUsage},
		{moduleerrors.New(moduleerrors.ErrInvalidDefinition, "x"), FailureDefinition, ExitUsage},
		{moduleerrors.New(moduleerrors.ErrUndeployBlocked, "x"), FailureBlocked, ExitFailure},
		{moduleerrors.New(moduleerrors.ErrUndeployDelete, "x"), FailureDelete, ExitFailure},
		{moduleerrors.New(moduleerrors.ErrUndeployWait, "x"), FailureWait, ExitFailure},
		{errors.New("connection refused"), FailureRuntime, ExitFailure},
	}

	for _, test := range tests {
		category, code := classify(test.err)
		g.Expect(category).To(Equal(test.category), "error %v", test.err)
		g.Expect(code).To(Equal(test.code), "error %v", test.err)
	}
}

// TestUndeployCommandNameModeForwardsSelector proves the positional
// definition name, the policy flags, and the caller's context reach
// the action, and a successful result renders the complete report.
func TestUndeployCommandNameModeForwardsSelector(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	ctx := t.Context()
	recorder := &recordingUndeploy{
		result: undeployer.Result{
			DefinitionUID: "uid-1",
			InstanceName:  "default",
			ModuleCRDName: "kueuemodules.kueue.opendatahub.io",
			PreserveCRDs:  true,
			Stages:        []undeployer.StageReport{{Stage: "instance", State: "complete"}},
			Actions: []undeployer.Action{{
				Stage: "instance",
				Target: undeployer.Target{
					GVK:       schema.GroupVersionKind{Group: "kueue.opendatahub.io", Version: "v1alpha1", Kind: "KueueModule"},
					Namespace: "ns",
					Name:      "kueue",
				},
				Outcome: "deleted",
			}},
		},
	}

	stdout, stderr, err := executeUndeploy(ctx, t, recorder.undeploy,
		"odh-kueue", "--preserve-crds", "--timeout", "90s")

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(stderr).To(BeEmpty())

	g.Expect(recorder.calls).To(Equal(1))
	g.Expect(recorder.contexts).To(HaveLen(1))
	g.Expect(recorder.contexts[0]).To(Equal(ctx))
	g.Expect(recorder.options).To(HaveLen(1))
	g.Expect(recorder.options[0].Name).To(Equal("odh-kueue"))
	g.Expect(recorder.options[0].PreserveCRDs).To(BeTrue())
	g.Expect(recorder.options[0].DryRun).To(BeFalse())
	g.Expect(recorder.options[0].Timeout).To(Equal(90 * time.Second))

	g.Expect(stdout).To(ContainSubstring("module undeploy odh-kueue: complete"))
	g.Expect(stdout).To(ContainSubstring("definition uid: uid-1"))
	g.Expect(stdout).To(ContainSubstring("preserve-crds: true"))
	g.Expect(stdout).To(ContainSubstring("stage instance: complete"))
	g.Expect(stdout).To(ContainSubstring(`instance: KueueModule "kueue" in namespace "ns": deleted`))
}

// TestUndeployCommandDryRunReportsPlanned proves a successful dry run
// is a preview, never a completion claim.
func TestUndeployCommandDryRunReportsPlanned(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	recorder := &recordingUndeploy{}

	stdout, _, err := executeUndeploy(t.Context(), t, recorder.undeploy,
		"odh-kueue", "--dry-run")

	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(recorder.options[0].DryRun).To(BeTrue())
	g.Expect(stdout).To(ContainSubstring("module undeploy odh-kueue: planned"))
}

// TestUndeployCommandInvalidSelectorFailsUsage proves selector and
// budget failures exit 2 before any action invocation.
func TestUndeployCommandInvalidSelectorFailsUsage(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tests := [][]string{
		{" ", "--timeout", "1s"},

		{"odh-kueue", "--timeout", "0"},
	}

	for _, args := range tests {
		recorder := &recordingUndeploy{}

		_, stderr, err := executeUndeploy(t.Context(), t, recorder.undeploy, args...)

		g.Expect(err).To(HaveOccurred(), "args %v", args)
		g.Expect(exitCodeOf(err)).To(Equal(ExitUsage), "args %v", args)
		g.Expect(stderr).To(ContainSubstring("invalid-options"), "args %v", args)
		g.Expect(recorder.calls).To(Equal(0), "args %v", args)
	}
}

// TestUndeployCommandRejectsNamespace proves the namespace flag is not
// accepted in any form.
func TestUndeployCommandRejectsNamespace(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	for _, args := range [][]string{
		{"odh-kueue", "--namespace", "ns"},
		{"odh-kueue", "-n", "ns"},
	} {
		recorder := &recordingUndeploy{}

		_, _, err := executeUndeploy(t.Context(), t, recorder.undeploy, args...)

		g.Expect(err).To(HaveOccurred(), "args %v", args)
		g.Expect(exitCodeOf(err)).To(Equal(ExitUsage), "args %v", args)
		g.Expect(recorder.calls).To(Equal(0), "args %v", args)
	}
}

// TestUndeployCommandHelpListsPolicyFlags proves the command help
// documents the selector and policy surface without a namespace flag.
func TestUndeployCommandHelpListsPolicyFlags(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	command := NewUndeployCommand(nil, genericclioptions.NewConfigFlags(true))

	g.Expect(command.Use).To(Equal("undeploy NAME"))
	g.Expect(command.Flags().Lookup("config")).To(BeNil())
	g.Expect(command.Flags().Lookup("preserve-crds")).NotTo(BeNil())
	g.Expect(command.Flags().Lookup("dry-run")).NotTo(BeNil())
	g.Expect(command.Flags().Lookup("timeout")).NotTo(BeNil())
	g.Expect(command.Flags().Lookup("output")).NotTo(BeNil())
	g.Expect(command.Flags().Lookup("namespace")).To(BeNil())
	g.Expect(command.Flags().ShorthandLookup("n")).To(BeNil())

	var help bytes.Buffer
	command.SetOut(&help)
	command.SetArgs([]string{"--help"})

	g.Expect(command.Execute()).To(Succeed())
	g.Expect(help.String()).To(ContainSubstring("Delete the selected instance"))
	g.Expect(help.String()).To(ContainSubstring("--preserve-crds"))
}

// exitCodeOf extracts the classified process exit status the way main
// reports it: exit.Error keeps its code, and every unclassified
// command or flag failure is a usage failure.
func exitCodeOf(err error) int {
	var coder *exit.Error
	if errors.As(err, &coder) {
		return coder.ExitCode()
	}

	return ExitUsage
}
