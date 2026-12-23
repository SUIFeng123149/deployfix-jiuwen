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

// 这一份是**apt 仓库**（参考实现 `release_repo.py` 440 行）：把 `.deb` 发布成
// **能用 apt 升级**的静态仓库。
//
//	<out>/pool/main/d/deployfix_0.38.0_amd64.deb      ← 包本体（按包名首字母分桶）
//	<out>/dists/stable/main/binary-amd64/Packages      ← 索引（dpkg-scanpackages 生成，权威）
//	<out>/dists/stable/main/binary-amd64/Packages.gz
//	<out>/dists/stable/Release                         ← 索引的哈希（**apt 会核这个**）
//	<out>/README.txt                                   ← sources.list 该写什么、为什么 trusted=yes
//
// **签名问题（如实说）**：项目没有签名密钥（ADR-8b），所以仓库是**未签名**的，
// 用户必须写 `[trusted=yes]`。这一点写进 README 与输出里，**不装作"仓库能用了"**。
// 但 **索引哈希仍然会校验**：`trusted=yes` 只跳过 GPG，`Packages` 与 `Release` 里的哈希
// 照样对不上就报错（`InspectRepo` 与真机验收都验这条）。

// RepoRunTimeoutSeconds 是 apt 那两处子进程的默认超时
// （`release_repo._run(argv, runner=None, timeout=300)` —— 参考实现的默认值）。
const RepoRunTimeoutSeconds = 300

// RepositoryRunner 复刻参考实现那几处 `runner=` 参数（`_run(argv, runner=runner)`）。
//
// **为什么要有它**：参考实现把每一处子进程都写成"可注入"的两条路 ——
// `runner is not None` 走注入的 runner（**不传 cwd、超时取 `_run` 的默认 300**），
// 否则走 `subprocess.run(..., cwd=str(out), timeout=None)`（`build_repo` 的扫描那一处
// **真的没传 timeout**）。两条路在 `calls` 里是**两种形状**（`cwd` 与 `timeout` 不同），
// 而金标把两种都冻住了 ⇒ Go 侧必须把这条缝照搬，不能合成一条
// （§10.4 第 138 条：参考实现里的"函数参数"与"模块级原语"是两条缝）。
//
// 生产装配不传它（`nil`）→ 走 `deps.Run`（挂子进程闸门）。金标不传它 →
// 走同一处。只有"想让这一步不起子进程"的调用方（验收程序）会传。
type RepositoryRunner func(argv []string) (int, string)

// runOptionsFor 复刻 `_run(argv, runner=…)` / `subprocess.run(..., cwd=…)` 这两个分支
// 在 `calls` 里留下的形状。
//
//	runner != nil → `timeout = RepoRunTimeoutSeconds`、`cwd = None`（`_run` 的默认）
//	runner == nil → `timeout = seconds`、`cwd = directory`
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

// hashFileWith 复刻 `hashlib.sha1(gz_path.read_bytes())` 这一类"读一次 + 算一种哈希"：
// 读的那一次**进 `calls`**（与参考实现同一行记账），哈希本身是纯计算。
func hashFileWith(deps Deps, path string, digest func([]byte) string) (string, error) {
	data, err := deps.FS.ReadBytes(path)
	if err != nil {
		return "", err
	}
	return digest(data), nil
}

// firstRunner 取可选 runner 的第一个（Python 的 `runner=None` 默认值）。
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

// IsRepoError 认出"建仓库失败"这一类错误（金标只冻类名，实机验收看文案）。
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

// Ok 复刻 `RepoResult.ok`：路径是目录**且**至少有一个包。
func (r *RepoResult) Ok(deps Deps) bool {
	return deps.FS.IsDir(r.Path) && len(r.Packages) > 0
}

// SourcesLine 复刻 `RepoResult.sources_line(base="")`（**用户会复制进
// `/etc/apt/sources.list.d/`** —— 逐字是契约）。
func (r *RepoResult) SourcesLine(base string) string {
	where := base
	if where == "" {
		where = r.Path
	}
	return "deb [trusted=yes] " + where + " " + r.Suite + " " + r.Component
}

// ToDict 复刻 `RepoResult.to_dict()`（键序固定；`size_mb` 保留一位小数）。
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

// roundOneDecimal 复刻 `round(x, 1)`（**半偶舍入**，与 Python 一致）。
func roundOneDecimal(value float64) float64 { return roundToEvenDigits(value, 1) }

// FindTool 复刻 `find_tool(name)` = `shutil.which(name)`。
func FindTool(deps Deps, name string) string { return deps.Which(name) }

// ControlFields 复刻 `control_fields(deb)`：读一个 `.deb` 的 control 字段（`dpkg-deb -f`）。
//
// 解析规则（真机撞出来的）：
//
//   - **续行**：以空格 / 制表符开头的行接在当前字段后面（`Description` 常见）；
//   - 没有冒号的行**跳过**（`if not _: continue`）—— 注意 `partition(":")` 在**没有冒号**时
//     返回 `(line, "", "")`，所以 `not _` 就是"没有冒号"；
//   - 键与值都 `strip()`。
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

// splitLines 复刻 `str.splitlines()`（**末尾的换行不产生空行**）。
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

// DebFileName 复刻 `deb_file_name(deb)`：包在仓库里的**规范文件名**
// `"<Package>_<Version>_<Architecture>.deb"`。
//
// v0.56.44 起交付物叫 `deployfix-client-linux-x86_64-<版本>.deb`（我们自己的命名标准），
// 但 **apt 仓库内部的 pool 是 dpkg/apt 的地盘**：那里按 Debian 惯例放。所以进 pool 时
// 按 control 字段**改名**（交付物本身不动）。control 读不出来就退回原文件名，
// 让后续步骤去报真正的错。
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

// PoolPath 复刻 `pool_path(deb, component, name="")`：apt 惯例
// `pool/<组件>/<包名首字母>/<文件名>`。
//
// 分桶规则：`package[:1].lower()` 是字母数字就用它，否则 `"lib"`。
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

// isASCIIAlnum 复刻 `str.isalnum()` 的 ASCII 子集（**空串 → false**）。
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

// PackagesEntry 复刻 `packages_entry(deb, component, runner=None)`：
// 一条 `Packages` 记录 = control 字段 + `Filename` / `Size` / `SHA256`。
//
// 三处细节：
//
//  1. **字段顺序 = control 里的出现顺序**，然后 append `Filename`（`fields["Filename"] = ...`）；
//  2. `Section` / `Priority` 用 `setdefault`（control 里有就不覆盖）；
//  3. 多行值（`Description`）的第一行走 `Key: value`，其余行**没有前导空格就补一个**
//     （`part if part.startswith((" ", "\t")) else f" {part}"`）。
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

// GuessArch 复刻 `guess_arch(debs)`：仓库的架构（取所有包的**交集**；
// 不同架构要分目录，这里只支持单一架构）。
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

// ReleaseText 复刻 `release_text(...)`：`dists/<suite>/Release`（索引文件的哈希）。
//
// `hashes` 形如 `{"Packages": {"SHA256": …, "MD5Sum": …, "size": …}, "Packages.gz": {...}}`，
// 路径**相对 `dists/<suite>/`**。
//
// **两个必须踩对的格式点**（真机 + 真 apt 挖出来的，第一版就是错的）：
//
//  1. 哈希段**紧跟在字段后面，中间不能有空行** —— 空行会终止 apt 的 tag 段，
//     于是它读不到任何哈希，只丢一句 `W: No Hash entry in Release file`，
//     **然后完全不校验索引**（篡改索引也不报错）；
//  2. **四个算法都给**（MD5Sum/SHA1/SHA256/SHA512）—— 与 `apt-ftparchive release` 的产物一致。
//
// 哈希行的宽度：`f" {digest} {size:>16} {name}"`（**size 右对齐到 16 列**）。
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

// timePlaceholder 是 `Release: Date` 的位置（真值由 `BuildRepo` 通过 `Strftime` 填进去 ——
// 把"哪一行是时间"与"时间怎么格式化"分开，免得测试要么冻时钟要么放宽断言）。
const timePlaceholder = "\x00DATE\x00"

// ReleaseTextWithDate 是 `ReleaseText` 的生产版本：把日期占位符换成真值。
func ReleaseTextWithDate(deps Deps, suite, component, arch string, hashes *pyjson.Object,
	origin, label, description string) string {
	text := ReleaseText(suite, component, arch, hashes, origin, label, description)
	moment := deps.GMTime()
	stamp := deps.Strftime("%a, %d %b %Y %H:%M:%S +0000", moment)
	return strings.Replace(text, timePlaceholder, stamp, 1)
}

// rightAlign 复刻 f-string 的 `{x:>16}`（**超长不截断** —— Python 的 `>` 只补不切）。
func rightAlign(text string, width int) string {
	if len(text) >= width {
		return text
	}
	return strings.Repeat(" ", width-len(text)) + text
}

// CleanIndex 复刻 `clean_index(output)`：只保留真正的**包段落**。
//
// **真机撞出来的**：`dpkg-scanpackages` 会把 `warning:` / `info:` 这类诊断信息写到
// **stdout**（不是 stderr），混进索引里 apt 会直接拒绝整个源：
// `E: Encountered a section with no Package: header`。
// 所以按空行切段，只留含 `Package:` 的段。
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

// RepoOptions 是 `build_repo` 的可选参数（**默认值就是参考实现的默认值**）。
type RepoOptions struct {
	Suite       string
	Component   string
	Origin      string
	Label       string
	Description string
	Clean       bool
	HasClean    bool
	// Runner 复刻 `build_repo(..., runner=None)`：非 nil 时每一步子进程都走它
	// （不传 cwd、超时取 `_run` 的默认值）；nil 时走 `deps.Run`（挂子进程闸门）。
	Runner RepositoryRunner
}

// DefaultRepoOptions 是"调用方什么都没给"时的默认值 —— **逐项就是参考实现的默认参数**。
//
// `clean` 的参考默认值是 `True`（`build_repo(..., clean: bool = True)`）：
// 金标那三条 `build_repo_*` 的 `calls` 从 `rmtree pool` / `rmtree dists` 开始就是它。
// 少一个默认 `true` 的话，`opts.Clean` 的零值会让 `go build` 路径**悄悄不清旧索引**
// （幂等性当场破：同一个目录重复建会留旧索引 —— 参考实现明确要清）。
func DefaultRepoOptions() RepoOptions {
	return RepoOptions{Suite: DefaultSuite, Component: DefaultComponent,
		Origin: DefaultOrigin, Label: DefaultLabel, Description: DefaultDescription,
		Clean: true}
}

// BuildRepo 复刻 `build_repo(deb_paths, out_dir, ...)`：
// 拷贝 `.deb` → 生成 `Packages`（优先 `dpkg-scanpackages`）→ `Packages.gz` → `Release`。
//
// 幂等：同一个目录重复建不会留旧索引（`clean=True` 时先清掉 `pool/` 与 `dists/`）。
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
		// 参考实现这一处的实参是 `deb_file_name(deb)` —— **再读一次 control**
		// （`guess_arch` 那次不复用），所以这里也照读一次。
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
		// 参考实现里 `dpkg-scanpackages` 有**两条**路（`runner is not None` vs 真
		// `subprocess.run`），两侧在 `calls` 里是两种形状：
		//
		//	runner  → `_run(argv, runner=runner)`：`timeout=300`、**cwd=None**
		//	真子进程 → `subprocess.run(argv, …, cwd=str(out), check=False)`：**不传 timeout**
		//
		// **cwd 不能省**：它写出来的 `Filename` 是相对当前目录的路径，不给 cwd 就会得到
		// 一条**错的索引**（而那个错法在"用内置生成器"的机器上完全看不出来）。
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
	// **记账顺序照参考实现**：`open("wb")` → `gzip.GzipFile(...)` → 把压缩字节写进去
	// → `stat` → `sha1(read_bytes())` → `sha512(read_bytes())` → `md5(read_bytes())`
	// → `sha256_file(...)`（内部也是读一次）。
	//
	// 参考实现那四条哈希**各读一次同一个文件**（`sha256_file` 内部分块读，对一个文件
	// 就是一行记账）—— 内容当然一样；但 `calls` 是契约的一半（"按什么顺序问了什么"），
	// 所以 Go 侧照抄"读四次"，而不是"读一次四条共用"
	// （§10.4 第 146 条的反面：能照抄的调用序一律照抄）。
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
	// **`stat` 在四次读之前**：参考实现把它放在 `Release:` 那个字典字面量的
	// `"size": gz_path.stat().st_size` 里，而四条哈希在它后面的 `SHA1/SHA512/MD5Sum`
	// 与最底下的 `"SHA256": sha256_file(gz_path)` 里 —— 逐字照抄这个次序。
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
	// `sha256_file(gz_path)` = 读一次 + 内容哈希 —— 走 `SHA256Of`（**生产那一份**）。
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

	// 参考实现这里是**三次独立的 `control_fields(deb)`**（`{... for deb in debs}` 两次 +
	// 最后那个 `sum(deb.stat().st_size ...)` 一次）—— 每次调用都真的再起一次
	// `dpkg-deb -f`，所以 `calls` 里看得到**三对** `which`/`run`。
	// 复用同一个 `fields` 会少两对（金标 `build_repo_*` 实测抓到），所以这里照抄。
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

// gzipBytes 复刻 `gzip.GzipFile(filename="", mode="wb", mtime=0)`（**mtime=0** ——
// 字节确定性靠它：同内容两次压缩必须产出同样的字节）。
//
// **压缩级别 = 9**：参考实现的假 gzip 走 `zlib.compressobj(9, …)`，真实现走
// CPython `gzip` 的默认级别 9 —— 两侧都是 9，所以这里也必须是 `BestCompression`
// （默认的 6 会得到另一串字节，长度都不同）。
//
// **一处已知差异**：Go 的 `compress/flate` 与 zlib 在**同一级别、同一输入**下
// 仍会产出不同的 deflate 字节流（实测：768 字节输入 → zlib 296 字节 / Go 299 字节，
// 差异只在最后一个块的收尾编码）—— 那是压缩库的实现细节，**不是判据**
// （任何解压器都接受两者；gzip 头的 `mtime=0` 与 trailer 的 CRC/长度两侧一致）。
// 金标里受影响的 3 条 `build_repo_*` 登记在 `allowed_differences.json`。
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

// ReadmeText 复刻 `readme_text(result)`（**用户会读它，逐字是契约**）。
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

// InspectRepo 复刻 `inspect_repo(path)`：看仓库是否成形
// （索引存在、**Release 里的哈希与文件对得上**）。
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
			// **再读一次**：参考实现这里是 `sha256_file(target)`，与上面那次
			// `index.read_bytes()` 是两次独立的读 —— 记账形状（`calls`）也照它。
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

// relativeTo 复刻 `Path(p).relative_to(root)`（**不是** `os.path.relpath` ——
// 前缀不匹配时参考实现抛 `ValueError`，这里如实返回空串，由调用方看到"没算出来"）。
//
// **两侧先归一**（这一条是 P4 第十一块的 Windows 真机验收抓出来的）：`pathlib` 在
// Windows 上把 `/` 与 `\` 都当分隔符（`PureWindowsPath("C:/a/b").relative_to("C:\\a")`
// 得到 `b`），所以参考实现**从来不会**因为两边分隔符写法不同而算不出来。
// 本函数原来做的是**原始字符串**前缀匹配 ⇒ 只要调用方给的两个形态不同
// （`C:/x/stage/DeployFix/DeployFix` vs `C:\x\stage` —— `FindArtifactExe` 返回 posix、
// 调用方传宿主形态，就正好这样），Windows 上必然回空串：
// `_prepare_deferred_apply` 于是**永远**返回 None（"退出后自动替换"在 Windows 上整条失效，
// 用户只会看到"挪不动旧安装")。归一之后两种写法都认，且**POSIX 上一字不变**
// （`hostpath.Str` 在 POSIX 下是恒等）⇒ 已冻结的金标 `calls`/字节不受影响。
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

// roundToEvenDigits 复刻 Python 的 `round(x, digits)`（**半偶舍入**）。
func roundToEvenDigits(value float64, digits int) float64 {
	scale := 1.0
	for index := 0; index < digits; index++ {
		scale *= 10
	}
	return roundHalfEven(value*scale) / scale
}

// pyList 复刻 `str(list)`（**Python 的列表字面量**：`['a', 'b']`）——
// 只用于拼错误消息（`sorted(archs)` 会原样出现在文案里）。
func pyList(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		quoted = append(quoted, "'"+item+"'")
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
