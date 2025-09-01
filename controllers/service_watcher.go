/*
Copyright 2024.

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

package controllers

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	networkingv1alpha1 "github.com/yourusername/gcp-loadbalancer-operator/api/v1alpha1"
)

// ServiceWatcher watches for services with specific annotations
type ServiceWatcher struct {
	client.Client
	Log    logr.Logger
	Scheme *runtime.Scheme
}

const (
	// Annotation keys
	ExposeAnnotation       = "loadbalancer.io/expose"
	RegionAnnotation       = "loadbalancer.io/region"
	ZoneAnnotation         = "loadbalancer.io/zone"
	PortsAnnotation        = "loadbalancer.io/ports"
	SourceRangesAnnotation = "loadbalancer.io/source-ranges"
	TagsAnnotation         = "loadbalancer.io/tags"
)

//+kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch
//+kubebuilder:rbac:groups=networking.io,resources=loadbalancers,verbs=get;list;watch;create;update;patch;delete

// Reconcile processes Service events and creates/updates LoadBalancer resources
func (r *ServiceWatcher) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Log.WithValues("service", req.NamespacedName)

	// Fetch the Service
	service := &corev1.Service{}
	err := r.Get(ctx, req.NamespacedName, service)
	if err != nil {
		if errors.IsNotFound(err) {
			// Service deleted, check if we need to delete LoadBalancer
			return r.handleServiceDeletion(ctx, req)
		}
		return ctrl.Result{}, err
	}

	// Check if service should be exposed
	if service.Annotations == nil || service.Annotations[ExposeAnnotation] != "true" {
		log.Info("Service does not have expose annotation, checking for existing LoadBalancer to delete")
		// Check if there's an existing LoadBalancer for this service that should be deleted
		return r.handleServiceDeletion(ctx, req)
	}

	// Service type should be NodePort or LoadBalancer
	if service.Spec.Type != corev1.ServiceTypeNodePort && service.Spec.Type != corev1.ServiceTypeLoadBalancer {
		log.Info("Service type is not NodePort or LoadBalancer, skipping")
		return ctrl.Result{}, nil
	}

	// Create or update LoadBalancer resource
	lb := &networkingv1alpha1.LoadBalancer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("lb-%s", service.Name),
			Namespace: service.Namespace,
		},
	}

	_, err = ctrl.CreateOrUpdate(ctx, r.Client, lb, func() error {
		// Set Service as owner
		if err := ctrl.SetControllerReference(service, lb, r.Scheme); err != nil {
			return err
		}

		// Update spec from annotations
		lb.Spec.ServiceName = service.Name
		lb.Spec.ServiceNamespace = service.Namespace

		// Set region from annotation or use default
		if region, ok := service.Annotations[RegionAnnotation]; ok {
			lb.Spec.Region = region
		} else {
			lb.Spec.Region = "us-central1" // default
		}

		// Set zone from annotation or use default
		if zone, ok := service.Annotations[ZoneAnnotation]; ok {
			lb.Spec.Zone = zone
		} else {
			lb.Spec.Zone = fmt.Sprintf("%s-a", lb.Spec.Region) // default to region-a
		}

		// Map service ports
		lb.Spec.Ports = []networkingv1alpha1.PortMapping{}
		for _, port := range service.Spec.Ports {
			// Skip if port doesn't have NodePort
			if port.NodePort == 0 {
				continue
			}

			portMapping := networkingv1alpha1.PortMapping{
				Protocol:   string(port.Protocol),
				Port:       port.Port,
				TargetPort: port.TargetPort.IntVal,
				NodePort:   port.NodePort,
			}

			// If TargetPort is not set, use Port
			if portMapping.TargetPort == 0 {
				portMapping.TargetPort = port.Port
			}

			lb.Spec.Ports = append(lb.Spec.Ports, portMapping)
		}

		// Set health check configuration
		if len(lb.Spec.Ports) > 0 {
			// Use the first port for health check by default
			lb.Spec.HealthCheck = networkingv1alpha1.HealthCheckConfig{
				Port:               lb.Spec.Ports[0].TargetPort,
				IntervalSeconds:    10,
				TimeoutSeconds:     5,
				HealthyThreshold:   2,
				UnhealthyThreshold: 3,
			}

			// Check if there's a specific health check path annotation
			if healthPath, ok := service.Annotations["loadbalancer.io/health-path"]; ok {
				lb.Spec.HealthCheck.Path = healthPath
			}
		}

		// Set firewall rules from annotations
		lb.Spec.FirewallRules = networkingv1alpha1.FirewallConfig{}

		// Parse source ranges
		if sourceRanges, ok := service.Annotations[SourceRangesAnnotation]; ok {
			lb.Spec.FirewallRules.SourceRanges = strings.Split(sourceRanges, ",")
			// Trim spaces
			for i := range lb.Spec.FirewallRules.SourceRanges {
				lb.Spec.FirewallRules.SourceRanges[i] = strings.TrimSpace(lb.Spec.FirewallRules.SourceRanges[i])
			}
		} else {
			lb.Spec.FirewallRules.SourceRanges = []string{"0.0.0.0/0"}
		}

		// Parse tags
		if tags, ok := service.Annotations[TagsAnnotation]; ok {
			lb.Spec.FirewallRules.Tags = strings.Split(tags, ",")
			// Trim spaces
			for i := range lb.Spec.FirewallRules.Tags {
				lb.Spec.FirewallRules.Tags[i] = strings.TrimSpace(lb.Spec.FirewallRules.Tags[i])
			}
		}

		return nil
	})

	if err != nil {
		log.Error(err, "Failed to create or update LoadBalancer")
		return ctrl.Result{}, err
	}

	log.Info("Successfully created/updated LoadBalancer for service")
	return ctrl.Result{}, nil
}

func (r *ServiceWatcher) handleServiceDeletion(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Log.WithValues("service", req.NamespacedName)

	// List LoadBalancers that might be associated with this service
	lbList := &networkingv1alpha1.LoadBalancerList{}
	if err := r.List(ctx, lbList, client.InNamespace(req.Namespace)); err != nil {
		return ctrl.Result{}, err
	}

	for _, lb := range lbList.Items {
		if lb.Spec.ServiceName == req.Name && lb.Spec.ServiceNamespace == req.Namespace {
			// Delete the LoadBalancer
			log.Info("Deleting LoadBalancer for service", "loadbalancer", lb.Name)
			if err := r.Delete(ctx, &lb); err != nil && !errors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
		}
	}

	return ctrl.Result{}, nil
}

// parsePortsAnnotation parses the ports annotation string
// Format: "80:8080,443:8443" where 80 is external port and 8080 is target port
func parsePortsAnnotation(portsStr string) ([]networkingv1alpha1.PortMapping, error) {
	var ports []networkingv1alpha1.PortMapping
	
	if portsStr == "" {
		return ports, nil
	}

	portPairs := strings.Split(portsStr, ",")
	for _, pair := range portPairs {
		parts := strings.Split(strings.TrimSpace(pair), ":")
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid port mapping format: %s", pair)
		}

		port, err := strconv.ParseInt(parts[0], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid port number: %s", parts[0])
		}

		targetPort, err := strconv.ParseInt(parts[1], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid target port number: %s", parts[1])
		}

		ports = append(ports, networkingv1alpha1.PortMapping{
			Protocol:   "TCP",
			Port:       int32(port),
			TargetPort: int32(targetPort),
		})
	}

	return ports, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *ServiceWatcher) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Service{}).
		Watches(
			&source.Kind{Type: &corev1.Service{}},
			&handler.EnqueueRequestForObject{},
		).
		Complete(r)
}
