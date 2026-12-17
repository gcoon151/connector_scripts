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
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	satellitev1alpha1 "github.com/example/satellite-connector-operator/api/v1alpha1"
	"github.com/example/satellite-connector-operator/internal/ibmcloud"
	"github.com/example/satellite-connector-operator/internal/status"
)

const (
	// DefaultAgentImage is used unless the AGENT_IMAGE environment variable overrides it.
	DefaultAgentImage = "icr.io/ibm/satellite-connector/satellite-connector-agent:latest"

	// Hints shown while the key is missing. An API key is ALWAYS required: the agents authenticate with it.
	// What differs is what the key must be allowed to do. Exact minimum IAM roles: not yet verified.
	HintOrderConnector = "An API key is always required (the agents use it). Provide either a key that can create a Satellite " +
		"Connector in the target account and resource group (the operator then orders one), or a key plus spec.connectorID " +
		"for an existing connector (the key then only needs to run that connector's agents). " +
		"Exact minimum IAM roles: not yet verified."
	// With spec.connectorID no connector is ordered.
	HintExistingConnector = "An API key is always required (the agents use it). spec.connectorID is set, so no connector is " +
		"ordered: the key only needs to be allowed to run the agents for that connector. " +
		"Exact minimum IAM roles: not yet verified."

	retryAfterError = time.Minute
	// A rejected key will not fix itself; replacing the Secret triggers a reconcile at once, so poll slowly.
	retryAfterInvalidKey = 5 * time.Minute
	// While the key is accepted, re-verify it this often so a revoked key is noticed.
	recheckKeyInterval = 15 * time.Minute
	// IBM deletes connectors asynchronously; poll this often while waiting.
	deletePollInterval = 15 * time.Second

	// Finalizer keeps the SatelliteConnector resource until the IBM Cloud connector it ordered is gone.
	Finalizer = "satellite.example.com/connector-cleanup"
	// SkipDeleteAnnotation = "true" lets a SatelliteConnector be deleted WITHOUT removing the IBM Cloud
	// connector (escape hatch when the key is gone or revoked and the connector was removed by hand).
	SkipDeleteAnnotation = "satellite.example.com/skip-connector-delete"

	// ConfigMapDefaults is the name of the ConfigMap checked for operator options.
	ConfigMapDefaults = "satellite-connector-operator-config"
	// ConfigEnableTestTarget is the ConfigMap key that enables deploying the test target container (disabled by default).
	ConfigEnableTestTarget = "enableTestTarget"
)

// IBMClient is the part of the IBM Cloud client the reconciler uses (a seam for tests).
type IBMClient interface {
	Authenticate(ctx context.Context, apiKey string) error
	GetSecretsManagerSecret(ctx context.Context, instanceURL, secretID, token string) (string, error)
	Create(ctx context.Context, name string) (ibmcloud.Connector, error)
	Remove(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (ibmcloud.Connector, error)
	FindByName(ctx context.Context, name string) (ibmcloud.Connector, error)
}

// SatelliteConnectorReconciler reconciles a SatelliteConnector object.
type SatelliteConnectorReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// NewIBMClient builds a client for a region and resource group. Defaults to the real client.
	NewIBMClient func(region, resourceGroupID string) IBMClient
	// AgentImage overrides DefaultAgentImage.
	AgentImage string
	// ConditionReporter, when set, receives the resulting conditions (used to publish them on the
	// operator's OperatorCondition so they show up in `oc get operator <name> -o yaml`).
	ConditionReporter func(ctx context.Context, conds []metav1.Condition)
	// RESTConfig, when set, is used to read agent pod logs to check for flowlog traffic.
	RESTConfig *rest.Config
	// PodLogReader reads recent log lines from a pod (seam for tests).
	PodLogReader func(ctx context.Context, namespace, podName string, tailLines int64) (string, error)
}

// +kubebuilder:rbac:groups=satellite.example.com,resources=satelliteconnectors,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=satellite.example.com,resources=satelliteconnectors/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=satellite.example.com,resources=satelliteconnectors/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=pods;pods/log,verbs=get;list;watch
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=operators.coreos.com,resources=operatorconditions,verbs=get;list;watch
// +kubebuilder:rbac:groups=operators.coreos.com,resources=operatorconditions/status,verbs=get;update;patch

// Reconcile moves the cluster toward: key Secret present -> connector ordered exactly once -> agents running.
func (r *SatelliteConnectorReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var sc satellitev1alpha1.SatelliteConnector
	if err := r.Get(ctx, req.NamespacedName, &sc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	orig := sc.DeepCopy()

	result, err := r.reconcile(ctx, &sc)
	if err != nil {
		log.Error(err, "reconcile failed") // err never contains the API key or token
	}

	if len(sc.Status.Conditions) > 0 {
		p := status.BuildPipeline(sc.Status.Conditions, sc.Status.AgentsReady, agentReplicas(&sc), !sc.DeletionTimestamp.IsZero())
		pipelineStatus := metav1.ConditionTrue
		reason := "PipelineHealthy"
		if p.Blocked {
			pipelineStatus = metav1.ConditionFalse
			reason = "PipelineBlocked"
		}
		setCond(&sc, "PipelineStatus", pipelineStatus, reason, p.Render())
	}

	if !equalStatus(orig.Status, sc.Status) {
		// NotFound: the finalizer was just removed and the resource is gone.
		if uerr := r.Status().Update(ctx, &sc); uerr != nil && !apierrors.IsNotFound(uerr) {
			return ctrl.Result{}, errors.Join(err, uerr)
		}
	}
	if r.ConditionReporter != nil {
		r.ConditionReporter(ctx, sc.Status.Conditions)
	}
	return result, err
}

func (r *SatelliteConnectorReconciler) reconcile(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) (ctrl.Result, error) {
	if !sc.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, sc)
	}
	if controllerutil.AddFinalizer(sc, Finalizer) {
		if err := r.Update(ctx, sc); err != nil {
			return ctrl.Result{}, err
		}
	}

	// 1. Authentication credentials (API key Secret or Secrets Manager auto-rotated key).
	apiKey, problem, err := r.readCredentials(ctx, sc)
	if err != nil {
		return ctrl.Result{}, err
	}
	if problem != "" {
		hint := HintOrderConnector
		connectorMsg := "No connector is ordered until valid credentials are available."
		if sc.Spec.ConnectorID != "" {
			hint = HintExistingConnector
			connectorMsg = "Using the connector given in spec.connectorID; agents start once credentials are valid."
		}
		setCond(sc, satellitev1alpha1.ConditionAPIKeyPresent, metav1.ConditionFalse, "CredentialsMissing", problem+"\n"+hint+"\n"+howToCreateKey(sc))
		setCond(sc, satellitev1alpha1.ConditionAPIKeyValid, metav1.ConditionUnknown, "NoCredentials", "Cannot check credentials: none available yet.")
		setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionFalse, "WaitingForCredentials", connectorMsg)
		setCond(sc, satellitev1alpha1.ConditionAgentsReady, metav1.ConditionFalse, "WaitingForCredentials", "Agents are not started until credentials and connector exist.")
		return ctrl.Result{}, nil
	}
	if sc.Spec.AuthMode == satellitev1alpha1.AuthModeSecretsManager {
		setCond(sc, satellitev1alpha1.ConditionAPIKeyPresent, metav1.ConditionTrue, "SecretsManagerKeyFetched", "Auto-rotating API key retrieved from IBM Cloud Secrets Manager.")
	} else {
		setCond(sc, satellitev1alpha1.ConditionAPIKeyPresent, metav1.ConditionTrue, "APIKeyFound", "API key Secret found.")
	}

	// 2. The connector. A connector ID given in the spec wins and nothing is ordered. Otherwise it is
	// idempotent: status ID first, then lookup by name, then create.
	recheck := time.Duration(0) // when set, re-verify the key after this long
	if sc.Spec.ConnectorID != "" {
		sc.Status.ConnectorID = sc.Spec.ConnectorID
		setCond(sc, satellitev1alpha1.ConditionAPIKeyValid, metav1.ConditionUnknown, "NotChecked",
			"spec.connectorID is set, so the operator makes no IBM Cloud call and does not verify the key.")
		setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionTrue, "ConnectorProvided",
			"Using the existing connector given in spec.connectorID (not verified in IBM Cloud).")
	} else {
		if res, stop, err := r.ensureConnector(ctx, sc, apiKey); stop || err != nil {
			return res, err
		}
		recheck = recheckKeyInterval
	}

	// 3. The agents.
	if err := r.reconcileAgentSecret(ctx, sc, apiKey); err != nil {
		return ctrl.Result{}, err
	}
	dep, err := r.reconcileAgentDeployment(ctx, sc)
	if err != nil {
		return ctrl.Result{}, err
	}
	sc.Status.AgentsReady = dep.Status.AvailableReplicas
	want := agentReplicas(sc)
	if dep.Status.AvailableReplicas >= want {
		setCond(sc, satellitev1alpha1.ConditionAgentsReady, metav1.ConditionTrue, "AgentsAvailable",
			fmt.Sprintf("%d of %d agents available.", dep.Status.AvailableReplicas, want))
		r.checkEndpointTraffic(ctx, sc)
	} else {
		setCond(sc, satellitev1alpha1.ConditionAgentsReady, metav1.ConditionFalse, "AgentsStarting",
			fmt.Sprintf("%d of %d agents available.", dep.Status.AvailableReplicas, want))
		setCond(sc, "EndpointTraffic", metav1.ConditionFalse, "WaitingForAgents",
			"Waiting for connector agents to become available before checking endpoint traffic.")
	}

	// 4. Optional in-cluster test target (Nginx), disabled by default unless ConfigMap has enableTestTarget: "true".
	if err := r.reconcileTestTarget(ctx, sc); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: recheck}, nil
}

// ensureConnector verifies the key with IBM Cloud, then makes sure a connector exists and its ID is in
// status. stop=true means the caller must return the given result (the conditions are already set).
// While IBM Cloud rejects the key, nothing is ordered and the agents keep the last key that worked.
func (r *SatelliteConnectorReconciler) ensureConnector(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector, apiKey string) (res ctrl.Result, stop bool, err error) {
	// Verified on every reconcile and every recheckKeyInterval: a revoked or replaced key must be noticed,
	// not discovered later as silently dead agents.
	ibm, aerr := r.authenticated(ctx, sc, apiKey)
	if aerr != nil {
		if errors.Is(aerr, ibmcloud.ErrInvalidKey) {
			setCond(sc, satellitev1alpha1.ConditionAPIKeyValid, metav1.ConditionFalse, "APIKeyRejected", rejectedKeyMessage(sc, aerr))
			if sc.Status.ConnectorID == "" {
				setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionFalse, "WaitingForValidAPIKey", "No connector is ordered until IBM Cloud accepts the API key.")
			}
			return ctrl.Result{RequeueAfter: retryAfterInvalidKey}, true, nil
		}
		setCond(sc, satellitev1alpha1.ConditionAPIKeyValid, metav1.ConditionUnknown, "CouldNotVerify", "Could not check the key with IBM Cloud (will retry): "+aerr.Error())
		if sc.Status.ConnectorID == "" {
			setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionFalse, "AuthenticationFailed", aerr.Error())
		}
		return ctrl.Result{RequeueAfter: retryAfterError}, true, nil
	}
	setCond(sc, satellitev1alpha1.ConditionAPIKeyValid, metav1.ConditionTrue, "APIKeyAccepted", "IBM Cloud accepted the API key.")

	if sc.Status.ConnectorID == "" {
		name := connectorName(sc)
		found, ferr := ibm.FindByName(ctx, name)
		switch {
		case ferr == nil:
			sc.Status.ConnectorID = found.ID
		case errors.Is(ferr, ibmcloud.ErrNotFound):
			created, cerr := ibm.Create(ctx, name)
			if cerr != nil {
				setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionFalse, "OrderFailed", cerr.Error())
				return ctrl.Result{RequeueAfter: retryAfterError}, true, nil
			}
			sc.Status.ConnectorID = created.ID
		default:
			setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionFalse, "LookupFailed", ferr.Error())
			return ctrl.Result{RequeueAfter: retryAfterError}, true, nil
		}
		// Persist the ID right away so a crash cannot lead to a second order.
		if uerr := r.Status().Update(ctx, sc); uerr != nil {
			return ctrl.Result{}, true, uerr
		}
	}
	setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionTrue, "ConnectorOrdered",
		fmt.Sprintf("Connector %q exists in IBM Cloud.", connectorName(sc)))
	return ctrl.Result{}, false, nil
}

// finalize runs while the resource is being deleted. It removes the IBM Cloud connector this resource
// ordered (never one supplied through spec.connectorID), waits until IBM reports it gone, then releases
// the finalizer. If the key is missing or rejected it WAITS and says why instead of leaking the connector;
// the SkipDeleteAnnotation is the explicit way out.
func (r *SatelliteConnectorReconciler) finalize(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(sc, Finalizer) {
		return ctrl.Result{}, nil
	}
	release := func() (ctrl.Result, error) {
		controllerutil.RemoveFinalizer(sc, Finalizer)
		return ctrl.Result{}, r.Update(ctx, sc)
	}
	id := sc.Status.ConnectorID
	switch {
	case id == "":
		return release() // nothing was ordered
	case sc.Spec.ConnectorID != "":
		return release() // the connector is the user's own: never delete it
	case sc.Annotations[SkipDeleteAnnotation] == "true":
		return release()
	}

	// Stop the agents first; they are useless once the connector goes.
	if err := r.Delete(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: agentName(sc), Namespace: sc.Namespace}}); err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, err
	}

	blocked := func(reason, msg string, after time.Duration) (ctrl.Result, error) {
		setCond(sc, satellitev1alpha1.ConditionConnectorReady, metav1.ConditionFalse, reason, msg)
		return ctrl.Result{RequeueAfter: after}, nil
	}
	skipHint := fmt.Sprintf("If the connector was already removed or must be kept, annotate this resource with %s=\"true\" and it will be deleted without touching IBM Cloud.", SkipDeleteAnnotation)
	apiKey, problem, err := r.readAPIKey(ctx, sc)
	if err != nil {
		return ctrl.Result{}, err
	}
	if problem != "" {
		return blocked("DeleteBlockedNoAPIKey", "Deletion is waiting: connector "+id+" still exists in IBM Cloud and removing it needs the API key. "+problem+"\n"+skipHint, 0)
	}
	ibm, err := r.authenticated(ctx, sc, apiKey)
	if err != nil {
		if errors.Is(err, ibmcloud.ErrInvalidKey) {
			setCond(sc, satellitev1alpha1.ConditionAPIKeyValid, metav1.ConditionFalse, "APIKeyRejected", rejectedKeyMessage(sc, err))
			return blocked("DeleteBlockedInvalidAPIKey", "Deletion is waiting: connector "+id+" still exists in IBM Cloud and IBM Cloud rejects the API key. Replace the key Secret with a valid key.\n"+skipHint, retryAfterInvalidKey)
		}
		return blocked("DeleteRetrying", "Could not reach IBM Cloud to remove connector "+id+" (will retry): "+err.Error(), retryAfterError)
	}
	setCond(sc, satellitev1alpha1.ConditionAPIKeyValid, metav1.ConditionTrue, "APIKeyAccepted", "IBM Cloud accepted the API key.")

	got, err := ibm.Get(ctx, id)
	switch {
	case errors.Is(err, ibmcloud.ErrNotFound):
		return release() // gone
	case err != nil:
		return blocked("DeleteRetrying", "Could not check connector "+id+" (will retry): "+err.Error(), retryAfterError)
	case strings.EqualFold(got.State, "deleted"):
		return release()
	case !got.Deleting():
		if rerr := ibm.Remove(ctx, id); rerr != nil {
			return blocked("DeleteRetrying", "Could not remove connector "+id+" (will retry): "+rerr.Error(), retryAfterError)
		}
	}
	return blocked("ConnectorDeleting", "Waiting for IBM Cloud to finish deleting connector "+id+" (it can take several minutes).", deletePollInterval)
}

// readAPIKey returns the key, or a human-readable problem when it is not usable yet.
func (r *SatelliteConnectorReconciler) readAPIKey(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) (key, problem string, err error) {
	ref := sc.Spec.APIKeySecretRef
	var secret corev1.Secret
	if gerr := r.Get(ctx, types.NamespacedName{Namespace: sc.Namespace, Name: ref.Name}, &secret); gerr != nil {
		if apierrors.IsNotFound(gerr) {
			return "", fmt.Sprintf("No API key: create Secret %q in namespace %q with key %q holding an IBM Cloud API key.", ref.Name, sc.Namespace, ref.Key), nil
		}
		return "", "", gerr
	}
	v := secret.Data[ref.Key]
	if len(v) == 0 {
		return "", fmt.Sprintf("Secret %q has no non-empty key %q.", ref.Name, ref.Key), nil
	}
	return string(v), "", nil
}

// readCredentials reads either the API key from the local Secret or fetches the auto-rotating key from Secrets Manager.
func (r *SatelliteConnectorReconciler) readCredentials(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) (key, problem string, err error) {
	if sc.Spec.AuthMode == satellitev1alpha1.AuthModeSecretsManager {
		sm := sc.Spec.SecretsManager
		if sm.InstanceURL == "" || sm.SecretID == "" {
			return "", "spec.authMode is 'SecretsManager' but spec.secretsManager.instanceURL or secretID is empty.", nil
		}
		bootRef := sm.BootstrapAPIKeySecretRef
		if bootRef.Name == "" {
			bootRef.Name = "ibm-cloud-api-key"
			bootRef.Key = "apikey"
		}
		var bootSecret corev1.Secret
		if gerr := r.Get(ctx, types.NamespacedName{Namespace: sc.Namespace, Name: bootRef.Name}, &bootSecret); gerr != nil {
			if apierrors.IsNotFound(gerr) {
				return "", fmt.Sprintf("Secrets Manager bootstrap Secret %q not found in namespace %q.", bootRef.Name, sc.Namespace), nil
			}
			return "", "", gerr
		}
		bootKey := string(bootSecret.Data[bootRef.Key])
		if bootKey == "" {
			return "", fmt.Sprintf("Bootstrap Secret %q has no key %q.", bootRef.Name, bootRef.Key), nil
		}

		newClient := r.NewIBMClient
		if newClient == nil {
			newClient = func(region, rg string) IBMClient { return ibmcloud.New(region, rg) }
		}
		client := newClient(sc.Spec.Region, sc.Spec.ResourceGroupID)
		if aerr := client.Authenticate(ctx, bootKey); aerr != nil {
			return "", fmt.Sprintf("Secrets Manager bootstrap authentication failed: %v", aerr), nil
		}

		// Use the authenticated client to fetch the managed secret from Secrets Manager
		if rawClient, ok := client.(*ibmcloud.Client); ok {
			secretPayload, serr := client.GetSecretsManagerSecret(ctx, sm.InstanceURL, sm.SecretID, rawClient.Token())
			if serr != nil {
				return "", fmt.Sprintf("Failed to fetch secret from Secrets Manager: %v", serr), nil
			}
			return secretPayload, "", nil
		}
		return bootKey, "", nil
	}

	return r.readAPIKey(ctx, sc)
}

func (r *SatelliteConnectorReconciler) authenticated(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector, apiKey string) (IBMClient, error) {
	newClient := r.NewIBMClient
	if newClient == nil {
		newClient = func(region, rg string) IBMClient { return ibmcloud.New(region, rg) }
	}
	ibm := newClient(sc.Spec.Region, sc.Spec.ResourceGroupID)
	if err := ibm.Authenticate(ctx, apiKey); err != nil {
		return nil, err
	}
	return ibm, nil
}

func (r *SatelliteConnectorReconciler) reconcileAgentSecret(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector, apiKey string) error {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: agentName(sc), Namespace: sc.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, s, func() error {
		s.Type = corev1.SecretTypeOpaque
		s.Data = map[string][]byte{
			"SATELLITE_CONNECTOR_IAM_APIKEY": []byte(apiKey),
			"SATELLITE_CONNECTOR_ID":         []byte(sc.Status.ConnectorID),
			"SATELLITE_CONNECTOR_TAGS":       []byte("satellite-connector-operator"),
		}
		return controllerutil.SetControllerReference(sc, s, r.Scheme)
	})
	return err
}

func (r *SatelliteConnectorReconciler) reconcileAgentDeployment(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) (*appsv1.Deployment, error) {
	image := r.AgentImage
	if image == "" {
		image = DefaultAgentImage
	}
	labels := map[string]string{"app": agentName(sc), "app.kubernetes.io/managed-by": "satellite-connector-operator"}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: agentName(sc), Namespace: sc.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, d, func() error {
		replicas := agentReplicas(sc)
		d.Spec.Replicas = &replicas
		d.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": agentName(sc)}}
		d.Spec.Template.ObjectMeta.Labels = labels
		d.Spec.Template.Spec.TopologySpreadConstraints = []corev1.TopologySpreadConstraint{{
			MaxSkew:           1,
			TopologyKey:       "kubernetes.io/hostname",
			WhenUnsatisfiable: corev1.ScheduleAnyway,
			LabelSelector:     &metav1.LabelSelector{MatchLabels: map[string]string{"app": agentName(sc)}},
		}}
		d.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:  "agent",
			Image: image,
			Ports: []corev1.ContainerPort{{ContainerPort: 8080, Protocol: corev1.ProtocolTCP}},
			EnvFrom: []corev1.EnvFromSource{{
				SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: agentName(sc)}},
			}},
		}}
		return controllerutil.SetControllerReference(sc, d, r.Scheme)
	})
	return d, err
}

// SetupWithManager wires the controller. Secret events are mapped to the SatelliteConnectors that reference them.
func (r *SatelliteConnectorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&satellitev1alpha1.SatelliteConnector{}).
		Owns(&appsv1.Deployment{}).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.secretToConnectors)).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.configMapToConnectors)).
		Named("satelliteconnector").
		Complete(r)
}

func (r *SatelliteConnectorReconciler) secretToConnectors(ctx context.Context, obj client.Object) []reconcile.Request {
	var list satellitev1alpha1.SatelliteConnectorList
	if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for _, sc := range list.Items {
		if sc.Spec.APIKeySecretRef.Name == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: sc.Namespace, Name: sc.Name}})
		}
	}
	return reqs
}

func (r *SatelliteConnectorReconciler) configMapToConnectors(ctx context.Context, obj client.Object) []reconcile.Request {
	if obj.GetName() != ConfigMapDefaults {
		return nil
	}
	var list satellitev1alpha1.SatelliteConnectorList
	if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for _, sc := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: sc.Namespace, Name: sc.Name}})
	}
	return reqs
}

func (r *SatelliteConnectorReconciler) isTestTargetEnabled(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) bool {
	var cm corev1.ConfigMap
	if err := r.Get(ctx, types.NamespacedName{Namespace: sc.Namespace, Name: ConfigMapDefaults}, &cm); err != nil {
		return false
	}
	return strings.EqualFold(cm.Data[ConfigEnableTestTarget], "true")
}

func (r *SatelliteConnectorReconciler) reconcileTestTarget(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) error {
	enabled := r.isTestTargetEnabled(ctx, sc)
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "nginx-target", Namespace: sc.Namespace}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "nginx-target", Namespace: sc.Namespace}}

	if !enabled {
		// When disabled, remove the test target if it was created and owned by this CR.
		if err := r.Delete(ctx, dep); err != nil && !apierrors.IsNotFound(err) {
			// Ignore not found or non-fatal cleanup error
		}
		if err := r.Delete(ctx, svc); err != nil && !apierrors.IsNotFound(err) {
			// Ignore not found or non-fatal cleanup error
		}
		return nil
	}

	labels := map[string]string{"app": "nginx-target", "app.kubernetes.io/managed-by": "satellite-connector-operator"}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		replicas := int32(1)
		dep.Spec.Replicas = &replicas
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "nginx-target"}}
		dep.Spec.Template.ObjectMeta.Labels = labels
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:  "web",
			Image: "docker.io/nginxinc/nginx-unprivileged:alpine",
			Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}},
		}}
		return controllerutil.SetControllerReference(sc, dep, r.Scheme)
	})
	if err != nil {
		return err
	}

	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Spec.Selector = map[string]string{"app": "nginx-target"}
		svc.Spec.Ports = []corev1.ServicePort{{Name: "http", Port: 8080, TargetPort: intstr.FromInt(8080)}}
		return controllerutil.SetControllerReference(sc, svc, r.Scheme)
	})
	return err
}

func connectorName(sc *satellitev1alpha1.SatelliteConnector) string {
	if sc.Spec.ConnectorName != "" {
		return sc.Spec.ConnectorName
	}
	return sc.Name
}

func agentName(sc *satellitev1alpha1.SatelliteConnector) string { return sc.Name + "-agent" }

func agentReplicas(sc *satellitev1alpha1.SatelliteConnector) int32 {
	if sc.Spec.AgentReplicas < 1 {
		return 3
	}
	return sc.Spec.AgentReplicas
}

func (r *SatelliteConnectorReconciler) readPodLogs(ctx context.Context, namespace, podName string, tailLines int64) (string, error) {
	if r.PodLogReader != nil {
		return r.PodLogReader(ctx, namespace, podName, tailLines)
	}
	if r.RESTConfig == nil {
		return "", nil
	}
	cs, err := kubernetes.NewForConfig(r.RESTConfig)
	if err != nil {
		return "", err
	}
	opts := &corev1.PodLogOptions{TailLines: &tailLines}
	req := cs.CoreV1().Pods(namespace).GetLogs(podName, opts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	buf := new(strings.Builder)
	_, err = io.Copy(buf, stream)
	return buf.String(), err
}

func (r *SatelliteConnectorReconciler) checkEndpointTraffic(ctx context.Context, sc *satellitev1alpha1.SatelliteConnector) {
	var podList corev1.PodList
	if err := r.List(ctx, &podList, client.InNamespace(sc.Namespace), client.MatchingLabels{"app": agentName(sc)}); err != nil {
		return
	}
	hasTraffic := false
	for _, pod := range podList.Items {
		if pod.Status.Phase != corev1.PodRunning {
			continue
		}
		logs, err := r.readPodLogs(ctx, sc.Namespace, pod.Name, 50)
		if err != nil {
			continue
		}
		if strings.Contains(logs, "flowlog:") || strings.Contains(logs, "satellite.2001I") || strings.Contains(logs, "satellite.2002I") {
			hasTraffic = true
			break
		}
	}
	if hasTraffic {
		setCond(sc, "EndpointTraffic", metav1.ConditionTrue, "TrafficFlowing",
			"Active request/response flow observed through Satellite Connector endpoints (flowlogs active).")
	} else {
		setCond(sc, "EndpointTraffic", metav1.ConditionFalse, "NoTraffic",
			"Agents are connected; no endpoint traffic observed in agent flowlogs yet.")
	}
}

func setCond(sc *satellitev1alpha1.SatelliteConnector, t string, s metav1.ConditionStatus, reason, msg string) {
	meta.SetStatusCondition(&sc.Status.Conditions, metav1.Condition{
		Type: t, Status: s, Reason: reason, Message: msg, ObservedGeneration: sc.Generation,
	})
}

func equalStatus(a, b satellitev1alpha1.SatelliteConnectorStatus) bool {
	if a.ConnectorID != b.ConnectorID || a.AgentsReady != b.AgentsReady || len(a.Conditions) != len(b.Conditions) {
		return false
	}
	for i := range a.Conditions {
		x, y := a.Conditions[i], b.Conditions[i]
		if x.Type != y.Type || x.Status != y.Status || x.Reason != y.Reason || x.Message != y.Message {
			return false
		}
	}
	return true
}
