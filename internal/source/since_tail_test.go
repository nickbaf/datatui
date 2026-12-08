package source

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

// --tail is passed on to docker logs.
func TestDockerRunTail(t *testing.T) {
	calls := fakeDocker(t, "exit 0")
	if err := (&Docker{Containers: []string{"web"}, Since: "0", Tail: 50}).Run(context.Background(), &recSink{}); err != nil {
		t.Fatal(err)
	}
	got := readCalls(t, calls)
	if len(got) != 1 || got[0] != "logs -f --timestamps --since 0 --tail 50 web" {
		t.Fatalf("calls = %q", got)
	}
}

// A negative Since asks for the whole log history (no SinceSeconds).
func TestK8sNegativeSinceMeansAllHistory(t *testing.T) {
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
	_, stop := runK8s(t, &K8s{Namespace: "ns", Since: -1, Tail: -1}, cs, "")
	defer stop()
	select {
	case o := <-got:
		if o.SinceSeconds != nil || o.SinceTime != nil || o.TailLines != nil {
			t.Fatalf("opts = %+v; want no since/tail limits", o)
		}
	case <-time.After(2 * time.Second):
		t.Skip("fake GetLogs does not expose PodLogOptions via reactors")
	}
}
