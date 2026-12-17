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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Condition types reported in status.conditions.
const (
	// ConditionAPIKeyPresent is True when the referenced Secret exists and holds a non-empty key.
	ConditionAPIKeyPresent = "APIKeyPresent"
	// ConditionAPIKeyValid is True when IBM Cloud accepted the key, False when IBM Cloud REJECTED it
	// (revoked, deleted, malformed), Unknown when it could not be checked (no key yet, network trouble,
	// or spec.connectorID is set so no IBM Cloud call is made).
	ConditionAPIKeyValid = "APIKeyValid"
	// ConditionConnectorReady is True when a Satellite Connector exists in IBM Cloud for this resource.
	ConditionConnectorReady = "ConnectorReady"
	// ConditionAgentsReady is True when all requested agent replicas are available.
	ConditionAgentsReady = "AgentsReady"
)

// SecretKeyRef points at a key inside a Secret in the same namespace as the SatelliteConnector.
type SecretKeyRef struct {
	// Name of the Secret.
	// +kubebuilder:default=ibm-cloud-api-key
	Name string `json:"name,omitempty"`
	// Key inside the Secret that holds the IBM Cloud API key.
	// +kubebuilder:default=apikey
	Key string `json:"key,omitempty"`
}

// AuthMode specifies the authentication mechanism used to access IBM Cloud APIs.
// +kubebuilder:validation:Enum=ApiKey;SecretsManager
type AuthMode string

const (
	// AuthModeApiKey uses an IBM Cloud API key supplied via a Kubernetes Secret.
	AuthModeApiKey AuthMode = "ApiKey"
	// AuthModeSecretsManager dynamically fetches and auto-rotates credentials from IBM Cloud Secrets Manager.
	AuthModeSecretsManager AuthMode = "SecretsManager"
)

// SecretsManagerSpec defines configuration for fetching auto-rotating keys from IBM Cloud Secrets Manager.
type SecretsManagerSpec struct {
	// InstanceURL is the Secrets Manager instance endpoint (e.g. https://<GUID>.<region>.secrets-manager.appdomain.cloud).
	InstanceURL string `json:"instanceURL,omitempty"`

	// SecretID is the GUID of the secret in Secrets Manager (arbitrary or dynamic IAM credential).
	SecretID string `json:"secretID,omitempty"`

	// BootstrapAPIKeySecretRef references a minimal read-only bootstrap key used to query Secrets Manager.
	// +optional
	BootstrapAPIKeySecretRef SecretKeyRef `json:"bootstrapAPIKeySecretRef,omitempty"`
}

// SatelliteConnectorSpec defines the desired state of SatelliteConnector.
type SatelliteConnectorSpec struct {
	// AuthMode determines whether to authenticate via a static Secret or IBM Cloud Secrets Manager.
	// Defaults to ApiKey.
	// +kubebuilder:default=ApiKey
	// +optional
	AuthMode AuthMode `json:"authMode,omitempty"`

	// SecretsManager specifies the Secrets Manager instance and secret ID for dynamic auto-rotating credentials.
	// Required when authMode is SecretsManager.
	// +optional
	SecretsManager SecretsManagerSpec `json:"secretsManager,omitempty"`

	// APIKeySecretRef references the Secret holding the IBM Cloud API key used to order the
	// connector and to run the agents. Required when authMode is ApiKey.
	// +optional
	APIKeySecretRef SecretKeyRef `json:"apiKeySecretRef,omitempty"`

	// Region is the IBM Cloud region the connector is ordered in.
	// +kubebuilder:default=us-east
	Region string `json:"region,omitempty"`

	// ConnectorName is the name of the connector in IBM Cloud. Defaults to the name of this resource.
	// +optional
	ConnectorName string `json:"connectorName,omitempty"`

	// ConnectorID is the ID of an existing Satellite Connector to use. When set, the operator orders
	// nothing and the API key only needs to be allowed to run the agents. When empty, the operator
	// orders (or adopts by name) a connector and the key must be allowed to create one.
	// +optional
	ConnectorID string `json:"connectorID,omitempty"`

	// ResourceGroupID is the IBM Cloud resource group the connector is created in.
	// +optional
	ResourceGroupID string `json:"resourceGroupID,omitempty"`

	// AgentReplicas is the number of connector agents to run (MVP: fixed, default 3).
	// +kubebuilder:default=3
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=6
	AgentReplicas int32 `json:"agentReplicas,omitempty"`
}

// SatelliteConnectorStatus defines the observed state of SatelliteConnector.
type SatelliteConnectorStatus struct {
	// ConnectorID is the ID of the connector ordered in IBM Cloud. Set once, then reused so the
	// connector is never ordered twice.
	// +optional
	ConnectorID string `json:"connectorID,omitempty"`

	// AgentsReady is the number of agent replicas that are available.
	// +optional
	AgentsReady int32 `json:"agentsReady,omitempty"`

	// Conditions describe what is present and what is still missing.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="APIKey",type=string,JSONPath=`.status.conditions[?(@.type=="APIKeyPresent")].status`
// +kubebuilder:printcolumn:name="KeyValid",type=string,JSONPath=`.status.conditions[?(@.type=="APIKeyValid")].status`
// +kubebuilder:printcolumn:name="Connector",type=string,JSONPath=`.status.conditions[?(@.type=="ConnectorReady")].status`
// +kubebuilder:printcolumn:name="Agents",type=string,JSONPath=`.status.conditions[?(@.type=="AgentsReady")].status`
// +kubebuilder:printcolumn:name="ConnectorID",type=string,JSONPath=`.status.connectorID`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// SatelliteConnector is the Schema for the satelliteconnectors API.
type SatelliteConnector struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SatelliteConnectorSpec   `json:"spec,omitempty"`
	Status SatelliteConnectorStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SatelliteConnectorList contains a list of SatelliteConnector.
type SatelliteConnectorList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SatelliteConnector `json:"items"`
}

func init() {
	SchemeBuilder.Register(&SatelliteConnector{}, &SatelliteConnectorList{})
}
