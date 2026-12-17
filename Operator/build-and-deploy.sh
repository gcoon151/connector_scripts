#!/usr/bin/env bash
set -euo pipefail

NAMESPACE="${1:-satellite-connector-operator}"

echo "=========================================================="
echo " Building & Deploying Satellite Connector Operator"
echo " Target Namespace: ${NAMESPACE}"
echo "=========================================================="

# 1. Ensure target namespace exists
if ! oc get namespace "${NAMESPACE}" >/dev/null 2>&1; then
  echo "--> Creating namespace ${NAMESPACE}..."
  oc create namespace "${NAMESPACE}"
fi

# 2. Apply Build Configuration and ImageStream
echo "--> Creating in-cluster ImageStream and BuildConfig..."
oc apply -f deploy/build/imagestream.yaml -n "${NAMESPACE}"
oc apply -f deploy/build/buildconfig.yaml -n "${NAMESPACE}"

# 3. Trigger in-cluster Docker build from local source
echo "--> Triggering in-cluster build with OpenShift builder..."
oc start-build satellite-connector-operator --from-dir=. --follow -n "${NAMESPACE}"

# 4. Apply CRD, RBAC, and Operator Deployment
echo "--> Applying CRD..."
oc apply -f deploy/crd.yaml

echo "--> Applying RBAC and Controller Deployment..."
sed "s/namespace: satellite-connector-operator/namespace: ${NAMESPACE}/g" deploy/rbac.yaml | oc apply -f -
sed "s/namespace: satellite-connector-operator/namespace: ${NAMESPACE}/g; s|image: image-registry.openshift-image-registry.svc:5000/satellite-connector-operator/|image: image-registry.openshift-image-registry.svc:5000/${NAMESPACE}/|g" deploy/operator.yaml | oc apply -f -

# 5. Wait for operator pod readiness
echo "--> Waiting for operator rollout..."
oc rollout status deployment/satellite-connector-operator-controller-manager -n "${NAMESPACE}" --timeout=120s

echo ""
echo "=========================================================="
echo " Operator successfully deployed to ${NAMESPACE}!"
echo "=========================================================="
echo ""
echo "Next Steps:"
echo "1. Create your IBM Cloud API Key Secret:"
echo "   oc create secret generic ibm-cloud-api-key \\"
echo "     --from-literal=apikey='<YOUR_IBM_CLOUD_API_KEY>' \\"
echo "     -n ${NAMESPACE}"
echo ""
echo "2. Create the SatelliteConnector Custom Resource:"
echo "   oc apply -f samples/satelliteconnector.yaml -n ${NAMESPACE}"
echo ""
echo "3. Monitor stage-by-stage status:"
echo "   oc describe satelliteconnector default -n ${NAMESPACE}"
echo "=========================================================="
