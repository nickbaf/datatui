package ui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickbaf/datatui/internal/ingest"
	"github.com/nickbaf/datatui/internal/patterns"
	"github.com/nickbaf/datatui/internal/source"
	"github.com/nickbaf/datatui/internal/store"
)

// fakeCluster stubs the discovery functions.
type fakeCluster struct {
	contexts  []string
	current   string
	ctxErr    error
	ns        map[string][]string // context -> namespaces
	nsDefault string
	nsErr     error
	pods      map[string][]source.PodInfo // namespace ("" = all) -> pods
	podsErr   error
	calls     []string
}

func (f *fakeCluster) install(t *testing.T) {
	t.Helper()
	oc, on, op, od := kubeContexts, kubeNamespaces, kubePods, dockerContainers
	t.Cleanup(func() { kubeContexts, kubeNamespaces, kubePods, dockerContainers = oc, on, op, od })
	kubeContexts = func() ([]string, string, error) {
		f.calls = append(f.calls, "contexts")
		return f.contexts, f.current, f.ctxErr
	}
	kubeNamespaces = func(ctx context.Context, kctx string) ([]string, string, error) {
		f.calls = append(f.calls, "ns:"+kctx)
		return f.ns[kctx], f.nsDefault, f.nsErr
	}
	kubePods = func(ctx context.Context, kctx, ns string) ([]source.PodInfo, error) {
		f.calls = append(f.calls, "pods:"+kctx+"/"+ns)
		return f.pods[ns], f.podsErr
	}
	dockerContainers = func(ctx context.Context) ([]source.ContainerInfo, error) {
		f.calls = append(f.calls, "docker")
		return []source.ContainerInfo{
			{Names: "web", Image: "nginx:1.27", Status: "Up 3 hours"},
			{Names: "db", Image: "postgres:17", Status: "Up 3 hours"},
			{Names: "cache", Image: "redis:7", Status: "Up 1 minute"},
		}, nil
	}
}

func defaultCluster() *fakeCluster {
	return &fakeCluster{
		contexts:  []string{"dev", "prod", "staging"},
		current:   "prod",
		ns:        map[string][]string{"prod": {"default", "payments", "search"}, "dev": {"default"}},
		nsDefault: "default",
		pods: map[string][]source.PodInfo{
			"payments": {
				{Name: "api-7d9f8c6b5-aaaaa", Namespace: "payments", Phase: "Running", Containers: []string{"api"}, Owner: "api-7d9f8c6b5"},
				{Name: "api-7d9f8c6b5-bbbbb", Namespace: "payments", Phase: "Running", Containers: []string{"api", "envoy"}, Owner: "api-7d9f8c6b5"},
				{Name: "worker-0", Namespace: "payments", Phase: "Pending", Containers: []string{"worker"}, Owner: "worker"},
			},
			"": {
				{Name: "api-7d9f8c6b5-aaaaa", Namespace: "payments", Phase: "Running", Owner: "api-7d9f8c6b5"},
				{Name: "es-0", Namespace: "search", Phase: "Running", Owner: "es"},
			},
		},
	}
}

type pickerHarness struct {
	*harness
	started []source.Source
}

func newPickerHarness(t *testing.T, f *fakeCluster, p *Picker, w, h int) *pickerHarness {
	t.Helper()
	f.install(t)
	st := store.New(0)
	miner := patterns.NewMiner(0.5)
	pipe := ingest.New(st, miner)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m := New(ctx, st, miner, pipe, Options{Picker: p})
	ph := &pickerHarness{harness: &harness{t: t, m: m}}
	m.startHook = func(srcs ...source.Source) { ph.started = append(ph.started, srcs...) }
	ph.send(tea.WindowSizeMsg{Width: w, Height: h})
	ph.run(m.Init())
	checkView(t, m, "picker init")
	return ph
}

func (ph *pickerHarness) p() *Picker { return ph.m.opts.Picker }

func (ph *pickerHarness) labels() []string {
	var out []string
	for _, i := range ph.p().visible() {
		out = append(out, strings.TrimSpace(ph.p().items[i].label))
	}
	return out
}

func (ph *pickerHarness) step(name string) {
	ph.t.Helper()
	ph.press(name)
	checkView(ph.t, ph.m, "after "+name)
}

func TestPickerK8sFlow(t *testing.T) {
	f := defaultCluster()
	k := &source.K8s{Selector: "app=x"}
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s", K8s: k}, 100, 30)
	p := ph.p()
	if p.step != stepContext || p.loading {
		t.Fatalf("step %d loading %v", p.step, p.loading)
	}
	if got := ph.labels(); !reflect.DeepEqual(got, []string{"dev", "prod", "staging"}) {
		t.Fatalf("contexts %v", got)
	}
	if p.items[p.cursor].value != "prod" {
		t.Fatalf("cursor should start on the current context, got %q", p.items[p.cursor].value)
	}
	if !strings.Contains(ph.screen(), "Pick a cluster context") || !strings.Contains(ph.screen(), "current") {
		t.Fatalf("screen:\n%s", ph.screen())
	}

	// Filter typing narrows the list and resets the cursor.
	ph.typeText("stag")
	if got := ph.labels(); !reflect.DeepEqual(got, []string{"staging"}) {
		t.Fatalf("filtered %v", got)
	}
	// esc clears the filter first instead of going back.
	ph.step("esc")
	if p.filter.String() != "" || len(ph.labels()) != 3 || ph.m.quitting {
		t.Fatalf("esc should clear filter: %q quitting=%v", p.filter.String(), ph.m.quitting)
	}
	// Pick prod (cursor moved to 0 by filter clear; go down once).
	ph.step("down")
	ph.step("enter")
	if p.step != stepNamespace || p.kctx != "prod" {
		t.Fatalf("step %d ctx %q", p.step, p.kctx)
	}
	if got := ph.labels(); !reflect.DeepEqual(got, []string{"* all namespaces", "default", "payments", "search"}) {
		t.Fatalf("namespaces %v", got)
	}
	if !strings.Contains(ph.screen(), "connect › prod") {
		t.Fatalf("crumb missing:\n%s", ph.screen())
	}
	ph.typeText("pay")
	ph.step("enter")
	if p.step != stepPods || p.ns != "payments" {
		t.Fatalf("step %d ns %q", p.step, p.ns)
	}
	// Grouped pods: header row for the api deployment, then its pods.
	if got := ph.labels(); !reflect.DeepEqual(got, []string{"api", "api-7d9f8c6b5-aaaaa", "api-7d9f8c6b5-bbbbb", "worker-0"}) {
		t.Fatalf("pods %v", got)
	}
	if !p.items[0].header || len(p.items[0].group) != 2 {
		t.Fatalf("group row %+v", p.items[0])
	}
	s := ph.screen()
	if !strings.Contains(s, "2 pods") || !strings.Contains(s, "2 containers") {
		t.Fatalf("details missing:\n%s", s)
	}

	// Group select toggles both pods; again un-toggles.
	ph.step("space")
	if !p.chosen["api-7d9f8c6b5-aaaaa"] || !p.chosen["api-7d9f8c6b5-bbbbb"] || p.count() != 2 {
		t.Fatalf("group select %v", p.chosen)
	}
	if p.cursor != 1 {
		t.Fatalf("space should advance the cursor, at %d", p.cursor)
	}
	p.cursor = 0
	ph.step("space")
	if p.count() != 0 {
		t.Fatalf("group unselect %v", p.chosen)
	}
	// ctrl+a selects all after toggling off (chosen holds false entries).
	ph.step("ctrl+a")
	if p.count() != 3 {
		t.Fatalf("ctrl+a selected %d: %v", p.count(), p.chosen)
	}
	ph.step("ctrl+a")
	if p.count() != 0 {
		t.Fatalf("ctrl+a again should clear: %v", p.chosen)
	}
	// Multi-select two single pods.
	p.cursor = 3
	ph.step("space") // worker-0
	p.cursor = 1
	ph.step("space") // aaaaa
	if !strings.Contains(ph.screen(), "2 selected") {
		t.Fatalf("selected count missing:\n%s", ph.screen())
	}

	// Back navigation: pods → namespaces → contexts → quit.
	ph.step("esc")
	if p.step != stepNamespace || len(p.crumbs) != 1 {
		t.Fatalf("back to ns: step %d crumbs %v", p.step, p.crumbs)
	}
	ph.step("esc")
	if p.step != stepContext || p.crumbs != nil {
		t.Fatalf("back to ctx: step %d crumbs %v", p.step, p.crumbs)
	}
	// Forward again and confirm.
	p.cursor = 1
	ph.step("enter")
	p.cursor = 2 // payments
	ph.step("enter")
	p.cursor = 2
	ph.step("space")
	p.cursor = 3
	ph.step("space")
	ph.step("enter")
	if len(ph.started) != 1 {
		t.Fatalf("started %d sources", len(ph.started))
	}
	got, ok := ph.started[0].(*source.K8s)
	if !ok {
		t.Fatalf("started %T", ph.started[0])
	}
	if got != k || got.Context != "prod" || got.Namespace != "payments" || got.AllNS || got.Selector != "app=x" ||
		!reflect.DeepEqual(got.Pods, []string{"api-7d9f8c6b5-bbbbb", "worker-0"}) {
		t.Fatalf("config %+v", got)
	}
	if ph.m.mode != modeLogs || ph.m.opts.Picker != nil {
		t.Fatalf("picker should be closed")
	}
	if ph.m.title != "prod › payments › 2 pods" {
		t.Fatalf("title %q", ph.m.title)
	}
	checkView(t, ph.m, "after start")
}

func TestPickerAllNamespacesAndFilterTakesVisible(t *testing.T) {
	f := defaultCluster()
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s"}, 90, 24)
	p := ph.p()
	ph.step("enter") // prod (current)
	if p.kctx != "prod" {
		t.Fatalf("ctx %q", p.kctx)
	}
	p.cursor = 0 // * all namespaces
	ph.step("enter")
	if p.step != stepPods || p.ns != "" {
		t.Fatalf("ns %q step %d", p.ns, p.step)
	}
	if got := ph.labels(); !reflect.DeepEqual(got, []string{"payments/api-7d9f8c6b5-aaaaa", "search/es-0"}) {
		t.Fatalf("all-ns pods %v", got)
	}
	// Nothing ticked but a filter typed: enter takes the visible pods.
	ph.typeText("es")
	ph.step("enter")
	k := ph.started[0].(*source.K8s)
	if !k.AllNS || k.Namespace != "" || !reflect.DeepEqual(k.Pods, []string{"es-0"}) {
		t.Fatalf("config %+v", k)
	}
	if ph.m.title != "prod › * all namespaces › 1 pods" {
		t.Fatalf("title %q", ph.m.title)
	}
}

func TestPickerNoSelectionTailsAllPods(t *testing.T) {
	f := defaultCluster()
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s", K8s: &source.K8s{Context: "prod", Namespace: "payments"}}, 90, 24)
	p := ph.p()
	if p.step != stepPods {
		t.Fatalf("flags should skip to pods, step %d", p.step)
	}
	if !strings.Contains(ph.screen(), "connect › prod › payments") {
		t.Fatalf("crumb:\n%s", ph.screen())
	}
	ph.step("enter")
	k := ph.started[0].(*source.K8s)
	if len(k.Pods) != 0 || k.Namespace != "payments" {
		t.Fatalf("config %+v", k)
	}
	if ph.m.title != "prod › payments › all pods" {
		t.Fatalf("title %q", ph.m.title)
	}
}

func TestPickerBackFromFlagContext(t *testing.T) {
	f := defaultCluster()
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s", K8s: &source.K8s{Context: "dev"}}, 90, 24)
	p := ph.p()
	if p.step != stepNamespace {
		t.Fatalf("step %d", p.step)
	}
	ph.step("esc")
	if p.step != stepContext || len(ph.labels()) != 3 {
		t.Fatalf("esc from a flag-given context should show contexts, step %d %v", p.step, ph.labels())
	}
	ph.step("esc")
	if !ph.m.quitting {
		t.Fatalf("esc on contexts should quit")
	}
}

func TestPickerIgnoresStaleAndLoading(t *testing.T) {
	f := defaultCluster()
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s"}, 90, 24)
	p := ph.p()
	// A late reply from an older load must not replace the list.
	ph.send(pickerMsg{gen: p.gen - 1, step: stepContext, items: []pickItem{{label: "ghost", value: "ghost"}}})
	if got := ph.labels(); len(got) != 3 {
		t.Fatalf("stale reply applied: %v", got)
	}
	ph.send(pickerMsg{gen: p.gen, step: stepPods, items: []pickItem{{label: "ghost", value: "ghost"}}})
	if got := ph.labels(); len(got) != 3 {
		t.Fatalf("wrong-step reply applied: %v", got)
	}
	// While loading, enter does nothing.
	p.loading = true
	ph.step("enter")
	if p.step != stepContext {
		t.Fatalf("enter while loading moved to step %d", p.step)
	}
	if !strings.Contains(ph.screen(), "loading") {
		t.Fatalf("loading not shown:\n%s", ph.screen())
	}
}

func TestPickerErrors(t *testing.T) {
	f := defaultCluster()
	f.ctxErr = errors.New("no kubeconfig \x1b[2J found\nat ~/.kube/config")
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s"}, 60, 12)
	s := ph.screen()
	if !strings.Contains(s, "no kubeconfig") {
		t.Fatalf("error not shown:\n%s", s)
	}
	// No namespace permission but a default namespace: still offered.
	f.ctxErr = nil
	f.nsErr = errors.New("forbidden")
	f.ns = map[string][]string{}
	ph.step("esc") // quits (contexts step)...
	ph.m.quitting = false
	ph2 := newPickerHarness(t, f, &Picker{Kind: "k8s", K8s: &source.K8s{Context: "prod"}}, 60, 12)
	if got := ph2.labels(); !reflect.DeepEqual(got, []string{"* all namespaces", "default"}) || ph2.p().err != "" {
		t.Fatalf("fallback namespaces %v err %q", got, ph2.p().err)
	}
}

func TestPickerDocker(t *testing.T) {
	f := defaultCluster()
	d := &source.Docker{}
	ph := newPickerHarness(t, f, &Picker{Kind: "docker", Docker: d}, 100, 30)
	p := ph.p()
	if p.step != stepContainers || len(ph.labels()) != 3 {
		t.Fatalf("containers %v", ph.labels())
	}
	if !strings.Contains(ph.screen(), "nginx:1.27 · Up 3 hours") {
		t.Fatalf("detail:\n%s", ph.screen())
	}
	// Nothing ticked: enter takes the highlighted one.
	p.cursor = 1
	ph.step("enter")
	if !reflect.DeepEqual(d.Containers, []string{"db"}) || ph.m.title != "docker › 1 containers" {
		t.Fatalf("containers %v title %q", d.Containers, ph.m.title)
	}

	// Multi-select via clicks.
	d2 := &source.Docker{}
	ph = newPickerHarness(t, f, &Picker{Kind: "docker", Docker: d2}, 100, 30)
	items := ph.zonesOf(zPickerItem)
	if len(items) != 3 {
		t.Fatalf("picker zones %d", len(items))
	}
	ph.clickZone(items[0], false)
	ph.m.lastClick = ph.m.lastClick.Add(-time.Second) // no double click
	ph.clickZone(items[2], false)
	if ph.p().count() != 2 {
		t.Fatalf("click select %v", ph.p().chosen)
	}
	ph.step("esc") // esc with empty filter on the first step quits
	if !ph.m.quitting {
		t.Fatal("esc should quit the docker picker")
	}
	ph.m.quitting = false
	ph.step("enter")
	if !reflect.DeepEqual(d2.Containers, []string{"cache", "web"}) {
		t.Fatalf("multi containers %v", d2.Containers)
	}
}

func TestPickerDockerEmptyDoesNotStart(t *testing.T) {
	f := defaultCluster()
	ph := newPickerHarness(t, f, &Picker{Kind: "docker"}, 80, 20)
	ph.send(pickerMsg{gen: ph.p().gen, step: stepContainers})
	ph.step("enter")
	if len(ph.started) != 0 || ph.m.opts.Picker == nil {
		t.Fatalf("started with no containers: %v", ph.started)
	}
	if !strings.Contains(ph.screen(), "nothing here") {
		t.Fatalf("empty list not shown:\n%s", ph.screen())
	}
}

func TestPickerDoubleClickConfirms(t *testing.T) {
	f := defaultCluster()
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s"}, 90, 24)
	items := ph.zonesOf(zPickerItem)
	ph.clickZone(items[2], false) // staging, single step: confirms directly
	if ph.p().step != stepNamespace || ph.p().kctx != "staging" {
		t.Fatalf("click on a context should open it: step %d ctx %q", ph.p().step, ph.p().kctx)
	}
	ph.p().kctx = "prod"
	ph.p().step = stepNamespace
	ph.send(pickerMsg{gen: ph.p().gen, step: stepNamespace, items: []pickItem{{label: "payments", value: "payments"}}})
	ph.clickZone(ph.mustZone(zPickerItem, ""), false)
	if ph.p().step != stepPods {
		t.Fatalf("step %d", ph.p().step)
	}
	// Double-click on a pod starts with just that pod selected once.
	zs := ph.zonesOf(zPickerItem)
	ph.clickZone(zs[3], false)
	ph.clickZone(zs[3], false)
	if len(ph.started) != 1 {
		t.Fatalf("double click did not start")
	}
	if k := ph.started[0].(*source.K8s); !reflect.DeepEqual(k.Pods, []string{"worker-0"}) {
		t.Fatalf("pods %v", k.Pods)
	}
}

func TestPickerWheelPasteAndSizes(t *testing.T) {
	f := defaultCluster()
	var many []string
	for i := 0; i < 80; i++ {
		many = append(many, fmt.Sprintf("ctx-%02d-日本🚀", i))
	}
	f.contexts = many
	ph := newPickerHarness(t, f, &Picker{Kind: "k8s"}, 100, 30)
	p := ph.p()
	ph.wheel(10, 10, true)
	ph.wheel(10, 10, true)
	if p.cursor != 6 {
		t.Fatalf("wheel cursor %d", p.cursor)
	}
	ph.wheel(10, 10, false)
	ph.step("pgdown")
	ph.step("pgdown")
	if p.cursor != 23 {
		t.Fatalf("pgdown cursor %d", p.cursor)
	}
	checkView(t, ph.m, "scrolled")
	if !strings.Contains(ph.screen(), "ctx-23") {
		t.Fatalf("cursor row not visible:\n%s", ph.screen())
	}
	ph.send(tea.PasteMsg{Content: "ctx-07\x1b[2J"})
	checkView(t, ph.m, "paste")
	if got := ph.labels(); len(got) != 1 {
		t.Fatalf("paste filter %q → %v", p.filter.String(), got)
	}
	for _, sz := range sizes {
		ph.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		checkView(t, ph.m, fmt.Sprintf("size %v", sz))
		ph.step("down")
		ph.click(sz[0]/2, sz[1]/2, false)
		checkView(t, ph.m, fmt.Sprintf("size %v click", sz))
	}
}
