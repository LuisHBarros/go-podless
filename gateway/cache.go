package main

import (
	"context"
	"fmt"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	appslisters "k8s.io/client-go/listers/apps/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

const gatewayLabel = "gateway=enabled"

// clusterCache holds the Deployments (with gateway=enabled) and Pods of every
// watched namespace, fed by watch. This way neither the request path nor
// /status has to query the Kubernetes API.
type clusterCache struct {
	namespaces []string
	factories  []informers.SharedInformerFactory
	deps       map[string]appslisters.DeploymentLister
	pods       map[string]corelisters.PodLister
	synced     []cache.InformerSynced
}

// newClusterCache builds the informers. onDeployments is called on every change
// to a watched Deployment (and on every resync).
func newClusterCache(cs kubernetes.Interface, namespaces []string, resync time.Duration, onDeployments func()) (*clusterCache, error) {
	c := &clusterCache{
		namespaces: namespaces,
		deps:       map[string]appslisters.DeploymentLister{},
		pods:       map[string]corelisters.PodLister{},
	}
	handler := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { onDeployments() },
		UpdateFunc: func(any, any) { onDeployments() },
		DeleteFunc: func(any) { onDeployments() },
	}
	for _, ns := range namespaces {
		// Deployments: only the ones labeled for the gateway.
		df := informers.NewSharedInformerFactoryWithOptions(cs, resync,
			informers.WithNamespace(ns),
			informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.LabelSelector = gatewayLabel }))
		di := df.Apps().V1().Deployments()
		if _, err := di.Informer().AddEventHandler(handler); err != nil {
			return nil, fmt.Errorf("namespace %s: %w", ns, err)
		}
		// Pods: all of them in the namespace (pods do not inherit the gateway=enabled label).
		pf := informers.NewSharedInformerFactoryWithOptions(cs, 0, informers.WithNamespace(ns))
		pi := pf.Core().V1().Pods()

		c.deps[ns] = di.Lister()
		c.pods[ns] = pi.Lister()
		c.synced = append(c.synced, di.Informer().HasSynced, pi.Informer().HasSynced)
		c.factories = append(c.factories, df, pf)
	}
	return c, nil
}

func (c *clusterCache) start(ctx context.Context) {
	for _, f := range c.factories {
		f.Start(ctx.Done())
	}
}

// waitForSync waits for the initial listing of everything.
func (c *clusterCache) waitForSync(ctx context.Context) bool {
	return cache.WaitForCacheSync(ctx.Done(), c.synced...)
}

func (c *clusterCache) hasSynced() bool {
	for _, s := range c.synced {
		if !s() {
			return false
		}
	}
	return true
}

// deployments returns the watched Deployments, in the configured namespace
// order and by name within each namespace.
func (c *clusterCache) deployments() []*appsv1.Deployment {
	var out []*appsv1.Deployment
	for _, ns := range c.namespaces {
		list, err := c.deps[ns].List(labels.Everything())
		if err != nil {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		out = append(out, list...)
	}
	return out
}

func (c *clusterCache) deployment(ns, name string) *appsv1.Deployment {
	l, ok := c.deps[ns]
	if !ok {
		return nil
	}
	d, err := l.Deployments(ns).Get(name)
	if err != nil {
		return nil
	}
	return d
}

// podsFor returns the namespace's pods that match the selector, sorted by name,
// excluding those that have finished (Succeeded/Failed).
func (c *clusterCache) podsFor(ns string, sel labels.Selector) []*corev1.Pod {
	l, ok := c.pods[ns]
	if !ok || sel == nil {
		return nil
	}
	list, err := l.Pods(ns).List(sel)
	if err != nil {
		return nil
	}
	out := list[:0:0]
	for _, p := range list {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// desiredReplicas treats a missing spec.replicas as 1, as Kubernetes does.
func desiredReplicas(d *appsv1.Deployment) int32 {
	if d.Spec.Replicas == nil {
		return 1
	}
	return *d.Spec.Replicas
}
