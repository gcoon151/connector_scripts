package controller

import (
	"fmt"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
)

// howToCreateKey returns copy-paste instructions for creating an IBM Cloud API key and the Secret
// this operator reads. It is shown in the APIKeyPresent condition while the key is missing.
// The one-liner pipes the key straight into the Secret so it never lands in shell history or a file
// (compare connector_scripts/2_key.sh). `jq -j` drops the trailing newline, which would otherwise
// make the key invalid.
func howToCreateKey(sc *satellitev1alpha1.SatelliteConnector) string {
	ref := sc.Spec.APIKeySecretRef
	return fmt.Sprintf(
		"To create the key and the Secret in one step (needs the ibmcloud CLI, jq and oc):\n"+
			"  ibmcloud login   (add --sso if your IBMid is federated)\n"+
			"  ibmcloud iam api-key-create satellite-connector-key -d \"Satellite Connector operator\" --output json | jq -j '.apikey // empty' | oc create secret generic %s -n %s --from-file=%s=/dev/stdin\n"+
			"The key is shown only once, so do not run the first command on its own. "+
			"If you already have a key in a file: oc create secret generic %s -n %s --from-file=%s=<path-to-file>. "+
			"Do not put the key in the SatelliteConnector resource or in a ConfigMap.",
		ref.Name, sc.Namespace, ref.Key, ref.Name, sc.Namespace, ref.Key)
}

// rejectedKeyMessage is shown in the APIKeyValid condition when IBM Cloud rejects the key (revoked,
// deleted, expired or malformed). It says what still works, what does not, and how to fix it.
// err comes from the IAM call and never contains the key.
func rejectedKeyMessage(sc *satellitev1alpha1.SatelliteConnector, err error) string {
	ref := sc.Spec.APIKeySecretRef
	return fmt.Sprintf(
		"IBM Cloud rejected the API key in Secret %q (key %q). It may have been revoked, deleted or mistyped. "+
			"The operator will not order, change or delete anything in IBM Cloud until a valid key is supplied; "+
			"agents that are already running keep using the last key they were given and will stop working if that key is revoked. "+
			"Fix: create a new key and replace the Secret (this is picked up at once):\n"+
			"  ibmcloud iam api-key-create satellite-connector-key -d \"Satellite Connector operator\" --output json | jq -j '.apikey // empty' | oc create secret generic %s -n %s --from-file=%s=/dev/stdin --dry-run=client -o yaml | oc apply -f -\n"+
			"IBM Cloud said: %v",
		ref.Name, ref.Key, ref.Name, sc.Namespace, ref.Key, err)
}
