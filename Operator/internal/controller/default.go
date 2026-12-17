package controller

import (
	"context"
	"os"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
)

// DefaultResourceName is the name of the SatelliteConnector created when none exists.
const DefaultResourceName = "default"

// EnsureDefault creates a default SatelliteConnector in the operator's namespace (env POD_NAMESPACE)
// when no SatelliteConnector exists anywhere, so a freshly installed operator has something to report
// "what is missing" on (HANDOFF section 1e). It never touches an existing resource.
// It implements manager.Runnable via RunnableFunc in main.go.
func EnsureDefault(ctx context.Context, c client.Client) error {
	ns := os.Getenv("POD_NAMESPACE")
	if ns == "" {
		return nil // not running in a cluster pod (e.g. `make run`): do nothing
	}
	var list satellitev1alpha1.SatelliteConnectorList
	if err := c.List(ctx, &list, client.Limit(1)); err != nil {
		return err
	}
	if len(list.Items) > 0 {
		return nil
	}
	sc := &satellitev1alpha1.SatelliteConnector{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultResourceName, Namespace: ns},
		Spec: satellitev1alpha1.SatelliteConnectorSpec{
			APIKeySecretRef: satellitev1alpha1.SecretKeyRef{Name: "ibm-cloud-api-key", Key: "apikey"},
			Region:          "us-east",
			AgentReplicas:   3,
		},
	}
	if err := c.Create(ctx, sc); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	logf.FromContext(ctx).Info("created default SatelliteConnector", "namespace", ns, "name", DefaultResourceName)
	return nil
}
