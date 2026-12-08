package source

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// A watch expiring (which resets the history window) while pod streams are
// starting must not race (run with -race).
func TestK8sSinceNoRaceOnRelist(t *testing.T) {
	for i := 0; i < 5; i++ {
		cs, fw := fakeCluster(pod("team", "api-1", "app"), pod("team", "api-2", "app"), pod("team", "api-3", "app"))
		k := &K8s{Namespace: "team", retry: 10 * time.Millisecond}
		_, stop := runK8s(t, k, cs, "team")
		fw.Stop()
		time.Sleep(50 * time.Millisecond)
		stop()
	}
}

// When run returns, no pod stream may still be sending lines.
func TestK8sRunReturnStopsStreams(t *testing.T) {
	cs := fake.NewClientset(pod("ns", "api-1", "app"))
	cs.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) {
		return true, nil, errors.New("watch forbidden")
	})
	k := &K8s{Namespace: "ns", retry: 5 * time.Millisecond}
	s := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := k.run(ctx, cs, "", s); err == nil || !strings.Contains(err.Error(), "watch forbidden") {
		t.Fatalf("err = %v", err)
	}
	n0 := len(s.Lines())
	time.Sleep(300 * time.Millisecond)
	if n1 := len(s.Lines()); n1 > n0 {
		t.Fatalf("%d -> %d lines after run returned", n0, n1)
	}
}

// children counts the child contexts registered on a *context.cancelCtx,
// holding its mutex so the read does not race with removeChild.
func children(ctx context.Context) int {
	v := reflect.ValueOf(ctx).Elem()
	mu := (*sync.Mutex)(unsafe.Pointer(v.FieldByName("mu").UnsafeAddr()))
	mu.Lock()
	defer mu.Unlock()
	return v.FieldByName("children").Len()
}

// Finished pod streams must release their contexts.
func TestK8sStreamContextsReleased(t *testing.T) {
	cs, fw := fakeCluster()
	k := &K8s{Namespace: "ns", retry: time.Millisecond}
	s := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = k.run(ctx, cs, "", s); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(50 * time.Millisecond)
	for i := 0; i < 50; i++ {
		p := pod("ns", fmt.Sprintf("job-%d", i), "app")
		_ = cs.Tracker().Add(p)
		fw.Add(p)
	}
	waitFor(t, "lines", func() bool { return len(s.Lines()) >= 50 })
	for i := 0; i < 50; i++ {
		_ = cs.CoreV1().Pods("ns").Delete(context.Background(), fmt.Sprintf("job-%d", i), metav1.DeleteOptions{})
	}
	time.Sleep(500 * time.Millisecond)
	if n := children(ctx); n != 0 {
		t.Fatalf("%d child contexts of finished pod streams still registered", n)
	}
}

// A failing re-list after a watch expiry is retried, so pods created later
// are still discovered.
func TestK8sTransientRelistErrorKeepsDiscovery(t *testing.T) {
	cs := fake.NewClientset(pod("ns", "a", "app"))
	var mu sync.Mutex
	var watchers []*watch.FakeWatcher
	cs.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) {
		fw := watch.NewFake()
		mu.Lock()
		watchers = append(watchers, fw)
		mu.Unlock()
		return true, fw, nil
	})
	var lists int32
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		if atomic.AddInt32(&lists, 1) == 2 {
			return true, nil, errors.New("etcdserver: request timed out")
		}
		return false, nil, nil
	})
	s := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- (&K8s{Namespace: "ns"}).run(ctx, cs, "", s) }()
	defer func() { cancel(); <-done }()
	waitSources(t, s, "a")
	mu.Lock()
	watchers[0].Stop()
	mu.Unlock()
	b := pod("ns", "b", "app")
	if _, err := cs.CoreV1().Pods("ns").Create(context.Background(), b, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(8 * time.Second)
	for {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("run returned %v (lists=%d), sources=%v", err, atomic.LoadInt32(&lists), sources(s))
		case <-deadline:
			t.Fatalf("timeout; sources=%v", sources(s))
		case <-time.After(20 * time.Millisecond):
		}
		mu.Lock()
		if len(watchers) > 1 {
			watchers[len(watchers)-1].Add(b)
			mu.Unlock()
			waitSources(t, s, "a", "b")
			if !s.hasEvent("retrying") {
				t.Fatalf("no retry event: %+v", s.Events())
			}
			return
		}
		mu.Unlock()
	}
}

// A stream whose log requests keep failing must stop once the pod is deleted.
func TestK8sFailingStreamStopsAfterPodDeleted(t *testing.T) {
	p := pod("ns", "p", "app")
	cs, fw := fakeCluster(p)
	var calls atomic.Int64
	cs.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() == "log" {
			calls.Add(1)
			return true, nil, errors.New(`pods "p" is forbidden: cannot get resource "pods/log"`)
		}
		return false, nil, nil
	})
	s, stop := runK8s(t, &K8s{Namespace: "ns"}, cs, "")
	waitFor(t, "error", func() bool { return s.hasEvent("forbidden") })
	if err := cs.CoreV1().Pods("ns").Delete(context.Background(), "p", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	fw.Delete(p)
	waitFor(t, "pod deleted", func() bool { return s.hasEvent("pod deleted") })
	before := calls.Load()
	time.Sleep(4 * time.Second)
	after := calls.Load()
	stop()
	if after != before {
		t.Fatalf("still calling GetLogs for deleted pod: %d -> %d", before, after)
	}
}

// Same, but without a watch event: the error path itself notices the pod
// is gone.
func TestK8sFailingStreamStopsWhenPodNotFound(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	var calls atomic.Int64
	cs.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() == "log" {
			calls.Add(1)
			return true, nil, errors.New("container not ready")
		}
		return false, nil, nil
	})
	s, stop := runK8s(t, &K8s{Namespace: "ns"}, cs, "")
	defer stop()
	waitFor(t, "error", func() bool { return s.hasEvent("not ready") })
	if err := cs.CoreV1().Pods("ns").Delete(context.Background(), "p", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond) // first backoff is 1s
	before := calls.Load()
	time.Sleep(2500 * time.Millisecond)
	if after := calls.Load(); after != before {
		t.Fatalf("still calling GetLogs for missing pod: %d -> %d", before, after)
	}
}

// logOpts captures the first PodLogOptions sent for a log request.
func logOpts(cs *fake.Clientset) chan *corev1.PodLogOptions {
	got := make(chan *corev1.PodLogOptions, 1)
	cs.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if ga, ok := a.(k8stesting.GenericAction); ok && a.GetSubresource() == "log" {
			if o, ok := ga.GetValue().(*corev1.PodLogOptions); ok {
				cp := *o
				select {
				case got <- &cp:
				default:
				}
			}
		}
		return false, nil, nil
	})
	return got
}

func TestK8sTailZeroPassedThrough(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	got := logOpts(cs)
	_, stop := runK8s(t, &K8s{Namespace: "ns", Tail: 0}, cs, "")
	defer stop()
	select {
	case o := <-got:
		if o.TailLines == nil || *o.TailLines != 0 {
			t.Fatalf("--tail 0: TailLines = %v, want 0", o.TailLines)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no log request")
	}
}

func TestK8sTailMinusOneMeansAll(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	got := logOpts(cs)
	_, stop := runK8s(t, &K8s{Namespace: "ns", Tail: -1}, cs, "")
	defer stop()
	select {
	case o := <-got:
		if o.TailLines != nil {
			t.Fatalf("--tail -1: TailLines = %d, want nil", *o.TailLines)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no log request")
	}
}

func TestKubeContextsMissingKubeconfigErrors(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent/kubeconfig")
	t.Setenv("HOME", t.TempDir())
	names, cur, err := KubeContexts()
	if err == nil || !strings.Contains(err.Error(), "no kubeconfig found") || !strings.Contains(err.Error(), "/nonexistent/kubeconfig") {
		t.Fatalf("names=%v cur=%q err=%v; want a no-kubeconfig error naming the path", names, cur, err)
	}
}

func TestDockerLogsFailureReportsError(t *testing.T) {
	fakeDocker(t, `if [ "$1" = logs ]; then echo "Error response from daemon: No such container: webb" 1>&2; exit 1; fi`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := &recSink{}
	_ = (&Docker{Containers: []string{"webb"}}).Run(ctx, s)
	for _, e := range s.Events() {
		if e.Err && e.Source == "webb" && strings.Contains(e.Text, "No such container: webb") {
			return
		}
	}
	t.Fatalf("docker logs exited 1 but no Err event naming the cause: %+v", s.Events())
}
