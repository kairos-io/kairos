package microvm

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// moduleDirs are where a system image keeps its kernel modules, by release.
var moduleDirs = []string{"usr/lib/modules", "lib/modules"}

// moduleName returns the name the kernel knows a module file by: the base
// name without .ko and whatever compression suffix follows it, with dashes
// read as underscores, which is how modprobe compares names.
func moduleName(file string) string {
	base := path.Base(file)
	if i := strings.Index(base, ".ko"); i >= 0 {
		base = base[:i]
	}
	return strings.ReplaceAll(base, "-", "_")
}

// moduleTree is the modules of one kernel release, as depmod described them.
type moduleTree struct {
	// dir is the directory of the release, relative to the root of the image.
	dir string
	// file maps a module name to its file, relative to dir.
	file map[string]string
	// deps maps a module name to the names it needs loaded first.
	deps map[string][]string
	// builtin holds the names compiled into the kernel.
	builtin map[string]bool
}

// findModuleTree returns the module tree of release, or of the only release
// the image has when release is empty.
func findModuleTree(root fs.FS, release string) (*moduleTree, error) {
	var found []string
	for _, base := range moduleDirs {
		entries, err := fs.ReadDir(root, base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			dir := path.Join(base, e.Name())
			if _, err := fs.Stat(root, path.Join(dir, "modules.dep")); err != nil {
				continue
			}
			if release == "" || e.Name() == release {
				found = append(found, dir)
			}
		}
		if len(found) > 0 {
			break
		}
	}
	switch {
	case len(found) == 0 && release != "":
		return nil, fmt.Errorf("the image has no modules for kernel release %s (looked for modules.dep under %s)", release, strings.Join(moduleDirs, " and "))
	case len(found) == 0:
		return nil, fmt.Errorf("the image has no kernel modules (looked for modules.dep under %s)", strings.Join(moduleDirs, " and "))
	case len(found) > 1:
		return nil, fmt.Errorf("the image has modules for more than one kernel release (%s): name the one to use", strings.Join(found, ", "))
	}

	t := &moduleTree{dir: found[0], file: map[string]string{}, deps: map[string][]string{}, builtin: map[string]bool{}}
	dep, err := fs.ReadFile(root, path.Join(t.dir, "modules.dep"))
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(bytes.NewReader(dep))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		file, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok || file == "" {
			continue
		}
		name := moduleName(file)
		t.file[name] = file
		for _, d := range strings.Fields(rest) {
			t.deps[name] = append(t.deps[name], moduleName(d))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading %s/modules.dep: %w", t.dir, err)
	}
	// A kernel with nothing built as a module of interest still has this
	// file; one built without modules at all may not.
	if builtin, err := fs.ReadFile(root, path.Join(t.dir, "modules.builtin")); err == nil {
		for _, line := range strings.Split(string(builtin), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				t.builtin[moduleName(line)] = true
			}
		}
	}
	return t, nil
}

// errNoModule is returned by loadOrder for a module the kernel neither has
// built in nor ships as a file.
var errNoModule = errors.New("neither built into the kernel nor shipped as a module")

// loadOrder returns the module names to load, in order, so that every name of
// want that is not built in is loaded after everything it depends on. A name
// of optional that the kernel does not have at all is left out; a name of
// want that it does not have is an error.
func (t *moduleTree) loadOrder(want, optional []string) ([]string, error) {
	var order []string
	seen := map[string]bool{}
	var visit func(name string, chain []string) error
	visit = func(name string, chain []string) error {
		name = strings.ReplaceAll(name, "-", "_")
		if seen[name] || t.builtin[name] {
			return nil
		}
		if _, ok := t.file[name]; !ok {
			return fmt.Errorf("module %s: %w", name, errNoModule)
		}
		for _, c := range chain {
			if c == name {
				return fmt.Errorf("module %s depends on itself through %s", name, strings.Join(chain, ", "))
			}
		}
		for _, d := range t.deps[name] {
			if err := visit(d, append(chain, name)); err != nil {
				return err
			}
		}
		seen[name] = true
		order = append(order, name)
		return nil
	}
	for _, name := range optional {
		if err := visit(name, nil); err != nil && !errors.Is(err, errNoModule) {
			return nil, err
		}
	}
	for _, name := range want {
		if err := visit(name, nil); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// readModule returns the module, uncompressed. The kernel can only take a
// compressed module when it was built to, and immucore does not ask it to: it
// hands over the bytes as they are.
func (t *moduleTree) readModule(root fs.FS, name string) ([]byte, error) {
	file := path.Join(t.dir, t.file[name])
	raw, err := fs.ReadFile(root, file)
	if err != nil {
		return nil, err
	}
	var r io.Reader
	switch {
	case strings.HasSuffix(file, ".ko"):
		return raw, nil
	case strings.HasSuffix(file, ".zst"):
		d, err := zstd.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		defer d.Close()
		r = d
	case strings.HasSuffix(file, ".xz"):
		d, err := xz.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		r = d
	case strings.HasSuffix(file, ".gz"):
		d, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		defer d.Close()
		r = d
	default:
		return nil, fmt.Errorf("%s: do not know how this module is compressed", file)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return out, nil
}
