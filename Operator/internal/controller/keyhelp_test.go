package controller

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
)

// The message must contain a paste-able command that creates exactly the Secret the operator reads.
func TestMissingKeyMessageHasCopyPasteCommandsMatchingTheSpec(t *testing.T) {
	sc := newSC()
	sc.Spec.APIKeySecretRef = satellitev1alpha1.SecretKeyRef{Name: "my-key", Key: "k"}
	r, c := newReconciler(t, &fakeIBM{}, sc)
	reconcileOnce(t, r)

	cond := meta.FindStatusCondition(getSC(t, c).Status.Conditions, satellitev1alpha1.ConditionAPIKeyPresent)
	if cond == nil {
		t.Fatal("no APIKeyPresent condition")
	}
	for _, want := range []string{
		"ibmcloud iam api-key-create",
		"jq -j '.apikey // empty'",
		"oc create secret generic my-key -n ns --from-file=k=/dev/stdin",
		"--from-file=k=<path-to-file>",
		"Do not put the key in the SatelliteConnector resource or in a ConfigMap",
	} {
		if !strings.Contains(cond.Message, want) {
			t.Errorf("message is missing %q\n%s", want, cond.Message)
		}
	}
	if len(cond.Message) > 32768 {
		t.Fatalf("condition message too long: %d", len(cond.Message))
	}
}
