package tools

import (
	"sync"

	"deployfix/src/internal/hostpath"
)

type RootSet struct {
	mu    sync.RWMutex
	roots []string
}

// Clone returns an independently mutable copy. Long-lived tool contexts can
// be shared by concurrent callers; cloning keeps attach operations local to
// one call while preserving the current root membership.
func (s *RootSet) Clone() *RootSet {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return &RootSet{roots: append([]string(nil), s.roots...)}
}

func NewRootSet(primary string) *RootSet {
	set := &RootSet{}
	set.Add(primary)
	return set
}

func (s *RootSet) Add(root string) bool {
	if s == nil {
		return false
	}
	normalized := hostpath.Resolve(root)
	if normalized == "" || normalized == "." {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.roots {
		if hostpath.Equal(item, normalized) {
			return false
		}
	}
	s.roots = append(s.roots, normalized)
	return true
}

func (s *RootSet) List() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.roots...)
}

func (s *RootSet) Contains(path string) bool {
	if s == nil {
		return false
	}
	target := hostpath.Resolve(path)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, root := range s.roots {
		if hostpath.IsRelativeTo(target, root) {
			return true
		}
	}
	return false
}

func (c *ToolContext) Roots() []string {
	if c == nil {
		return nil
	}
	if c.RootSet != nil {
		return c.RootSet.List()
	}
	return []string{hostpath.Resolve(c.Project.Root)}
}

// ContainsRoot 判 cwd 是否落在会话的某个根里（`exec_command` 的 cwd 白名单判据）。
func (c *ToolContext) ContainsRoot(path string) bool {
	if c == nil {
		return false
	}
	if c.RootSet != nil {
		return c.RootSet.Contains(path)
	}
	return hostpath.IsRelativeTo(hostpath.Resolve(path), hostpath.Resolve(c.Project.Root))
}
