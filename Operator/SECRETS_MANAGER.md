# Advanced Authentication: IBM Cloud Secrets Manager (Auto-Rotation)

This branch (`feature/secrets-manager-auth`) enables dynamic secret retrieval and **automated credential rotation** using **IBM Cloud Secrets Manager**.

Instead of storing production credentials in local Kubernetes manifests or manually cycling secrets, the operator fetches credentials directly from Secrets Manager and automatically reloads when rotated.

---

## Architecture & Auto-Rotation Flow

```mermaid
sequenceDiagram
    autonumber
    Operator Pod->>IBM Cloud IAM: Authenticate with minimal bootstrap key
    IBM Cloud IAM-->>Operator Pod: Return short-lived IAM Bearer Token
    Operator Pod->>Secrets Manager: GET /api/v2/secrets/{secret_id}
    Secrets Manager-->>Operator Pod: Return Managed Secret / Auto-Rotated Key
    Operator Pod->>IBM Cloud Satellite: Order / Manage Connector with Managed Key
    Note over Operator Pod,Secrets Manager: Polls periodically; hot-reloads on key rotation
```

---

## 2-Step Setup

### 1. Store or Configure Dynamic Secrets in Secrets Manager
Using the IBM Cloud CLI or Web Console, locate your secret GUID:

```bash
# Example: List secrets in your instance
export SECRETS_MANAGER_URL="https://<GUID>.<REGION>.secrets-manager.appdomain.cloud"
ibmcloud sm secrets
```

### 2. Deploy on OpenShift with Secrets Manager Auth

Create your Custom Resource:

```yaml
apiVersion: satellite.example.com/v1alpha1
kind: SatelliteConnector
metadata:
  name: default
  namespace: satellite-connector-operator
spec:
  authMode: SecretsManager
  secretsManager:
    instanceURL: "https://f8260f42-ac70-4709-a661-ddfa1e742f35.us-east.secrets-manager.appdomain.cloud"
    secretID: "4b92c451-2cf1-45b9-923f-e8b9412cf810"
  connectorName: default-connector
  region: us-east
  agentReplicas: 3
```

```bash
oc apply -f samples/satelliteconnector-secrets-manager.yaml -n satellite-connector-operator
```

### 3. Verify Progress Pipeline
```bash
oc describe satelliteconnector default -n satellite-connector-operator
```

```yaml
Status:
  Conditions:
    - Type:    PipelineStatus
      Status:  True
      Reason:  PipelineHealthy
      Message: [🟢 ✓ 1. Auth: Valid (Secrets Manager Auto-Rotate)] ──▶ [🟢 ✓ 2. Cloud Connector: Ready] ──▶ [🟢 ✓ 3. Agents: 3/3 Connected] ──▶ [⚪ ⋯ 4. Traffic: Idle]
```
