package patterns

import (
	"testing"
	"time"
)

func TestVersionTracksTemplateEdits(t *testing.T) {
	m := NewMiner(0.5)
	v0 := m.Version()
	m.Add("user alice logged in from web", time.Time{}, 0)
	v1 := m.Version()
	if v1 == v0 {
		t.Fatal("new cluster did not change the version")
	}
	m.Add("user bob logged in from web", time.Time{}, 0)
	v2 := m.Version()
	if v2 == v1 || m.Len() != 1 {
		t.Fatalf("generalising a template did not change the version (len %d)", m.Len())
	}
	m.Add("user carol logged in from web", time.Time{}, 0)
	if m.Version() != v2 {
		t.Fatal("version changed though no template did")
	}
}
