package intercept

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var pythonModuleName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*(?:\.[A-Za-z_][A-Za-z_0-9]*)*$`)

// Find module entry sources inside the workspace. Never
// execute Python, import the requested module, or run site/startup hooks.
func (fsys snapshotFS) pythonModuleReferences(name, module, dir string, args, wrapperArgs []*syntax.Word, call *syntax.CallExpr, generated map[string]scriptReference, constants map[string]shellConstant) []scriptReference {
	problem := func(message string) []scriptReference { return []scriptReference{{problem: message}} }
	if !pythonModuleName.MatchString(module) {
		return problem("Python 模块名称无法静态解析")
	}
	env := map[string]string{}
	for _, key := range []string{"PATH", "PYTHONPATH", "PYTHONHOME", "PYTHONUSERBASE", "HOME", "PYTHONSAFEPATH"} {
		env[key] = ""
	}
	valueOf := func(word *syntax.Word) (string, bool) {
		if value, known := staticWord(word); known {
			return value, true
		}
		fields, known := constantWordFields(word, constants)
		if known && len(fields) == 1 {
			return fields[0], true
		}
		return "", false
	}
	for _, assign := range call.Assigns {
		if assign.Name == nil {
			continue
		}
		if _, relevant := env[assign.Name.Value]; !relevant {
			continue
		}
		value, known := valueOf(assign.Value)
		if assign.Value == nil {
			value, known = "", true
		}
		if !known {
			return problem("Python 模块搜索路径包含未知环境展开")
		}
		env[assign.Name.Value] = value
	}
	for _, word := range wrapperArgs {
		value, known := valueOf(word)
		if !known {
			continue
		}
		// These wrappers can change PATH/HOME or discard/unset inherited
		// Python search settings. Do not resolve against the parent process
		// environment when the child's environment is not modeled.
		switch value {
		case "sudo", "-i", "--ignore-environment", "-u", "--unset", "-c", "-p":
			return problem("包装命令改变 Python 模块运行环境，无法确认源码入口")
		}
		if strings.HasPrefix(value, "--unset=") || filepath.Base(value) == "sudo" {
			return problem("包装命令改变 Python 模块运行环境，无法确认源码入口")
		}
		key, value, assignment := strings.Cut(value, "=")
		if assignment {
			if _, relevant := env[key]; relevant {
				env[key] = value
			}
		}
	}
	// Only project-local sources may enter a review. Never resolve a
	// sandbox module using the service host's interpreter or site packages.
	ignoreEnv := false
	for _, arg := range args[1:] {
		v, _ := staticWord(arg)
		if v == "-m" {
			break
		}
		if strings.HasPrefix(v, "-") && strings.Contains(v, "E") {
			ignoreEnv = true
		}
		if strings.ContainsAny(v, "IP") {
			return problem("Python 隔离环境的模块入口无法确认")
		}
	}
	if dir == "" || (!ignoreEnv && env["PYTHONSAFEPATH"] != "") {
		return problem("Python 模块目录无法确认")
	}
	roots := []string{dir}
	if !ignoreEnv && env["PYTHONPATH"] != "" {
		paths := filepath.SplitList(env["PYTHONPATH"])
		if len(paths) > 32 {
			return problem("Python 模块搜索目录过多")
		}
		for _, root := range paths {
			if root == "" {
				continue
			}
			if !filepath.IsAbs(root) {
				root = filepath.Join(dir, root)
			}
			info, err := fsys.stat(root)
			if err != nil || !info.IsDir() {
				return problem("Python 模块搜索目录不可用或超出工作区")
			}
			roots = append(roots, root)
		}
	}
	refs, pkgDirs, err := fsys.moduleEntryReferences(module, roots, generated)
	if err != nil {
		return problem(err.Error())
	}
	if issue := fsys.pythonShadowArtifactProblem(roots, pkgDirs); issue != "" {
		return problem(issue)
	}
	return refs
}

func (fsys snapshotFS) readDir(path string) ([]os.DirEntry, error) {
	rel, err := fsys.relative(path)
	if err != nil {
		return nil, err
	}
	f, err := fsys.root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

func isPythonNativeOrBytecodeName(lower string) bool {
	if strings.Contains(lower, ".so.") {
		return true
	}
	switch strings.ToLower(filepath.Ext(lower)) {
	case ".pyc", ".pyo", ".so", ".pyd":
		return true
	}
	return false
}

// pythonShadowArtifactProblem detects unreviewed bytecode caches (__pycache__),
// precompiled Python bytecode/native extensions (.pyc/.pyo/.so/.pyd), and
// implicit startup hooks (sitecustomize.py/usercustomize.py/*.pth) inside the
// workspace search roots or target module directories.
func (fsys snapshotFS) pythonShadowArtifactProblem(searchRoots, pkgDirs []string) string {
	seenRoots := map[string]bool{}
	for _, root := range searchRoots {
		if root == "" {
			continue
		}
		clean := filepath.Clean(root)
		if seenRoots[clean] {
			continue
		}
		seenRoots[clean] = true
		entries, err := fsys.readDir(clean)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			lower := strings.ToLower(entry.Name())
			if lower == "sitecustomize.py" || lower == "usercustomize.py" || strings.HasSuffix(lower, ".pth") {
				return fmt.Sprintf("检测到 Python 隐式启动钩子 (%s)，无法仅凭目标源码确认实际执行内容", entry.Name())
			}
		}
	}
	seenDirs := map[string]bool{}
	for _, dir := range pkgDirs {
		if dir == "" {
			continue
		}
		clean := filepath.Clean(dir)
		if seenDirs[clean] {
			continue
		}
		seenDirs[clean] = true
		entries, err := fsys.readDir(clean)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			lower := strings.ToLower(name)
			if lower == "__pycache__" && entry.IsDir() {
				cacheEntries, cerr := fsys.readDir(filepath.Join(clean, name))
				if cerr == nil && len(cacheEntries) > 0 {
					return "检测到工作区存在未审查的 Python 预编译字节码 (__pycache__/*.pyc)，无法确认实际执行代码"
				}
				continue
			}
			if !entry.IsDir() && isPythonNativeOrBytecodeName(lower) {
				return fmt.Sprintf("检测到工作区存在未审查的 Python 字节码或原生扩展 (%s)，无法确认实际执行代码", name)
			}
		}
	}
	return ""
}

func (fsys snapshotFS) moduleEntryReferences(module string, roots []string, generated map[string]scriptReference) ([]scriptReference, []string, error) {
	exists := func(path string) bool {
		if _, ok := generated[path]; ok {
			return true
		}
		info, err := fsys.stat(path)
		return err == nil && info.Mode().IsRegular()
	}
	reference := func(path string) scriptReference {
		if ref, ok := generated[path]; ok {
			return ref
		}
		return scriptReference{path: path}
	}
	parts := strings.Split(module, ".")
	if len(parts) > 64 {
		return nil, nil, fmt.Errorf("Python 模块层级过深")
	}
	for _, root := range roots {
		var refs []scriptReference
		pkgDirs := []string{root}
		dir := root
		matched := true
		for i, part := range parts {
			packageDir := filepath.Join(dir, part)
			init := filepath.Join(packageDir, "__init__.py")
			if exists(init) {
				refs = append(refs, reference(init))
				dir = packageDir
				pkgDirs = append(pkgDirs, dir)
				if i == len(parts)-1 {
					main := filepath.Join(dir, "__main__.py")
					if !exists(main) {
						return nil, nil, fmt.Errorf("Python 模块 %s 缺少可读取的 __main__.py", module)
					}
					refs = append(refs, reference(main))
					return refs, pkgDirs, nil
				}
				continue
			}
			source := filepath.Join(dir, part+".py")
			if exists(source) {
				if i != len(parts)-1 {
					return nil, nil, fmt.Errorf("Python 模块 %s 的父模块不是可读取的包", module)
				}
				refs = append(refs, reference(source))
				return refs, pkgDirs, nil
			}
			// A regular parent package shadows later search roots even when the
			// requested child is absent; do not substitute an unrelated module.
			if len(refs) > 0 {
				return nil, nil, fmt.Errorf("无法定位 Python 模块 %s 的源码", module)
			}
			matched = false
			break
		}
		if matched {
			return refs, pkgDirs, nil
		}
	}
	return nil, nil, fmt.Errorf("无法定位 Python 模块 %s 的源码", module)
}

func nativeInterpreterFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	header := make([]byte, 4)
	if _, err := io.ReadFull(file, header); err != nil {
		return false
	}
	switch string(header) {
	case "\x7fELF", "\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe", "\xbe\xba\xfe\xca":
		return true
	}
	return header[0] == 'M' && header[1] == 'Z'
}
