# Advanced Authentication: IAM Trusted Profiles (Zero Secrets)

This branch (`feature/trusted-profile-auth`) enables **IBM Cloud IAM Trusted Profiles for Compute Resources (`ROKS_SA` / `IKS_SA`)**.

When using Trusted Profiles, **no API keys, tokens, or long-lived credentials are ever created or stored in Kubernetes Secrets, ConfigMaps, or etcd.**

---

## How It Works

```mermaid
sequenceDiagram
    autonumber
    Operator Pod->>Operator Pod: Read in-cluster ServiceAccount token (/var/run/secrets/.../token)
    Operator Pod->>IBM Cloud IAM: POST /identity/token (grant_type=cr-token, profile_id=Profile-...)
    IBM Cloud IAM->>IBM Cloud IAM: Validate cluster OIDC issuer + ROKS_SA link
    IBM Cloud IAM-->>Operator Pod: Return short-lived (1hr) auto-rotating Bearer Token
    Operator Pod->>IBM Cloud Satellite: Order / Manage Connector using Bearer Token
```

---

## 2-Step IBM Cloud Setup

### 1. Create the IAM Trusted Profile
```bash
ibmcloud iam trusted-profile-create SatelliteConnectorOperator \
  --description "Trusted profile for Satellite Connector Operator"
```
*(Copy the generated Profile ID, e.g. `Profile-25a21599-94dc-402c-8caa-7c23a2dd621f`)*

### 2. Link the Profile to the OpenShift Service Account
Get your cluster CRN (`ibmcloud ks cluster get --cluster <CLUSTER_NAME> | grep "CRN:"`), then create the compute resource link:

```bash
ibmcloud iam trusted-profile-link-create SatelliteConnectorOperator \
  --name operator-sa-link \
  --cr-type ROKS_SA \
  --link-crn "<YOUR_CLUSTER_CRN>" \
  --link-namespace "satellite-connector-operator" \
  --link-name "satellite-connector-operator-controller-manager"
```

### 3. Assign Permissions to the Profile
```bash
ibmcloud iam trusted-profile-policy-create SatelliteConnectorOperator \
  --roles Administrator,Editor \
  --service-name containers-kubernetes
```

---

## Deploying on OpenShift

Apply the Trusted Profile Custom Resource:

```yaml
apiVersion: satellite.example.com/v1alpha1
kind: SatelliteConnector
metadata:
  name: default
  namespace: satellite-connector-operator
spec:
  authMode: TrustedProfile
  trustedProfileID: "Profile-25a21599-94dc-402c-8caa-7c23a2dd621f"
  connectorName: default-connector
  region: us-east
  agentReplicas: 3
```

```bash
oc apply -f samples/satelliteconnector-trusted-profile.yaml -n satellite-connector-operator
```

### Terminal Status
```bash
oc describe satelliteconnector default -n satellite-connector-operator
```

```yaml
Status:
  Conditions:
    - Type:    PipelineStatus
      Status:  True
      Reason:  PipelineHealthy
      Message: [🟢 ✓ 1. Auth: Valid (Trusted Profile)] ──▶ [🟢 ✓ 2. Cloud Connector: Ready] ──▶ [🟢 ✓ 3. Agents: 3/3 Connected] ──▶ [⚪ ⋯ 4. Traffic: Idle]
```
