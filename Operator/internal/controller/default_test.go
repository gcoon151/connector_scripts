package controller

import (
	"context"
	"testing"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestEnsureDefaultCreatesOnceAndOnlyWhenNoneExists(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "opns")
	_, c := newReconciler(t, &fakeIBM{})
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := EnsureDefault(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	var list satellitev1alpha1.SatelliteConnectorList
	if err := c.List(ctx, &list, client.InNamespace("opns")); err != nil || len(list.Items) != 1 {
		t.Fatalf("want exactly 1 default, got %d (err %v)", len(list.Items), err)
	}
}

func TestEnsureDefaultLeavesExistingAlone(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "opns")
	_, c := newReconciler(t, &fakeIBM{}, newSC()) // existing resource in namespace "ns"
	if err := EnsureDefault(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	var list satellitev1alpha1.SatelliteConnectorList
	_ = c.List(context.Background(), &list)
	if len(list.Items) != 1 {
		t.Fatalf("must not create a default when one exists, got %d", len(list.Items))
	}
}

func TestEnsureDefaultNoopOutsideCluster(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "")
	_, c := newReconciler(t, &fakeIBM{})
	if err := EnsureDefault(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	var list satellitev1alpha1.SatelliteConnectorList
	_ = c.List(context.Background(), &list)
	if len(list.Items) != 0 {
		t.Fatal("must do nothing without POD_NAMESPACE")
	}
}
