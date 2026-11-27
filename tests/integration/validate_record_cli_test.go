//go:build integration

// Recorded-validation CLI scenarios: the name selector reads only the
// live definition and its deployment record — never the context
// namespace, local files, or the image environment — record defects
// fail with redeploy guidance, the Failed apply phase stays
// informational, optional requirements pass by recorded absence, and
// config/source identity mismatches are classified as installation
// failures.
package integration

import (
	"testing"

	. "github.com/onsi/gomega"

	validatecli "github.com/lburgazzoli/odh-platform-tools/cmd/module/validate"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/validator"
)

// TestCLIValidateNameModeUsesRecordNotContext proves the name selector
// validates the recorded installation only: every controller and
// ConfigMap read addresses the recorded namespace while the kubeconfig
// context carries a different one, and a wrong related-image value in
// the process environment never becomes an expectation.
func TestCLIValidateNameModeUsesRecordNotContext(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyValidateAPI()

	outcome := startValidateCLIName(t, api, validateDefinitionName,
		[]string{"RELATED_IMAGE_VALIDATE_TOOL=quay.io/example/wrong-env-value:v9"},
		"--output", "json")

	g.Expect(api.mutationAttempts()).To(BeEmpty(),
		"the validate CLI attempted cluster mutations")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)
	g.Expect(outcome.stderr).To(BeEmpty())

	report := validateJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("pass"))
	g.Expect(report.Namespace).To(Equal(validateNamespace))
	g.Expect(report.Definition).To(Equal(validateDefinitionName))
	g.Expect(report.Installation).NotTo(BeNil())
	g.Expect(report.Installation.Definition).To(Equal(validateDefinitionName))
	g.Expect(report.Installation.AttemptID).To(Equal(validateAttemptID))

	statuses := map[string]validatecli.Check{}
	for i := range report.Checks {
		statuses[report.Checks[i].ID] = report.Checks[i]
	}

	g.Expect(statuses[validator.CheckRelatedImages].Status).To(Equal(validator.StatusPass))

	// Every workload read addressed the recorded namespace, and the
	// context namespace was never resolved into any request.
	for _, request := range api.servedRequests() {
		g.Expect(request).NotTo(ContainSubstring("context-ns-must-not-be-used"))
	}

	g.Expect(api.servedRequests()).To(ContainElement(
		"GET /apis/apps/v1/namespaces/" + validateNamespace + "/deployments/" + validateDeploymentName))
	g.Expect(api.servedRequests()).To(ContainElement(
		"GET /api/v1/namespaces/" + validateNamespace + "/configmaps/" + validateConfigMapName))
}

// TestCLIValidateNameModeMissingDefinition proves a name that selects
// no live definition is an installation failure with live-definition
// guidance, never a namespace search or a workload observation.
func TestCLIValidateNameModeMissingDefinition(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyValidateAPI()
	api.definition = []validateResponse{validateMissing()}

	outcome := runValidateCLIName(t, api, "unknown-module", "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("installation"))
	g.Expect(outcome.stderr).To(ContainSubstring("unknown-module"))

	report := validateJSONReport(t, outcome.stdout)

	g.Expect(report.Failure).NotTo(BeNil())
	g.Expect(report.Failure.Category).To(Equal("installation"))

	// No workload was ever observed: the selector failed first.
	for _, request := range api.servedRequests() {
		g.Expect(request).NotTo(ContainSubstring("/deployments/"))
		g.Expect(request).NotTo(ContainSubstring("/configmaps/"))
	}
}

// TestCLIValidateMissingRecordGivesRedeployGuidance proves a legacy
// live definition without a deployment record fails with the record
// category and redeploy guidance instead of judging workloads.
func TestCLIValidateMissingRecordGivesRedeployGuidance(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyValidateAPI()
	api.definition = []validateResponse{validateOK(validateLiveDefinitionNoRecordJSON)}

	outcome := runValidateCLIName(t, api, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("record"))
	g.Expect(outcome.stderr).To(ContainSubstring("redeploy"))

	report := validateJSONReport(t, outcome.stdout)

	g.Expect(report.Failure).NotTo(BeNil())
	g.Expect(report.Failure.Category).To(Equal("record"))
	g.Expect(report.Failure.Message).To(ContainSubstring("redeploy"))

	// The unusable record was classified before any workload read.
	for _, request := range api.servedRequests() {
		g.Expect(request).NotTo(ContainSubstring("/deployments/"))
	}
}

// TestCLIValidateStaleRecordGivesRedeployGuidance proves a record that
// belongs to an older generation than the live definition fails with
// the record category and redeploy guidance.
func TestCLIValidateStaleRecordGivesRedeployGuidance(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyValidateAPI()
	api.definition = []validateResponse{validateOK(validateLiveDefinitionStaleRecordJSON)}

	outcome := runValidateCLIName(t, api, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("record"))

	report := validateJSONReport(t, outcome.stdout)

	g.Expect(report.Failure).NotTo(BeNil())
	g.Expect(report.Failure.Category).To(Equal("record"))
	g.Expect(report.Failure.Message).To(ContainSubstring("generation"))
}

// TestCLIValidateFailedPhaseRequiresRedeploy verifies rejection of old failed records.
func TestCLIValidateFailedPhaseRequiresRedeploy(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyValidateAPI()
	api.definition = []validateResponse{validateOK(validateLiveDefinitionFailedPhaseJSON)}

	outcome := runValidateCLIName(t, api, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1), outcome.stderr)

	report := validateJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("failed"))
	g.Expect(report.Failure.Message).To(ContainSubstring("redeploy"))
}

// TestCLIValidateRecordedAbsencePasses proves the intentional absence
// of the optional init-container and related-image requirements is a
// recorded fact: matching live observations pass with not-applicable
// explanations.
func TestCLIValidateRecordedAbsencePasses(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyValidateAPI()
	api.definition = []validateResponse{validateOK(validateLiveDefinitionMinimalJSON)}
	api.deployment = []validateResponse{validateOK(validatePlainDeploymentJSON)}

	outcome := runValidateCLIName(t, api, validateDefinitionName, "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(0), outcome.stderr)

	report := validateJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("pass"))

	statuses := map[string]validatecli.Check{}
	for i := range report.Checks {
		statuses[report.Checks[i].ID] = report.Checks[i]
	}

	g.Expect(statuses[validator.CheckInitContainer].Status).To(Equal(validator.StatusPass))
	g.Expect(statuses[validator.CheckInitContainer].Message).To(ContainSubstring("not applicable"))
	g.Expect(statuses[validator.CheckRelatedImages].Status).To(Equal(validator.StatusPass))
	g.Expect(statuses[validator.CheckRelatedImages].Message).To(ContainSubstring("not applicable"))
}

// TestCLIValidateMissingRelatedEnvFails proves a recorded, nonempty
// related-image requirement the live controller does not satisfy is a
// held finding: the check fails to the budget and names the missing
// environment variable.
func TestCLIValidateMissingRelatedEnvFails(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	api := healthyValidateAPI()
	api.deployment = []validateResponse{validateOK(validateMissingRelatedEnvDeploymentJSON)}

	outcome := runValidateCLIName(t, api, validateDefinitionName,
		"--timeout", "2s", "--output", "json")

	g.Expect(outcome.exitCode).To(Equal(1))
	g.Expect(outcome.stderr).To(ContainSubstring("timeout"))

	report := validateJSONReport(t, outcome.stdout)

	g.Expect(report.Status).To(Equal("failed"))

	statuses := map[string]validatecli.Check{}
	for i := range report.Checks {
		statuses[report.Checks[i].ID] = report.Checks[i]
	}

	g.Expect(statuses[validator.CheckRelatedImages].Status).To(Equal(validator.StatusFail))
	g.Expect(statuses[validator.CheckRelatedImages].Message).To(ContainSubstring(
		`related image "RELATED_IMAGE_VALIDATE_TOOL" is not set`))

	// The unrelated controller checks still pass.
	g.Expect(statuses[validator.CheckControllerImage].Status).To(Equal(validator.StatusPass))
	g.Expect(statuses[validator.CheckInitContainer].Status).To(Equal(validator.StatusPass))
}
