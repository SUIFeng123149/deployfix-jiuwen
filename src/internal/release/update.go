package release

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"

	"deployfix/src/internal/pyjson"
)

var versionPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)*`)

type CheckUpdateOptions struct {
	Current     string
	PlatformKey string
	TTLSeconds  float64
	HasTTL      bool
	Force       bool
	Timeout     float64
	Format      string
}

// DefaultCheckOptions 是"调用方什么都没给"时的默认值（`ttl_s=DEFAULT_TTL_S` / `timeout=3.0`）。
func DefaultCheckOptions() CheckUpdateOptions {
	return CheckUpdateOptions{TTLSeconds: DefaultTTLS, HasTTL: true, Timeout: 3.0}
}

func CheckUpdate(deps Deps, config *pyjson.Object, opts CheckUpdateOptions) (*UpdateInfo, error) {
	if !opts.HasTTL {
		opts.TTLSeconds = DefaultTTLS
	}
	if opts.Timeout == 0 {
		opts.Timeout = 3.0
	}
	current := opts.Current
	if current == "" {
		current = PackageVersion()
	}
	platformKey := opts.PlatformKey
	if platformKey == "" {
		platformKey = deps.PlatformKey()
	}
	if !IsEnabled(config) {
		return nil, nil
	}
	if GateClosedNetwork(deps.GateEnv) {
		return nil, ErrNetworkGateClosed
	}

	state := LastCheck(deps, config)
	now := deps.Time()
	if !opts.Force && opts.TTLSeconds > 0 &&
		(now-pyFloat(state, "checked_at")) < opts.TTLSeconds {
		cached := objOf(mustGet(state, "update"))
		if cached == nil {
			return nil, nil
		}
		return updateInfoFromDict(cached), nil
	}

	url := ManifestURL(config)
	raw, err := deps.HTTPGet(url, opts.Timeout)
	if err != nil {
		return nil, nil
	}
	obj, decodeErr := pyjson.DecodeObject([]byte(raw))
	if decodeErr != nil {
		return nil, nil
	}
	manifest := ManifestFromDict(obj)
	info := UpdateFromManifest(manifest, current, platformKey, opts.Format)

	payload := pyjson.NewObjectFrom(
		pyjson.F("checked_at", json.Number(pyFloatLiteral(now))),
		pyjson.F("manifest_url", url),
		pyjson.F("latest", manifest.Version),
		pyjson.F("formats", pyjson.AsList(manifest.AvailableFormats(platformKey))),
	)
	if info != nil {
		payload.Set("update", info.ToDict())
	} else {
		payload.Set("update", nil)
	}
	_ = writeState(deps, config, payload)
	return info, nil
}

func updateInfoFromDict(obj *pyjson.Object) *UpdateInfo {
	if obj == nil {
		return nil
	}
	return &UpdateInfo{
		Current:   pyStr(obj, "current"),
		Available: pyStr(obj, "available"),
		Channel:   pyOrStr(pyStr(obj, "channel"), DefaultChannel),
		Platform:  pyStr(obj, "platform"),
		URL:       pyStr(obj, "url"),
		SHA256:    pyStr(obj, "sha256"),
		SizeBytes: pyInt(obj, "size_bytes"),
		Notes:     pyStr(obj, "notes"),
		Required:  pyBool(obj, "required"),
		Format:    pyStr(obj, "format"),
	}
}

func writeState(deps Deps, config *pyjson.Object, payload *pyjson.Object) error {
	path := StatePath(config)
	if err := deps.FS.MkdirAll(parentOf(path)); err != nil {
		if IsGateClosed(err) {
			return err
		}
		return nil
	}
	text, err := pyjsonIndent2(payload)
	if err != nil {
		return nil
	}
	if err := deps.FS.WriteText(path, text); err != nil {
		if IsGateClosed(err) {
			return err
		}
		return nil
	}
	return nil
}

func pyFloat(obj *pyjson.Object, key string) float64 {
	if obj == nil {
		return 0
	}
	value, present := obj.Get(key)
	if !present {
		return 0
	}
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
		return 0
	case string:
		return parseFloatOr0(typed)
	default:
		return float64(toInt(value))
	}
}

func pyBool(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	value, present := obj.Get(key)
	if !present {
		return false
	}
	flag, ok := value.(bool)
	return ok && flag
}

func DownloadPackage(deps Deps, info *UpdateInfo, outDir string, timeoutSeconds float64,
	fetcher func(url, target string, timeoutSeconds float64) error) (string, string) {
	if info == nil || info.URL == "" {
		return "", "更新信息里没有下载地址"
	}
	if timeoutSeconds == 0 {
		timeoutSeconds = 300.0
	}
	if GateClosedNetwork(deps.GateEnv) {
		return "", "下载未执行（闸门未开：" + EnvAllowNetwork + "=1）"
	}
	if GateClosedWrite(deps.GateEnv) {
		return "", "下载未执行（闸门未开：" + EnvAllowWrite + "=1）"
	}
	if err := deps.FS.MkdirAll(outDir); err != nil {
		if IsGateClosed(err) {
			return "", "下载未执行（闸门未开：" + gateEnvOf(err) + "=1）"
		}
		return "", "下载失败：" + deps.ErrorType(err) + ": " + err.Error()
	}
	name := packageNameFromURL(info.URL)
	if name == "" {
		name = "deployfix-client-" + info.Available + ".zip"
	}
	target := joinPath(outDir, name)
	download := fetcher
	if download == nil {
		download = deps.HTTPDownload
	}
	if err := download(info.URL, target, timeoutSeconds); err != nil {
		return "", "下载失败：" + deps.ErrorType(err) + ": " + err.Error()
	}
	ok, detail := VerifyPackage(deps, target, info.SHA256)
	if !ok {
		_ = deps.FS.Remove(target)
		return "", detail
	}
	return target, detail
}

// gateEnvOf 从闸门错误里取出环境变量名。
func gateEnvOf(err error) string {
	var typed GateClosedError
	if errors.As(err, &typed) {
		return typed.Env
	}
	return EnvAllowWrite
}

func packageNameFromURL(url string) string {
	trimmed := strings.TrimRight(url, "/")
	if trimmed == "" {
		return ""
	}
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

func InstallationForm(deps Deps, root string) string {
	if deps.Environ("APPIMAGE") != "" {
		return FormatAppImage
	}
	candidates := []string{}
	if root != "" {
		candidates = append(candidates, configExpandUser(root))
	} else {
		if running := RunningInstallRoot(deps); running != "" {
			candidates = append(candidates, running)
		}
		if fallback := deps.DefaultInstallRoot(); fallback != "" {
			candidates = append(candidates, fallback)
		}
	}
	for _, candidate := range candidates {
		if deps.FS.HasInstallManifest(candidate) {
			return FormatZip
		}
	}
	payloadExe := joinPath(DebPayloadDir, ArtifactDirName)
	if deps.FS.IsFile(payloadExe) {
		return FormatDeb
	}
	if DpkgHasPackage(deps, DebPackageName) {
		return FormatDeb
	}
	return ""
}

func DpkgHasPackage(deps Deps, name string) bool {
	return deps.DpkgHasPackage(name)
}

func dpkgHasPackagePrimitive(deps interface {
	Which(string) string
	Run([]string, RunOptions) (*RunResult, error)
}, name string) bool {
	dpkg := deps.Which("dpkg")
	if dpkg == "" {
		return false
	}
	result, err := deps.Run([]string{dpkg, "-s", name}, RunOptions{TimeoutSeconds: 10})
	if err != nil || result == nil {
		return false
	}
	return result.Code == 0 && strings.Contains(result.Stdout, "Status: install ok installed")
}

func RunningInstallRoot(deps Deps) string {
	seen := []string{}
	roots := deps.LookupInstallRoot([]string{deps.Executable(), deps.Argv0()}, deps.Environ)
	for _, absolute := range roots {
		seen = append(seen, parentsOf(absolute, 4)...)
	}
	for _, candidate := range seen {
		if deps.FS.IsFile(joinPath(candidate, InstallManifestName)) {
			return candidate
		}
	}
	return ""
}

func parentsOf(path string, limit int) []string {
	out := []string{}
	if strings.HasPrefix(path, "/") {
		current := path
		for index := 0; index < limit; index++ {
			trimmed := strings.TrimSuffix(current, "/")
			cut := strings.LastIndex(trimmed, "/")
			if cut < 0 {
				break
			}
			if cut == 0 {
				break
			}
			current = trimmed[:cut]
			out = append(out, current)
		}
		return out
	}
	// 相对路径：`pathlib` 给的是 `.`、`.`、…（同一条）。
	current := parentOf(path)
	for index := 0; index < limit; index++ {
		if current == "" {
			current = "."
		}
		out = append(out, current)
	}
	return out
}

// stageProbeTimeoutSeconds 是 `_stage_and_probe(package, runner, timeout=180)` 的默认值。
const stageProbeTimeoutSeconds = 180

type notExistError struct{ Path string }

func (e notExistError) Error() string {
	return "[Errno 2] No such file or directory: '" + e.Path + "'"
}

// Unwrap 让它同时是 `os.IsNotExist` 意义上的"不存在"（生产 `ErrorType` 归类靠它）。
func (e notExistError) Unwrap() error { return os.ErrNotExist }

func StageAndProbe(deps Deps, packagePath string, runner func([]string) string,
	timeoutSeconds int) (string, string, string) {
	if timeoutSeconds == 0 {
		timeoutSeconds = stageProbeTimeoutSeconds
	}
	staging := stagingDirFor(deps, packagePath)
	sourceIsDir := deps.FS.IsDir(packagePath)
	if err := deps.FS.MkdirTemp(staging); err != nil {
		if IsGateClosed(err) {
			return "", "", "更新包打不开：write gate closed"
		}
		return "", "", "更新包打不开：" + deps.ErrorType(err) + ": " + err.Error()
	}
	if err := unpackInto(deps, packagePath, sourceIsDir, staging); err != nil {
		_ = deps.FS.RemoveTemp(staging)
		return "", "", "更新包打不开：" + deps.ErrorType(err) + ": " + err.Error()
	}
	exe := FindArtifactExe(deps, staging)
	if exe == "" {
		_ = deps.FS.RemoveTemp(staging)
		return "", "", "更新包里没有可执行文件（不像客户端产物）"
	}
	argv := []string{exe, "version"}
	output := ""
	if runner != nil {
		output = runner(argv)
	} else {
		result, err := deps.Run(argv, RunOptions{TimeoutSeconds: timeoutSeconds})
		if err != nil {
			_ = deps.FS.RemoveTemp(staging)
			return "", "", "新产物跑不起来：" + deps.ErrorType(err) + ": " + err.Error()
		}
		output = result.Stdout + result.Stderr
	}
	matches := versionPattern.FindAllString(output, -1)
	version := ""
	if len(matches) > 0 {
		version = matches[len(matches)-1]
	}
	return staging, version, ""
}

func FindArtifactExe(deps Deps, root string) string {
	for _, candidate := range []string{
		joinPath(root, ArtifactDirName, ArtifactDirName+".exe"),
		joinPath(root, ArtifactDirName, ArtifactDirName),
		joinPath(root, ArtifactDirName+".exe"),
		joinPath(root, ArtifactDirName),
	} {
		if deps.FS.IsFile(candidate) {
			return candidate
		}
	}
	exeHits := deps.FS.Glob(root, "**/"+ArtifactDirName+".exe")
	sortStrings(exeHits)
	nameHits := deps.FS.Glob(root, "**/"+ArtifactDirName)
	sortStrings(nameHits)
	for _, item := range append(exeHits, nameHits...) {
		if deps.FS.IsFile(item) {
			return item
		}
	}
	return ""
}

func unpackInto(deps Deps, packagePath string, sourceIsDir bool, staging string) error {
	if sourceIsDir {
		destination := staging
		if LooksLikeArtifactDir(deps, packagePath) {
			destination = joinPath(staging, ArtifactDirName)
		}
		return copyTree(deps, packagePath, destination)
	}
	if err := deps.FS.ExtractZip(packagePath, staging); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return notExistError{Path: packagePath}
		}
		return err
	}
	return nil
}

func LooksLikeArtifactDir(deps Deps, path string) bool {
	for _, candidate := range []string{
		joinPath(path, ArtifactDirName+".exe"),
		joinPath(path, ArtifactDirName),
	} {
		if deps.FS.IsFile(candidate) {
			return true
		}
	}
	if deps.FS.IsDir(joinPath(path, "_internal")) {
		return true
	}
	return deps.FS.IsFile(joinPath(path, ClientBundleManifest))
}

func copyTree(deps Deps, source, target string) error {
	if err := deps.FS.MkdirAll(target); err != nil {
		return err
	}
	for _, pattern := range []string{"*", "*/*", "*/*/*", "*/*/*/*"} {
		for _, item := range deps.FS.Glob(source, pattern) {
			if deps.FS.IsDir(item) {
				if err := deps.FS.MkdirAll(joinPath(target, relOf(item, source))); err != nil {
					return err
				}
				continue
			}
			if !deps.FS.IsFile(item) {
				continue
			}
			destination := joinPath(target, relOf(item, source))
			if err := deps.FS.MkdirAll(parentOf(destination)); err != nil {
				return err
			}
			if err := deps.FS.CopyFile(item, destination); err != nil {
				return err
			}
		}
	}
	return nil
}

// relOf 取相对路径（`Path(p).relative_to(root)` 的宽松版：算不出就回本名）。
func relOf(path, root string) string {
	if relative := relativeTo(path, root); relative != "" {
		return relative
	}
	return baseNameOf(path)
}

func stagingDirFor(deps Deps, packagePath string) string {
	if packagePath == "" {
		return "deployfix-update-stage"
	}
	return joinPath(parentOf(packagePath), "deployfix-update-stage")
}

type NotMigratedError struct{ What string }

func (e *NotMigratedError) Error() string {
	return "这一步还没迁移到 Go：" + e.What + "（依赖 `internal/clientinstaller`，见 NotMigratedModules）"
}

// IsNotMigrated 认出"未迁移"这一类错误。
func IsNotMigrated(err error) bool {
	var typed *NotMigratedError
	return errors.As(err, &typed)
}
