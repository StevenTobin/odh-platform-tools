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

// Package undeployer tears down one module installation on a development cluster.
package undeployer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"

	toolapi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/installation"
	"github.com/lburgazzoli/odh-platform-tools/pkg/util/option"
)

// DefaultTimeout bounds one teardown invocation.
const DefaultTimeout = 5 * time.Minute

var crdGVR = apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions")
var crdGVK = apiextensionsv1.SchemeGroupVersion.WithKind("CustomResourceDefinition")

// Options controls teardown and its polling budget.
type Options struct {
	PreserveCRDs bool
	DryRun       bool
	Timeout      time.Duration
	PollInterval time.Duration
}

// ApplyTo replaces the teardown settings.
func (o Options) ApplyTo(target *Options) {
	*target = o
}

// Undeployer removes a module from a development cluster.
type Undeployer struct {
	client        dynamic.Interface
	installations *installation.Service
	options       Options
}

// New constructs a teardown service using the supplied dynamic client.
func New(client dynamic.Interface, opts ...option.Option[Options]) *Undeployer {
	options := Options{}
	for _, opt := range opts {
		if opt != nil {
			opt.ApplyTo(&options)
		}
	}
	if options.Timeout == 0 {
		options.Timeout = DefaultTimeout
	}
	if options.PollInterval == 0 {
		options.PollInterval = time.Second
	}

	return &Undeployer{
		client:        client,
		installations: installation.NewService(installation.NewObjectReader(client), installation.NewObjectLister(client)),
		options:       options,
	}
}

// Run removes the module instance, its backing CRD, and its definition in order.
func (r *Undeployer) Run(ctx context.Context, name string) (Result, error) {
	result := Result{DefinitionName: name, PreserveCRDs: r.options.PreserveCRDs, DryRun: r.options.DryRun}
	if strings.TrimSpace(name) == "" || r.client == nil || r.options.Timeout <= 0 || r.options.PollInterval <= 0 {
		return result, moduleerrors.New(moduleerrors.ErrInvalidUndeployOptions, "undeploy requires a name, client, and positive timeouts")
	}
	ctx, cancel := context.WithTimeout(ctx, r.options.Timeout)
	defer cancel()

	current, err := r.installations.Lookup(ctx, name)
	if errors.Is(err, moduleerrors.ErrInstallationNotFound) {
		result.Notice = "module definition is already absent"
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.DefinitionUID = current.UID
	result.Instance = current.Definition.Spec.Instance.Type.GroupVersionKind()
	result.InstanceName = current.Definition.Spec.Instance.Name
	if current.UID == "" || result.Instance.Group == "" || result.Instance.Version == "" || result.Instance.Kind == "" {
		return result, moduleerrors.New(moduleerrors.ErrUndeployBlocked, "the definition has an incomplete module identity")
	}

	crd, instanceGVR, err := r.backingCRD(ctx, result.Instance.GroupKind())
	if err != nil {
		return result, err
	}
	instance := Target{GVK: result.Instance, Name: result.InstanceName}
	if crd.UID != "" {
		result.ModuleCRDName = crd.Name
		result.ModuleCRDUID = crd.UID
		live, err := r.client.Resource(instanceGVR).Get(ctx, result.InstanceName, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			return result, fmt.Errorf("read module instance: %w", err)
		case live.GetUID() == "":
			return result, moduleerrors.New(moduleerrors.ErrUndeployBlocked, "the module instance has no UID")
		default:
			instance.UID = live.GetUID()
		}
	}

	result.stage(StagePreflight, StageStateCompleted, "resolved teardown targets")
	if r.options.DryRun {
		result.Notice = "dry run: no changes were made"
	}

	if crd.UID == "" {
		result.stage(StageInstance, StageStateSkipped, "backing module CRD is absent")
		result.stage(StageModuleCRD, StageStateSkipped, "backing module CRD is absent")
	} else {
		if err := r.remove(ctx, &result, StageInstance, instanceGVR, instance, false); err != nil {
			return result, err
		}
		if r.options.PreserveCRDs {
			result.record(StageModuleCRD, crd, OutcomePreserved, "backing CRD retained")
			result.stage(StageModuleCRD, StageStateSkipped, "backing CRD retained")
		} else if err := r.remove(ctx, &result, StageModuleCRD, crdGVR, crd, false); err != nil {
			return result, err
		}
	}

	owner := Target{GVK: installation.DefinitionGVR.GroupVersion().WithKind(toolapi.Kind), Name: name, UID: current.UID}
	err = r.remove(ctx, &result, StageInstallation, installation.DefinitionGVR, owner, true)
	return result, err
}

func (r *Undeployer) remove(
	ctx context.Context,
	result *Result,
	stage Stage,
	gvr schema.GroupVersionResource,
	target Target,
	foreground bool,
) error {
	if target.UID == "" {
		result.record(stage, target, OutcomeAlreadyAbsent, "target is already absent")
		result.stage(stage, StageStateCompleted, "target is already absent")
		return nil
	}
	if r.options.DryRun {
		result.record(stage, target, OutcomePlanned, "delete "+target.Describe())
		result.stage(stage, StageStatePlanned, "delete and wait")
		return nil
	}

	options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &target.UID}}
	if foreground {
		options.PropagationPolicy = new(metav1.DeletePropagationForeground)
	}
	resource := r.client.Resource(gvr)
	err := resource.Delete(ctx, target.Name, options)
	switch {
	case apierrors.IsNotFound(err):
		result.record(stage, target, OutcomeAlreadyAbsent, "target is already absent")
	case apierrors.IsConflict(err):
		return moduleerrors.New(moduleerrors.ErrInstallationChanged, "target changed before deletion: "+target.Describe(), moduleerrors.WithCause(err))
	case err != nil:
		return moduleerrors.New(moduleerrors.ErrUndeployDelete, "deleting "+target.Describe()+" failed", moduleerrors.WithCause(err))
	default:
		result.record(stage, target, OutcomeDeleted, "deletion requested")
	}

	err = wait.PollUntilContextCancel(ctx, r.options.PollInterval, true, func(ctx context.Context) (bool, error) {
		live, err := resource.Get(ctx, target.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return true, nil
		case err != nil:
			return false, err
		case live.GetUID() != target.UID:
			return false, moduleerrors.New(moduleerrors.ErrInstallationChanged, "target was replaced during deletion: "+target.Describe())
		default:
			return false, nil
		}
	})
	if err != nil {
		if errors.Is(err, moduleerrors.ErrInstallationChanged) {
			return err
		}
		return moduleerrors.New(moduleerrors.ErrUndeployWait, "waiting for "+target.Describe()+" to disappear failed: completion is unconfirmed", moduleerrors.WithCause(err))
	}
	result.stage(stage, StageStateCompleted, "target is gone")
	return nil
}

func (r *Undeployer) backingCRD(ctx context.Context, kind schema.GroupKind) (Target, schema.GroupVersionResource, error) {
	objects, err := r.installations.List(ctx, crdGVR)
	if err != nil {
		return Target{}, schema.GroupVersionResource{}, err
	}

	var crd Target
	var instanceGVR schema.GroupVersionResource
	for _, object := range objects {
		group, _, _ := unstructured.NestedString(object.Object, "spec", "group")
		crdKind, _, _ := unstructured.NestedString(object.Object, "spec", "names", "kind")
		if group != kind.Group || crdKind != kind.Kind {
			continue
		}
		if crd.UID != "" {
			return Target{}, schema.GroupVersionResource{}, moduleerrors.New(moduleerrors.ErrUndeployBlocked, "several CRDs match "+kind.String())
		}
		var typed apiextensionsv1.CustomResourceDefinition
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &typed); err != nil {
			return Target{}, schema.GroupVersionResource{}, fmt.Errorf("decode backing CRD: %w", err)
		}
		plural := typed.Spec.Names.Plural
		if typed.UID == "" || typed.Name == toolapi.CRDName || typed.Spec.Scope != apiextensionsv1.ClusterScoped ||
			plural == "" || typed.Name != plural+"."+group {
			return Target{}, schema.GroupVersionResource{}, moduleerrors.New(moduleerrors.ErrUndeployBlocked, "invalid backing module CRD: "+typed.Name)
		}
		for _, version := range typed.Spec.Versions {
			if version.Storage && version.Served && version.Name != "" {
				instanceGVR = schema.GroupVersionResource{Group: group, Version: version.Name, Resource: plural}
				break
			}
		}
		if instanceGVR.Resource == "" {
			return Target{}, schema.GroupVersionResource{}, moduleerrors.New(moduleerrors.ErrUndeployBlocked, "the backing module CRD has no served storage version")
		}
		crd = Target{GVK: crdGVK, Name: typed.Name, UID: typed.UID}
	}
	return crd, instanceGVR, nil
}
