package source

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
	Tail      int64          // lines per container to start with (-1 = all within Since, 0 = none)

	// Client, when set, is used instead of a client built from kubeconfig
	// (for embedding, and for tests with a fake clientset).
	Client kubernetes.Interface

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
	if len(cfg.Contexts) == 0 {
		// A missing kubeconfig loads as an empty config with no error; say
		// so instead of offering an empty list.
		paths := rules.GetLoadingPrecedence()
		var found []string
		for _, f := range paths {
			if _, serr := os.Stat(f); serr == nil {
				found = append(found, f)
			}
		}
		if len(found) == 0 {
			return nil, "", fmt.Errorf("no kubeconfig found (looked in %s)", strings.Join(paths, ", "))
		}
		return nil, "", fmt.Errorf("no contexts in kubeconfig (%s)", strings.Join(found, ", "))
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
	if k.Client != nil {
		return k.run(ctx, k.Client, "default", sink)
	}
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

	// streamHandle identifies one running container stream, so a stream that
	// exits late cannot remove the entry of a newer stream with the same id.
	type streamHandle struct{ cancel context.CancelFunc }
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		active = map[string]*streamHandle{} // ns/pod/container → stream
	)
	multiNS := k.AllNS
	// Never return while streams are still sending to sink.
	defer func() {
		mu.Lock()
		for id, h := range active {
			h.cancel()
			delete(active, id)
		}
		mu.Unlock()
		wg.Wait()
	}()

	start := func(p *corev1.Pod, since time.Duration) {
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
			h := &streamHandle{cancel: cancel}
			active[id] = h
			mu.Unlock()

			label := p.Name
			if len(p.Spec.Containers) > 1 {
				label += "/" + c
			}
			if multiNS {
				label = p.Namespace + "/" + label
			}
			wg.Add(1)
			go func(pod, ns, container, label, id string, since time.Duration) {
				defer wg.Done()
				defer func() {
					cancel()
					mu.Lock()
					if active[id] == h {
						delete(active, id)
					}
					mu.Unlock()
				}()
				k.stream(cctx, cs, ns, pod, container, label, since, sink)
			}(p.Name, p.Namespace, c, label, id, since)
		}
	}
	// stopPod cancels every container stream of a deleted pod.
	stopPod := func(p *corev1.Pod) {
		prefix := p.Namespace + "/" + p.Name + "/"
		mu.Lock()
		for id, h := range active {
			if strings.HasPrefix(id, prefix) {
				h.cancel()
				delete(active, id)
			}
		}
		mu.Unlock()
	}
	// pause waits d (or until ctx is done) and reports whether to go on.
	pause := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}

	// The first list and watch fail hard (bad selector, RBAC); once running,
	// errors are treated as transient and retried with backoff so a brief
	// API outage does not end pod discovery.
	first := true
	backoff := time.Second
	retryErr := func(what string, err error) bool {
		sink.Event(Event{Source: "k8s", Text: what + ": " + err.Error() + " (retrying)", Err: true})
		ok := pause(backoff)
		if backoff < 30*time.Second {
			backoff *= 2
		}
		return ok
	}
	for {
		l, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: k.Selector})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if first {
				sink.Event(Event{Source: "k8s", Text: "list pods: " + err.Error(), Err: true})
				return err
			}
			if !retryErr("list pods", err) {
				return ctx.Err()
			}
			continue
		}
		n := 0
		for i := range l.Items {
			if k.wantPod(l.Items[i].Name) {
				start(&l.Items[i], since)
				n++
			}
		}
		sink.Event(Event{Source: "k8s", Text: fmt.Sprintf("watching %d pods", n)})

		w, err := cs.CoreV1().Pods(ns).Watch(ctx, metav1.ListOptions{LabelSelector: k.Selector, ResourceVersion: l.ResourceVersion})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if first {
				sink.Event(Event{Source: "k8s", Text: "watch: " + err.Error(), Err: true})
				return err
			}
			if !retryErr("watch", err) {
				return ctx.Err()
			}
			continue
		}
		first = false
		backoff = time.Second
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
				start(p, since)
				if !had && ev.Type == watch.Added {
					sink.Event(Event{Source: p.Name, Text: "pod added"})
				}
			case watch.Deleted:
				stopPod(p)
				sink.Event(Event{Source: p.Name, Text: "pod deleted"})
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Watch expired; relist and continue. Pause briefly so a watch that
		// keeps closing straight away cannot spin the API server.
		since = 30 * time.Second
		if !pause(time.Second) {
			return ctx.Err()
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
	if k.Tail >= 0 {
		t := k.Tail
		opts.TailLines = &t
	}
	backoff := time.Second
	for attempt := 0; ctx.Err() == nil; attempt++ {
		opened := time.Now()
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
			// Stop retrying once the pod is gone.
			if _, gerr := cs.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{}); apierrors.IsNotFound(gerr) {
				return
			}
			continue
		}
		var last time.Time
		_ = readLines(ctx, rc, func(text string) {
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
		} else if opts.TailLines != nil && *opts.TailLines == 0 {
			// --tail 0 saw nothing: resume from when that stream opened
			// rather than asking for zero lines again.
			mt := metav1.NewTime(opened)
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
