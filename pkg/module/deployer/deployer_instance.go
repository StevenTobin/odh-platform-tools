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
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/retry"
	fwresources "github.com/opendatahub-io/odh-platform-utilities/framework/resources"
	moduletck "github.com/opendatahub-io/odh-platform-utilities/framework/testing/module"
)

func loadInstance(path string, definition *toolApi.PlatformModuleDefinition) (*unstructured.Unstructured, error) {
	fixture, err := moduletck.LoadFixture(path)
	if err != nil {
		return nil, moduleerrors.New(
			moduleerrors.ErrInvalidInstance,
			fmt.Sprintf("invalid module instance %s: %v", path, err),
			moduleerrors.WithCause(err),
		)
	}

	expectedGVK := definition.Spec.Instance.Type.GroupVersionKind()
	switch {
	case fixture.GroupVersionKind() != expectedGVK:
		return nil, invalidInstance(path, fmt.Sprintf("GVK %s does not match %s", fixture.GroupVersionKind(), expectedGVK))
	case fixture.GetName() != definition.Spec.Instance.Name:
		return nil, invalidInstance(path, fmt.Sprintf("name %q does not match %q", fixture.GetName(), definition.Spec.Instance.Name))
	case fixture.GetNamespace() != "":
		return nil, invalidInstance(path, fmt.Sprintf("must be cluster-scoped, namespace is %q", fixture.GetNamespace()))
	case strings.TrimSpace(fixture.GetGenerateName()) != "":
		return nil, invalidInstance(path, "must not set metadata.generateName")
	case fixture.GetUID() != "":
		return nil, invalidInstance(path, "must not set metadata.uid")
	case fixture.GetResourceVersion() != "":
		return nil, invalidInstance(path, "must not set metadata.resourceVersion")
	case fixture.GetGeneration() != 0:
		return nil, invalidInstance(path, "must not set metadata.generation")
	case instanceHasCreationTimestamp(fixture):
		return nil, invalidInstance(path, "must not set metadata.creationTimestamp")
	case len(fixture.GetFinalizers()) != 0:
		return nil, invalidInstance(path, "must not set metadata.finalizers")
	case len(fixture.GetManagedFields()) != 0:
		return nil, invalidInstance(path, "must not set metadata.managedFields")
	}

	return fixture, nil
}

func instanceHasCreationTimestamp(fixture *unstructured.Unstructured) bool {
	timestamp := fixture.GetCreationTimestamp()
	return !timestamp.IsZero()
}

func invalidInstance(path, message string) error {
	return moduleerrors.New(
		moduleerrors.ErrInvalidInstance,
		fmt.Sprintf("invalid module instance %s: %s", path, message),
	)
}

func (r *Deployer) applyInstance(ctx context.Context) error {
	if r.instance == nil {
		return nil
	}

	err := retry.OnError(
		ctx,
		func(attemptCtx context.Context) error {
			instance := r.instance.DeepCopy()
			return fwresources.Apply(attemptCtx, r.client, instance,
				crclient.FieldOwner(r.options.FieldManager), crclient.ForceOwnership)
		},
		r.payloadRetryOptions,
	)
	if err != nil {
		return moduleerrors.New(
			moduleerrors.ErrDeployApply,
			"applying the module instance failed",
			moduleerrors.WithCause(err),
		)
	}

	return nil
}
