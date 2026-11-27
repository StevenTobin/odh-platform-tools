package validate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	moduleerrors "github.com/lburgazzoli/odh-platform-tools/pkg/module/errors"
	"github.com/lburgazzoli/odh-platform-tools/pkg/module/validator"
)

// TestActionRejectsInvalidOptionsBeforeClusterAccess proves invalid
// selector combinations and timeout values fail before the getter is
// consulted.
func TestActionRejectsInvalidOptionsBeforeClusterAccess(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	_, err := Action(t.Context(), nil, validator.Options{
		Name:    "invalid name",
		Timeout: time.Minute,
	})
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidValidateOptions)).To(BeTrue())

	_, err = Action(t.Context(), nil, validator.Options{
		Name:    "module",
		Timeout: 0,
	})
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidValidateOptions)).To(BeTrue())

	_, err = Action(t.Context(), nil, validator.Options{
		Timeout: time.Minute,
	})
	g.Expect(errors.Is(err, moduleerrors.ErrInvalidValidateOptions)).To(BeTrue())
}

// TestActionNameModeUsesLiveDefinitionLookup checks the name-only path
// performs one live definition lookup and does not resolve the
// kubeconfig namespace, acquire source inputs, or query a workload.
func TestActionNameModeUsesLiveDefinitionLookup(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)

	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests = append(requests, request.Method+" "+request.URL.Path)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
	}))
	t.Cleanup(server.Close)

	result, err := Action(t.Context(), kubeconfigFor(t, server.URL), validator.Options{
		Name:    "live-module",
		Timeout: 5 * time.Second,
	})

	g.Expect(errors.Is(err, moduleerrors.ErrInstallationNotFound)).To(BeTrue(), "%v", err)
	g.Expect(result.Namespace).To(BeEmpty())
	g.Expect(requests).To(ConsistOf(
		"GET /apis/config.opendatahub.io/v1alpha1/platformmoduledefinitions/live-module",
	))
}

// TestActionCallerCancellationIsPreserved checks an expired caller
// context is returned before any getter or cluster access.
func TestActionCallerCancellationIsPreserved(t *testing.T) {
	t.Parallel()

	g := NewWithT(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := Action(ctx, nil, validator.Options{
		Name:    "live-module",
		Timeout: time.Minute,
	})
	g.Expect(errors.Is(err, context.Canceled)).To(BeTrue())
}
