# Satellite Connector Operator (In-Cluster Build & Deploy)

A Kubernetes / OpenShift operator that orders an **IBM Cloud Satellite Connector** and runs **connector agent pods** in your cluster to establish a secure link tunnel.

This directory is designed for **native OpenShift in-cluster builds**: your OpenShift cluster builds the operator container image directly using OpenShift's internal build engine and registry, with **zero external image registry dependencies** (no Quay or Docker Hub credentials required) and **no `operator-sdk` required**.

---

## 4-Domain Lifecycle Status Pipeline

The operator continuously monitors and reports status across all 4 stages:

```
[🟢 ✓ 1. Auth: Valid] ──▶ [🟢 ✓ 2. Cloud Connector: Ready] ──▶ [🟢 ✓ 3. Agents: 3/3 Connected] ──▶ [🟢 ✓ 4. Traffic: Flowing (200 OK)]
```

1. **Domain 1 (Auth):** Verifies the IBM Cloud API key Secret and validates it against IAM.
2. **Domain 2 (Cloud Connector):** Orders (or adopts) the Satellite Connector in IBM Cloud idempotently.
3. **Domain 3 (Agents):** Deploys and manages the in-cluster connector agent workload pods.
4. **Domain 4 (Traffic):** Scans agent flowlogs to verify live traffic routing through the tunnel.

> For an architectural overview and step-by-step diagrammed walkthrough, see [**`flow.md`**](flow.md).

---

## Prerequisites

- **OpenShift cluster (4.12+)** with `oc` CLI logged in as a cluster administrator or project admin.
- An **IBM Cloud IAM API key** with permissions to create Satellite Connectors. Create one via:
  ```bash
  ibmcloud iam api-key-create my-operator-key -d "Key for Satellite Connector Operator"
  ```

---

## Quickstart: Automated In-Cluster Build & Deploy

Run the automated build and deployment script:

```bash
cd Operator
./build-and-deploy.sh satellite-connector-operator
```

This single command:
1. Creates the `satellite-connector-operator` namespace.
2. Creates an `ImageStream` and `BuildConfig` targeting OpenShift's internal registry.
3. Triggers an in-cluster multi-stage Docker build from local source (`oc start-build`).
4. Applies the CRD, RBAC, and Operator Deployment.
5. Waits for the controller manager to reach `Running` state.

---

## Step-by-Step Manual Instructions

If you prefer running each step individually:

### 1. Create Namespace & Build Image
```bash
# Create namespace
oc create namespace satellite-connector-operator

# Apply ImageStream and BuildConfig
oc apply -f deploy/build/imagestream.yaml -n satellite-connector-operator
oc apply -f deploy/build/buildconfig.yaml -n satellite-connector-operator

# Build container image directly in OpenShift
oc start-build satellite-connector-operator --from-dir=. --follow -n satellite-connector-operator
```

### 2. Deploy CRD, RBAC, and Operator Manager
```bash
# Install CustomResourceDefinition
oc apply -f deploy/crd.yaml

# Apply ServiceAccount, ClusterRole, and ClusterRoleBinding
oc apply -f deploy/rbac.yaml

# Deploy Operator Controller
oc apply -f deploy/operator.yaml
```

---

## Using the Operator

### 1. Create the API Key Secret

Create the Secret holding your IBM Cloud API key in the operator namespace:

```bash
oc create secret generic ibm-cloud-api-key \
  --from-literal=apikey='<YOUR_IBM_CLOUD_API_KEY>' \
  -n satellite-connector-operator
```

> **Security Note:** The operator only consumes this Secret in-memory to exchange for an IAM token. It never logs, echoes, or exposes the API key in status conditions, events, or logs.

### 2. Create the SatelliteConnector Custom Resource

Apply the sample custom resource:

```bash
oc apply -f samples/satelliteconnector.yaml -n satellite-connector-operator
```

Sample manifest (`samples/satelliteconnector.yaml`):
```yaml
apiVersion: satellite.example.com/v1alpha1
kind: SatelliteConnector
metadata:
  name: default
  namespace: satellite-connector-operator
spec:
  connectorName: default-connector
  region: us-east
  agentReplicas: 3
  apiKeySecretRef:
    name: ibm-cloud-api-key
    key: apikey
```

### 3. Monitor Status & Progress Pipeline

Check high-level printer columns:
```bash
oc get satelliteconnector -n satellite-connector-operator
```

View the detailed 4-domain visual status pipeline:
```bash
oc describe satelliteconnector default -n satellite-connector-operator
```

You will see the pipeline progress:
```
Status:
  Conditions:
    Type:    PipelineStatus
    Status:  True
    Reason:  PipelineHealthy
    Message: [🟢 ✓ 1. Auth: Valid] ──▶ [🟢 ✓ 2. Cloud Connector: Ready] ──▶ [🟢 ✓ 3. Agents: 3/3 Connected] ──▶ [🟢 ✓ 4. Traffic: Flowing (200 OK)]
```

---

## Enterprise Authentication Modes (Branches)

This repository maintains dedicated feature branches for advanced enterprise authentication architectures:

| Branch | Auth Mode | Description | Documentation |
|---|---|---|---|
| **`main`** | **Kubernetes Secret (`ApiKey`)** | Standard onboarding using a Kubernetes API key Secret (`ibm-cloud-api-key`). Simple, self-contained, and guided. | [README.md](README.md) |
| **`feature/trusted-profile-auth`** | **IAM Trusted Profile (`TrustedProfile`)** | **Zero-secret operation:** Exchanging in-cluster OpenShift ServiceAccount JWT tokens (`ROKS_SA` / `IKS_SA`) directly with IAM. No Secrets or long-lived API keys in etcd. | [TRUSTED_PROFILES.md](https://github.com/gcoon151/connector_scripts/blob/feature/trusted-profile-auth/Operator/TRUSTED_PROFILES.md) |
| **`feature/secrets-manager-auth`** | **Secrets Manager (`SecretsManager`)** | Dynamic retrieval and auto-rotation of API keys from IBM Cloud Secrets Manager API v2 with automatic operator re-authentication upon rotation. | [SECRETS_MANAGER.md](https://github.com/gcoon151/connector_scripts/blob/feature/secrets-manager-auth/Operator/SECRETS_MANAGER.md) |

---

## Optional: In-Cluster Test Target

To verify end-to-end traffic flow through the tunnel without deploying custom apps, enable the test target via ConfigMap:

```bash
oc apply -f samples/configmap.yaml -n satellite-connector-operator
```

This deploys an unprivileged `nginx-target:8080` service. Create a Satellite Connector endpoint pointing to `nginx-target:8080` and send traffic; the operator will scan the agent flowlogs and transition Domain 4 to `[🟢 ✓ 4. Traffic: Flowing (200 OK)]`.

---

## Cleanup & Teardown

To delete the connector and clean up in-cluster resources:

```bash
# Delete custom resource (initiates async deprovisioning in IBM Cloud via finalizer)
oc delete satelliteconnector default -n satellite-connector-operator

# Delete operator deployment and RBAC
oc delete -f deploy/operator.yaml -n satellite-connector-operator
oc delete -f deploy/rbac.yaml
oc delete -f deploy/crd.yaml
```

To delete in-cluster agents while **preserving** the cloud connector in IBM Cloud:
```bash
oc annotate satelliteconnector default satellite.example.com/skip-connector-delete="true" -n satellite-connector-operator
oc delete satelliteconnector default -n satellite-connector-operator
```
