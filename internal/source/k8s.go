package source

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// K8s tails logs from every pod matching the filters, like stern, and picks
// up new pods as they start.
type K8s struct {
	Context   string         // kube context ("" = current)
	Namespace string         // "" = context default
	AllNS     bool           // all namespaces
	Selector  string         // label selector
	PodRe     *regexp.Regexp // pod name filter (nil = all)
	Pods      []string       // explicit pod names (overrides PodRe if set)
	Container string         // container name filter ("" = all)
	Since     time.Duration  // how far back to start (0 = 10m, negative = all history)
	Tail      int64          // lines per container to start with (-1 = all within Since)

	retry time.Duration // pause before re-opening an ended log stream (0 = 2s)
}

func (k *K8s) Name() string {
	ns := k.Namespace
	if k.AllNS {
		ns = "*"
	}
	return "k8s:" + ns
}

// KubeContexts lists contexts from kubeconfig and the current one.
func KubeContexts() (names []string, current string, err error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	cfg, err := rules.Load()
	if err != nil {
		return nil, "", err
	}
	for n := range cfg.Contexts {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, cfg.CurrentContext, nil
}

func clientFor(kctx string) (*kubernetes.Clientset, string, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	over := &clientcmd.ConfigOverrides{CurrentContext: kctx}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, over)
	rc, err := cc.ClientConfig()
	if err != nil {
		return nil, "", err
	}
	rc.QPS, rc.Burst = 50, 100
	ns, _, _ := cc.Namespace()
	cs, err := kubernetes.NewForConfig(rc)
	return cs, ns, err
}

// KubeNamespaces lists namespaces in a context.
func KubeNamespaces(ctx context.Context, kctx string) ([]string, string, error) {
	cs, def, err := clientFor(kctx)
	if err != nil {
		return nil, "", err
	}
	l, err := cs.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, def, err
	}
	var out []string
	for _, n := range l.Items {
		out = append(out, n.Name)
	}
	sort.Strings(out)
	return out, def, nil
}

// PodInfo is a short pod description for the picker.
type PodInfo struct {
	Name       string
	Namespace  string
	Phase      string
	Containers []string
	Owner      string // e.g. deployment/replicaset name prefix
}

// KubePods lists pods in a namespace ("" = all).
func KubePods(ctx context.Context, kctx, ns string) ([]PodInfo, error) {
	cs, _, err := clientFor(kctx)
	if err != nil {
		return nil, err
	}
	l, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var out []PodInfo
	for _, p := range l.Items {
		pi := PodInfo{Name: p.Name, Namespace: p.Namespace, Phase: string(p.Status.Phase)}
		for _, c := range p.Spec.Containers {
			pi.Containers = append(pi.Containers, c.Name)
		}
		if len(p.OwnerReferences) > 0 {
			pi.Owner = p.OwnerReferences[0].Name
		}
		out = append(out, pi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (k *K8s) wantPod(name string) bool {
	if len(k.Pods) > 0 {
		for _, p := range k.Pods {
			if p == name {
				return true
			}
		}
		return false
	}
	return k.PodRe == nil || k.PodRe.MatchString(name)
}

func (k *K8s) Run(ctx context.Context, sink Sink) error {
	cs, defNS, err := clientFor(k.Context)
	if err != nil {
		sink.Event(Event{Source: "k8s", Text: err.Error(), Err: true})
		return err
	}
	return k.run(ctx, cs, defNS, sink)
}

// run does the work of Run against any clientset; defNS is the namespace
// used when k.Namespace is empty.
func (k *K8s) run(ctx context.Context, cs kubernetes.Interface, defNS string, sink Sink) error {
	ns := k.Namespace
	if ns == "" {
		ns = defNS
	}
	if k.AllNS {
		ns = ""
	}
	since := k.Since
	if since == 0 {
		since = 10 * time.Minute
	}

	var mu sync.Mutex
	active := map[string]context.CancelFunc{} // ns/pod/container → cancel
	multiNS := k.AllNS

	start := func(p *corev1.Pod) {
		statuses := map[string]bool{}
		for _, s := range append(p.Status.ContainerStatuses, p.Status.InitContainerStatuses...) {
			statuses[s.Name] = s.State.Running != nil || s.State.Terminated != nil
		}
		names := []string{}
		for _, c := range p.Spec.Containers {
			if k.Container == "" || k.Container == c.Name || strings.Contains(c.Name, k.Container) {
				names = append(names, c.Name)
			}
		}
		for _, c := range names {
			if !statuses[c] {
				continue
			}
			id := p.Namespace + "/" + p.Name + "/" + c
			mu.Lock()
			if _, ok := active[id]; ok {
				mu.Unlock()
				continue
			}
			cctx, cancel := context.WithCancel(ctx)
			active[id] = cancel
			mu.Unlock()

			label := p.Name
			if len(p.Spec.Containers) > 1 {
				label += "/" + c
			}
			if multiNS {
				label = p.Namespace + "/" + label
			}
			go func(pod, ns, container, label, id string) {
				defer func() {
					mu.Lock()
					delete(active, id)
					mu.Unlock()
				}()
				k.stream(cctx, cs, ns, pod, container, label, since, sink)
			}(p.Name, p.Namespace, c, label, id)
		}
	}

	for {
		l, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: k.Selector})
		if err != nil {
			sink.Event(Event{Source: "k8s", Text: "list pods: " + err.Error(), Err: true})
			return err
		}
		n := 0
		for i := range l.Items {
			if k.wantPod(l.Items[i].Name) {
				start(&l.Items[i])
				n++
			}
		}
		sink.Event(Event{Source: "k8s", Text: fmt.Sprintf("watching %d pods", n)})

		w, err := cs.CoreV1().Pods(ns).Watch(ctx, metav1.ListOptions{LabelSelector: k.Selector, ResourceVersion: l.ResourceVersion})
		if err != nil {
			sink.Event(Event{Source: "k8s", Text: "watch: " + err.Error(), Err: true})
			return err
		}
	events:
		for {
			var ev watch.Event
			select {
			case <-ctx.Done():
				w.Stop()
				return ctx.Err()
			case e, ok := <-w.ResultChan():
				if !ok {
					break events
				}
				ev = e
			}
			p, ok := ev.Object.(*corev1.Pod)
			if !ok || !k.wantPod(p.Name) {
				continue
			}
			switch ev.Type {
			case watch.Added, watch.Modified:
				mu.Lock()
				_, had := active[p.Namespace+"/"+p.Name+"/"+firstContainer(p)]
				mu.Unlock()
				start(p)
				if !had && ev.Type == watch.Added {
					sink.Event(Event{Source: p.Name, Text: "pod added"})
				}
			case watch.Deleted:
				sink.Event(Event{Source: p.Name, Text: "pod deleted"})
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Watch expired; relist and continue. Pause briefly so a watch that
		// keeps closing straight away cannot spin the API server.
		since = 30 * time.Second
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func firstContainer(p *corev1.Pod) string {
	if len(p.Spec.Containers) > 0 {
		return p.Spec.Containers[0].Name
	}
	return ""
}

func (k *K8s) stream(ctx context.Context, cs kubernetes.Interface, ns, pod, container, label string, since time.Duration, sink Sink) {
	retry := k.retry
	if retry <= 0 {
		retry = 2 * time.Second
	}
	opts := &corev1.PodLogOptions{Container: container, Follow: true, Timestamps: true}
	if since >= 0 { // negative = the whole log history
		secs := int64(since.Seconds())
		if secs < 1 {
			secs = 1 // the API rejects sinceSeconds <= 0
		}
		opts.SinceSeconds = &secs
	}
	if k.Tail >= 0 && k.Tail != 0 {
		t := k.Tail
		opts.TailLines = &t
	}
	backoff := time.Second
	for attempt := 0; ctx.Err() == nil; attempt++ {
		rc, err := cs.CoreV1().Pods(ns).GetLogs(pod, opts).Stream(ctx)
		if err != nil {
			if attempt == 0 || attempt%10 == 0 {
				sink.Event(Event{Source: label, Text: err.Error(), Err: true})
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 10*time.Second {
				backoff *= 2
			}
			continue
		}
		var last time.Time
		readLines(ctx, rc, func(text string) {
			at := time.Now()
			// Strip the RFC3339 timestamp kubelet prepends; use it as arrival.
			if t, rest, ok := splitTimestamp(text); ok {
				at, last, text = t, t, rest
			}
			sink.Line(Line{Text: text, Source: label, At: at})
		})
		rc.Close()
		if ctx.Err() != nil {
			return
		}
		// Stream ended (container restarted or log rotated): resume from last.
		if !last.IsZero() {
			mt := metav1.NewTime(last.Add(time.Nanosecond))
			opts.SinceTime, opts.SinceSeconds, opts.TailLines = &mt, nil, nil
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
		// If the pod is gone, stop.
		if _, err := cs.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{}); err != nil {
			return
		}
	}
}
