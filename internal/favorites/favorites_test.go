package favorites

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/source"
)

func i64(n int64) *int64 { return &n }

// Every kind survives sources → favorite → sources unchanged.
func TestRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		srcs []source.Source
	}{
		{"k8s selector", []source.Source{&source.K8s{Context: "prod", Namespace: "payments", Selector: "app=api", Container: "app", Since: time.Hour, Tail: 50}}},
		{"k8s pods all ns", []source.Source{&source.K8s{Context: "dev", AllNS: true, Pods: []string{"a", "b"}, Since: -1, Tail: -1}}},
		{"k8s regex", []source.Source{&source.K8s{PodRe: regexp.MustCompile("^api-"), Tail: 0}}},
		{"docker", []source.Source{&source.Docker{Containers: []string{"web", "db"}, Since: "0", Tail: 20}}},
		{"docker all", []source.Source{&source.Docker{Since: "5m0s", Tail: -1}}},
		{"one file", []source.Source{source.File{Path: "/var/log/a.log", Follow: true}}},
		{"merged files", []source.Source{source.MergedFiles{Paths: []string{"/a.log", "/b.log"}}}},
		{"followed files", []source.Source{source.File{Path: "/a.log", Follow: true}, source.File{Path: "/b.log", Follow: true}}},
		{"shell", []source.Source{&source.Command{Shell: "kubectl logs -f deploy/api"}}},
		{"argv", []source.Source{&source.Command{Argv: []string{"stern", "api"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := FromSources(c.srcs)
			if err != nil {
				t.Fatal(err)
			}
			f.Name = "x"
			if err := f.Validate(); err != nil {
				t.Fatalf("invalid favorite %+v: %v", f, err)
			}
			got, title, err := Sources(f)
			if err != nil {
				t.Fatal(err)
			}
			if title != "x" {
				t.Errorf("title %q", title)
			}
			if !sameSources(c.srcs, got) {
				t.Fatalf("round trip\n got %#v\nwant %#v", got, c.srcs)
			}
		})
	}
}

// sameSources compares sources, ignoring the command label and comparing
// regexps by their text.
func sameSources(a, b []source.Source) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		switch x := a[i].(type) {
		case *source.K8s:
			y, ok := b[i].(*source.K8s)
			if !ok {
				return false
			}
			xc, yc := *x, *y
			if (xc.PodRe == nil) != (yc.PodRe == nil) || xc.PodRe != nil && xc.PodRe.String() != yc.PodRe.String() {
				return false
			}
			xc.PodRe, yc.PodRe = nil, nil
			if len(xc.Pods) == 0 && len(yc.Pods) == 0 {
				xc.Pods, yc.Pods = nil, nil
			}
			if !reflect.DeepEqual(xc, yc) {
				return false
			}
		case *source.Command:
			y, ok := b[i].(*source.Command)
			if !ok || x.Shell != y.Shell || !reflect.DeepEqual(x.Argv, y.Argv) && len(x.Argv)+len(y.Argv) > 0 {
				return false
			}
		case *source.Docker:
			y, ok := b[i].(*source.Docker)
			if !ok {
				return false
			}
			xc, yc := *x, *y
			if len(xc.Containers) == 0 && len(yc.Containers) == 0 {
				xc.Containers, yc.Containers = nil, nil
			}
			if !reflect.DeepEqual(xc, yc) {
				return false
			}
		default:
			if !reflect.DeepEqual(a[i], b[i]) {
				return false
			}
		}
	}
	return true
}

func TestFromSourcesRefusals(t *testing.T) {
	if _, err := FromSources(nil); !errors.Is(err, ErrNothing) {
		t.Errorf("nothing: %v", err)
	}
	if _, err := FromSources([]source.Source{source.File{Path: "/a"}, source.Stdin{}}); !errors.Is(err, ErrStdin) {
		t.Errorf("stdin: %v", err)
	}
	if _, err := FromSources([]source.Source{&source.K8s{}, &source.Docker{}}); err == nil {
		t.Error("mixed kinds accepted")
	}
	if _, err := FromSources([]source.Source{source.File{Path: "/a"}, &source.Command{Shell: "x"}}); err == nil {
		t.Error("files + command accepted")
	}
	if _, err := FromSources([]source.Source{&source.K8s{}, &source.K8s{}}); err == nil {
		t.Error("two k8s sources accepted")
	}
}

// Relative paths are stored absolute.
func TestPathsStoredAbsolute(t *testing.T) {
	f, err := FromSources([]source.Source{source.File{Path: "rel/app.log"}})
	if err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if want := filepath.Join(wd, "rel", "app.log"); len(f.Paths) != 1 || f.Paths[0] != want {
		t.Fatalf("paths %q want %q", f.Paths, want)
	}
}

func TestSourcesErrors(t *testing.T) {
	for _, f := range []config.Favorite{
		{Name: "a", Kind: config.KindK8s, PodRegex: "("},
		{Name: "a", Kind: config.KindK8s, Since: "soon"},
		{Name: "a", Kind: config.KindDocker, Since: "-"},
		{Name: "a", Kind: config.KindFiles},
		{Name: "a", Kind: config.KindCommand},
		{Name: "a", Kind: "loki"},
	} {
		if _, _, err := Sources(f); err == nil {
			t.Errorf("%+v: no error", f)
		}
	}
	// "0" is all history; a tail of 0 is kept.
	srcs, _, err := Sources(config.Favorite{Name: "a", Kind: config.KindK8s, Since: "0", Tail: i64(0)})
	if err != nil {
		t.Fatal(err)
	}
	if k := srcs[0].(*source.K8s); k.Since >= 0 || k.Tail != 0 {
		t.Errorf("since %v tail %d", k.Since, k.Tail)
	}
	home, _ := os.UserHomeDir()
	srcs, _, _ = Sources(config.Favorite{Name: "a", Kind: config.KindFiles, Paths: []string{"~/x.log"}})
	if f := srcs[0].(source.File); f.Path != filepath.Join(home, "x.log") {
		t.Errorf("~ not expanded: %q", f.Path)
	}
}

type sink struct {
	mu     sync.Mutex
	lines  []string
	events []source.Event
}

func (s *sink) Line(l source.Line) { s.mu.Lock(); s.lines = append(s.lines, l.Text); s.mu.Unlock() }
func (s *sink) Event(e source.Event) {
	s.mu.Lock()
	s.events = append(s.events, e)
	s.mu.Unlock()
}

// A file favorite whose file is gone opens fine and reports the missing
// file as an error event (shown in the app), rather than failing.
func TestMissingFileIsAnEvent(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone.log")
	for _, f := range []config.Favorite{
		{Name: "one", Kind: config.KindFiles, Paths: []string{missing}},
		{Name: "two", Kind: config.KindFiles, Paths: []string{missing, missing + "2"}},
	} {
		srcs, _, err := Sources(f)
		if err != nil {
			t.Fatal(err)
		}
		s := &sink{}
		for _, src := range srcs {
			_ = src.Run(context.Background(), s)
		}
		if len(s.events) == 0 || !s.events[0].Err || !strings.Contains(s.events[0].Text, "gone.log") {
			t.Errorf("%s: events %+v", f.Name, s.events)
		}
	}
}

func TestDescribeAndDefaultName(t *testing.T) {
	cases := []struct {
		f         config.Favorite
		desc, def string
	}{
		{config.Favorite{Kind: config.KindK8s, Context: "prod", Namespace: "api", Selector: "app=api"}, "k8s · prod/api · app=api", "api"},
		{config.Favorite{Kind: config.KindK8s, Namespace: "payments", Selector: "app=api,tier=web"}, "k8s · payments · app=api,tier=web", "payments/app=api,tier=web"},
		{config.Favorite{Kind: config.KindK8s, Context: "dev", AllNamespaces: true}, "k8s · dev/all namespaces · all pods", "dev"},
		{config.Favorite{Kind: config.KindK8s, Pods: []string{"a", "b"}, PodRegex: "x", Container: "c"}, "k8s · default namespace · 2 pods · pods ~ x · container c", "k8s"},
		{config.Favorite{Kind: config.KindDocker}, "docker · all running containers", "docker"},
		{config.Favorite{Kind: config.KindDocker, Containers: []string{"web", "db"}}, "docker · web, db", "web,db"},
		{config.Favorite{Kind: config.KindFiles, Paths: []string{"/x/a.log", "/y/b.log"}, Follow: true, Filter: "level>=warn"}, "files · a.log, b.log · follow · filter: level>=warn", "a.log +1"},
		{config.Favorite{Kind: config.KindCommand, Command: "kubectl logs -f deploy/api -n prod"}, "cmd · kubectl logs -f deploy/api -n prod", "kubectl logs -f"},
		{config.Favorite{Kind: config.KindCommand, Argv: []string{"stern", "api"}}, "cmd · stern api", "stern api"},
	}
	for _, c := range cases {
		if got := Describe(c.f); got != c.desc {
			t.Errorf("Describe(%+v) = %q, want %q", c.f, got, c.desc)
		}
		if got := DefaultName(c.f); got != c.def {
			t.Errorf("DefaultName(%+v) = %q, want %q", c.f, got, c.def)
		}
	}
	long := DefaultName(config.Favorite{Kind: config.KindFiles, Paths: []string{"/" + strings.Repeat("x", 100)}})
	if len([]rune(long)) > 40 {
		t.Errorf("default name too long: %q", long)
	}
}

func TestRef(t *testing.T) {
	for in, want := range map[string]string{
		"api":       "@api",
		"prod/api":  "@prod/api",
		"My Log":    "'@My Log'",
		"it's":      `'@it'\''s'`,
		"a$b":       "'@a$b'",
		"app=api,x": "@app=api,x",
	} {
		if got := Ref(in); got != want {
			t.Errorf("Ref(%q) = %q, want %q", in, got, want)
		}
	}
}
