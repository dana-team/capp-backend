package namespaces

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// ServiceMonitorName is the name of the ServiceMonitor written into every
	// namespace the API creates.
	ServiceMonitorName = "knative-private-services"

	// knativeServiceTypeLabel and knativePrivateServiceType select the
	// private Service Knative creates for every revision; it targets the
	// revision's pods directly and carries the queue-proxy metrics ports.
	knativeServiceTypeLabel   = "networking.internal.knative.dev/serviceType"
	knativePrivateServiceType = "Private"
)

// ServiceMonitorOptions describes the ServiceMonitor that namespace create and
// PUT write. A nil *ServiceMonitorOptions writes none.
type ServiceMonitorOptions struct {
	Port     string
	Path     string
	Interval string
	Labels   map[string]string
}

// WithServiceMonitor makes create and PUT write a ServiceMonitor for the
// Knative private Services of the namespace. nil turns it off.
func (h *Handler) WithServiceMonitor(opts *ServiceMonitorOptions) *Handler {
	if opts != nil {
		clone := *opts
		clone.Labels = maps.Clone(opts.Labels)
		h.serviceMonitor = &clone
	} else {
		h.serviceMonitor = nil
	}
	return h
}

func (o *ServiceMonitorOptions) build(namespace string) *monitoringv1.ServiceMonitor {
	labels := maps.Clone(o.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	labels[consts.ManagedLabelKey] = consts.ManagedLabelValue
	return &monitoringv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{Name: ServiceMonitorName, Namespace: namespace, Labels: labels},
		Spec: monitoringv1.ServiceMonitorSpec{
			Selector: metav1.LabelSelector{MatchLabels: map[string]string{knativeServiceTypeLabel: knativePrivateServiceType}},
			Endpoints: []monitoringv1.Endpoint{{
				Port:     o.Port,
				Path:     o.Path,
				Interval: monitoringv1.Duration(o.Interval),
			}},
		},
	}
}

// ensure creates the namespace's ServiceMonitor, or brings an
// existing one back to the configuration, so a PUT repeated after a create
// that failed at this step completes it. A ServiceMonitor of that name that
// the backend did not create is left alone and answers 409.
func (o *ServiceMonitorOptions) ensure(ctx context.Context, c client.Client, namespace string) error {
	if o == nil {
		return nil
	}
	desired := o.build(namespace)
	current := &monitoringv1.ServiceMonitor{}
	err := c.Get(ctx, client.ObjectKeyFromObject(desired), current)
	if k8serrors.IsNotFound(err) {
		err = c.Create(ctx, desired)
		if !k8serrors.IsAlreadyExists(err) {
			return err
		}
		// Created by a concurrent request since the read: compare with it.
		err = c.Get(ctx, client.ObjectKeyFromObject(desired), current)
	}
	if err != nil {
		return err
	}
	if current.Labels[consts.ManagedLabelKey] != consts.ManagedLabelValue {
		return apierrors.NewConflict(fmt.Sprintf("ServiceMonitor %q exists and is not managed by capp-backend", ServiceMonitorName))
	}
	if current.DeletionTimestamp != nil {
		return apierrors.NewConflict(fmt.Sprintf("ServiceMonitor %q is terminating", ServiceMonitorName))
	}
	labelsMatch := true
	for key, value := range desired.Labels {
		if current.Labels[key] != value {
			labelsMatch = false
			break
		}
	}
	if labelsMatch && equality.Semantic.DeepEqual(current.Spec, desired.Spec) {
		return nil
	}
	if current.Labels == nil {
		current.Labels = map[string]string{}
	}
	maps.Copy(current.Labels, desired.Labels)
	current.Spec = desired.Spec
	return c.Update(ctx, current)
}

// serviceMonitorFailure tells the caller that the rest of the namespace is
// written and that a PUT of the namespace writes the ServiceMonitor, since a
// repeated create answers 409 for the existing namespace. A conflict the
// backend detected itself keeps its own message.
func serviceMonitorFailure(namespace string, err error) error {
	var apiErr *apierrors.APIError
	if errors.As(err, &apiErr) {
		return err
	}
	return apierrors.NewPartialFailure(fmt.Sprintf("namespace %q is saved, but its ServiceMonitor could not be written; a PUT of the namespace writes it", namespace), err)
}
