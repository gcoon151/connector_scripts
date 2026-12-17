package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
	"github.com/example/satellite-connector-operator/internal/ibmcloud"
)

var errRejected = fmt.Errorf("%w: IAM token request returned HTTP 400: key not found", ibmcloud.ErrInvalidKey)

func cond(t *testing.T, sc *satellitev1alpha1.SatelliteConnector, typ string) *metav1.Condition {
	t.Helper()
	c := meta.FindStatusCondition(sc.Status.Conditions, typ)
	if c == nil {
		t.Fatalf("condition %s not set", typ)
	}
	return c
}

// orderedSC returns a reconciler with a connector already ordered and agents running.
func orderedSC(t *testing.T) (*SatelliteConnectorReconciler, client.Client, *fakeIBM) {
	t.Helper()
	ibm := &fakeIBM{}
	r, c := newReconciler(t, ibm, newSC(), keySecret())
	reconcileOnce(t, r)
	if ibm.creates != 1 {
		t.Fatalf("setup: creates = %d", ibm.creates)
	}
	return r, c, ibm
}

func deleteSC(t *testing.T, c client.Client) {
	t.Helper()
	if err := c.Delete(context.Background(), getSC(t, c)); err != nil {
		t.Fatal(err)
	}
}

func scGone(c client.Client) bool {
	var sc satellitev1alpha1.SatelliteConnector
	err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo"}, &sc)
	return apierrors.IsNotFound(err)
}

func TestFinalizerIsAddedAndKeyIsReportedValid(t *testing.T) {
	_, c, _ := orderedSC(t)
	sc := getSC(t, c)
	found := false
	for _, f := range sc.Finalizers {
		found = found || f == Finalizer
	}
	if !found {
		t.Fatalf("finalizer missing: %v", sc.Finalizers)
	}
	if cond(t, sc, satellitev1alpha1.ConditionAPIKeyValid).Status != metav1.ConditionTrue {
		t.Fatal("want APIKeyValid=True")
	}
}

func TestDeleteRemovesConnectorWaitsThenReleases(t *testing.T) {
	r, c, ibm := orderedSC(t)
	deleteSC(t, c)

	reconcileOnce(t, r) // asks IBM to remove, then waits
	if ibm.removes != 1 {
		t.Fatalf("removes = %d, want 1", ibm.removes)
	}
	if scGone(c) {
		t.Fatal("resource must stay while IBM is still deleting")
	}
	if got := cond(t, getSC(t, c), satellitev1alpha1.ConditionConnectorReady); got.Reason != "ConnectorDeleting" {
		t.Fatalf("reason = %s", got.Reason)
	}
	if cond(t, getSC(t, c), satellitev1alpha1.ConditionAPIKeyValid).Status != metav1.ConditionTrue {
		t.Fatal("an accepted key must be reported valid while deleting")
	}

	reconcileOnce(t, r) // still deleting: must not call Remove again
	if ibm.removes != 1 || scGone(c) {
		t.Fatalf("removes = %d gone=%v", ibm.removes, scGone(c))
	}

	ibm.existing = nil // IBM finished
	reconcileOnce(t, r)
	if !scGone(c) {
		t.Fatal("resource should be gone after IBM finished deleting")
	}
}

func TestDeleteStopsAgentsAndDeletesNothingElseWhenNoConnectorWasOrdered(t *testing.T) {
	ibm := &fakeIBM{}
	r, c := newReconciler(t, ibm, newSC()) // no key, nothing ordered
	reconcileOnce(t, r)
	deleteSC(t, c)
	reconcileOnce(t, r)
	if !scGone(c) || ibm.removes != 0 {
		t.Fatalf("gone=%v removes=%d", scGone(c), ibm.removes)
	}
}

func TestDeleteNeverRemovesAConnectorSuppliedBySpec(t *testing.T) {
	ibm := &fakeIBM{existing: []ibmcloud.Connector{{ID: "existing-id", Name: "mine", State: "CREATED"}}}
	r, c := newReconciler(t, ibm, newSCWithConnectorID(), keySecret())
	reconcileOnce(t, r)
	deleteSC(t, c)
	reconcileOnce(t, r)
	if !scGone(c) || ibm.removes != 0 {
		t.Fatalf("gone=%v removes=%d: a user-supplied connector must be left alone", scGone(c), ibm.removes)
	}
}

func TestDeleteWaitsWhenKeyIsGoneAndSaysHowToProceed(t *testing.T) {
	r, c, ibm := orderedSC(t)
	if err := c.Delete(context.Background(), keySecret()); err != nil {
		t.Fatal(err)
	}
	deleteSC(t, c)
	reconcileOnce(t, r)

	if scGone(c) || ibm.removes != 0 {
		t.Fatalf("must not release (leak the connector) without a key: gone=%v removes=%d", scGone(c), ibm.removes)
	}
	got := cond(t, getSC(t, c), satellitev1alpha1.ConditionConnectorReady)
	if got.Reason != "DeleteBlockedNoAPIKey" || !strings.Contains(got.Message, SkipDeleteAnnotation) {
		t.Fatalf("%s: %s", got.Reason, got.Message)
	}

	// Supplying the key again lets the deletion proceed.
	if err := c.Create(context.Background(), keySecret()); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if ibm.removes != 1 {
		t.Fatalf("removes = %d", ibm.removes)
	}
}

func TestDeleteWaitsWhenKeyIsRejectedThenSkipAnnotationReleases(t *testing.T) {
	r, c, ibm := orderedSC(t)
	ibm.authErr = errRejected
	deleteSC(t, c)
	reconcileOnce(t, r)

	if scGone(c) || ibm.removes != 0 {
		t.Fatalf("gone=%v removes=%d", scGone(c), ibm.removes)
	}
	sc := getSC(t, c)
	if got := cond(t, sc, satellitev1alpha1.ConditionConnectorReady); got.Reason != "DeleteBlockedInvalidAPIKey" {
		t.Fatalf("reason = %s", got.Reason)
	}
	if cond(t, sc, satellitev1alpha1.ConditionAPIKeyValid).Status != metav1.ConditionFalse {
		t.Fatal("want APIKeyValid=False")
	}

	sc.Annotations = map[string]string{SkipDeleteAnnotation: "true"}
	if err := c.Update(context.Background(), sc); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if !scGone(c) || ibm.removes != 0 {
		t.Fatalf("skip annotation should release without calling IBM: gone=%v removes=%d", scGone(c), ibm.removes)
	}
}

func TestRejectedKeyOrdersNothingAndExplainsTheFix(t *testing.T) {
	ibm := &fakeIBM{authErr: errRejected}
	r, c := newReconciler(t, ibm, newSC(), keySecret())
	reconcileOnce(t, r)

	sc := getSC(t, c)
	if ibm.creates != 0 || sc.Status.ConnectorID != "" {
		t.Fatal("must not order with a rejected key")
	}
	v := cond(t, sc, satellitev1alpha1.ConditionAPIKeyValid)
	if v.Status != metav1.ConditionFalse || v.Reason != "APIKeyRejected" {
		t.Fatalf("%+v", v)
	}
	for _, want := range []string{"ibm-cloud-api-key", "api-key-create", "revoked"} {
		if !strings.Contains(v.Message, want) {
			t.Fatalf("message lacks %q: %s", want, v.Message)
		}
	}
	if strings.Contains(v.Message, secretKeyValue) {
		t.Fatal("message leaks the key")
	}
	// APIKeyPresent stays true: the Secret exists, it is the key that is bad.
	if cond(t, sc, satellitev1alpha1.ConditionAPIKeyPresent).Status != metav1.ConditionTrue {
		t.Fatal("want APIKeyPresent=True")
	}
}

// A key revoked after everything is running must be noticed and must not touch the agents.
func TestKeyRevokedLaterIsNoticedAndAgentSecretKeepsLastGoodKey(t *testing.T) {
	r, c, ibm := orderedSC(t)
	ibm.authErr = errRejected

	bad := keySecret()
	bad.Data["apikey"] = []byte("REPLACEMENT-BAD-KEY")
	if err := c.Update(context.Background(), bad); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)

	sc := getSC(t, c)
	if cond(t, sc, satellitev1alpha1.ConditionAPIKeyValid).Status != metav1.ConditionFalse {
		t.Fatal("want APIKeyValid=False")
	}
	if cond(t, sc, satellitev1alpha1.ConditionConnectorReady).Status != metav1.ConditionTrue {
		t.Fatal("the connector still exists; ConnectorReady must stay True")
	}
	var agent corev1.Secret
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo-agent"}, &agent); err != nil {
		t.Fatal(err)
	}
	if string(agent.Data["SATELLITE_CONNECTOR_IAM_APIKEY"]) != secretKeyValue {
		t.Fatal("agent Secret must keep the last key that worked, not be overwritten with a rejected one")
	}
	if ibm.creates != 1 {
		t.Fatalf("creates = %d", ibm.creates)
	}

	// Fixing the key recovers on the next reconcile.
	ibm.authErr = nil
	good := keySecret()
	good.Data["apikey"] = []byte("NEW-GOOD-KEY")
	if err := c.Update(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if cond(t, getSC(t, c), satellitev1alpha1.ConditionAPIKeyValid).Status != metav1.ConditionTrue {
		t.Fatal("want APIKeyValid=True after the key was replaced")
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo-agent"}, &agent); err != nil {
		t.Fatal(err)
	}
	if string(agent.Data["SATELLITE_CONNECTOR_IAM_APIKEY"]) != "NEW-GOOD-KEY" {
		t.Fatal("agent Secret should pick up the new key")
	}
}

func TestNetworkTroubleIsNotReportedAsRejectedKey(t *testing.T) {
	ibm := &fakeIBM{authErr: fmt.Errorf("IAM token request failed: dial tcp: timeout")}
	r, c := newReconciler(t, ibm, newSC(), keySecret())
	reconcileOnce(t, r)
	v := cond(t, getSC(t, c), satellitev1alpha1.ConditionAPIKeyValid)
	if v.Status != metav1.ConditionUnknown || v.Reason != "CouldNotVerify" {
		t.Fatalf("%+v", v)
	}
}
