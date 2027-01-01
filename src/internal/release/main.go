package release

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// MainOptions 是 `RunMain` 里"由调用方决定"的那部分。
type MainOptions struct {
	LoadConfig           func() (*pyjson.Object, error)
	PackageVersionString string
}

func RunMain(deps Deps, args []string, out io.Writer, opts MainOptions) int {
	if len(args) == 0 {
		return cliUsageError(out, "release", "需要子命令：publish / check / verify")
	}
	switch args[0] {
	case "publish":
		return runReleasePublish(deps, args[1:], out)
	case "verify":
		return runReleaseVerify(deps, args[1:], out)
	case "check":
		return runReleaseCheck(deps, args[1:], out, opts)
	}
	return cliUsageError(out, "release", "未知子命令："+args[0])
}

func runReleasePublish(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseCLI(args,
		[]string{"--out", "--version", "--base-url", "--platform", "--channel", "--notes",
			"--min-version", "--file-count", "--format"},
		nil)
	if err != nil {
		return cliUsageError(out, "release publish", err.Error())
	}
	if len(parsed.rest) != 1 {
		return cliUsageError(out, "release publish", "需要一个位置参数：产物 zip")
	}
	options := DefaultPublishOptions()
	options.Channel = DefaultChannel
	options.Version = parsed.or("--version", "")
	options.BaseURL = parsed.or("--base-url", "")
	options.PlatformKey = parsed.or("--platform", "")
	options.Channel = parsed.or("--channel", DefaultChannel)
	options.Notes = parsed.or("--notes", "")
	options.MinVersion = parsed.or("--min-version", "")
	options.Format = parsed.or("--format", "")
	if raw, present := parsed.value("--file-count"); present {
		count, convErr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if convErr != nil {
			return cliUsageError(out, "release publish", "--file-count 不是整数："+raw)
		}
		options.FileCount = count
	}
	result, err := Publish(deps, parsed.rest[0], parsed.or("--out", "dist/artifacts/release"), options)
	if err != nil {
		fmt.Fprintln(out, "✗ "+err.Error())
		return 1
	}
	manifest := result.Manifest
	key := options.PlatformKey
	if key == "" {
		key = deps.PlatformKey()
	}
	releasedFormat := options.Format
	if releasedFormat == "" {
		releasedFormat = FormatOf(parsed.rest[0])
	}
	if releasedFormat == "" {
		releasedFormat = FormatZip
	}
	entry := publishEntryFor(manifest, key, releasedFormat)
	safePrint(out, "✓ 发布 "+manifest.Version+"（"+manifest.Channel+"）")
	size, _ := deps.FS.StatSize(result.TargetPath)
	safePrint(out, "  包："+result.TargetPath+"（"+formatMB(size)+" MB）")
	if entry != nil {
		safePrint(out, "  形态 "+releasedFormat+"｜平台 "+entry.Platform+
			"｜sha256 "+pytext.TruncateRunes(entry.SHA256, 16)+"…")
	} else {
		safePrint(out, "  形态 "+releasedFormat+"（清单里没找到条目？）")
	}
	formats := manifest.AvailableFormats(key)
	shown := "（无）"
	if len(formats) > 0 {
		shown = strings.Join(formats, "、")
	}
	safePrint(out, "  该平台现有形态："+shown)
	platforms := sortedKeys(manifest.Packages)
	safePrint(out, "  清单："+result.ManifestPath+"（含 "+strconv.Itoa(len(platforms))+" 个平台："+
		strings.Join(platforms, "、")+"）")
	safePrint(out, "  下一步：把整个发行目录放到 [update].manifest_url 指向的位置")
	return 0
}

func publishEntryFor(manifest *ReleaseManifest, key string, format string) *PackageEntry {
	if manifest == nil {
		return nil
	}
	if table := objOf(mustGet(manifest.Variants, key)); table != nil {
		if entry, present := table.Get(format); present {
			typed := relPackageEntry(entry)
			return &typed
		}
	}
	if entry, present := manifest.Packages.Get(key); present {
		typed := relPackageEntry(entry)
		return &typed
	}
	return nil
}

func relPackageEntry(value any) PackageEntry {
	switch typed := value.(type) {
	case PackageEntry:
		return typed
	case *PackageEntry:
		if typed != nil {
			return *typed
		}
	}
	return PackageEntry{}
}

func runReleaseVerify(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseCLI(args, []string{"--sha256"}, nil)
	if err != nil {
		return cliUsageError(out, "release verify", err.Error())
	}
	if len(parsed.rest) != 1 {
		return cliUsageError(out, "release verify", "需要一个位置参数：待校验文件")
	}
	expected, present := parsed.value("--sha256")
	if !present {
		return cliUsageError(out, "release verify", "缺少必填参数 --sha256")
	}
	ok, detail := VerifyPackage(deps, parsed.rest[0], expected)
	prefix := "✗ "
	if ok {
		prefix = "✓ "
	}
	safePrint(out, prefix+detail)
	if ok {
		return 0
	}
	return 1
}

func runReleaseCheck(deps Deps, args []string, out io.Writer, opts MainOptions) int {
	parsed, err := parseCLI(args, []string{"--current", "--platform", "--url", "--download-to"},
		[]string{"--force", "--json"})
	if err != nil {
		return cliUsageError(out, "release check", err.Error())
	}
	config := pyjson.NewObject()
	if opts.LoadConfig != nil {
		if loaded, loadErr := opts.LoadConfig(); loadErr == nil && loaded != nil {
			config = loaded
		}
	}
	if url, present := parsed.value("--url"); present {
		update := objOf(mustGet(config, "update"))
		if update == nil {
			update = pyjson.NewObject()
		}
		update.Set("manifest_url", url)
		update.Set("enabled", true)
		config.Set("update", update)
	}
	checkOptions := DefaultCheckOptions()
	checkOptions.Current = parsed.or("--current", "")
	if checkOptions.Current == "" {
		checkOptions.Current = opts.PackageVersionString
	}
	checkOptions.PlatformKey = parsed.or("--platform", "")
	checkOptions.Force = parsed.flag("--force")
	info, checkErr := CheckUpdate(deps, config, checkOptions)
	if checkErr != nil {
		fmt.Fprintln(out, "✗ "+checkErr.Error())
		return 1
	}
	if parsed.flag("--json") {
		payload := any(nil)
		if info != nil {
			payload = info.ToDict()
		}
		text, encodeErr := pyjsonIndent2(payload)
		if encodeErr != nil {
			fmt.Fprintln(out, "✗ "+encodeErr.Error())
			return 1
		}
		safePrint(out, text)
	} else if info != nil {
		safePrint(out, info.Summary())
	} else {
		url := ManifestURL(config)
		if url == "" {
			url = "（未配置）"
		}
		safePrint(out, "已是最新（或无更新源）："+url)
	}
	if target, present := parsed.value("--download-to"); present && info != nil {
		path, detail := DownloadPackage(deps, info, target, 300, nil)
		if path == "" {
			safePrint(out, "✗ "+detail)
			return 1
		}
		safePrint(out, "✓ 已下载并校验："+path)
	}
	return 0
}

// ── release_repo.main 的命令体 ──────────────────────────────────────────────

func RunMainRepo(deps Deps, args []string, out io.Writer) int {
	if len(args) == 0 {
		return cliUsageError(out, "release_repo", "需要子命令：build / inspect")
	}
	switch args[0] {
	case "build":
		return runRepoBuild(deps, args[1:], out)
	case "inspect":
		return runRepoInspect(deps, args[1:], out)
	}
	return cliUsageError(out, "release_repo", "未知子命令："+args[0])
}

func runRepoBuild(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseCLI(args, []string{"--out", "--suite", "--component"}, []string{"--json"})
	if err != nil {
		return cliUsageError(out, "release_repo build", err.Error())
	}
	if len(parsed.rest) == 0 {
		return cliUsageError(out, "release_repo build", "至少给一个 .deb")
	}
	options := DefaultRepoOptions()
	options.Suite = parsed.or("--suite", DefaultSuite)
	options.Component = parsed.or("--component", DefaultComponent)
	result, buildErr := BuildRepo(deps, parsed.rest, parsed.or("--out", "dist/artifacts/apt"), options)
	if buildErr != nil {
		fmt.Fprintln(out, "✗ "+buildErr.Error())
		return 1
	}
	if parsed.flag("--json") {
		text, encodeErr := pyjsonIndent2(result.ToDict(deps))
		if encodeErr != nil {
			fmt.Fprintln(out, "✗ "+encodeErr.Error())
			return 1
		}
		safePrint(out, text)
		return 0
	}
	safePrint(out, "OK 仓库："+result.Path)
	safePrint(out, "  包："+strings.Join(result.Packages, ", ")+" "+
		strings.Join(result.Versions, ", ")+"（"+result.Arch+"）｜"+
		formatMB1(result.SizeMB)+" MB")
	safePrint(out, "  客户端加源："+result.SourcesLine(""))
	safePrint(out, "  注意：**未签名** —— 所以要用 [trusted=yes]（见仓库里的 README.txt）")
	return 0
}

func runRepoInspect(deps Deps, args []string, out io.Writer) int {
	parsed, err := parseCLI(args, nil, nil)
	if err != nil {
		return cliUsageError(out, "release_repo inspect", err.Error())
	}
	if len(parsed.rest) != 1 {
		return cliUsageError(out, "release_repo inspect", "需要一个位置参数：仓库目录")
	}
	payload := InspectRepo(deps, parsed.rest[0])
	if !pyTruthy(mustGet(payload, "exists")) {
		safePrint(out, "x 找不到 "+parsed.rest[0])
		return 1
	}
	safePrint(out, "仓库："+pyStr(payload, "path"))
	for _, raw := range arrOf(mustGet(payload, "indices")) {
		index := objOf(raw)
		safePrint(out, "  索引 "+pyStr(index, "path")+"（"+strconv.FormatInt(pyInt(index, "size"), 10)+
			" 字节，sha256 "+pytext.TruncateRunes(pyStr(index, "sha256"), 12)+"…）")
	}
	safePrint(out, "  Release："+pyText(mustGet(payload, "release"))+"｜签名："+
		pyText(mustGet(payload, "signed")))
	problems := arrOf(mustGet(payload, "problems"))
	for _, problem := range problems {
		safePrint(out, "  ✗ "+pyText(problem))
	}
	if len(problems) > 0 {
		return 1
	}
	return 0
}

type cliArgs struct {
	values map[string]string
	flags  map[string]bool
	rest   []string
}

func parseCLI(args []string, valueFlags []string, boolFlags []string) (*cliArgs, error) {
	wants := map[string]bool{}
	for _, name := range valueFlags {
		wants[name] = true
	}
	switches := map[string]bool{}
	for _, name := range boolFlags {
		switches[name] = true
	}
	parsed := &cliArgs{values: map[string]string{}, flags: map[string]bool{}}
	index := 0
	for index < len(args) {
		token := args[index]
		index++
		if !strings.HasPrefix(token, "--") {
			parsed.rest = append(parsed.rest, token)
			continue
		}
		name, inline, hasInline := strings.Cut(token, "=")
		switch {
		case switches[name]:
			parsed.flags[name] = true
		case wants[name]:
			if hasInline {
				parsed.values[name] = inline
				continue
			}
			if index >= len(args) {
				return nil, fmt.Errorf("%s 需要一个值", name)
			}
			parsed.values[name] = args[index]
			index++
		default:
			return nil, fmt.Errorf("未知参数：%s", name)
		}
	}
	return parsed, nil
}

func (c *cliArgs) value(name string) (string, bool) {
	value, present := c.values[name]
	return value, present
}

func (c *cliArgs) or(name, fallback string) string {
	if value, present := c.values[name]; present {
		return value
	}
	return fallback
}

func (c *cliArgs) flag(name string) bool { return c.flags[name] }

// cliUsageError 是"参数不对"的统一出口（argparse 也是退出码 2）。
func cliUsageError(out io.Writer, command string, message string) int {
	fmt.Fprintln(out, "用法错误（"+command+"）："+message)
	return 2
}

func safePrint(out io.Writer, text string) { fmt.Fprintln(out, text) }

func formatMB1(value float64) string { return formatFloatFixed(value, 1) }

func arrOf(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}
