// Package registrytest 提供 registry.Client 的内存实现，供命令层与安装器单测使用。
package registrytest

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/polarismesh/airegistry-cli/internal/errs"
	"github.com/polarismesh/airegistry-cli/internal/registry"
)

// Skill 是 Fake 中的一个 Skill 定义。
type Skill struct {
	Namespace     string
	Name          string
	Description   string
	Tags          []string
	ActiveVersion string
	// Versions: version -> 文件内容（相对路径 -> 内容），必须包含 SKILL.md。
	Versions map[string]map[string]string
}

// Fake 是线程安全的内存 Registry。
type Fake struct {
	mu     sync.Mutex
	skills map[string]*Skill
	// Err* 非空时对应方法直接返回该错误。
	ErrPing, ErrSearch, ErrResolve, ErrFetch error
	// Calls 记录调用次数，key 为方法名。
	Calls  map[string]int
	Closed bool
}

// New 创建 Fake。
func New(skills ...*Skill) *Fake {
	f := &Fake{skills: map[string]*Skill{}, Calls: map[string]int{}}
	for _, s := range skills {
		f.Put(s)
	}
	return f
}

// Put 新增或替换 Skill。
func (f *Fake) Put(s *Skill) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.skills[s.Namespace+"/"+s.Name] = s
}

// SetActive 修改 activeVersion（模拟服务端发布新版本）。
func (f *Fake) SetActive(namespace, name, version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.skills[namespace+"/"+name]; ok {
		s.ActiveVersion = version
	}
}

func (f *Fake) call(name string) {
	f.mu.Lock()
	f.Calls[name]++
	f.mu.Unlock()
}

// Ping 实现 registry.Client。
func (f *Fake) Ping(namespace string) error {
	f.call("Ping")
	return f.ErrPing
}

// Search 实现 registry.Client：Keyword 对 name/description 做子串匹配，Tag 精确匹配。
func (f *Fake) Search(req registry.SearchRequest) (*registry.SearchResult, error) {
	f.call("Search")
	if f.ErrSearch != nil {
		return nil, f.ErrSearch
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []registry.SkillSummary
	for _, s := range f.skills {
		if s.Namespace != req.Namespace || s.ActiveVersion == "" {
			continue
		}
		if req.Keyword != "" && !strings.Contains(s.Name, req.Keyword) && !strings.Contains(s.Description, req.Keyword) {
			continue
		}
		if req.Tag != "" && !contains(s.Tags, req.Tag) {
			continue
		}
		all = append(all, registry.SkillSummary{
			Namespace: s.Namespace, Name: s.Name, Description: s.Description,
			Tags: s.Tags, ActiveVersion: s.ActiveVersion, LatestVersion: s.ActiveVersion,
		})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	total := uint32(len(all))
	start := int(req.Offset)
	if start > len(all) {
		start = len(all)
	}
	end := len(all)
	if req.Limit > 0 && start+int(req.Limit) < end {
		end = start + int(req.Limit)
	}
	return &registry.SearchResult{Total: total, Items: all[start:end]}, nil
}

// Resolve 实现 registry.Client。
func (f *Fake) Resolve(namespace, name, version string) (*registry.SkillVersion, error) {
	f.call("Resolve")
	if f.ErrResolve != nil {
		return nil, f.ErrResolve
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.skills[namespace+"/"+name]
	if !ok || s.ActiveVersion == "" {
		return nil, errs.New(errs.CodeNotFound, "skill %s/%s not found", namespace, name)
	}
	v := version
	if v == "" {
		v = s.ActiveVersion
	}
	if _, ok := s.Versions[v]; !ok {
		return nil, errs.New(errs.CodeNotFound, "skill %s/%s version %s not found", namespace, name, v)
	}
	return &registry.SkillVersion{Namespace: namespace, Name: name, Version: v,
		ActiveVersion: s.ActiveVersion, Description: s.Description}, nil
}

// Fetch 实现 registry.Client：把文件写到 cacheDir/fake/<ns>/<name>/<version>/ 并返回。
func (f *Fake) Fetch(namespace, name, version, cacheDir string) (*registry.Package, error) {
	f.call("Fetch")
	if f.ErrFetch != nil {
		return nil, f.ErrFetch
	}
	if version == "" {
		return nil, errs.New(errs.CodeInvalidArgument, "version must not be empty")
	}
	f.mu.Lock()
	s, ok := f.skills[namespace+"/"+name]
	var files map[string]string
	if ok {
		files = s.Versions[version]
	}
	f.mu.Unlock()
	if files == nil {
		return nil, errs.New(errs.CodeNotFound, "skill %s/%s version %s not found", namespace, name, version)
	}
	root := filepath.Join(cacheDir, "fake", namespace, name, version)
	if err := os.RemoveAll(root); err != nil {
		return nil, errs.Wrap(errs.CodeDisk, err, "clean fake cache")
	}
	h := sha256.New()
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rel := range keys {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, errs.Wrap(errs.CodeDisk, err, "mkdir fake cache")
		}
		if err := os.WriteFile(p, []byte(files[rel]), 0o644); err != nil {
			return nil, errs.Wrap(errs.CodeDisk, err, "write fake cache")
		}
		h.Write([]byte(rel))
		h.Write([]byte(files[rel]))
	}
	return &registry.Package{Namespace: namespace, Name: name, Version: version,
		RootDir: root, Digest: hex.EncodeToString(h.Sum(nil))}, nil
}

// Close 实现 registry.Client。
func (f *Fake) Close() { f.Closed = true }

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

var _ registry.Client = (*Fake)(nil)
