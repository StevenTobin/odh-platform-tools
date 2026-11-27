//go:build integration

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

// The offline undeploy CLI harness.
//
// Real boundaries: the production CLI process with its default Action
// — the real loader for --config selectors, standard kubeconfig
// resolution, the context-aware discovery and dynamic clients, and
// the guarded undeployer service — over scripted Kubernetes HTTP
// replies. Only the server is simulated, with fixed per-path
// responses exactly like the validate harness: GET sequences advance
// once per request and repeat their last response, DELETE replies are
// fixed per path with the request body captured for the
// UID-precondition and propagation-policy assertions. There is no
// object store, no mutation semantics, and no garbage-collection
// emulation — what a later read observes is exactly what its scripted
// response says, and every request is journaled so phase ordering and
// the no-mutation contract are asserted on the wire.
package integration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	jsonv2 "encoding/json/v2"

	. "github.com/onsi/gomega"

	undeploycli "github.com/lburgazzoli/odh-platform-tools/cmd/module/undeploy"
)

// undeployAPI is the scripted undeploy endpoint: per-path GET
// response sequences that advance once per request and repeat their
// last response, per-path DELETE replies defaulting to success, a
// complete request journal, and the captured body of every DELETE.
type undeployAPI struct {
	mu sync.Mutex

	gets     map[string][]validateResponse
	getCalls map[string]int

	deletes map[string]validateResponse

	requests     []string
	mutations    []string
	deleteBodies map[string][]string
}

// newUndeployAPI builds an empty scripted endpoint.
func newUndeployAPI() *undeployAPI {
	return &undeployAPI{
		gets:         map[string][]validateResponse{},
		getCalls:     map[string]int{},
		deletes:      map[string]validateResponse{},
		deleteBodies: map[string][]string{},
	}
}

// scriptGET fixes one path's GET response sequence; the last response
// repeats once the sequence is exhausted.
func (a *undeployAPI) scriptGET(path string, responses ...validateResponse) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.gets[path] = responses
}

// scriptDELETE fixes one path's DELETE reply.
func (a *undeployAPI) scriptDELETE(path string, response validateResponse) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.deletes[path] = response
}

// healthyUndeployAPI scripts the direct reads and deletion barriers.
func healthyUndeployAPI() *undeployAPI {
	api := newUndeployAPI()

	api.scriptGET(undeployDefinitionObjectPath,
		validateOK(undeployDefinitionJSON),
		validateMissing())

	api.scriptGET(undeployInstanceObjectPath,
		validateOK(undeployInstanceJSON),
		validateMissing())

	api.scriptGET(undeployCRDListPath, validateOK(undeployCRDListJSON))
	api.scriptGET(undeployCRDObjectPath, validateMissing())

	return api
}

func (a *undeployAPI) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	a.mu.Lock()

	a.requests = append(a.requests, request.Method+" "+request.URL.Path)

	if request.Method != http.MethodGet {
		a.mutations = append(a.mutations, request.Method+" "+request.URL.Path)

		var response validateResponse

		if request.Method == http.MethodDelete {
			body, _ := io.ReadAll(request.Body)
			a.deleteBodies[request.URL.Path] = append(a.deleteBodies[request.URL.Path], string(body))

			response = a.deletes[request.URL.Path]
		}

		a.mu.Unlock()

		if response.body == "" && response.status == 0 {
			response = validateOK(undeployStatusJSON)
		}

		writer.Header().Set("Content-Type", "application/json")

		if response.status != 0 {
			writer.WriteHeader(response.status)
		}

		_, _ = writer.Write([]byte(response.body))

		return
	}

	sequence, scripted := a.gets[request.URL.Path]

	if scripted {
		calls := a.getCalls[request.URL.Path]
		a.getCalls[request.URL.Path]++

		if calls >= len(sequence) {
			calls = len(sequence) - 1
		}

		response := sequence[calls]

		a.mu.Unlock()

		if response.block {
			// The held read ends only when the CLI's context tears
			// the connection down.
			<-request.Context().Done()

			return
		}

		writer.Header().Set("Content-Type", "application/json")

		if response.status != 0 {
			writer.WriteHeader(response.status)
		}

		_, _ = writer.Write([]byte(response.body))

		return
	}

	a.mu.Unlock()

	// Unscripted paths are visible in the journal so unexpected
	// client requests surface in failure diagnostics.
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusNotFound)
	_, _ = writer.Write([]byte(validateNotFoundJSON))
}

// servedRequests reports every request the endpoint served, method
// and path, in order.
func (a *undeployAPI) servedRequests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	return append([]string(nil), a.requests...)
}

// requestCount reports how many requests the endpoint served.
func (a *undeployAPI) requestCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	return len(a.requests)
}

// mutationAttempts reports every non-GET request the CLI attempted.
func (a *undeployAPI) mutationAttempts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	return append([]string(nil), a.mutations...)
}

// deleteBodiesOf returns the captured request bodies of every DELETE
// addressed to one path, in order.
func (a *undeployAPI) deleteBodiesOf(path string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	return append([]string(nil), a.deleteBodies[path]...)
}

// undeployDeleteOptions decodes one captured DELETE request body: the
// guarded UID precondition and the optional propagation policy.
type undeployDeleteOptions struct {
	Preconditions struct {
		UID string `json:"uid"`
	} `json:"preconditions"`

	PropagationPolicy string `json:"propagationPolicy"`
}

// decodeUndeployDelete decodes one captured DELETE body.
func decodeUndeployDelete(t *testing.T, body string) undeployDeleteOptions {
	t.Helper()

	var options undeployDeleteOptions

	if err := jsonv2.Unmarshal([]byte(body), &options); err != nil {
		t.Fatalf("decoding delete request body %q: %v", body, err)
	}

	return options
}

// startUndeployCLI runs the built CLI's undeploy command against the
// scripted endpoint: an explicit temporary kubeconfig, a generous
// watchdog, and the caller's arguments after the command name. It
// never uses the ambient kubeconfig or current context.
func startUndeployCLI(
	t *testing.T,
	api *undeployAPI,
	args ...string,
) validateCLIOutcome {
	t.Helper()

	commandArgs := append([]string{
		"module", "undeploy",
		"--kubeconfig", "%kubeconfig%",
	}, args...)

	return startUndeployCLIExact(t, api, commandArgs...)
}

// startUndeployCLIExact runs the built CLI with the caller's exact
// argument vector — including any root or group position — against
// the scripted endpoint. The literal %kubeconfig% in any position is
// replaced with the generated temporary kubeconfig path, and onStarted
// is invoked right after the process starts. See startUndeployCLI.
func startUndeployCLIExact(
	t *testing.T,
	api *undeployAPI,
	args ...string,
) validateCLIOutcome {
	return startUndeployCLIHook(t, api, nil, args...)
}

// startUndeployCLIHook behaves like startUndeployCLIExact with an
// optional hook invoked right after the process starts.
func startUndeployCLIHook(
	t *testing.T,
	api *undeployAPI,
	onStarted func(command *exec.Cmd),
	args ...string,
) validateCLIOutcome {
	t.Helper()

	server := httptest.NewServer(api)
	t.Cleanup(server.Close)

	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kubeconfig,
		[]byte(validateKubeconfigYAMLFor(server.URL)), 0o600); err != nil {
		t.Fatal(err)
	}

	commandArgs := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "%kubeconfig%" {
			commandArgs = append(commandArgs, kubeconfig)

			continue
		}

		commandArgs = append(commandArgs, arg)
	}

	// The watchdog is the only forced kill in the suite; every
	// scenario budget is far shorter.
	ctx, cancel := context.WithTimeout(context.Background(), validateWatchdog)
	defer cancel()

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(ctx, cliBinary, commandArgs...)
	command.Stdout = &stdout
	command.Stderr = &stderr

	if err := command.Start(); err != nil {
		t.Fatal(err)
	}

	if onStarted != nil {
		onStarted(command)
	}

	exitCode := 0

	if err := command.Wait(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			// The watchdog fired: report it as an invalid exit
			// status so the scenario fails loudly.
			exitCode = -1
		}
	}

	return validateCLIOutcome{
		stdout:   stdout.String(),
		stderr:   stderr.String(),
		exitCode: exitCode,
	}
}

// runUndeployCLI executes the CLI and asserts the requested
// no-mutation contract: when readOnly is true, no DELETE, PATCH, or
// POST was ever attempted.
func runUndeployCLI(
	t *testing.T,
	api *undeployAPI,
	readOnly bool,
	args ...string,
) validateCLIOutcome {
	t.Helper()

	outcome := startUndeployCLI(t, api, args...)

	if readOnly {
		NewWithT(t).Expect(api.mutationAttempts()).To(BeEmpty(),
			"the undeploy CLI attempted cluster mutations")
	}

	return outcome
}

// undeployJSONReport decodes one executed JSON report document.
func undeployJSONReport(t *testing.T, data string) undeploycli.Report {
	t.Helper()

	var report undeploycli.Report

	if err := jsonv2.Unmarshal([]byte(data), &report); err != nil {
		t.Fatalf("decoding undeploy report: %v", err)
	}

	return report
}
