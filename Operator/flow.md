# Satellite Connector Operator — End-to-End Execution Flow

This document demonstrates the full lifecycle, architecture, and operator reconciliation flow for tech leads and architectural review.

---

## 1. Executive Summary

The **Satellite Connector Operator** demonstrates an enterprise pattern for cloud-ordered Kubernetes workloads:
1. **Zero External Registry Friction:** Built and packaged entirely inside OpenShift using Red Hat Universal Base Images (`ubi9/go-toolset` and `ubi9/ubi-minimal`) and OpenShift's internal image registry.
2. **Declarative & Event-Driven:** Watches standard Kubernetes Secrets; no interactive prompts or hardcoded credentials.
3. **4-Domain Visual Status Pipeline:** Reports clear stage-by-stage status directly in `oc describe` output using native UTF-8 status badges.
4. **Idempotent & Safe Teardown:** Never orders duplicate cloud resources; uses Kubernetes finalizers to cleanly delete cloud resources upon custom resource removal.

---

## 2. Architecture & The 4-Domain Pipeline

```mermaid
flowchart LR
    D1["<b>Domain 1: Auth</b><br/>• Secret Watch<br/>• IAM Token Exchange"] --> D2["<b>Domain 2: Cloud Provisioning</b><br/>• Idempotent GraphQL Order<br/>• Persist ID in Status"]
    D2 --> D3["<b>Domain 3: In-Cluster Agents</b><br/>• Deploy Agent Pods<br/>• Soft Topology Spread"]
    D3 --> D4["<b>Domain 4: Traffic Flow</b><br/>• Flowlog Stream Scanner<br/>• Test Target Circuit"]
```

### Visual Pipeline Badges in Terminal

| Badge | Stage Status | Meaning |
|---|---|---|
| `🟢 ✓` | Healthy / Completed | Stage passed and operating normally. |
| `🟡 ⟳` | In Progress / Provisioning | Stage is working (e.g. pulling image, waiting for IBM Cloud). |
| `🔴 ✗` | Error / Blocked | Action required by user (e.g. missing API key, IAM rejected). |
| `⚪ ⋯` | Waiting | Waiting for earlier prerequisite stage to complete. |

---

## 3. Step-by-Step Execution Walkthrough

### Step 1: In-Cluster Build with Red Hat UBI

The cluster administrator runs a single build-and-deploy command:

```bash
./build-and-deploy.sh satellite-connector-operator
```

```
==========================================================
 Building & Deploying Satellite Connector Operator
 Target Namespace: satellite-connector-operator
==========================================================
--> Creating namespace satellite-connector-operator...
--> Creating in-cluster ImageStream and BuildConfig...
--> Triggering in-cluster build with OpenShift builder...
    [1/2] FROM registry.access.redhat.com/ubi9/go-toolset:latest AS builder
    [1/2] RUN CGO_ENABLED=0 go build -a -o manager cmd/main.go
    [2/2] FROM registry.access.redhat.com/ubi9/ubi-minimal:latest
    [2/2] Pushing image to internal registry:5000/satellite-connector-operator/...
--> Applying CRD, RBAC, and Deployment...
--> Waiting for operator rollout...
deployment.apps/satellite-connector-operator-controller-manager condition met: 1/1 Running
```

---

### Step 2: Guided Onboarding (Missing API Key State)

The user creates the Custom Resource before supplying credentials:

```bash
oc apply -f samples/satelliteconnector.yaml -n satellite-connector-operator
```

```bash
oc describe satelliteconnector default -n satellite-connector-operator
```

#### Terminal Status Output:
```yaml
Status:
  Conditions:
    - Type:    PipelineStatus
      Status:  False
      Reason:  PipelineBlocked
      Message: [🔴 ✗ 1. Auth: Missing Key] ──▶ [⚪ ⋯ 2. Cloud Connector] ──▶ [⚪ ⋯ 3. In-Cluster Agents] ──▶ [⚪ ⋯ 4. Traffic]

    - Type:    APIKeyPresent
      Status:  False
      Reason:  APIKeyMissing
      Message: No API key: create Secret "ibm-cloud-api-key" in namespace "satellite-connector-operator" with key "apikey".
               Run: oc create secret generic ibm-cloud-api-key --from-literal=apikey='<KEY>' -n satellite-connector-operator
```

---

### Step 3: Secret Creation & Automated Cloud Provisioning

The user creates the API key Secret:

```bash
oc create secret generic ibm-cloud-api-key \
  --from-literal=apikey='<YOUR_IBM_CLOUD_API_KEY>' \
  -n satellite-connector-operator
```

#### What Happens Automatically:
1. Controller's **Secret Watch** intercepts the creation event and triggers reconcile.
2. Authenticates with IBM Cloud IAM and retrieves an access token.
3. Orders (or adopts by name) the Satellite Connector in IBM Cloud and **immediately saves** the connector ID into `.status.connectorID` to ensure strict idempotency across controller restarts.
4. Generates the agent Secret and deploys the agent Deployment with **3 replicas** distributed across worker nodes.

```bash
oc get satelliteconnector,deployment,pods -n satellite-connector-operator
```

```
NAME                                               APIKEY   KEYVALID   CONNECTOR   AGENTS   CONNECTORID   AGE
satelliteconnector.satellite.example.com/default   True     True       True        True     U2F0ZWx...    26s

NAME                                                              READY   UP-TO-DATE   AVAILABLE   AGE
deployment.apps/default-agent                                     3/3     3            3           20s
deployment.apps/satellite-connector-operator-controller-manager   1/1     1            1           8m

NAME                                                              READY   STATUS      RESTARTS   AGE
pod/default-agent-7d9b89c99c-fvf64                                1/1     Running     0          20s
pod/default-agent-7d9b89c99c-h6xwz                                1/1     Running     0          20s
pod/default-agent-7d9b89c99c-lmr5m                                1/1     Running     0          20s
```

#### Terminal Status Output:
```yaml
Status:
  Agents Ready: 3
  Connector ID: U2F0ZWxsaXRlQ29ubmVjdG9yOiJkY2k0MWZwdzFmdnZyc2FsM29wZyI
  Conditions:
    - Type:    PipelineStatus
      Status:  True
      Reason:  PipelineHealthy
      Message: [🟢 ✓ 1. Auth: Valid] ──▶ [🟢 ✓ 2. Cloud Connector: Ready] ──▶ [🟢 ✓ 3. Agents: 3/3 Connected] ──▶ [⚪ ⋯ 4. Traffic: Idle]
```

---

### Step 4: Live End-to-End Traffic Flow Verification

To verify that the in-cluster tunnel is passing real application traffic, the user toggles the optional test target via ConfigMap:

```bash
oc apply -f samples/configmap.yaml -n satellite-connector-operator
```

```yaml
# samples/configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: satellite-connector-operator-config
data:
  enableTestTarget: "true"
```

#### What Happens:
1. Controller watches the ConfigMap and deploys `deployment/nginx-target` and `service/nginx-target:8080`.
2. When traffic hits the Satellite Connector endpoint, it routes across the link tunnel to `nginx-target:8080`.
3. The operator's log scanner inspects the agent pod streams for `flowlog: start` / `end` events (IDs `satellite.2001I` / `satellite.2002I`).
4. Pipeline transitions Domain 4 to **Flowing (200 OK)**:

```bash
oc describe satelliteconnector default -n satellite-connector-operator
```

```yaml
Status:
  Conditions:
    - Type:    PipelineStatus
      Status:  True
      Reason:  PipelineHealthy
      Message: [🟢 ✓ 1. Auth: Valid] ──▶ [🟢 ✓ 2. Cloud Connector: Ready] ──▶ [🟢 ✓ 3. Agents: 3/3 Connected] ──▶ [🟢 ✓ 4. Traffic: Flowing (200 OK)]
```

---

### Step 5: Teardown & Finalizer Lifecycle

When the custom resource is deleted:

```bash
oc delete satelliteconnector default -n satellite-connector-operator
```

```mermaid
sequenceDiagram
    autonumber
    User->>Kubernetes: oc delete satelliteconnector default
    Kubernetes->>Operator: Reconcile with DeletionTimestamp set
    Operator->>Kubernetes: Terminate Agent Deployment
    Operator->>IBM Cloud: POST removeSatelliteConnector(ID)
    loop Asynchronous Poll
        Operator->>IBM Cloud: GET node(id)
        IBM Cloud-->>Operator: State: DELETING (keep waiting)
    end
    IBM Cloud-->>Operator: 404 Not Found (Teardown Confirmed)
    Operator->>Kubernetes: Remove Finalizer
    Kubernetes-->>User: Custom Resource Removed Cleanly
```

*(Optional: Annotating the CR with `satellite.example.com/skip-connector-delete="true"` releases the finalizer immediately without deleting the cloud connector.)*

---

## 4. Key Takeaways for Tech Leads

- **Production-Grade Security:** Runs as non-root (UID 65532), `readOnlyRootFilesystem: true`, capabilities dropped, and all external status strings sanitized against terminal escape injection.
- **Zero API Key Leakage:** API keys and tokens are never written to Custom Resource status, events, logs, or pipeline banners.
- **Reusable Pattern:** The exact same 4-domain pipeline architecture forms the basis of the [`ibm-cloud-operator-template`](https://github.com/gcoon151/ibm-cloud-operator-template) for future services (e.g. Satellite Storage, Database provisioning, etc.).
