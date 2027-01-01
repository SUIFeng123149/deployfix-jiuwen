package release

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const RepoRunTimeoutSeconds = 300

type RepositoryRunner func(argv []string) (int, string)

func runOptionsFor(runner RepositoryRunner, seconds int, directory string) RunOptions {
	if runner != nil {
		return RunOptions{TimeoutSeconds: RepoRunTimeoutSeconds}
	}
	return RunOptions{TimeoutSeconds: seconds, Dir: directory}
}

// runRepoCommand 走两条路之一（runner 优先）。
func runRepoCommand(deps Deps, runner RepositoryRunner, argv []string, options RunOptions) (int, string, error) {
	if runner != nil {
		code, output := runner(argv)
		return code, output, nil
	}
	result, err := deps.Run(argv, options)
	if err != nil {
		return 0, "", err
	}
	return result.Code, result.Stdout, nil
}

func hashFileWith(deps Deps, path string, digest func([]byte) string) (string, error) {
	data, err := deps.FS.ReadBytes(path)
	if err != nil {
		return "", err
	}
	return digest(data), nil
}

func firstRunner(runners []RepositoryRunner) RepositoryRunner {
	if len(runners) == 0 {
		return nil
	}
	return runners[0]
}

// RepoError 是建仓库失败（消息可直接展示）。
type RepoError struct{ Msg string }

func (e *RepoError) Error() string { return e.Msg }

func newRepoError(format string, args ...any) *RepoError {
	return &RepoError{Msg: sprintf(format, args...)}
}

func IsRepoError(err error) bool {
	var typed *RepoError
	return errors.As(err, &typed)
}

// RepoResult 是 `@dataclass RepoResult`。
type RepoResult struct {
	Path      string
	Suite     string
	Component string
	Arch      string
	Packages  []string
	Versions  []string
	SizeMB    float64
	Signed    bool
	Steps     []string
}

// NewRepoResult 建一个默认结果（suite/component 用常量默认值）。
func NewRepoResult(path string) *RepoResult {
	return &RepoResult{Path: path, Suite: DefaultSuite, Component: DefaultComponent}
}

func (r *RepoResult) Ok(deps Deps) bool {
	return deps.FS.IsDir(r.Path) && len(r.Packages) > 0
}

func (r *RepoResult) SourcesLine(base string) string {
	where := base
	if where == "" {
		where = r.Path
	}
	return "deb [trusted=yes] " + where + " " + r.Suite + " " + r.Component
}

func (r *RepoResult) ToDict(deps Deps) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("kind", RepoEntryKind),
		pyjson.F("path", r.Path),
		pyjson.F("suite", r.Suite),
		pyjson.F("component", r.Component),
		pyjson.F("arch", r.Arch),
		pyjson.F("packages", pyjson.AsList(r.Packages)),
		pyjson.F("versions", pyjson.AsList(r.Versions)),
		pyjson.F("size_mb", roundOneDecimal(r.SizeMB)),
		pyjson.F("signed", r.Signed),
		pyjson.F("sources_line", r.SourcesLine("")),
		pyjson.F("ok", r.Ok(deps)),
	)
}

func roundOneDecimal(value float64) float64 { return roundToEvenDigits(value, 1) }

func FindTool(deps Deps, name string) string { return deps.Which(name) }

func ControlFields(deps Deps, deb string, runner ...RepositoryRunner) (map[string]string, []string, error) {
	dpkg := FindTool(deps, "dpkg-deb")
	if dpkg == "" {
		return nil, nil, newRepoError("找不到 dpkg-deb：装一下 dpkg（Debian 系打包工具）")
	}
	argv := []string{dpkg, "-f", deb}
	injected := firstRunner(runner)
	code, output, err := runRepoCommand(deps, injected, argv,
		runOptionsFor(injected, RepoRunTimeoutSeconds, ""))
	if err != nil {
		return nil, nil, err
	}
	if code != 0 {
		return nil, nil, newRepoError("读不出 %s 的 control 字段：%s",
			baseNameOf(deb), pytext.TruncateRunes(strings.TrimSpace(output), 200))
	}
	fields := map[string]string{}
	order := []string{}
	current := ""
	for _, line := range splitLines(output) {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && current != "" {
			fields[current] = fields[current] + "\n" + line
			continue
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		current = strings.TrimSpace(key)
		if _, seen := fields[current]; !seen {
			order = append(order, current)
		}
		fields[current] = strings.TrimSpace(value)
	}
	return fields, order, nil
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	trimmed := strings.TrimRight(text, "\r\n")
	if trimmed == "" {
		return []string{""}
	}
	return strings.FieldsFunc(trimmed, func(r rune) bool { return r == '\n' || r == '\r' })
}

func DebFileName(deps Deps, deb string, runner ...RepositoryRunner) string {
	fields, _, err := ControlFields(deps, deb, runner...)
	if err != nil {
		return baseNameOf(deb)
	}
	pkg, version, arch := fields["Package"], fields["Version"], fields["Architecture"]
	if pkg != "" && version != "" && arch != "" {
		return pkg + "_" + version + "_" + arch + ".deb"
	}
	return baseNameOf(deb)
}

func PoolPath(deb, component, name string) string {
	if name == "" {
		name = baseNameOf(deb)
	}
	pkg := strings.Split(name, "_")[0]
	first := ""
	if runes := []rune(pkg); len(runes) > 0 {
		first = string(runes[0])
	}
	bucket := "lib"
	if isASCIIAlnum(first) {
		bucket = strings.ToLower(first)
	}
	return "pool/" + component + "/" + bucket + "/" + name
}

func isASCIIAlnum(text string) bool {
	if text == "" {
		return false
	}
	for _, ch := range text {
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
			continue
		}
		return false
	}
	return true
}

func PackagesEntry(deps Deps, deb, component string, runner ...RepositoryRunner) (string, error) {
	fields, order, err := ControlFields(deps, deb, runner...)
	if err != nil {
		return "", err
	}
	for _, required := range []string{"Package", "Version", "Architecture"} {
		if fields[required] == "" {
			return "", newRepoError("%s 的 control 里缺 %s（不像一个 .deb）",
				baseNameOf(deb), required)
		}
	}
	ordered := append([]string{}, order...)
	setField := func(key, value string) {
		if _, present := fields[key]; !present {
			ordered = append(ordered, key)
		}
		fields[key] = value
	}
	setField("Filename", PoolPath(deb, component, DebFileName(deps, deb, runner...)))
	size, _ := deps.FS.StatSize(deb)
	setField("Size", itoa(size))
	digest, hashErr := SHA256Of(deps, deb)
	if hashErr != nil {
		return "", hashErr
	}
	setField("SHA256", digest)
	if fields["Section"] == "" {
		setField("Section", "utils")
	}
	if fields["Priority"] == "" {
		setField("Priority", "optional")
	}
	lines := []string{}
	for _, key := range ordered {
		parts := splitLines(fields[key])
		if len(parts) == 0 {
			parts = []string{""}
		}
		lines = append(lines, key+": "+parts[0])
		for _, part := range parts[1:] {
			if strings.HasPrefix(part, " ") || strings.HasPrefix(part, "\t") {
				lines = append(lines, part)
				continue
			}
			lines = append(lines, " "+part)
		}
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func GuessArch(deps Deps, debs []string, runner ...RepositoryRunner) (string, error) {
	archs := map[string]bool{}
	for _, deb := range debs {
		fields, _, err := ControlFields(deps, deb, runner...)
		if err != nil {
			return "", err
		}
		archs[fields["Architecture"]] = true
	}
	delete(archs, "")
	if len(archs) == 0 {
		return "", nil
	}
	if len(archs) > 1 {
		return "", newRepoError("一个仓库只放一种架构的包，收到：%s（分架构要各自建一份仓库）",
			pyList(sortedKeysOf(archs)))
	}
	for key := range archs {
		return key, nil
	}
	return "", nil
}

func ReleaseText(suite, component, arch string, hashes *pyjson.Object,
	origin, label, description string) string {
	lines := []string{
		"Origin: " + origin,
		"Label: " + label,
		"Suite: " + suite,
		"Codename: " + suite,
		"Architectures: " + arch,
		"Components: " + component,
		"Description: " + description,
		"Date: " + timePlaceholder,
		"Acquire-By-Hash: no",
		"NotAutomatic: no",
	}
	for _, algo := range []string{"MD5Sum", "SHA1", "SHA256", "SHA512"} {
		names := sortedKeys(hashes)
		entries := []string{}
		for _, name := range names {
			digests := objOf(mustGet(hashes, name))
			if pyStr(digests, algo) == "" {
				continue
			}
			entries = append(entries, name)
		}
		if len(entries) == 0 {
			continue
		}
		lines = append(lines, algo+":")
		for _, name := range entries {
			digests := objOf(mustGet(hashes, name))
			size := pyInt(digests, "size")
			lines = append(lines, " "+pyStr(digests, algo)+" "+
				rightAlign(itoa(size), 16)+" "+name)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

const timePlaceholder = "\x00DATE\x00"

// ReleaseTextWithDate 是 `ReleaseText` 的生产版本：把日期占位符换成真值。
func ReleaseTextWithDate(deps Deps, suite, component, arch string, hashes *pyjson.Object,
	origin, label, description string) string {
	text := ReleaseText(suite, component, arch, hashes, origin, label, description)
	moment := deps.GMTime()
	stamp := deps.Strftime("%a, %d %b %Y %H:%M:%S +0000", moment)
	return strings.Replace(text, timePlaceholder, stamp, 1)
}

func rightAlign(text string, width int) string {
	if len(text) >= width {
		return text
	}
	return strings.Repeat(" ", width-len(text)) + text
}

func CleanIndex(output string) string {
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	blocks := []string{}
	for _, block := range strings.Split(normalized, "\n\n") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		blocks = append(blocks, block)
	}
	kept := []string{}
	for _, block := range blocks {
		trimmed := strings.Trim(block, "\n")
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "Package:") {
				kept = append(kept, trimmed)
				break
			}
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n\n") + "\n"
}

type RepoOptions struct {
	Suite       string
	Component   string
	Origin      string
	Label       string
	Description string
	Clean       bool
	HasClean    bool
	Runner      RepositoryRunner
}

func DefaultRepoOptions() RepoOptions {
	return RepoOptions{Suite: DefaultSuite, Component: DefaultComponent,
		Origin: DefaultOrigin, Label: DefaultLabel, Description: DefaultDescription,
		Clean: true}
}

func BuildRepo(deps Deps, debPaths []string, outDir string, opts RepoOptions) (*RepoResult, error) {
	if len(debPaths) == 0 {
		return nil, newRepoError("至少要给一个 .deb")
	}
	debs := make([]string, 0, len(debPaths))
	for _, item := range debPaths {
		absolute := absPath(configExpandUser(item))
		if !deps.FS.IsFile(absolute) {
			return nil, newRepoError("找不到包：%s", absolute)
		}
		debs = append(debs, absolute)
	}
	out := absPath(configExpandUser(outDir))
	if opts.Clean {
		for _, stale := range []string{"pool", "dists"} {
			if err := deps.FS.RemoveAll(joinPath(out, stale)); err != nil {
				if IsGateClosed(err) {
					return nil, err
				}
				return nil, err
			}
		}
	}
	if err := deps.FS.MkdirAll(out); err != nil {
		if IsGateClosed(err) {
			return nil, err
		}
		return nil, err
	}

	runner := opts.Runner
	arch, err := GuessArch(deps, debs, runner)
	if err != nil {
		return nil, err
	}
	indexDir := joinPath(out, "dists", opts.Suite, opts.Component, "binary-"+arch)
	if err := deps.FS.MkdirAll(indexDir); err != nil {
		return nil, err
	}
	poolNames := map[string]string{}
	for _, deb := range debs {
		poolNames[deb] = DebFileName(deps, deb, runner)
		target := joinPath(out, PoolPath(deb, opts.Component, poolNames[deb]))
		if err := deps.FS.MkdirAll(parentOf(target)); err != nil {
			return nil, err
		}
		if absPath(target) == deb {
			continue
		}
		if err := deps.FS.CopyFile(deb, target); err != nil {
			return nil, err
		}
	}

	scan := FindTool(deps, "dpkg-scanpackages")
	indexPath := joinPath(indexDir, "Packages")
	usedScanner := "内置生成"
	if scan != "" {
		argv := []string{scan, "-m", "pool", "/dev/null"}
		code, text, runErr := runRepoCommand(deps, runner, argv,
			runOptionsFor(runner, 0, out))
		if runErr != nil {
			return nil, runErr
		}
		indexBody := CleanIndex(text)
		if code != 0 || indexBody == "" {
			return nil, newRepoError("dpkg-scanpackages 失败（退出码 %d）：%s",
				code, pytext.TruncateRunes(strings.TrimSpace(text), 300))
		}
		if err := deps.FS.WriteText(indexPath, indexBody); err != nil {
			return nil, err
		}
		usedScanner = "dpkg-scanpackages"
	} else {
		body := ""
		for _, deb := range debs {
			entry, entryErr := PackagesEntry(deps, deb, opts.Component, runner)
			if entryErr != nil {
				return nil, entryErr
			}
			body += entry
		}
		if err := deps.FS.WriteText(indexPath, body); err != nil {
			return nil, err
		}
	}

	raw, err := deps.FS.ReadBytes(indexPath)
	if err != nil {
		return nil, err
	}
	gzPath := joinPath(indexDir, "Packages.gz")
	compressed, gzErr := gzipBytes(raw)
	if gzErr != nil {
		return nil, gzErr
	}
	if _, err := deps.FS.Compress(gzPath, compressed); err != nil {
		return nil, err
	}
	if err := deps.FS.WriteBytes(gzPath, compressed); err != nil {
		return nil, err
	}

	indexName := opts.Component + "/binary-" + arch + "/Packages"
	gzName := opts.Component + "/binary-" + arch + "/Packages.gz"
	gzSize, _ := deps.FS.StatSize(gzPath)
	gzipSHA1, err := hashFileWith(deps, gzPath, sha1Hex)
	if err != nil {
		return nil, err
	}
	gzipSHA512, err := hashFileWith(deps, gzPath, sha512Hex)
	if err != nil {
		return nil, err
	}
	gzipMD5, err := hashFileWith(deps, gzPath, md5Hex)
	if err != nil {
		return nil, err
	}
	gzipSHA256, err := SHA256Of(deps, gzPath)
	if err != nil {
		return nil, err
	}
	hashes := pyjson.NewObjectFrom(
		pyjson.F(indexName, pyjson.NewObjectFrom(
			pyjson.F("size", int64(len(raw))),
			pyjson.F("SHA256", sha256Hex(raw)),
			pyjson.F("SHA1", sha1Hex(raw)),
			pyjson.F("SHA512", sha512Hex(raw)),
			pyjson.F("MD5Sum", md5Hex(raw)),
		)),
		pyjson.F(gzName, pyjson.NewObjectFrom(
			pyjson.F("size", gzSize),
			pyjson.F("SHA256", gzipSHA256),
			pyjson.F("SHA1", gzipSHA1),
			pyjson.F("SHA512", gzipSHA512),
			pyjson.F("MD5Sum", gzipMD5),
		)),
	)
	// `Release` 的时间戳由注入的时钟给（`gmtime` + `strftime` 两次调用都进契约）。
	release := joinPath(out, "dists", opts.Suite, "Release")
	releaseBody := ReleaseTextWithDate(deps, opts.Suite, opts.Component, arch, hashes,
		opts.Origin, opts.Label, opts.Description)
	if err := deps.FS.WriteText(release, releaseBody); err != nil {
		return nil, err
	}

	packageSet := map[string]bool{}
	for _, deb := range debs {
		fields, _, fieldErr := ControlFields(deps, deb, runner)
		if fieldErr != nil {
			return nil, fieldErr
		}
		packageSet[fields["Package"]] = true
	}
	versions := []string{}
	for _, deb := range debs {
		fields, _, fieldErr := ControlFields(deps, deb, runner)
		if fieldErr != nil {
			return nil, fieldErr
		}
		versions = append(versions, fields["Version"])
	}
	totalSize := int64(0)
	for _, deb := range debs {
		if size, present := deps.FS.StatSize(deb); present {
			totalSize += size
		}
	}
	result := &RepoResult{
		Path: out, Suite: opts.Suite, Component: opts.Component, Arch: arch,
		Packages: sortedKeysOf(packageSet),
		Versions: versions,
		SizeMB:   float64(totalSize) / 1048576.0,
	}
	readme := joinPath(out, "README.txt")
	if err := deps.FS.WriteText(readme, ReadmeText(result)); err != nil {
		return nil, err
	}
	result.Steps = []string{
		itoa(int64(len(debs))) + " 个包进 pool（" + arch + "）",
		"索引：" + relativeTo(indexPath, out) + "（" + usedScanner + "）",
		"Release：" + relativeTo(release, out) + "（未签名 —— 用 [trusted=yes]）",
		"用法：" + result.SourcesLine("https://example.com/deployfix/apt"),
	}
	return result, nil
}

func gzipBytes(raw []byte) ([]byte, error) {
	buffer := &byteBuffer{}
	writer, err := gzip.NewWriterLevel(buffer, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	writer.ModTime = timeUnixZero()
	writer.Name = ""
	writer.OS = 255 // Go 默认 255（未知）；这里显式写出来，免得将来变了没人知道
	if _, err := writer.Write(raw); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func ReadmeText(result *RepoResult) string {
	line := result.SourcesLine("https://example.com/deployfix/apt")
	return "DeployFix（妙手）APT 仓库\n" +
		"=========================\n" +
		"\n" +
		"这个目录就是一个静态 apt 源，扔到任何 HTTP 服务器（或 file:// 路径）上即可。\n" +
		"\n" +
		"客户端配置（Debian/Ubuntu）\n" +
		"---------------------------\n" +
		"    echo \"" + line + "\" \\\n" +
		"      | sudo tee /etc/apt/sources.list.d/deployfix.list\n" +
		"    sudo apt update\n" +
		"    sudo apt install deployfix\n" +
		"    # 之后升级就是发行版的老规矩：\n" +
		"    sudo apt update && sudo apt upgrade\n" +
		"\n" +
		"**为什么是 `[trusted=yes]`**：这个仓库**没有 GPG 签名**（项目决定暂缓签名，见 ADR-8b）。\n" +
		"`trusted=yes` 的含义是\"跳过签名校验\"，它**不影响索引哈希校验**\n" +
		"（`Packages` 与 `Release` 里的 SHA256 对不上，apt 照样报错）。\n" +
		"没有签名 = 传输完整性有保障、**来源真实性没有保障** —— 上线前必须补签名。\n" +
		"\n" +
		"内容\n" +
		"----\n" +
		"    包：" + strings.Join(result.Packages, ", ") + "（版本 " +
		strings.Join(result.Versions, ", ") + "，架构 " + result.Arch + "）\n" +
		"    索引：dists/" + result.Suite + "/" + result.Component + "/binary-" +
		result.Arch + "/Packages(.gz)\n" +
		"    元数据：dists/" + result.Suite + "/Release\n"
}

func InspectRepo(deps Deps, path string) *pyjson.Object {
	root := path
	out := pyjson.NewObjectFrom(
		pyjson.F("path", root),
		pyjson.F("exists", deps.FS.IsDir(root)),
		pyjson.F("indices", []any{}),
		pyjson.F("problems", []any{}),
	)
	if !deps.FS.IsDir(root) {
		return out
	}
	indices := []any{}
	for _, index := range deps.FS.Glob(root, "dists/*/*/binary-*/Packages") {
		data, err := deps.FS.ReadBytes(index)
		if err != nil {
			continue
		}
		size, _ := deps.FS.StatSize(index)
		indices = append(indices, pyjson.NewObjectFrom(
			pyjson.F("path", relativeTo(index, root)),
			pyjson.F("sha256", sha256Hex(data)),
			pyjson.F("size", size),
		))
	}
	out.Set("indices", indices)
	problems := []any{}
	for _, release := range deps.FS.Glob(root, "dists/*/Release") {
		text, err := deps.FS.ReadText(release)
		if err != nil {
			continue
		}
		out.Set("release", relativeTo(release, root))
		releaseDir := parentOf(release)
		out.Set("signed",
			deps.FS.IsFile(joinPath(releaseDir, "InRelease")) ||
				deps.FS.IsFile(joinPath(releaseDir, "Release.gpg")))
		for _, line := range strings.Split(text, "\n") {
			parts := strings.Fields(line)
			if len(parts) != 3 || len([]rune(parts[0])) != 64 {
				continue
			}
			digest, name := parts[0], parts[2]
			target := joinPath(releaseDir, name)
			if !deps.FS.IsFile(target) {
				problems = append(problems, "Release 提到 "+name+"，但文件不在")
				continue
			}
			actual, hashErr := SHA256Of(deps, target)
			if hashErr != nil || actual != digest {
				problems = append(problems, name+" 的 SHA256 与 Release 不符")
			}
		}
	}
	out.Set("problems", problems)
	return out
}

// ── 哈希族（apt 的四个算法）────────────────────────────────────────────────

func md5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func sha512Hex(data []byte) string {
	sum := sha512.Sum512(data)
	return hex.EncodeToString(sum[:])
}

func relativeTo(path, root string) string {
	target := hostpath.Str(path)
	base := hostpath.Str(root)
	prefix := strings.TrimRight(base, `/\`)
	if target == prefix {
		return ""
	}
	if strings.HasPrefix(target, prefix+"/") || strings.HasPrefix(target, prefix+`\`) {
		return hostpath.AsPosix(target[len(prefix)+1:])
	}
	return ""
}

// sprintf 把 `fmt.Sprintf` 收在一处（本文件只用来拼错误消息）。
func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

// timeUnixZero 是 gzip 头里那个 mtime（`mtime=0`）。
func timeUnixZero() time.Time { return time.Unix(0, 0) }

// byteBuffer 是 `bytes.Buffer` 的别名（产出 gzip 字节）。
type byteBuffer = bytes.Buffer

func roundToEvenDigits(value float64, digits int) float64 {
	scale := 1.0
	for index := 0; index < digits; index++ {
		scale *= 10
	}
	return roundHalfEven(value*scale) / scale
}

func pyList(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		quoted = append(quoted, "'"+item+"'")
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
