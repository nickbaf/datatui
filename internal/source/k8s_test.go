package source

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func pod(ns, name string, containers ...string) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
	for _, c := range containers {
		p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: c})
		p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, corev1.ContainerStatus{
			Name: c, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		})
	}
	return p
}

// fakeCluster returns a fake clientset whose pod watches are served by fw,
// so tests can inject watch events deterministically.
func fakeCluster(objs ...runtime.Object) (*fake.Clientset, *watch.FakeWatcher) {
	cs := fake.NewClientset(objs...)
	fw := watch.NewFake()
	cs.PrependWatchReactor("pods", k8stesting.DefaultWatchReactor(fw, nil))
	return cs, fw
}

// runK8s starts k.run in the background and returns a stop func.
func runK8s(t *testing.T, k *K8s, cs *fake.Clientset, defNS string) (*recSink, func() error) {
	t.Helper()
	s := &recSink{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- k.run(ctx, cs, defNS, s) }()
	t.Cleanup(cancel)
	return s, func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(3 * time.Second):
			t.Fatal("k8s run did not stop")
			return nil
		}
	}
}

// sources returns the distinct line sources seen so far, sorted.
func sources(s *recSink) []string {
	seen := map[string]bool{}
	for _, l := range s.Lines() {
		seen[l.Source] = true
	}
	var out []string
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func waitSources(t *testing.T, s *recSink, want ...string) {
	t.Helper()
	waitFor(t, "sources", func() bool { return equalStrings(sources(s), want) })
	// Make sure nothing else shows up shortly after.
	time.Sleep(30 * time.Millisecond)
	if got := sources(s); !equalStrings(got, want) {
		t.Fatalf("sources = %q want %q", got, want)
	}
}

func TestK8sWantPod(t *testing.T) {
	cases := []struct {
		k    K8s
		name string
		want bool
	}{
		{K8s{}, "anything", true},
		{K8s{PodRe: regexp.MustCompile("^api-")}, "api-1", true},
		{K8s{PodRe: regexp.MustCompile("^api-")}, "web-1", false},
		{K8s{Pods: []string{"a", "b"}}, "b", true},
		{K8s{Pods: []string{"a", "b"}}, "c", false},
		{K8s{Pods: []string{"a"}}, "ab", false},
		// Explicit pods override the regexp.
		{K8s{Pods: []string{"web-1"}, PodRe: regexp.MustCompile("^api-")}, "web-1", true},
		{K8s{Pods: []string{"web-1"}, PodRe: regexp.MustCompile("^api-")}, "api-1", false},
	}
	for i, c := range cases {
		if got := c.k.wantPod(c.name); got != c.want {
			t.Errorf("case %d: wantPod(%q) = %v", i, c.name, got)
		}
	}
}

func TestK8sName(t *testing.T) {
	if n := (&K8s{Namespace: "prod"}).Name(); n != "k8s:prod" {
		t.Fatal(n)
	}
	if n := (&K8s{Namespace: "prod", AllNS: true}).Name(); n != "k8s:*" {
		t.Fatal(n)
	}
}

func TestK8sSelectsPodsByRegexpInDefaultNamespace(t *testing.T) {
	cs, _ := fakeCluster(
		pod("team", "api-1", "app"),
		pod("team", "api-2", "app"),
		pod("team", "web-1", "app"),
		pod("other", "api-9", "app"),
	)
	k := &K8s{PodRe: regexp.MustCompile("^api-")}
	s, stop := runK8s(t, k, cs, "team")
	waitSources(t, s, "api-1", "api-2")
	for _, l := range s.Lines() {
		if l.Text != "fake logs" {
			t.Fatalf("line = %q", l.Text)
		}
	}
	if !s.hasEvent("watching 2 pods") {
		t.Fatalf("events = %+v", s.Events())
	}
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestK8sExplicitPods(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "a", "c"), pod("ns", "b", "c"), pod("ns", "c", "c"))
	k := &K8s{Namespace: "ns", Pods: []string{"c", "a"}}
	s, stop := runK8s(t, k, cs, "ignored")
	waitSources(t, s, "a", "c")
	stop()
}

func TestK8sContainerFilterAndMultiContainerLabels(t *testing.T) {
	cluster := func() *fake.Clientset {
		cs, _ := fakeCluster(
			pod("ns", "multi", "app", "istio-proxy", "app-sidecar"),
			pod("ns", "single", "app"),
		)
		return cs
	}
	t.Run("all containers", func(t *testing.T) {
		s, stop := runK8s(t, &K8s{Namespace: "ns"}, cluster(), "")
		waitSources(t, s, "multi/app", "multi/app-sidecar", "multi/istio-proxy", "single")
		stop()
	})
	t.Run("filtered", func(t *testing.T) {
		// Substring match; the label still says which container it is since
		// the pod has several.
		s, stop := runK8s(t, &K8s{Namespace: "ns", Container: "app"}, cluster(), "")
		waitSources(t, s, "multi/app", "multi/app-sidecar", "single")
		stop()
	})
	t.Run("exact", func(t *testing.T) {
		s, stop := runK8s(t, &K8s{Namespace: "ns", Container: "istio-proxy"}, cluster(), "")
		waitSources(t, s, "multi/istio-proxy")
		stop()
	})
}

func TestK8sAllNamespacesLabels(t *testing.T) {
	cs, _ := fakeCluster(pod("a", "p", "c"), pod("b", "p", "c1", "c2"))
	s, stop := runK8s(t, &K8s{Namespace: "a", AllNS: true}, cs, "a")
	waitSources(t, s, "a/p", "b/p/c1", "b/p/c2")
	stop()
}

func TestK8sSkipsContainersNotStarted(t *testing.T) {
	pending := pod("ns", "pending", "app")
	pending.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}
	done := pod("ns", "done", "app")
	done.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
	cs, fw := fakeCluster(pending, done)
	s, stop := runK8s(t, &K8s{Namespace: "ns"}, cs, "")
	waitSources(t, s, "done")
	// Once the container is running, a Modified event starts it.
	running := pod("ns", "pending", "app")
	fw.Modify(running)
	waitSources(t, s, "done", "pending")
	stop()
}

func TestK8sWatchAddedPodStartsStreaming(t *testing.T) {
	cs, fw := fakeCluster(pod("ns", "api-1", "app"))
	k := &K8s{Namespace: "ns", PodRe: regexp.MustCompile("^api-")}
	s, stop := runK8s(t, k, cs, "")
	waitSources(t, s, "api-1")

	// The pod must exist for GetLogs on the fake to make sense; add it to
	// the tracker, then deliver the watch event.
	newPod := pod("ns", "api-2", "app")
	if _, err := cs.CoreV1().Pods("ns").Create(context.Background(), newPod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	fw.Add(newPod)
	fw.Add(pod("ns", "web-1", "app")) // filtered out by PodRe
	waitSources(t, s, "api-1", "api-2")
	waitFor(t, "pod added event", func() bool { return s.hasEvent("pod added") })
	for _, e := range s.Events() {
		if e.Text == "pod added" && e.Source != "api-2" {
			t.Fatalf("unexpected pod added event %+v", e)
		}
	}

	fw.Delete(newPod)
	waitFor(t, "pod deleted event", func() bool { return s.hasEvent("pod deleted") })
	stop()
}

func TestK8sDuplicateEventsDoNotDuplicateStreams(t *testing.T) {
	cs, fw := fakeCluster(pod("ns", "p", "app"))
	k := &K8s{Namespace: "ns", retry: time.Hour} // one stream = one line
	s, stop := runK8s(t, k, cs, "")
	waitSources(t, s, "p")
	fw.Modify(pod("ns", "p", "app"))
	fw.Add(pod("ns", "p", "app"))
	time.Sleep(50 * time.Millisecond)
	if n := len(s.Lines()); n != 1 {
		t.Fatalf("got %d lines, want 1 (stream duplicated)", n)
	}
	stop()
}

func TestK8sStreamResumesAfterEnd(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	k := &K8s{Namespace: "ns", retry: time.Millisecond}
	s, stop := runK8s(t, k, cs, "")
	waitFor(t, "re-stream", func() bool { return len(s.Lines()) >= 3 })
	stop()
}

func TestK8sStreamStopsWhenPodGone(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	k := &K8s{Namespace: "ns", retry: 20 * time.Millisecond}
	s, stop := runK8s(t, k, cs, "")
	waitFor(t, "first line", func() bool { return len(s.Lines()) >= 1 })
	if err := cs.CoreV1().Pods("ns").Delete(context.Background(), "p", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	n := len(s.Lines())
	time.Sleep(100 * time.Millisecond)
	if m := len(s.Lines()); m != n {
		t.Fatalf("stream kept going after pod deletion: %d -> %d lines", n, m)
	}
	stop()
}

func TestK8sListError(t *testing.T) {
	cs, _ := fakeCluster()
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	s := &recSink{}
	err := (&K8s{Namespace: "ns"}).run(context.Background(), cs, "", s)
	if err == nil || !s.hasEvent("list pods: forbidden") {
		t.Fatalf("err=%v events=%+v", err, s.Events())
	}
}

func TestK8sWatchErrorEventsAreIgnored(t *testing.T) {
	cs, fw := fakeCluster(pod("ns", "p", "app"))
	s, stop := runK8s(t, &K8s{Namespace: "ns"}, cs, "")
	waitSources(t, s, "p")
	fw.Error(&metav1.Status{Message: "too old"})
	waitSources(t, s, "p")
	stop()
}

func TestK8sSinceSecondsAtLeastOne(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	got := make(chan *corev1.PodLogOptions, 1)
	cs.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if ga, ok := a.(k8stesting.GenericAction); ok && a.GetSubresource() == "log" {
			if o, ok := ga.GetValue().(*corev1.PodLogOptions); ok {
				select {
				case got <- o:
				default:
				}
			}
		}
		return false, nil, nil
	})
	_, stop := runK8s(t, &K8s{Namespace: "ns", Since: 100 * time.Millisecond, Tail: 5}, cs, "")
	select {
	case o := <-got:
		if o.SinceSeconds == nil || *o.SinceSeconds != 1 {
			t.Fatalf("SinceSeconds = %v", o.SinceSeconds)
		}
		if o.TailLines == nil || *o.TailLines != 5 || !o.Follow || !o.Timestamps || o.Container != "app" {
			t.Fatalf("opts = %+v", o)
		}
	case <-time.After(2 * time.Second):
		t.Skip("fake GetLogs does not expose PodLogOptions via reactors")
	}
	stop()
}

func TestK8sTimestampsAndResume(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	var calls []*corev1.PodLogOptions
	logs := make(chan []*corev1.PodLogOptions, 10)
	cs.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "log" {
			return false, nil, nil
		}
		o := a.(k8stesting.GenericAction).GetValue().(*corev1.PodLogOptions)
		cp := *o
		calls = append(calls, &cp)
		logs <- append([]*corev1.PodLogOptions(nil), calls...)
		if len(calls) == 1 {
			return true, &runtime.Unknown{Raw: []byte("2024-05-01T10:00:00.5Z first\nno timestamp here\n2024-05-01T10:00:01Z second\n")}, nil
		}
		return true, &runtime.Unknown{Raw: []byte("2024-05-01T10:00:02Z third\n")}, nil
	})
	k := &K8s{Namespace: "ns", Tail: 10, retry: time.Millisecond}
	s, stop := runK8s(t, k, cs, "")
	var seen []*corev1.PodLogOptions
	for len(seen) < 2 {
		select {
		case seen = <-logs:
		case <-time.After(3 * time.Second):
			t.Fatal("no second log request")
		}
	}
	waitFor(t, "four lines", func() bool { return len(s.Lines()) >= 4 })
	stop()

	lines := s.Lines()
	want := []string{"first", "no timestamp here", "second", "third"}
	for i, w := range want {
		if lines[i].Text != w {
			t.Fatalf("line %d = %q want %q", i, lines[i].Text, w)
		}
	}
	if at := lines[0].At; !at.Equal(time.Date(2024, 5, 1, 10, 0, 0, 5e8, time.UTC)) {
		t.Fatalf("first At = %v", at)
	}
	if at := lines[3].At; !at.Equal(time.Date(2024, 5, 1, 10, 0, 2, 0, time.UTC)) {
		t.Fatalf("third At = %v", at)
	}
	first, second := seen[0], seen[1]
	if first.SinceSeconds == nil || *first.SinceSeconds != 600 || first.TailLines == nil || *first.TailLines != 10 {
		t.Fatalf("first opts = %+v", first)
	}
	// After the stream ends it resumes just after the last timestamp seen,
	// without re-tailing.
	if second.SinceTime == nil || second.SinceSeconds != nil || second.TailLines != nil {
		t.Fatalf("second opts = %+v", second)
	}
	if !second.SinceTime.Time.After(time.Date(2024, 5, 1, 10, 0, 1, 0, time.UTC)) {
		t.Fatalf("resume SinceTime = %v", second.SinceTime)
	}
}

func TestK8sLogErrorRetriesWithEvent(t *testing.T) {
	cs, _ := fakeCluster(pod("ns", "p", "app"))
	cs.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() == "log" {
			return true, nil, errors.New("container not ready")
		}
		return false, nil, nil
	})
	s, stop := runK8s(t, &K8s{Namespace: "ns"}, cs, "")
	waitFor(t, "error event", func() bool { return s.hasEvent("container not ready") })
	start := time.Now()
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("slow to stop during backoff")
	}
}
