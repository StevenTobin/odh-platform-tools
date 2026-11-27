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

package errors

import (
	stderrors "errors"
)

// ErrInvalidUndeployOptions identifies invalid per-call undeploy action
// options, distinct from definition, lookup, and cluster failures.
var ErrInvalidUndeployOptions = stderrors.New(
	"invalid undeploy options",
)

// ErrInstallationNotFound identifies a missing live installation: the
// selected PlatformModuleDefinition or a selected teardown target is
// absent.
var ErrInstallationNotFound = stderrors.New(
	"module installation not found",
)

// ErrDeploymentRecordUnavailable identifies a deployment record that is
// missing, incomplete, or stale, so it cannot back recorded validation
// or teardown decisions.
var ErrDeploymentRecordUnavailable = stderrors.New(
	"deployment record unavailable",
)

// ErrInstallationChanged identifies an installation whose UID,
// generation, or deployment attempt changed during an operation,
// invalidating the observed baseline.
var ErrInstallationChanged = stderrors.New(
	"module installation changed",
)

// ErrDeploymentStatusWrite identifies a failure persisting the
// deployment record through the status subresource.
var ErrDeploymentStatusWrite = stderrors.New(
	"deployment status write failed",
)

// ErrUndeployBlocked identifies a teardown refusal raised by the
// safety preflight — sharing, ownership ancestry, or identity findings
// — before any mutation.
var ErrUndeployBlocked = stderrors.New(
	"undeploy blocked",
)

// ErrUndeployDelete identifies a failure deleting a teardown target.
var ErrUndeployDelete = stderrors.New(
	"undeploy delete failed",
)

// ErrUndeployWait identifies a failure or timeout waiting for a
// teardown stage to complete.
var ErrUndeployWait = stderrors.New(
	"undeploy wait failed",
)
