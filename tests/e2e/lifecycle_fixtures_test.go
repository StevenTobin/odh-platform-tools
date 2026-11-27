//go:build e2e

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

// Fixtures for the live lifecycle scenarios: the open module CRD —
// the packaged singleton rule removed — under which a second instance
// name can exist for the sharing blocker.
package e2e

import (
	"testing"
)

// openModuleCRDTemplate is the example module CRD with its singleton
// name rule removed: the sharing scenarios create a second instance
// of the same kind, which the packaged rule would reject at admission.
const openModuleCRDTemplate = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: MODULEPLURAL.e2eUNIQUESUFFIX.platform.opendatahub.io
spec:
  group: e2eUNIQUESUFFIX.platform.opendatahub.io
  names:
    plural: MODULEPLURAL
    singular: helmmodule
    kind: MODULEKIND
    listKind: MODULEKINDList
  scope: Cluster
  versions:
  - name: v1alpha1
    served: true
    storage: true
    subresources:
      status: {}
    schema:
      openAPIV3Schema:
        type: object
        properties:
          status:
            type: object
            properties:
              phase:
                type: string
              observedGeneration:
                type: integer
                format: int64
                minimum: 0
              conditions:
                type: array
                x-kubernetes-list-type: atomic
                items:
                  type: object
                  required: [type, status]
                  properties:
                    type:
                      type: string
                    status:
                      type: string
                      enum: ["True", "False", "Unknown"]
                    reason:
                      type: string
                    message:
                      type: string
                    severity:
                      type: string
                    lastTransitionTime:
                      type: string
                      format: date-time
                    lastHeartbeatTime:
                      type: string
                      format: date-time
                    observedGeneration:
                      type: integer
                      format: int64
                      minimum: 0
              releases:
                type: array
                x-kubernetes-list-type: map
                x-kubernetes-list-map-keys: [name]
                items:
                  type: object
                  required: [name]
                  properties:
                    name:
                      type: string
                    version:
                      type: string
                    repoUrl:
                      type: string
`

// writeHelmModuleOpenCRD materializes the Helm scenario tree with the
// open module CRD in place of the packaged singleton one.
func (s *scenario) writeHelmModuleOpenCRD(t *testing.T) {
	t.Helper()

	s.writeHelmModule(t, controllerImage(t), nil)

	s.writeModuleFile(t, "manifests/chart/templates/crd.yaml",
		s.markManifest(t, s.render(openModuleCRDTemplate, controllerImage(t))))
}
