package main

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	appslisters "k8s.io/client-go/listers/apps/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

const gatewayLabel = "gateway=enabled"

// clusterCache holds the Deployments (with gateway=enabled), Pods, Services and
// EndpointSlices of every watched namespace, fed by watch. This way neither the
// request path nor /status has to query the Kubernetes API.
type clusterCache struct {
	namespaces []string
	factories  []informers.SharedInformerFactory
	deps       map[string]appslisters.DeploymentLister
	pods       map[string]corelisters.PodLister
	services   map[string]corelisters.ServiceLister
	slices     map[string]cache.Indexer // EndpointSlices, indexed by Service name
	synced     []cache.InformerSynced
}

// sliceServiceIndex indexes EndpointSlices by the name of the Service they belong to.
const sliceServiceIndex = "service"

// newClusterCache builds the informers. onDeployments is called on every change
// to a watched Deployment (and on every resync).
func newClusterCache(cs kubernetes.Interface, namespaces []string, resync time.Duration, onDeployments func()) (*clusterCache, error) {
	c := &clusterCache{
		namespaces: namespaces,
		deps:       map[string]appslisters.DeploymentLister{},
		pods:       map[string]corelisters.PodLister{},
		services:   map[string]corelisters.ServiceLister{},
		slices:     map[string]cache.Indexer{},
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
		// Services and EndpointSlices: to send each request to a ready pod (see endpoints).
		si := pf.Core().V1().Services()
		ei := pf.Discovery().V1().EndpointSlices()
		if err := ei.Informer().AddIndexers(cache.Indexers{sliceServiceIndex: sliceService}); err != nil {
			return nil, fmt.Errorf("namespace %s: %w", ns, err)
		}

		c.deps[ns] = di.Lister()
		c.pods[ns] = pi.Lister()
		c.services[ns] = si.Lister()
		c.slices[ns] = ei.Informer().GetIndexer()
		c.synced = append(c.synced, di.Informer().HasSynced, pi.Informer().HasSynced,
			si.Informer().HasSynced, ei.Informer().HasSynced)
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

func sliceService(obj any) ([]string, error) {
	s, ok := obj.(*discoveryv1.EndpointSlice)
	if !ok {
		return nil, nil
	}
	if name := s.Labels[discoveryv1.LabelServiceName]; name != "" {
		return []string{name}, nil
	}
	return nil, nil
}

// endpoints returns the ready "ip:port" addresses behind port `port` of the
// Service ns/name, sorted. It returns nil when the Service or that port is
// unknown, or no endpoint is ready, and the caller then uses the Service address.
//
// The Service's port is matched by number, and the EndpointSlice port by the
// Service port's name, because the pod's port (targetPort) may differ.
// IPv4 addresses are preferred; IPv6 is used only when there is no IPv4 one.
func (c *clusterCache) endpoints(ns, name string, port int) []string {
	portName, ok := c.servicePortName(ns, name, port)
	if !ok {
		return nil
	}
	objs, err := c.slices[ns].ByIndex(sliceServiceIndex, name)
	if err != nil {
		return nil
	}
	byFamily := map[discoveryv1.AddressType][]string{}
	seen := map[string]bool{}
	for _, obj := range objs {
		s := obj.(*discoveryv1.EndpointSlice)
		if s.AddressType != discoveryv1.AddressTypeIPv4 && s.AddressType != discoveryv1.AddressTypeIPv6 {
			continue
		}
		for _, addr := range readyAddresses(s, portName) {
			if !seen[addr] {
				seen[addr] = true
				byFamily[s.AddressType] = append(byFamily[s.AddressType], addr)
			}
		}
	}
	out := byFamily[discoveryv1.AddressTypeIPv4]
	if len(out) == 0 {
		out = byFamily[discoveryv1.AddressTypeIPv6]
	}
	sort.Strings(out)
	return out
}

// servicePortName returns the name of the Service's TCP port numbered port.
func (c *clusterCache) servicePortName(ns, name string, port int) (string, bool) {
	sl, ok := c.services[ns]
	if !ok {
		return "", false
	}
	svc, err := sl.Services(ns).Get(name)
	if err != nil {
		return "", false
	}
	for _, p := range svc.Spec.Ports {
		if int(p.Port) == port && isTCP(p.Protocol) {
			return p.Name, true
		}
	}
	return "", false
}

// readyAddresses returns "ip:port" for each ready endpoint of the slice, where
// port is the slice's number for the port named portName.
func readyAddresses(s *discoveryv1.EndpointSlice, portName string) []string {
	target := int32(0)
	for _, p := range s.Ports {
		if p.Port != nil && deref(p.Name) == portName && (p.Protocol == nil || isTCP(*p.Protocol)) {
			target = *p.Port
			break
		}
	}
	if target < 1 {
		return nil
	}
	var out []string
	for _, e := range s.Endpoints {
		// A nil Ready means "unknown" and, by the API's contract, counts as ready.
		if (e.Conditions.Ready != nil && !*e.Conditions.Ready) || len(e.Addresses) == 0 {
			continue
		}
		out = append(out, net.JoinHostPort(e.Addresses[0], strconv.Itoa(int(target))))
	}
	return out
}

func isTCP(p corev1.Protocol) bool { return p == "" || p == corev1.ProtocolTCP }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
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
