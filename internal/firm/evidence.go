package firm

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Evidence writes every agent's work to disk in folders that mirror the
// reporting line: board/ceo/cio/head_research/technical_analyst/cycle-000012/…
// A superior's folder therefore contains the evidence of everyone below
// them, and nobody's folder contains a peer's.
type Evidence struct {
	root string
	org  *Org
	mu   sync.Mutex
}

func newEvidence(root string, org *Org) *Evidence {
	os.MkdirAll(root, 0o755)
	return &Evidence{root: root, org: org}
}

func (e *Evidence) Root() string { return e.root }

// AgentDir returns the agent's folder relative to the evidence root.
func (e *Evidence) AgentDir(agent string) string {
	return filepath.Join(e.org.Chain(agent)...)
}

var unsafeChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func slug(s string) string {
	s = strings.Trim(unsafeChars.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 60 {
		s = s[:60]
	}
	if s == "" {
		s = "record"
	}
	return s
}

func cycleFolder(cycle int64) string {
	if cycle <= 0 {
		return "general"
	}
	return fmt.Sprintf("cycle-%06d", cycle)
}

// Write stores a markdown evidence file and returns its path relative to root.
func (e *Evidence) Write(agent string, cycle int64, name, content string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	dir := filepath.Join(e.AgentDir(agent), cycleFolder(cycle))
	if err := os.MkdirAll(filepath.Join(e.root, dir), 0o755); err != nil {
		return ""
	}
	base := time.Now().Format("150405") + "-" + slug(name)
	rel := filepath.Join(dir, base+".md")
	for i := 2; fileExists(filepath.Join(e.root, rel)); i++ {
		rel = filepath.Join(dir, fmt.Sprintf("%s-%d.md", base, i))
	}
	if err := os.WriteFile(filepath.Join(e.root, rel), []byte(content), 0o644); err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}

// WriteDossier stores the cycle dossier in the CEO's office, visible to the
// CEO and the Board above it.
func (e *Evidence) WriteDossier(cycle int64, content string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	dir := filepath.Join(e.AgentDir("ceo"), "_cycle-dossiers")
	os.MkdirAll(filepath.Join(e.root, dir), 0o755)
	rel := filepath.Join(dir, cycleFolder(cycle)+".md")
	os.WriteFile(filepath.Join(e.root, rel), []byte(content), 0o644)
	return filepath.ToSlash(rel)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Entry is one item in an evidence folder listing.
type Entry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Agent    string    `json:"agent,omitempty"`
	Count    int       `json:"count,omitempty"`
}

// resolve maps a request path to a filesystem path, confined to the viewer's
// folder. viewer "" means the owner of the firm, who may see everything.
func (e *Evidence) resolve(viewer, rel string) (string, string, error) {
	base := ""
	if viewer != "" {
		if e.org.Get(viewer) == nil {
			return "", "", fmt.Errorf("unknown viewer %q", viewer)
		}
		base = filepath.ToSlash(e.AgentDir(viewer))
	}
	clean := filepath.ToSlash(filepath.Clean("/" + rel))[1:]
	if clean == "" {
		clean = base
	}
	if base != "" && clean != base && !strings.HasPrefix(clean, base+"/") {
		return "", "", fmt.Errorf("access denied: %s is outside %s's evidence folder (%s)", clean, viewer, base)
	}
	full := filepath.Join(e.root, filepath.FromSlash(clean))
	rootAbs, _ := filepath.Abs(e.root)
	fullAbs, _ := filepath.Abs(full)
	if fullAbs != rootAbs && !strings.HasPrefix(fullAbs, rootAbs+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path escapes evidence root")
	}
	return full, clean, nil
}

func (e *Evidence) List(viewer, rel string) (string, []Entry, error) {
	full, clean, err := e.resolve(viewer, rel)
	if err != nil {
		return "", nil, err
	}
	ents, err := os.ReadDir(full)
	if err != nil {
		if os.IsNotExist(err) {
			return clean, []Entry{}, nil
		}
		return clean, nil, err
	}
	out := []Entry{}
	for _, d := range ents {
		info, err := d.Info()
		if err != nil {
			continue
		}
		p := d.Name()
		if clean != "" {
			p = clean + "/" + d.Name()
		}
		en := Entry{Name: d.Name(), Path: p, Dir: d.IsDir(), Size: info.Size(), Modified: info.ModTime()}
		if d.IsDir() {
			if e.org.Get(d.Name()) != nil {
				en.Agent = d.Name()
			}
			if sub, err := os.ReadDir(filepath.Join(full, d.Name())); err == nil {
				en.Count = len(sub)
			}
		}
		out = append(out, en)
	}
	// Cycle folders (newest first), then the agents below this one, then files (newest first).
	group := func(e Entry) int {
		switch {
		case e.Dir && e.Agent == "":
			return 0
		case e.Dir:
			return 1
		}
		return 2
	}
	sort.Slice(out, func(i, j int) bool {
		gi, gj := group(out[i]), group(out[j])
		if gi != gj {
			return gi < gj
		}
		if gi == 1 {
			return out[i].Name < out[j].Name
		}
		return out[i].Name > out[j].Name
	})
	return clean, out, nil
}

func (e *Evidence) Read(viewer, rel string) (string, error) {
	full, _, err := e.resolve(viewer, rel)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	if len(b) > 2<<20 {
		b = b[:2<<20]
	}
	return string(b), nil
}
