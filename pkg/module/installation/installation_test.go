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

package installation

import (
	"context"
	"errors"
	"testing"

	. "github.com/onsi/gomega"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// TestLookupDecodesDefaultsAndRecord proves one live read decodes the
// versioned definition, applies the loader's placement defaults to the
// unexpanded persisted spec, and captures the server identity and the
// deployment record.
func TestLookupDecodesDefaultsAndRecord(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	definition := testDefinition("feast")
	definition.Status.Deployment = testRecord(v1alpha1.DeploymentPhaseApplied)

	service := NewService(func(
		_ context.Context,
		_ schema.GroupVersionResource,
		namespace string,
		name string,
	) (*unstructured.Unstructured, error) {
		g.Expect(namespace).To(Equal(""))
		g.Expect(name).To(Equal("feast"))

		return toUnstructured(t, definition), nil
	}, nil)

	installation, err := service.Lookup(context.Background(), "feast")
	g.Expect(err).NotTo(HaveOccurred())

	g.Expect(installation.UID).To(Equal(types.UID("uid-feast")))
	g.Expect(installation.Generation).To(Equal(int64(3)))
	g.Expect(installation.ResourceVersion).To(Equal("42"))

	// The persisted spec was unexpanded: defaulting fills the instance
	// and container names exactly like a local load.
	g.Expect(installation.Definition.Spec.Instance.Name).To(Equal("feast"))
	g.Expect(installation.Definition.Spec.Controller.Deployment.Container.Name).
		To(Equal("manager"))
	g.Expect(installation.Definition.Spec.Controller.Deployment.Container.Image).
		To(Equal("{{FEAST_IMAGE}}"))

	g.Expect(installation.Record).NotTo(BeNil())
	g.Expect(installation.Record.AttemptID).To(Equal("attempt-1"))
	g.Expect(installation.Record.Phase).To(Equal(v1alpha1.DeploymentPhaseApplied))
}

// TestLookupLegacyDefinitionWithoutRecord proves legacy objects without
// status.deployment still load — teardown eligibility must not require
// a deployment record.
func TestLookupLegacyDefinitionWithoutRecord(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	definition := testDefinition("feast")
	definition.Status.Deployment = nil
	definition.Status.Phase = "Provisioning"

	service := NewService(func(
		context.Context, schema.GroupVersionResource, string, string,
	) (*unstructured.Unstructured, error) {
		return toUnstructured(t, definition), nil
	}, nil)

	installation, err := service.Lookup(context.Background(), "feast")
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(installation.Record).To(BeNil())
	g.Expect(installation.Definition.Status.Phase).To(Equal("Provisioning"))
}

// TestLookupAbsentDefinition proves absence classifies with
// ErrInstallationNotFound, distinctly from runtime failures.
func TestLookupAbsentDefinition(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	service := NewService(func(
		context.Context, schema.GroupVersionResource, string, string,
	) (*unstructured.Unstructured, error) {
		return nil, apierrors.NewNotFound(DefinitionGVR.GroupResource(), "feast")
	}, nil)

	_, err := service.Lookup(context.Background(), "feast")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInstallationNotFound)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring("feast"))
}

// TestLookupForbiddenRead proves a permission failure stays distinct
// from absence while its Kubernetes cause stays reachable.
func TestLookupForbiddenRead(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	service := NewService(func(
		context.Context, schema.GroupVersionResource, string, string,
	) (*unstructured.Unstructured, error) {
		return nil, apierrors.NewForbidden(DefinitionGVR.GroupResource(), "feast", errors.New("denied"))
	}, nil)

	_, err := service.Lookup(context.Background(), "feast")
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, moduleerrors.ErrInstallationNotFound)).To(BeFalse())
	g.Expect(apierrors.IsForbidden(err)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring(`read module definition "feast"`))
}

// TestLookupCancelledContext proves a dead invocation context keeps
// its cancellation identity instead of becoming a runtime category.
func TestLookupCancelledContext(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	service := NewService(func(
		context.Context, schema.GroupVersionResource, string, string,
	) (*unstructured.Unstructured, error) {
		return nil, apierrors.NewForbidden(DefinitionGVR.GroupResource(), "feast", errors.New("denied"))
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := service.Lookup(ctx, "feast")
	g.Expect(err).To(MatchError(context.Canceled))
}

// TestLookupBlankName proves a blank name fails locally without any
// cluster request.
func TestLookupBlankName(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	called := false
	service := NewService(func(
		context.Context, schema.GroupVersionResource, string, string,
	) (*unstructured.Unstructured, error) {
		called = true

		return nil, errors.New("unexpected read")
	}, nil)

	_, err := service.Lookup(context.Background(), " ")
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(ContainSubstring("definition name must not be blank"))
	g.Expect(called).To(BeFalse())
}

// TestListDefinitionsFollowsContinuation proves definition listing
// follows the server's continuation tokens so no page can hide a
// definition, and decodes each aggregated entry.
func TestListFollowsContinuation(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	first := testDefinition("feast")
	second := testDefinition("training")

	var requests []string

	service := NewService(nil, func(
		_ context.Context,
		gvr schema.GroupVersionResource,
		options metav1.ListOptions,
	) (*unstructured.UnstructuredList, error) {
		g.Expect(gvr).To(Equal(DefinitionGVR))

		requests = append(requests, options.Continue)

		switch options.Continue {
		case "":
			page := &unstructured.UnstructuredList{
				Items: []unstructured.Unstructured{*toUnstructured(t, first)},
			}
			page.SetContinue("token-2")

			return page, nil
		case "token-2":
			return &unstructured.UnstructuredList{
				Items: []unstructured.Unstructured{*toUnstructured(t, second)},
			}, nil
		default:
			return nil, errors.New("unexpected continuation token")
		}
	})

	installations, err := service.List(t.Context(), DefinitionGVR)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(installations).To(HaveLen(2))
	g.Expect(installations[0].GetName()).To(Equal("feast"))
	g.Expect(installations[1].GetName()).To(Equal("training"))
	g.Expect(requests).To(Equal([]string{"", "token-2"}))
}

// TestListRepeatedContinuationToken proves a server that repeats its
// continuation token fails instead of looping.
func TestListRepeatedContinuationToken(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	definition := testDefinition("feast")

	service := NewService(nil, func(
		context.Context, schema.GroupVersionResource, metav1.ListOptions,
	) (*unstructured.UnstructuredList, error) {
		page := &unstructured.UnstructuredList{
			Items: []unstructured.Unstructured{*toUnstructured(t, definition)},
		}
		page.SetContinue("stuck")

		return page, nil
	})

	_, err := service.List(context.Background(), DefinitionGVR)
	g.Expect(err).To(HaveOccurred())
	g.Expect(err.Error()).To(ContainSubstring("repeated its continuation token"))
}

// TestListCancelledBetweenPages proves pagination honours a context
// that dies between pages, keeping the cancellation identity.
func TestListCancelledBetweenPages(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	definition := testDefinition("feast")
	ctx, cancel := context.WithCancel(context.Background())

	service := NewService(nil, func(
		context.Context, schema.GroupVersionResource, metav1.ListOptions,
	) (*unstructured.UnstructuredList, error) {
		cancel()

		page := &unstructured.UnstructuredList{
			Items: []unstructured.Unstructured{*toUnstructured(t, definition)},
		}
		page.SetContinue("token-2")

		return page, nil
	})

	_, err := service.List(ctx, DefinitionGVR)
	g.Expect(err).To(HaveOccurred())
	g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
}

// TestListForbidden proves a list permission failure surfaces with its
// Kubernetes cause reachable and the resource named.
func TestListForbidden(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	service := NewService(nil, func(
		context.Context, schema.GroupVersionResource, metav1.ListOptions,
	) (*unstructured.UnstructuredList, error) {
		return nil, apierrors.NewForbidden(DefinitionGVR.GroupResource(), "", errors.New("denied"))
	})

	_, err := service.List(context.Background(), DefinitionGVR)
	g.Expect(err).To(HaveOccurred())
	g.Expect(apierrors.IsForbidden(err)).To(BeTrue())
	g.Expect(err.Error()).To(ContainSubstring(DefinitionGVR.String()))
}
