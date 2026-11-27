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

package helm_test

import (
	"testing"
	"testing/fstest"

	. "github.com/onsi/gomega"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	toolApi "github.com/lburgazzoli/odh-platform-tools/pkg/module/api/v1alpha1"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/renderer/helm"
)

// filesChartFS is a chart whose template exposes two candidate
// .Files entries: one packaged, one excluded by .helmignore.
var filesChartFS = fstest.MapFS{
	".helmignore": &fstest.MapFile{Data: []byte("excluded.txt\n")},
	"Chart.yaml": &fstest.MapFile{Data: []byte(`apiVersion: v2
name: synthetic
version: 1.0.0
`)},
	"values.yaml":  &fstest.MapFile{Data: []byte("replicas: 1\n")},
	"packaged.txt": &fstest.MapFile{Data: []byte("packaged-content")},
	"excluded.txt": &fstest.MapFile{Data: []byte("secret-content")},
	"templates/configmap.yaml": &fstest.MapFile{Data: []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: files
data:
  packaged: {{ .Files.Get "packaged.txt" }}
  excluded: {{ .Files.Get "excluded.txt" }}
`)},
}

// fsDefinition returns a Helm definition named synthetic.
func fsDefinition() toolApi.PlatformModuleDefinition {
	return toolApi.PlatformModuleDefinition{
		TypeMeta:   metav1.TypeMeta{APIVersion: toolApi.APIVersion, Kind: toolApi.Kind},
		ObjectMeta: metav1.ObjectMeta{Name: "synthetic"},
		Spec: toolApi.PlatformModuleDefinitionSpec{
			Manifests: toolApi.Manifests{
				Format: toolApi.FormatHelm,
			},
		},
	}
}

// TestNewFromFSLoadsChartEntirelyInMemory proves the filesystem
// constructor loads the chart from the read-only tree with Helm's own
// packaging semantics: .helmignore excludes files, .Files exposes the
// rest, and rendering never touches the operating-system disk.
func TestNewFromFSLoadsChartEntirelyInMemory(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	native, err := helm.NewFromFS(fsDefinition(), filesChartFS, "", "modules")
	g.Expect(err).NotTo(HaveOccurred())

	resources, err := native.Process(t.Context(), nil)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resources).To(HaveLen(1))

	configMap := resources[0]
	g.Expect(configMap.GetKind()).To(Equal("ConfigMap"))
	g.Expect(configMap.GetName()).To(Equal("files"))

	// The packaged file is exposed through .Files; the ignored file is
	// absent from the chart package, so .Files has nothing to return.
	data := configMap.Object["data"]
	g.Expect(data).To(HaveKeyWithValue("packaged", any("packaged-content")))
	g.Expect(data.(map[string]any)["excluded"]).To(BeNil())
}

// TestNewFromFSLoadsChartAtEntry proves a non-root entry selects the
// chart directory inside the wider tree.
func TestNewFromFSLoadsChartAtEntry(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	tree := fstest.MapFS{}
	for path, file := range filesChartFS {
		tree["module/manifests/chart/"+path] = file
	}

	native, err := helm.NewFromFS(fsDefinition(), tree,
		"module/manifests/chart", "modules")
	g.Expect(err).NotTo(HaveOccurred())

	resources, err := native.Process(t.Context(), nil)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(resources).To(HaveLen(1))
	g.Expect(resources[0].GetName()).To(Equal("files"))
}

// TestNewFromFSRejectsMissingCharts proves a tree without a chart at
// the entry fails instead of falling back to any disk path.
func TestNewFromFSRejectsMissingCharts(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	native, err := helm.NewFromFS(fsDefinition(), fstest.MapFS{}, "", "modules")
	g.Expect(err).NotTo(HaveOccurred())

	_, err = native.Process(t.Context(), nil)
	g.Expect(err).To(HaveOccurred())
}
