// Package favorites turns saved favorites (config.Favorite) into sources
// and back: what a session was opened with can be saved under a name and
// opened again later from the launcher or with `datatui @name`.
package favorites

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/source"
)

// ErrStdin is returned for a session that reads a pipe: what was piped in
// cannot be replayed.
var ErrStdin = errors.New("logs piped into datatui cannot be saved as a favorite (save the command instead: datatui fav add NAME -- cmd 'kubectl logs -f …')")

// ErrNothing is returned when there are no sources to save.
var ErrNothing = errors.New("nothing is open yet, so there is nothing to save")

// Sources builds the sources a favorite opens and a title for the top bar.
// Paths that do not exist are not an error here: the file source reports
// them in the app.
func Sources(f config.Favorite) ([]source.Source, string, error) {
	switch f.Kind {
	case config.KindK8s:
		k := &source.K8s{
			Context: f.Context, Namespace: f.Namespace, AllNS: f.AllNamespaces,
			Selector: f.Selector, Pods: f.Pods, Container: f.Container, Tail: -1,
		}
		if f.PodRegex != "" {
			re, err := regexp.Compile(f.PodRegex)
			if err != nil {
				return nil, "", fmt.Errorf("favorite %q: podRegex: %w", f.Name, err)
			}
			k.PodRe = re
		}
		since, err := parseSince(f.Since)
		if err != nil {
			return nil, "", fmt.Errorf("favorite %q: %w", f.Name, err)
		}
		switch {
		case since < 0:
			k.Since = -1 // all history
		case since > 0:
			k.Since = since
		}
		if f.Tail != nil {
			k.Tail = *f.Tail
		}
		return []source.Source{k}, f.Name, nil
	case config.KindDocker:
		d := &source.Docker{Containers: f.Containers, Tail: -1}
		since, err := parseSince(f.Since)
		if err != nil {
			return nil, "", fmt.Errorf("favorite %q: %w", f.Name, err)
		}
		switch {
		case since < 0:
			d.Since = "0"
		case since > 0:
			d.Since = since.String()
		}
		if f.Tail != nil {
			d.Tail = *f.Tail
		}
		return []source.Source{d}, f.Name, nil
	case config.KindFiles:
		paths := make([]string, 0, len(f.Paths))
		for _, p := range f.Paths {
			paths = append(paths, expandHome(p))
		}
		if len(paths) == 0 {
			return nil, "", fmt.Errorf("favorite %q has no files", f.Name)
		}
		if len(paths) > 1 && !f.Follow {
			return []source.Source{source.MergedFiles{Paths: paths}}, f.Name, nil
		}
		var srcs []source.Source
		for _, p := range paths {
			srcs = append(srcs, source.File{Path: p, Follow: f.Follow})
		}
		return srcs, f.Name, nil
	case config.KindCommand:
		c := &source.Command{Label: f.Name, Shell: f.Command, Argv: f.Argv}
		if strings.TrimSpace(c.Shell) == "" && len(c.Argv) == 0 {
			return nil, "", fmt.Errorf("favorite %q has no command", f.Name)
		}
		return []source.Source{c}, f.Name, nil
	}
	return nil, "", fmt.Errorf("favorite %q: unknown kind %q", f.Name, f.Kind)
}

// parseSince reads Favorite.Since: "" is the default (0 here), "0" all
// history (negative), anything else a positive duration.
func parseSince(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if s == "0" {
		d, err = 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("since: %w", err)
	}
	if d <= 0 {
		return -1, nil
	}
	return d, nil
}

// expandHome turns a leading ~/ (common in hand-edited files) into the home
// directory.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// FromSources describes the sources of a session as a favorite (without a
// name or filter). Files are stored with absolute paths. A session that
// reads stdin gives ErrStdin; sources of different kinds cannot share one
// favorite.
func FromSources(srcs []source.Source) (config.Favorite, error) {
	var f config.Favorite
	if len(srcs) == 0 {
		return f, ErrNothing
	}
	setKind := func(k string) error {
		if f.Kind != "" && f.Kind != k {
			return fmt.Errorf("this session mixes %s and %s sources; a favorite holds one kind", f.Kind, k)
		}
		f.Kind = k
		return nil
	}
	addPath := func(p string) error {
		abs, err := filepath.Abs(p)
		if err != nil {
			return err
		}
		f.Paths = append(f.Paths, abs)
		return nil
	}
	for _, s := range srcs {
		switch s := s.(type) {
		case source.Stdin, *source.Stdin:
			return config.Favorite{}, ErrStdin
		case source.File:
			if err := setKind(config.KindFiles); err != nil {
				return config.Favorite{}, err
			}
			if err := addPath(s.Path); err != nil {
				return config.Favorite{}, err
			}
			f.Follow = f.Follow || s.Follow
		case source.MergedFiles:
			if err := setKind(config.KindFiles); err != nil {
				return config.Favorite{}, err
			}
			for _, p := range s.Paths {
				if err := addPath(p); err != nil {
					return config.Favorite{}, err
				}
			}
		case *source.K8s:
			if f.Kind != "" {
				return config.Favorite{}, setKindErr(f.Kind, config.KindK8s)
			}
			f.Kind = config.KindK8s
			f.Context, f.Namespace, f.AllNamespaces = s.Context, s.Namespace, s.AllNS
			f.Selector, f.Container = s.Selector, s.Container
			f.Pods = append([]string(nil), s.Pods...)
			if s.PodRe != nil {
				f.PodRegex = s.PodRe.String()
			}
			switch {
			case s.Since < 0:
				f.Since = "0"
			case s.Since > 0 && s.Since != 10*time.Minute:
				f.Since = s.Since.String()
			}
			if s.Tail != -1 {
				t := s.Tail
				f.Tail = &t
			}
		case *source.Docker:
			if f.Kind != "" {
				return config.Favorite{}, setKindErr(f.Kind, config.KindDocker)
			}
			f.Kind = config.KindDocker
			f.Containers = append([]string(nil), s.Containers...)
			switch s.Since {
			case "", "10m", "10m0s":
			default:
				f.Since = s.Since
			}
			if s.Tail > 0 {
				t := s.Tail
				f.Tail = &t
			}
		case *source.Command:
			if f.Kind != "" {
				return config.Favorite{}, setKindErr(f.Kind, config.KindCommand)
			}
			f.Kind = config.KindCommand
			f.Command, f.Argv = s.Shell, append([]string(nil), s.Argv...)
		default:
			return config.Favorite{}, fmt.Errorf("the %s source cannot be saved as a favorite", s.Name())
		}
	}
	return f, nil
}

func setKindErr(have, k string) error {
	return fmt.Errorf("this session has more than one source (%s, %s); a favorite holds one", have, k)
}

// Describe is a short, one-line summary of what a favorite opens, such as
// "k8s · prod/payments · app=api".
func Describe(f config.Favorite) string {
	parts := []string{f.Kind}
	switch f.Kind {
	case config.KindK8s:
		where := f.Namespace
		if f.AllNamespaces {
			where = "all namespaces"
		}
		if where == "" {
			where = "default namespace"
		}
		if f.Context != "" {
			where = f.Context + "/" + where
		}
		parts = append(parts, where)
		switch {
		case f.Selector != "":
			parts = append(parts, f.Selector)
		case len(f.Pods) == 1:
			parts = append(parts, f.Pods[0])
		case len(f.Pods) > 1:
			parts = append(parts, strconv.Itoa(len(f.Pods))+" pods")
		case f.PodRegex == "":
			parts = append(parts, "all pods")
		}
		if f.PodRegex != "" {
			parts = append(parts, "pods ~ "+f.PodRegex)
		}
		if f.Container != "" {
			parts = append(parts, "container "+f.Container)
		}
	case config.KindDocker:
		if len(f.Containers) == 0 {
			parts = append(parts, "all running containers")
		} else {
			parts = append(parts, strings.Join(f.Containers, ", "))
		}
	case config.KindFiles:
		var names []string
		for _, p := range f.Paths {
			names = append(names, filepath.Base(p))
		}
		parts = append(parts, strings.Join(names, ", "))
		if f.Follow {
			parts = append(parts, "follow")
		}
	case config.KindCommand:
		parts[0] = "cmd"
		if f.Command != "" {
			parts = append(parts, f.Command)
		} else {
			parts = append(parts, strings.Join(f.Argv, " "))
		}
	}
	if f.Filter != "" {
		parts = append(parts, "filter: "+f.Filter)
	}
	return strings.Join(parts, " · ")
}

// DefaultName suggests a name for a favorite: the selector or namespace,
// the containers, the file names or the program.
func DefaultName(f config.Favorite) string {
	var s string
	switch f.Kind {
	case config.KindK8s:
		switch {
		case f.Selector != "":
			s = f.Selector
			if i := strings.IndexAny(s, "=,"); i >= 0 && strings.Count(s, "=") == 1 && !strings.Contains(s, ",") {
				s = s[i+1:]
			}
		case len(f.Pods) == 1:
			s = f.Pods[0]
		case f.Namespace != "":
			s = f.Namespace
		default:
			s = f.Context
		}
		if f.Namespace != "" && s != f.Namespace {
			s = f.Namespace + "/" + s
		}
	case config.KindDocker:
		s = strings.Join(f.Containers, ",")
		if s == "" {
			s = "docker"
		}
	case config.KindFiles:
		if len(f.Paths) > 0 {
			s = filepath.Base(f.Paths[0])
			if len(f.Paths) > 1 {
				s += fmt.Sprintf(" +%d", len(f.Paths)-1)
			}
		}
	case config.KindCommand:
		words := f.Argv
		if f.Command != "" {
			words = strings.Fields(f.Command)
		}
		if len(words) > 3 {
			words = words[:3]
		}
		s = strings.Join(words, " ")
	}
	s = config.SanitizeName(s)
	if r := []rune(s); len(r) > 40 {
		s = strings.TrimSpace(string(r[:40]))
	}
	if s == "" {
		s = f.Kind
	}
	return s
}

// Ref is how a favorite is opened from a shell: @name, quoted when the name
// has characters a shell would treat specially ('@my api').
func Ref(name string) string {
	ref := "@" + name
	for _, r := range ref {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@._-+:,/=", r)) {
			return "'" + strings.ReplaceAll(ref, "'", `'\''`) + "'"
		}
	}
	return ref
}
