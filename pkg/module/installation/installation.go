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

// Package installation provides the read boundary over live module
// installations: context-bound PlatformModuleDefinition lookup and
// listing, live-versus-supplied identity comparison, baseline change
// detection, and deployment-record validation. It performs no writes,
// rendering, source acquisition, or namespace fallback.
package installation

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	fwresources "github.com/opendatahub-io/odh-platform-utilities/framework/resources"

	"github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
)

// DefinitionGVR is the explicit resource identity of the live
// PlatformModuleDefinition objects this package reads; lookups never
// discover or guess this mapping.
var DefinitionGVR = schema.GroupVersionResource{
	Group:    "config.opendatahub.io",
	Version:  "v1alpha1",
	Resource: "platformmoduledefinitions",
}

// listPageLimit bounds each list request so servers return pages the
// caller follows with continuation tokens.
const listPageLimit = 500

// definitionScheme decodes live definitions into the versioned type.
var definitionScheme = runtime.NewScheme()

func init() {
	if err := v1alpha1.AddToScheme(definitionScheme); err != nil {
		panic(fmt.Sprintf("register module definition scheme types: %v", err))
	}
}

// ObjectReader reads one object by explicit GVR. A missing object must
// be reported as a Kubernetes NotFound error; an empty namespace
// addresses a cluster-scoped object. Implementations must respect the
// invocation context.
type ObjectReader func(
	ctx context.Context,
	gvr schema.GroupVersionResource,
	namespace string,
	name string,
) (*unstructured.Unstructured, error)

// ObjectLister lists one page of objects for an explicit
// cluster-scoped GVR under explicit list options, returning the
// server's continuation token through the list's metadata.
// Implementations must respect the invocation context.
type ObjectLister func(
	ctx context.Context,
	gvr schema.GroupVersionResource,
	options metav1.ListOptions,
) (*unstructured.UnstructuredList, error)

// NewObjectReader adapts a standard dynamic client to the reader seam.
// The returned function performs only context-aware GET requests.
func NewObjectReader(client dynamic.Interface) ObjectReader {
	return func(
		ctx context.Context,
		gvr schema.GroupVersionResource,
		namespace string,
		name string,
	) (*unstructured.Unstructured, error) {
		return client.Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	}
}

// NewObjectLister adapts a standard dynamic client to the lister seam.
// The returned function performs only context-aware LIST requests.
func NewObjectLister(client dynamic.Interface) ObjectLister {
	return func(
		ctx context.Context,
		gvr schema.GroupVersionResource,
		options metav1.ListOptions,
	) (*unstructured.UnstructuredList, error) {
		return client.Resource(gvr).List(ctx, options)
	}
}

// Service reads live module installations through injected
// context-aware seams. It never writes, renders, acquires sources, or
// falls back to a namespace default.
type Service struct {
	reader ObjectReader
	lister ObjectLister
}

// NewService returns an installation service over the injected seams.
func NewService(reader ObjectReader, lister ObjectLister) *Service {
	return &Service{reader: reader, lister: lister}
}

// Installation is one live module installation as observed at read
// time: the decoded, defaulted definition with its server identity and
// the deployment record it currently carries, if any.
type Installation struct {
	// Definition is the decoded live definition with the instance and
	// main container names defaulted exactly like a local load.
	Definition v1alpha1.PlatformModuleDefinition

	// UID is the live definition's server-assigned UID.
	UID types.UID

	// Generation is the live definition's metadata.generation.
	Generation int64

	// ResourceVersion is the live definition's resourceVersion.
	ResourceVersion string

	// Record is the status.deployment record; nil on legacy objects
	// written before the field existed.
	Record *v1alpha1.DeploymentRecord
}

// Lookup reads one live definition by name. Absence is classified with
// ErrInstallationNotFound; context cancellation keeps its identity;
// every other read failure is returned wrapped with its cause so each
// caller classifies it for its own command.
func (s *Service) Lookup(ctx context.Context, name string) (Installation, error) {
	if strings.TrimSpace(name) == "" {
		return Installation{}, fmt.Errorf("definition name must not be blank")
	}

	if err := ctx.Err(); err != nil {
		return Installation{}, err
	}

	object, err := s.reader(ctx, DefinitionGVR, "", name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return Installation{}, moduleerrors.New(
				moduleerrors.ErrInstallationNotFound,
				fmt.Sprintf("module definition %q was not found", name))
		}

		return Installation{}, fmt.Errorf("read module definition %q: %w", name, err)
	}

	return decodeInstallation(object)
}

// List reads every object of one explicit cluster-scoped GVR,
// following the server's continuation tokens so no page can hide a
// later entry. It applies a bounded page size and fails on a repeated
// continuation token rather than looping.
func (s *Service) List(
	ctx context.Context,
	gvr schema.GroupVersionResource,
) ([]unstructured.Unstructured, error) {
	options := metav1.ListOptions{Limit: listPageLimit}

	var objects []unstructured.Unstructured

	for {
		page, err := s.lister(ctx, gvr, options)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", gvr.String(), err)
		}

		objects = append(objects, page.Items...)

		continueToken := page.GetContinue()
		if continueToken == "" {
			return objects, nil
		}

		if continueToken == options.Continue {
			return nil, fmt.Errorf(
				"list %s: server repeated its continuation token", gvr.String())
		}

		options.Continue = continueToken

		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}

// decodeInstallation converts one live definition object into the
// versioned type and applies the same defaults a local load would.
func decodeInstallation(object *unstructured.Unstructured) (Installation, error) {
	var definition v1alpha1.PlatformModuleDefinition
	if err := fwresources.ObjectFromUnstructured(definitionScheme, object, &definition); err != nil {
		return Installation{}, fmt.Errorf(
			"decode module definition %q: %w", object.GetName(), err)
	}

	applyDefaults(&definition)

	return Installation{
		Definition:      definition,
		UID:             object.GetUID(),
		Generation:      object.GetGeneration(),
		ResourceVersion: object.GetResourceVersion(),
		Record:          definition.Status.Deployment,
	}, nil
}

// applyDefaults mirrors the loader's placement defaults so a live spec
// that was persisted unexpanded yields the same identity and selectors
// as a local load: the instance name falls back to metadata.name and
// the main container name to the shared default.
func applyDefaults(definition *v1alpha1.PlatformModuleDefinition) {
	if definition.Spec.Instance.Name == "" {
		definition.Spec.Instance.Name = definition.Name
	}

	if definition.Spec.Controller.Deployment.Container == nil {
		definition.Spec.Controller.Deployment.Container = &v1alpha1.ContainerDefinition{
			Name: v1alpha1.DefaultMainContainerName,
		}

		return
	}

	if container := definition.Spec.Controller.Deployment.Container; container.Name == "" {
		container.Name = v1alpha1.DefaultMainContainerName
	}
}
