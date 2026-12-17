/*
Copyright 2026.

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

package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
)

func TestTestTargetDisabledByDefault(t *testing.T) {
	ctx := context.Background()
	sc := &satellitev1alpha1.SatelliteConnector{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "ns"},
		Spec: satellitev1alpha1.SatelliteConnectorSpec{
			APIKeySecretRef: satellitev1alpha1.SecretKeyRef{Name: "ibm-cloud-api-key", Key: "apikey"},
			AgentReplicas:   1,
		},
	}
	sec := keySecret()
	r, cl := newReconciler(t, &fakeIBM{}, sc, sec)

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: "demo"}})
	if err != nil {
		t.Fatalf("Reconcile failed: %v", err)
	}

	var dep appsv1.Deployment
	err = cl.Get(ctx, types.NamespacedName{Namespace: "ns", Name: "nginx-target"}, &dep)
	if !apierrors.IsNotFound(err) {
		t.Errorf("nginx-target Deployment should NOT exist by default, got err: %v", err)
	}
}

func TestTestTargetEnabledByConfigMap(t *testing.T) {
	ctx := context.Background()
	sc := &satellitev1alpha1.SatelliteConnector{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "ns"},
		Spec: satellitev1alpha1.SatelliteConnectorSpec{
			APIKeySecretRef: satellitev1alpha1.SecretKeyRef{Name: "ibm-cloud-api-key", Key: "apikey"},
			AgentReplicas:   1,
		},
	}
	sec := keySecret()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: ConfigMapDefaults, Namespace: "ns"},
		Data:       map[string]string{ConfigEnableTestTarget: "true"},
	}
	r, cl := newReconciler(t, &fakeIBM{}, sc, sec, cm)

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: "demo"}})
	if err != nil {
		t.Fatalf("Reconcile failed: %v", err)
	}

	var dep appsv1.Deployment
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns", Name: "nginx-target"}, &dep); err != nil {
		t.Errorf("nginx-target Deployment should exist when enabled in ConfigMap, got: %v", err)
	}

	var svc corev1.Service
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "ns", Name: "nginx-target"}, &svc); err != nil {
		t.Errorf("nginx-target Service should exist when enabled in ConfigMap, got: %v", err)
	}
}
