// Package opcondition publishes the operator's conditions on its OLM OperatorCondition object, so
// they appear under `oc get operator <name> -o yaml` (status.components.refs[].conditions).
//
// It writes status.conditions (verified on coon-opdev to surface in the Operator's refs), not
// spec.conditions, which is the operator-to-OLM channel used by the operator-lib helper.
package opcondition

import (
	"context"
	"os"

	apiv2 "github.com/operator-framework/api/pkg/operators/v2"
	"github.com/operator-framework/operator-lib/conditions"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/example/satellite-connector-operator/internal/status"
)

// EnvName is set by OLM in the operator pod. When it is missing (for example `make run`), reporting is off.
const EnvName = "OPERATOR_CONDITION_NAME"

// NewReporter returns a function that copies conditions onto the OperatorCondition's status, or nil
// when the operator was not installed by OLM. c must read directly from the API server (not an informer cache).
func NewReporter(c client.Client) func(ctx context.Context, conds []metav1.Condition) {
	if os.Getenv(EnvName) == "" {
		return nil
	}
	return func(ctx context.Context, conds []metav1.Condition) {
		log := logf.FromContext(ctx)
		nn, err := conditions.GetNamespacedName()
		if err != nil {
			log.Error(err, "cannot determine OperatorCondition name")
			return
		}
		oc := &apiv2.OperatorCondition{}
		if err := c.Get(ctx, *nn, oc); err != nil {
			log.Error(err, "cannot read OperatorCondition")
			return
		}
		before := oc.DeepCopy()

		// Synthesize the top-level visual pipeline banner
		p := status.BuildPipeline(conds, 0, 3, false)
		pipelineStatus := metav1.ConditionTrue
		reason := "PipelineHealthy"
		if p.Blocked {
			pipelineStatus = metav1.ConditionFalse
			reason = "PipelineBlocked"
		}

		meta.SetStatusCondition(&oc.Status.Conditions, metav1.Condition{
			Type:    "PipelineStatus",
			Status:  pipelineStatus,
			Reason:  reason,
			Message: p.Render(),
		})

		for _, cond := range conds {
			meta.SetStatusCondition(&oc.Status.Conditions, metav1.Condition{
				Type: cond.Type, Status: cond.Status, Reason: cond.Reason, Message: cond.Message,
			})
		}
		if equalConds(before.Status.Conditions, oc.Status.Conditions) {
			return
		}
		if err := c.Status().Update(ctx, oc); err != nil {
			log.Error(err, "cannot update OperatorCondition status")
		}
	}
}

func equalConds(a, b []metav1.Condition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type || a[i].Status != b[i].Status || a[i].Reason != b[i].Reason || a[i].Message != b[i].Message {
			return false
		}
	}
	return true
}
