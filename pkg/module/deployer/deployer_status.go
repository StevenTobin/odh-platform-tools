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

package deployer

import (
	"context"
	"uuid"

	fwresources "github.com/opendatahub-io/odh-platform-utilities/framework/resources"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

func (r *Deployer) writeDeploymentRecord(ctx context.Context, record *toolApi.DeploymentRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	live := &toolApi.PlatformModuleDefinition{}
	if err := r.client.Get(ctx, crclient.ObjectKeyFromObject(r.owner), live); err != nil {
		return deploymentStatusError(err)
	}
	if live.UID != r.owner.UID || live.Generation != r.owner.Generation || live.DeletionTimestamp != nil {
		return moduleerrors.New(moduleerrors.ErrInstallationChanged, "the module definition changed during deployment")
	}
	if record == nil && live.Status.Deployment == nil {
		return nil
	}
	if record != nil {
		record.AttemptID = uuid.New().String()
		record.ObservedGeneration = live.Generation
		record.Phase = toolApi.DeploymentPhaseApplied
	}
	live.Status.Deployment = record
	if err := fwresources.EnsureGroupVersionKind(r.client.Scheme(), live); err != nil {
		return deploymentStatusError(err)
	}
	if err := r.client.Status().Update(ctx, live); err != nil {
		return deploymentStatusError(err)
	}
	return nil
}

func deploymentStatusError(err error) error {
	return moduleerrors.New(moduleerrors.ErrDeploymentStatusWrite,
		safeFailureMessage("persisting the module deployment record failed", err), moduleerrors.WithCause(err))
}
