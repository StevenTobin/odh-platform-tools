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

// Package undeploy provides the module undeploy command and reports.
package undeploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/dynamic"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/undeployer"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/exit"
)

// Process exit statuses.
const (
	ExitSuccess = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// DefaultTimeout is the overall teardown budget unless overridden.
const DefaultTimeout = undeployer.DefaultTimeout

// Options selects the definition and teardown settings.
type Options struct {
	// Name selects the live PlatformModuleDefinition by name.
	Name string

	// PreserveCRDs retains the backing module custom resource
	// definition instead of deleting it.
	PreserveCRDs bool

	// DryRun reports the teardown plan without any mutation.
	DryRun bool

	// Timeout is the overall budget covering acquisition, lookups,
	// preflight, deletes, and waits; it must be positive.
	Timeout time.Duration
}

// Validate checks the single-selector rule and the budget, returning
// ErrInvalidUndeployOptions.
func (o Options) Validate() error {
	switch {
	case strings.TrimSpace(o.Name) == "":
		return moduleerrors.New(
			moduleerrors.ErrInvalidUndeployOptions,
			"invalid undeploy options: the definition name must not be blank",
		)
	case o.Timeout <= 0:
		return moduleerrors.New(
			moduleerrors.ErrInvalidUndeployOptions,
			fmt.Sprintf("invalid undeploy options: --timeout must be positive, got %s", o.Timeout),
		)
	default:
		return nil
	}
}

// Run is the command's undeploy action.
type Run func(
	ctx context.Context,
	getter genericclioptions.RESTClientGetter,
	options Options,
) (undeployer.Result, error)

// Action composes the Kubernetes client and runs teardown.
func Action(
	ctx context.Context,
	getter genericclioptions.RESTClientGetter,
	options Options,
) (undeployer.Result, error) {
	if err := ctx.Err(); err != nil {
		return undeployer.Result{}, err
	}

	if err := options.Validate(); err != nil {
		return undeployer.Result{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()

	restConfig, err := getter.ToRESTConfig()
	if err != nil {
		return undeployer.Result{}, moduleerrors.WrapStage("resolve the Kubernetes configuration", err)
	}

	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return undeployer.Result{}, moduleerrors.WrapStage("create the dynamic client", err)
	}

	service := undeployer.New(dynamicClient, undeployer.Options{
		PreserveCRDs: options.PreserveCRDs,
		DryRun:       options.DryRun,
		Timeout:      options.Timeout,
	})
	result, err := service.Run(ctx, options.Name)
	if err != nil {
		// The partial result stays: attempted and completed stages
		// drive the failure report even when the teardown fails.
		return result, moduleerrors.WrapStage("undeploy the module", err)
	}

	return result, nil
}

// Classified execution failure categories of one undeploy invocation.
const (
	FailureCancelled      = "cancelled"
	FailureTimeout        = "timeout"
	FailureInvalidOptions = "invalid-options"
	FailureDefinition     = "definition"
	FailureBlocked        = "blocked"
	FailureDelete         = "delete"
	FailureWait           = "wait"
	FailureRuntime        = "runtime"
)

// Cancellation and deadline identity takes precedence over every other
// failure category.
func classify(err error) (string, int) {
	switch {
	case err == nil:
		return "", ExitSuccess
	case errors.Is(err, context.Canceled):
		return FailureCancelled, ExitFailure
	case errors.Is(err, context.DeadlineExceeded):
		return FailureTimeout, ExitFailure
	case errors.Is(err, moduleerrors.ErrInvalidUndeployOptions):
		return FailureInvalidOptions, ExitUsage
	case errors.Is(err, moduleerrors.ErrInvalidDefinition):
		return FailureDefinition, ExitUsage
	case errors.Is(err, moduleerrors.ErrUndeployBlocked), errors.Is(err, moduleerrors.ErrInstallationChanged):
		return FailureBlocked, ExitFailure
	case errors.Is(err, moduleerrors.ErrUndeployDelete):
		return FailureDelete, ExitFailure
	case errors.Is(err, moduleerrors.ErrUndeployWait):
		return FailureWait, ExitFailure
	default:
		return FailureRuntime, ExitFailure
	}
}

// undeployOptions holds the parsed `module undeploy` flag values of
// one execution.
type undeployOptions struct {
	preserveCRDs bool
	dryRun       bool
	timeout      time.Duration
	format       outputFormat
}

// NewUndeployCommand binds flags to the supplied action and formats its result.
func NewUndeployCommand(action Run, getter genericclioptions.RESTClientGetter) *cobra.Command {
	options := undeployOptions{
		format:  FormatText,
		timeout: DefaultTimeout,
	}

	command := &cobra.Command{
		Use:           "undeploy NAME",
		Short:         "Tear down one module installation",
		Long:          "Delete the selected instance, its backing CRD, and the named module definition.",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(command *cobra.Command, args []string) error {
			return options.execute(command, args, action, getter)
		},
	}

	flags := command.Flags()
	flags.BoolVar(&options.preserveCRDs, "preserve-crds", false,
		"retain the backing module custom resource definition")
	flags.BoolVar(&options.dryRun, "dry-run", false,
		"report the teardown plan — stages, direct targets, and retention policy — without any mutation")
	flags.DurationVar(&options.timeout, "timeout", DefaultTimeout,
		"overall teardown budget covering lookups, deletion, and waits; positive, and shortened by any earlier caller deadline")
	flags.Var(&options.format, "output",
		"report format: text or json (default text)")

	return command
}

func (o undeployOptions) execute(
	command *cobra.Command,
	args []string,
	action Run,
	getter genericclioptions.RESTClientGetter,
) error {
	var result undeployer.Result

	var err error

	request := Options{
		Name:         args[0],
		PreserveCRDs: o.preserveCRDs,
		DryRun:       o.dryRun,
		Timeout:      o.timeout,
	}

	if err = request.Validate(); err == nil {
		result, err = action(command.Context(), getter, request)
	}

	category, code := classify(err)

	var failure *Failure
	if err != nil {
		failure = &Failure{Category: category, Message: err.Error()}
	}

	status := StatusComplete
	if err != nil {
		status = StatusIncomplete
	} else if o.dryRun {
		status = StatusPlanned
	}

	report := newReport(request.Name, result, failure, status)

	// Preserve the action error if writing its report also fails.
	if writeErr := writeReport(command.OutOrStdout(), o.format.String(), report); writeErr != nil {
		return &exit.Error{
			Code: ExitFailure,
			Err:  errors.Join(err, fmt.Errorf("write report: %w", writeErr)),
		}
	}

	// Execution failures are also summarized on stderr.
	if failure != nil {
		if _, writeErr := fmt.Fprintf(command.ErrOrStderr(), "module undeploy %s: %s: %s\n",
			request.Name, category, err); writeErr != nil {
			return &exit.Error{
				Code: ExitFailure,
				Err:  errors.Join(err, fmt.Errorf("write failure summary: %w", writeErr)),
			}
		}
	}

	if code == ExitSuccess {
		return nil
	}

	return &exit.Error{Code: code, Err: err}
}
