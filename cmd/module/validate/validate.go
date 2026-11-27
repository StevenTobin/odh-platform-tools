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

// Package validate provides the module validate command and reports.
package validate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/installation"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/validator"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/exit"
)

// Process exit statuses.
const (
	ExitSuccess = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// DefaultTimeout is the overall validation budget unless overridden.
const DefaultTimeout = validator.DefaultTimeout

// Run is the command's validation action.
type Run func(
	ctx context.Context,
	getter genericclioptions.RESTClientGetter,
	options validator.Options,
) (validator.Result, error)

// Action validates the named installation under one overall deadline.
func Action(
	ctx context.Context,
	getter genericclioptions.RESTClientGetter,
	options validator.Options,
) (validator.Result, error) {
	if err := ctx.Err(); err != nil {
		return validator.Result{}, err
	}

	if err := options.Validate(); err != nil {
		return validator.Result{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()

	result := validator.Result{}
	restConfig, err := getter.ToRESTConfig()
	if err != nil {
		return result, moduleerrors.WrapStage("resolve the Kubernetes configuration", err)
	}

	// The caller's configured request timeout bounds each single
	// request independently and never extends the budget; every
	// operation is also context-bounded.
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		return result, moduleerrors.WrapStage("create the discovery client", err)
	}

	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return result, moduleerrors.WrapStage("create the dynamic client", err)
	}

	reader := installation.NewObjectReader(dynamicClient)
	installations := installation.NewService(reader, nil)

	service := validator.NewRecordedService(
		validator.NewDiscoveryFunc(discoveryClient),
		reader,
		installations,
	)

	validated, validateErr := service.ValidateRecorded(ctx, options.Name)
	if validateErr != nil {
		return validated, moduleerrors.WrapStage("validate the running module", validateErr)
	}

	return validated, nil
}

// Classified execution failure categories of one validate invocation.
const (
	FailureTimeout        = "timeout"
	FailureCancelled      = "cancelled"
	FailureInvalidOptions = "invalid-options"
	FailureDefinition     = "definition"
	FailureInstallation   = "installation"
	FailureRecord         = "record"
	FailureRuntime        = "runtime"
)

// Cancellation and deadline identity takes precedence over the option,
// input, definition, source, installation, record, and runtime failure
// categories.
func classify(err error) (string, int) {
	switch {
	case err == nil:
		return "", ExitSuccess
	case errors.Is(err, context.DeadlineExceeded):
		return FailureTimeout, ExitFailure
	case errors.Is(err, context.Canceled):
		return FailureCancelled, ExitFailure
	case errors.Is(err, moduleerrors.ErrInvalidValidateOptions):
		return FailureInvalidOptions, ExitUsage
	case errors.Is(err, moduleerrors.ErrInvalidDefinition):
		return FailureDefinition, ExitUsage
	case errors.Is(err, moduleerrors.ErrDeploymentRecordUnavailable):
		return FailureRecord, ExitFailure
	case errors.Is(err, moduleerrors.ErrInstallationNotFound),
		errors.Is(err, moduleerrors.ErrInstallationChanged):
		return FailureInstallation, ExitFailure
	default:
		return FailureRuntime, ExitFailure
	}
}

// validateOptions holds the parsed `module validate` flag values of one
// execution.
type validateOptions struct {
	timeout time.Duration
	format  outputFormat
}

// NewValidateCommand binds flags to the supplied action and formats its result.
func NewValidateCommand(action Run, getter genericclioptions.RESTClientGetter) *cobra.Command {
	options := validateOptions{
		format:  FormatText,
		timeout: DefaultTimeout,
	}

	command := &cobra.Command{
		Use:           "validate NAME",
		Short:         "Check a running module against the platform contract",
		Long:          "Check the named live module against the platform contract using recorded deployment settings.",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(command *cobra.Command, args []string) error {
			return options.execute(command, args, action, getter)
		},
	}

	flags := command.Flags()
	flags.DurationVar(&options.timeout, "timeout", DefaultTimeout,
		"overall validation budget, including connection, discovery, and waiting; positive, and shortened by any earlier caller deadline")
	flags.Var(&options.format, "output",
		"report format: text or json (default text)")

	return command
}

func (o validateOptions) execute(
	command *cobra.Command,
	args []string,
	action Run,
	getter genericclioptions.RESTClientGetter,
) error {
	var result validator.Result

	var err error

	request := validator.Options{Name: args[0], Timeout: o.timeout}
	if err = request.Validate(); err == nil {
		result, err = action(command.Context(), getter, request)
	}

	category, code := classify(err)

	var failure *Failure
	if err != nil {
		failure = &Failure{Category: category, Message: err.Error()}
	}

	passed := err == nil && result.Passed()

	report := newReport(request.Name, result, failure, passed)

	// Preserve the action error if writing its report also fails.
	if writeErr := writeReport(command.OutOrStdout(), o.format.String(), report); writeErr != nil {
		return &exit.Error{
			Code: ExitFailure,
			Err:  errors.Join(err, fmt.Errorf("write report: %w", writeErr)),
		}
	}

	// Execution failures are also summarized on stderr.
	if failure != nil {
		if _, writeErr := fmt.Fprintf(command.ErrOrStderr(), "module validate %s: %s: %s\n",
			request.Name, category, err); writeErr != nil {
			return &exit.Error{
				Code: ExitFailure,
				Err:  errors.Join(err, fmt.Errorf("write failure summary: %w", writeErr)),
			}
		}
	}

	switch {
	case code != ExitSuccess:
		return &exit.Error{Code: code, Err: err}
	case !passed:
		// Findings without an execution failure still fail the
		// invocation; the report carries the details.
		return &exit.Error{Code: ExitFailure}
	default:
		return nil
	}
}
