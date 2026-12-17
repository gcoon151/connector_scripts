package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
)

func newSCWithConnectorID() *satellitev1alpha1.SatelliteConnector {
	sc := newSC()
	sc.Spec.ConnectorID = "existing-id"
	return sc
}

// An API key is required even when the connector ID is supplied: the agents authenticate with it.
func TestConnectorIDStillRequiresAnAPIKey(t *testing.T) {
	ibm := &fakeIBM{}
	r, c := newReconciler(t, ibm, newSCWithConnectorID())
	reconcileOnce(t, r)

	sc := getSC(t, c)
	cond := meta.FindStatusCondition(sc.Status.Conditions, satellitev1alpha1.ConditionAPIKeyPresent)
	if cond == nil || cond.Status != metav1.ConditionFalse {
		t.Fatalf("want APIKeyPresent=False, got %+v", cond)
	}
	if !strings.Contains(cond.Message, "An API key is always required") || !strings.Contains(cond.Message, "only needs to be allowed to run the agents") {
		t.Fatalf("message should say a key is required but only needs to run agents: %q", cond.Message)
	}
	var agent corev1.Secret
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo-agent"}, &agent); err == nil {
		t.Fatal("agents must not be configured without a key")
	}
}

func TestConnectorIDWithKeyOrdersNothingAndConfiguresAgents(t *testing.T) {
	ibm := &fakeIBM{authErr: context.Canceled} // any IBM call would fail the test via a status change or create count
	r, c := newReconciler(t, ibm, newSCWithConnectorID(), keySecret())
	for i := 0; i < 2; i++ {
		reconcileOnce(t, r)
	}
	if ibm.creates != 0 {
		t.Fatalf("must not order when spec.connectorID is set, ordered %d", ibm.creates)
	}
	sc := getSC(t, c)
	if sc.Status.ConnectorID != "existing-id" {
		t.Fatalf("status.connectorID = %q", sc.Status.ConnectorID)
	}
	if cc := meta.FindStatusCondition(sc.Status.Conditions, satellitev1alpha1.ConditionConnectorReady); cc == nil || cc.Status != metav1.ConditionTrue || cc.Reason != "ConnectorProvided" {
		t.Fatalf("want ConnectorReady=True/ConnectorProvided, got %+v", cc)
	}
	var agent corev1.Secret
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo-agent"}, &agent); err != nil {
		t.Fatal(err)
	}
	if string(agent.Data["SATELLITE_CONNECTOR_ID"]) != "existing-id" || string(agent.Data["SATELLITE_CONNECTOR_IAM_APIKEY"]) != secretKeyValue {
		t.Fatal("agent Secret must carry the provided connector ID and the API key")
	}
}
