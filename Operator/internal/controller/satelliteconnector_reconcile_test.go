package controller

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
	"github.com/example/satellite-connector-operator/internal/ibmcloud"
)

const secretKeyValue = "TOP-SECRET-API-KEY"

type fakeIBM struct {
	existing []ibmcloud.Connector
	creates  int
	removes  int
	authErr  error
}

// Remove mimics IBM: the connector goes to "deleting" and stays listed until the test drops it.
func (f *fakeIBM) Remove(_ context.Context, id string) error {
	f.removes++
	for i := range f.existing {
		if f.existing[i].ID == id {
			f.existing[i].State = "deleting"
		}
	}
	return nil
}

func (f *fakeIBM) Authenticate(context.Context, string) error { return f.authErr }
func (f *fakeIBM) GetSecretsManagerSecret(context.Context, string, string, string) (string, error) {
	return "sm-secret-payload", nil
}
func (f *fakeIBM) Create(_ context.Context, name string) (ibmcloud.Connector, error) {
	f.creates++
	c := ibmcloud.Connector{ID: "id-" + name, Name: name, State: "CREATED"}
	f.existing = append(f.existing, c)
	return c, nil
}
func (f *fakeIBM) Get(_ context.Context, id string) (ibmcloud.Connector, error) {
	for _, c := range f.existing {
		if c.ID == id {
			return c, nil
		}
	}
	return ibmcloud.Connector{}, ibmcloud.ErrNotFound
}
func (f *fakeIBM) FindByName(_ context.Context, name string) (ibmcloud.Connector, error) {
	for _, c := range f.existing {
		if c.Name == name && !c.Deleting() {
			return c, nil
		}
	}
	return ibmcloud.Connector{}, ibmcloud.ErrNotFound
}

func newReconciler(t *testing.T, ibm *fakeIBM, objs ...client.Object) (*SatelliteConnectorReconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = satellitev1alpha1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&satellitev1alpha1.SatelliteConnector{}).WithObjects(objs...).Build()
	return &SatelliteConnectorReconciler{
		Client: c, Scheme: scheme,
		NewIBMClient: func(string, string) IBMClient { return ibm },
	}, c
}

func newSC() *satellitev1alpha1.SatelliteConnector {
	return &satellitev1alpha1.SatelliteConnector{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "ns"},
		Spec: satellitev1alpha1.SatelliteConnectorSpec{
			APIKeySecretRef: satellitev1alpha1.SecretKeyRef{Name: "ibm-cloud-api-key", Key: "apikey"},
			Region:          "us-east", AgentReplicas: 3,
		},
	}
}

func keySecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "ibm-cloud-api-key", Namespace: "ns"},
		Data:       map[string][]byte{"apikey": []byte(secretKeyValue)},
	}
}

func reconcileOnce(t *testing.T, r *SatelliteConnectorReconciler) {
	t.Helper()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: "demo"}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	// In a live cluster, adding a finalizer updates the object and triggers a subsequent reconcile.
	var sc satellitev1alpha1.SatelliteConnector
	if err := r.Get(context.Background(), req.NamespacedName, &sc); err == nil && len(sc.Status.Conditions) == 0 {
		if _, err := r.Reconcile(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
}

func getSC(t *testing.T, c client.Client) *satellitev1alpha1.SatelliteConnector {
	t.Helper()
	var sc satellitev1alpha1.SatelliteConnector
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo"}, &sc); err != nil {
		t.Fatal(err)
	}
	return &sc
}

func TestNoKeyReportsWhatIsMissingAndOrdersNothing(t *testing.T) {
	ibm := &fakeIBM{}
	r, c := newReconciler(t, ibm, newSC())
	reconcileOnce(t, r)

	sc := getSC(t, c)
	cond := meta.FindStatusCondition(sc.Status.Conditions, satellitev1alpha1.ConditionAPIKeyPresent)
	if cond == nil || cond.Status != metav1.ConditionFalse {
		t.Fatalf("want APIKeyPresent=False, got %+v", cond)
	}
	if !strings.Contains(cond.Message, "ibm-cloud-api-key") || !strings.Contains(cond.Message, "An API key is always required") || !strings.Contains(cond.Message, "spec.connectorID") {
		t.Fatalf("message should name the Secret and the permissions hint: %q", cond.Message)
	}
	if ibm.creates != 0 || sc.Status.ConnectorID != "" {
		t.Fatalf("must not order without a key")
	}
}

func TestKeyAppearsOrdersExactlyOnceAndStartsAgents(t *testing.T) {
	ibm := &fakeIBM{}
	r, c := newReconciler(t, ibm, newSC())
	reconcileOnce(t, r) // no key yet

	if err := c.Create(context.Background(), keySecret()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // repeated reconciles (e.g. Secret updated) must not re-order
		reconcileOnce(t, r)
	}
	if ibm.creates != 1 {
		t.Fatalf("connector ordered %d times, want 1", ibm.creates)
	}
	sc := getSC(t, c)
	if sc.Status.ConnectorID != "id-demo" {
		t.Fatalf("connector id = %q", sc.Status.ConnectorID)
	}
	if cc := meta.FindStatusCondition(sc.Status.Conditions, satellitev1alpha1.ConditionConnectorReady); cc == nil || cc.Status != metav1.ConditionTrue {
		t.Fatalf("want ConnectorReady=True, got %+v", cc)
	}

	var agent corev1.Secret
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo-agent"}, &agent); err != nil {
		t.Fatal(err)
	}
	if string(agent.Data["SATELLITE_CONNECTOR_ID"]) != "id-demo" || string(agent.Data["SATELLITE_CONNECTOR_IAM_APIKEY"]) != secretKeyValue {
		t.Fatal("agent Secret has wrong content")
	}
	var dep appsv1.Deployment
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "demo-agent"}, &dep); err != nil {
		t.Fatal(err)
	}
	if *dep.Spec.Replicas != 3 {
		t.Fatalf("replicas = %d", *dep.Spec.Replicas)
	}
}

func TestExistingConnectorIsAdoptedNotReordered(t *testing.T) {
	ibm := &fakeIBM{existing: []ibmcloud.Connector{{ID: "preexisting", Name: "demo", State: "CREATED"}}}
	r, c := newReconciler(t, ibm, newSC(), keySecret())
	reconcileOnce(t, r)
	if ibm.creates != 0 {
		t.Fatal("must not create when a connector with that name exists")
	}
	if got := getSC(t, c).Status.ConnectorID; got != "preexisting" {
		t.Fatalf("connector id = %q", got)
	}
}

func TestAPIKeyNeverAppearsInStatus(t *testing.T) {
	ibm := &fakeIBM{}
	r, c := newReconciler(t, ibm, newSC(), keySecret())
	reconcileOnce(t, r)
	b, _ := json.Marshal(getSC(t, c))
	if strings.Contains(string(b), secretKeyValue) {
		t.Fatal("API key leaked into the SatelliteConnector resource")
	}
}
