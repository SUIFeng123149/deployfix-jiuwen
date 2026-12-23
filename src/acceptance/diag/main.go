// Command diag 是 **P1 第十一包的真机验收（下）：一键诊断包**（`internal/diag`）。
//
// 为什么必须真机：金标冻住了"包里每个文件的字节 + 缺席项 + 摘要文案"，但**冻不住装配** ——
// 「真读一个 0600 的 config.toml 时密钥真的被抹了吗」「真 SQLite 会话库里的 payload 会不会
// 原样进包」「写出来的 zip 里到底有没有密钥」「`--anonymize` 真的把用户名换成 <user> 了吗」
// 这四件事只有真机判 —— 诊断包是要**发给别人的**，漏一个密钥就是事故。
//
// 判据：
//  1. **真现场**：真配置文件（含真 `sk-` 值）+ 真日志（含非法 UTF-8 字节、含**回环 token 的
//     `?token=<hex>` 形态**）+ **真 SQLite 会话库**（payload/摘要里也有真密钥）→ `Collect()`；
//  2. **泄漏检查**：包内每个文件的文本里**不许出现**真 `sk-` 密钥（硬判据），也**不许出现**
//     引擎回环 token 的明文（本轨加固后从 `WARN` **翻成硬判据** —— 原先参考实现同源缺陷，
//     日志正文里的裸 token 不在任何防线内，当时如实报 `WARN` + 登记待办，不假装通过）；
//  3. **真写 zip**：文件真落盘、zip 真能打开、`manifest.json` 与包内条目一一对应，
//     并且**把 zip 解出来再扫一遍**（密钥/裸 token 不许在压缩包里复活）；
//  4. `--anonymize` 真机：真 SQLite 行里的用户名真的被换成 `<user>`；
//     `README.txt` 的 sha256 与参考实现常量一致。
//
// **判别性**：`acceptance/diag/probe` 是同一套现场 + 只问一件事的诊断器（把加固规则摘掉后
// 同一个 fixture 必须命中明文）—— 证明这里的中止判据真的在测东西。
//
// 用法：`diag-accept.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/diag"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/winhost"
)

// 真密钥（只活在这个进程的临时目录里，跑完随临时目录一起删）。
//
// `engineToken` 照**真形态**造：`secrets.token_hex(16)` 的产出是 32 位纯 hex，而回环 token
// 是通过 `client.ui_url()` 的 `?token=<token>` 作为**查询参数**进 URL 的，随后被 uvicorn 的
// access log 记进 `engine.log` —— 下面 `fixture()` 就按这条真路径铺现场。
// 这里用 `1144` 打头只为"一眼看出是假的"，绝不用真 token（铁律 6）。
const (
	secretKey     = "sk-accept0123456789abcdef"
	engineToken   = "engine-token-must-never-leak"
	loopbackToken = "1144778899aabbccddeeff0011223344"
	readmeSHA256  = "67ff2123cc2c57600a8e614e6cba70c9d07c7c071a899c4f4d5fe06ba5a7983d"
	// tailLimit 尾窗大小：要**够装下那两行 access log**（约 100 字节/行）。原来 300 字节时
	// 尾部窗口只剩最后两行，"包内扫一遍明文"这条判据就在窗口外空转 —— 实测踩到过
	// （`?token=` 那两行被截掉 ⇒ 断言看着绿，其实没测到东西）。1000 仍然小于整份日志，
	// 所以 5.2/5.3 的"真截断"判据照样成立。
	tailLimit = 1000
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== internal/diag · 一键诊断包（真机验收）==")
	fmt.Printf("  平台    : %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("  运行时  : %s\n\n", runtime.Version())

	root, err := os.MkdirTemp("", "df-accept-diag-")
	if err != nil {
		fmt.Println("FAIL  建临时目录失败:", err)
		return 1
	}
	defer os.RemoveAll(root)

	env := fixture(root)
	bundle := env.deps.Collect(diag.CollectOptions{Config: map[string]any{"port": 8760},
		Sessions: 20, LogTailBytes: tailLimit})

	checkCollect(env, bundle)
	checkNoSecrets(bundle)
	checkZip(env, bundle)
	checkAnonymize(env, bundle)
	checkTailBytes(env)
	checkConsole()

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// env 真现场：真配置文件、真日志（含非法 UTF-8）、真 SQLite 会话库（行里带用户名与密钥）。
type env struct {
	root   string
	home   string
	config string
	log    string
	db     string
	user   string
	deps   diag.Deps
}

func fixture(root string) *env {
	name := currentUser()
	// 数据目录路径里**故意带上真用户名** —— `--anonymize` 的判据要能真的看见它被换掉。
	home := filepath.Join(root, name, "home")
	configPath := filepath.Join(home, "config.toml")
	logPath := filepath.Join(home, "engine.log")
	dbPath := filepath.Join(home, "sessions.db")
	if err := os.MkdirAll(home, 0o777); err != nil {
		fmt.Println("FAIL  建目录失败:", err)
		os.Exit(1)
	}
	writeFile(configPath, "[llm]\napi_key = \""+secretKey+"\"\nport = 8760\n")
	// 日志：噪声（**要够多**，这样 `tailLimit=1000` 仍然小于整份日志 ⇒ 5.2/5.3 的"真截断"
	// 判据成立；同时尾部窗口还能整段装下那两行 access log）+ 键名式裸 token + **真形态**的
	// 回环 token（`?token=<32hex>`，照 `client.ui_url()` 拼出来的 URL 被 uvicorn access log
	// 记下的样子）+ 非法 UTF-8 字节 + 尾标记 —— 尾部窗口里几样都在。
	logText := strings.Repeat("noise-line\n", 120) + "engine token=" + engineToken + "\n" +
		`INFO:     127.0.0.1:5765 - "GET /?token=` + loopbackToken + ` HTTP/1.1" 200 OK` + "\n" +
		`INFO:     127.0.0.1:6001 - "GET /api/v1/remote/sessions/b1/events?token=` +
		loopbackToken + ` HTTP/1.1" 200 OK` + "\n" +
		"bad\xff\xfebytes\n" + "tail-marker\n"
	writeBytes(logPath, []byte(logText))

	// 真 SQLite：两条会话，project_root 里**带真用户名**、payload/摘要里**带真密钥**
	// （诊断包只该看到 list() 暴露的那几列，payload 里的密钥一个字都不该出现）。
	opened, err := store.Open(dbPath)
	if err != nil {
		fmt.Println("FAIL  开会话库失败:", err)
		os.Exit(1)
	}
	for index, id := range []string{"s1", "s2"} {
		projectRoot := filepath.Join(root, "home", name, fmt.Sprintf("proj%d", index+1))
		payload := map[string]any{"api_key": secretKey, "note": fmt.Sprintf("第 %d 条", index+1)}
		if err := opened.Create(id, projectRoot, "docker", payload); err != nil {
			fmt.Println("FAIL  造会话失败:", err)
			os.Exit(1)
		}
		if err := opened.SetSummary(id, "部署成功（摘要里也放一个 "+secretKey+"）"); err != nil {
			fmt.Println("FAIL  写摘要失败:", err)
			os.Exit(1)
		}
	}
	_ = opened.Close()

	executable, _ := os.Executable()
	deps := diag.System()
	deps.Environ = func() map[string]string {
		return map[string]string{"DEPLOYFIX_HOME": home, "LOCALAPPDATA": filepath.Join(root, "local")}
	}
	deps.Now = time.Now
	deps.Version = "0.0.0-accept"
	deps.RuntimeVersion = strings.TrimPrefix(runtime.Version(), "go")
	deps.Platform = runtime.GOOS + "-" + runtime.GOARCH
	deps.PlatformSystem = runtime.GOOS
	deps.PlatformRelease = "accept"
	deps.Executable = executable
	deps.Username = name
	deps.AppDir = func() string { return home }
	deps.ConfigPath = func() string { return configPath }
	deps.EngineLogPath = func() string { return logPath }
	// 引擎没在跑（真话：没有 engine.json）→ 包里的 engine.json 应当是"缺席 + 原因"。
	deps.EngineInfo = nil
	// 这几个包还没迁移（P1 收尾 / P2）：如实在包里报"未接线"，**绝不假装**。
	deps.BuildCaps = nil
	deps.ListToolchains = nil
	deps.RunSelfcheck = nil
	// 控制台状态走**真 `internal/winhost`**（P1 出口轮已把 `console_state` 搬进去，
	// 原来临时放在本程序里的那段 Win32 探针已删）。
	deps.ConsoleState = func() any { return winhost.ConsoleState(winhost.System()) }
	// 会话摘要走**真 SQLite**（这也是要验收的装配点）。
	deps.ListSessions = func(limit int) (any, error) {
		opened, err := store.Open(dbPath)
		if err != nil {
			return nil, err
		}
		defer opened.Close()
		rows, err := opened.List(limit)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, row)
		}
		return out, nil
	}
	return &env{root: root, home: home, config: configPath, log: logPath, db: dbPath,
		user: name, deps: deps}
}

func checkCollect(env *env, bundle *diag.Bundle) {
	text := func(name string) string { return string(bundle.Files[name]) }
	check("1.1 真读真配：config.redacted.toml 在包里", len(bundle.Files["config.redacted.toml"]) > 0,
		fmt.Sprintf("files=%d", len(bundle.Files)))
	check("1.2 配置里的密钥被抹成 ***（真文件、真读取）",
		strings.Contains(text("config.redacted.toml"), `api_key = "***"`) &&
			!strings.Contains(text("config.redacted.toml"), secretKey),
		text("config.redacted.toml"))
	sessions := text("sessions.json")
	check("1.3 真 SQLite 会话摘要进了包（两条、带真 project_root）",
		strings.Contains(sessions, `"s1"`) && strings.Contains(sessions, `"s2"`) &&
			strings.Contains(sessions, env.user),
		sessions)
	check("1.4 会话 payload / 摘要里的密钥一个字都没进包",
		!strings.Contains(sessions, "api_key") && !strings.Contains(sessions, secretKey) &&
			!strings.Contains(sessions, "摘要"),
		sessions)

	meta := bundle.Meta
	check("1.5 meta.json 的 home == 真数据目录", metaGet(meta, "home") == env.home,
		fmt.Sprintf("home=%v", metaGet(meta, "home")))
	check("1.6 sessions_limit / log_tail_bytes 传参生效",
		fmt.Sprint(metaGet(meta, "sessions_limit")) == "20" &&
			fmt.Sprint(metaGet(meta, "log_tail_bytes")) == fmt.Sprint(tailLimit),
		fmt.Sprintf("sessions_limit=%v log_tail_bytes=%v", metaGet(meta, "sessions_limit"),
			metaGet(meta, "log_tail_bytes")))
	generated := fmt.Sprint(metaGet(meta, "generated_at"))
	stamp, err := time.Parse("2006-01-02T15:04:05Z", generated)
	check("1.7 generated_at 是真时钟（UTC，误差 < 5 分钟）",
		err == nil && time.Since(stamp) < 5*time.Minute,
		fmt.Sprintf("generated_at=%s err=%v", generated, err))
	check("1.8 真正的缺失项如实带原因",
		missingReason(bundle, "capabilities.json") != "" &&
			missingReason(bundle, "engine.json") != "" &&
			missingReason(bundle, "engine.log") == "" &&
			missingReason(bundle, "config.redacted.toml") == "",
		missingText(bundle))

	log := string(bundle.Files["engine.log"])
	// **反空转**：先把"带 token 的那两行真的落在尾部窗口里"钉死。否则一旦 tailLimit / 噪声行数
	// 调偏，那两行被截到窗口外 ⇒ 2.2/2.3 会**看着绿其实什么都没测**（本轨实测踩到过一次）。
	// 判据用"前缀 `token=` 在不在"（**不打**明文那一整串，免得把值写进日志里的判据）。
	check("1.9a 反空转：带 token 的 access 行进尾部窗口了（窗口内可见 `token=` 前缀）",
		strings.Contains(log, "token="), trimLogLine(log))
	check("1.9 真日志进了包且是尾部截断（含回环 token 那两行与坏字节）",
		strings.Contains(log, "省略前面") && strings.Contains(log, "token=***") &&
			strings.Contains(log, "tail-marker"), log)
	check("1.10 非法 UTF-8 被替换（不 panic、不留原字节）",
		strings.ContainsRune(log, '\uFFFD') && !strings.Contains(log, "bad\xff"), log)

	digest := sha256.Sum256(bundle.Files["README.txt"])
	check("1.11 README.txt 的 sha256 与参考实现一致",
		hex.EncodeToString(digest[:]) == readmeSHA256, hex.EncodeToString(digest[:]))
	check("1.12 Summary 文案与包内文件数一致",
		strings.HasPrefix(diag.Summary(bundle), fmt.Sprintf("%d 个文件", len(bundle.Files))),
		diag.Summary(bundle))
}

// checkNoSecrets 泄漏检查：把包内**所有**文本拼起来扫两遍 ——
//
//	① `sk-` 真密钥（配置里那份）：**硬判据**，出现一处就是事故；
//	② 引擎回环 token 的明文：**同样是硬判据**。
//
// ② 的来历（本轨唯一的行为改动）：参考实现的 `scrub()` 只认 `sk-`/`ghp_` 这类**值形态**与
// **键名式**行级脱敏，日志正文里 `?token=<32hex>` 的回环 token 不在任何防线内（`engine.json`
// 里的 token 是被显式 `pop` 掉的，那是另一条路）。参考实现那一侧的 `src/**` **一字未改**
// （与参考实现保持行为等价是迁移的底线），加固只加在 Go 侧并有登记：
// `testdata/golden/diag/allowed_differences.json` 的 `engine_log_url_token`。
// 所以这里从"如实报 WARN + 登记待办"**翻成硬判据**。
func checkNoSecrets(bundle *diag.Bundle) {
	keys, tokens := scanSecrets(bundle.Files)
	check("2.1 包内文本无 sk- 真密钥（配置里那份）", len(keys) == 0,
		fmt.Sprintf("扫描 %d 个文件，命中 %v", len(bundle.Files), keys))
	check("2.2 回环 token 的明文也没进包（日志正文里的 `?token=<hex>`）", len(tokens) == 0,
		fmt.Sprintf("扫描 %d 个文件，命中 %v", len(bundle.Files), tokens))
	log := string(bundle.Files["engine.log"])
	check("2.3 脱敏痕迹可见：`token=` 保留、值被换成 `***`",
		strings.Contains(log, "token=***") && !strings.Contains(log, "token="+loopbackToken),
		trimLogLine(log))
	check("2.4 键名式裸 token（`engine token=<值>`）不在防线内、如实照旧进包",
		strings.Contains(log, "engine token="+engineToken),
		"参考实现与 Go 都只按 `sk-`/`ghp_` 这类**前缀式**值形态抹；`engine token=<任意串>` "+
			"既无前缀、也不是 `token=` 后跟 hex 的那一档 ⇒ 两侧逐字一致地保留（**不是**本轨漏抹）")
}

// trimLogLine 从日志里挑出带 `token` 的那几行作证据（整份日志太长）。
func trimLogLine(log string) string {
	kept := []string{}
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "token") {
			kept = append(kept, strings.TrimSpace(line))
		}
	}
	return strings.Join(kept, " ／ ")
}

// scanSecrets 扫一遍包内文本：返回命中 `sk-` 密钥的文件、命中**回环 token 明文**的文件。
func scanSecrets(files map[string][]byte) ([]string, []string) {
	keys, tokens := []string{}, []string{}
	for file, payload := range files {
		body := string(payload)
		if strings.Contains(body, secretKey) {
			keys = append(keys, file)
		}
		if strings.Contains(body, loopbackToken) {
			tokens = append(tokens, file)
		}
	}
	return keys, tokens
}

func checkZip(env *env, bundle *diag.Bundle) {
	outDir := filepath.Join(env.root, "out")
	path, err := diag.WriteBundle(bundle, outDir, "", time.Now())
	if err != nil {
		check("3.1 真写 zip", false, err)
		return
	}
	info, statErr := os.Stat(path)
	check("3.1 真写 zip：文件真落盘", statErr == nil && info != nil && info.Size() > 0,
		fmt.Sprintf("path=%s size=%v err=%v", path, sizeOf(info), statErr))
	check("3.2 文件名是时间戳形态", regexp.MustCompile(
		`^deployfix-diag-\d{8}-\d{6}\.zip$`).MatchString(filepath.Base(path)), filepath.Base(path))

	reader, err := zip.OpenReader(path)
	if err != nil {
		check("3.3 zip 真能打开", false, err)
		return
	}
	defer reader.Close()
	names := []string{}
	zipped := map[string][]byte{}
	manifest := map[string]any{}
	for _, entry := range reader.File {
		names = append(names, entry.Name)
		handle, err := entry.Open()
		if err != nil {
			check("3.3 读 "+entry.Name, false, err)
			continue
		}
		raw, _ := io.ReadAll(handle)
		_ = handle.Close()
		zipped[entry.Name] = raw
		if entry.Name == "manifest.json" {
			if decoded, err := pyjson.Decode(raw); err == nil {
				if obj, ok := decoded.(*pyjson.Object); ok {
					manifest = objAsMap(obj)
				}
			}
		}
	}
	sort.Strings(names)
	check("3.3 zip 真能打开且条目齐", len(names) == len(bundle.Files)+1,
		fmt.Sprintf("条目=%d 包内文件=%d", len(names), len(bundle.Files)))
	keys, tokens := scanSecrets(zipped)
	check("3.4 解压后再扫一遍：sk- 密钥没有在压缩包里复活", len(keys) == 0,
		fmt.Sprintf("命中=%v", keys))
	check("3.4a 解压后回环 token 的明文也没复活", len(tokens) == 0,
		fmt.Sprintf("命中=%v", tokens))

	listed := []string{}
	if files, ok := manifest["files"].([]any); ok {
		for _, item := range files {
			listed = append(listed, fmt.Sprint(item))
		}
	}
	want := []string{}
	for name := range bundle.Files {
		want = append(want, name)
	}
	sort.Strings(want)
	check("3.5 manifest.files == 包内文件（排序后）", fmt.Sprint(listed) == fmt.Sprint(want),
		fmt.Sprintf("manifest=%v 实际=%v", listed, want))
	check("3.6 manifest.meta.deployfix == 版本",
		fmt.Sprint(mapOfAny(manifest["meta"])["deployfix"]) == "0.0.0-accept",
		fmt.Sprint(manifest["meta"]))
}

func checkAnonymize(env *env, plain *diag.Bundle) {
	check("4.1 不加 --anonymize：真 SQLite 行 / meta 里的用户名原样（如实）",
		strings.Contains(string(plain.Files["sessions.json"]), env.user) &&
			strings.Contains(fmt.Sprint(metaGet(plain.Meta, "home")), env.user),
		fmt.Sprintf("home=%v", metaGet(plain.Meta, "home")))

	anon := env.deps.Collect(diag.CollectOptions{Config: map[string]any{},
		Sessions: 20, LogTailBytes: tailLimit, Anonymize: true})
	sessions := string(anon.Files["sessions.json"])
	check("4.2 加 --anonymize：真 SQLite 行里的用户名被换成 <user>",
		strings.Contains(sessions, "<user>") && !strings.Contains(sessions, env.user),
		trimPaths(sessions))
	check("4.3 加 --anonymize：meta 里的路径也被换掉",
		strings.Contains(fmt.Sprint(metaGet(anon.Meta, "home")), "<user>") &&
			!strings.Contains(fmt.Sprint(metaGet(anon.Meta, "home")), env.user),
		fmt.Sprintf("home=%v", metaGet(anon.Meta, "home")))
	check("4.4 匿名化后照样不含密钥 / payload",
		!strings.Contains(sessions, secretKey) && !strings.Contains(sessions, "api_key"),
		trimPaths(sessions))
}

func checkTailBytes(env *env) {
	small := filepath.Join(env.root, "small.log")
	writeFile(small, "abc")
	text, err := diag.TailBytes(small, 200000)
	check("5.1 小文件不截断", err == nil && text == "abc", fmt.Sprintf("text=%q err=%v", text, err))
	text, err = diag.TailBytes(env.log, tailLimit)
	check("5.2 真文件截断：报出省略字节数（真算）",
		err == nil && strings.HasPrefix(text, "…（省略前面 "), text)
	if info, statErr := os.Stat(env.log); statErr == nil {
		check("5.3 省略的字节数 == 文件大小 - limit",
			strings.Contains(text, fmt.Sprintf("省略前面 %d 字节", info.Size()-tailLimit)),
			fmt.Sprintf("文件=%d 文案=%s", info.Size(), text))
	}
	// 参考实现的**真实怪癖**（金标 `collect/sessions_limit_and_tail` 钉住的正是它）：
	// `head = fh.read(200)` 会把文件指针推走，于是 `body = fh.read()` 是**这 200 字节之后**的
	// 剩余部分 —— 当 `limit <= 200` 时整个尾部窗口被 head 读走，包里只剩"截断点附近 80 字"预览。
	// 真机把它也钉一遍（免得有人"顺手修好"，那会同时改掉契约与金标）。
	quirk, err := diag.TailBytes(env.log, 120)
	check("5.4 limit<=200 时 body 为空（照抄参考实现，别顺手修）",
		err == nil && strings.HasSuffix(quirk, "…）\n") && !strings.Contains(quirk, "tail-marker"),
		fmt.Sprintf("尾部=%s", quirk[len(quirk)-20:]))
}

func checkConsole() {
	state := winhost.ConsoleState(winhost.System())
	platform := fmt.Sprint(objAsMap(state)["platform"])
	if runtime.GOOS == "windows" {
		check("6.1 Windows：真问了一次控制台状态（Win32 调用没崩）", platform == "nt",
			fmt.Sprint(state))
		return
	}
	check("6.1 非 Windows：platform=posix（与参考实现同口径）", platform == "posix",
		fmt.Sprint(state))
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func currentUser() string {
	if found, err := user.Current(); err == nil && found.Username != "" {
		name := found.Username
		if index := strings.LastIndexAny(name, `\/`); index >= 0 {
			name = name[index+1:]
		}
		return name
	}
	if name := os.Getenv("USERNAME"); name != "" {
		return name
	}
	return os.Getenv("USER")
}

func metaGet(meta *pyjson.Object, key string) any {
	if meta == nil {
		return nil
	}
	value, _ := meta.Get(key)
	return value
}

func missingReason(bundle *diag.Bundle, item string) string {
	for _, row := range bundle.Missing {
		if row["item"] == item {
			return row["reason"]
		}
	}
	return ""
}

func missingText(bundle *diag.Bundle) string {
	parts := []string{}
	for _, row := range bundle.Missing {
		parts = append(parts, row["item"]+"("+row["reason"]+")")
	}
	return strings.Join(parts, "；")
}

func objAsMap(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	for _, field := range obj.Fields() {
		switch item := field.Value.(type) {
		case *pyjson.Object:
			out[field.Key] = objAsMap(item)
		default:
			out[field.Key] = item
		}
	}
	return out
}

func mapOfAny(value any) map[string]any {
	if item, ok := value.(map[string]any); ok {
		return item
	}
	return map[string]any{}
}

func sizeOf(info os.FileInfo) int64 {
	if info == nil {
		return -1
	}
	return info.Size()
}

// trimPaths 只留路径片段（会话 JSON 很长，证据里没必要铺满）。
func trimPaths(text string) string {
	return trim(strings.ReplaceAll(text, `"`, ""))
}

func writeFile(path, text string) { writeBytes(path, []byte(text)) }

func writeBytes(path string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		fmt.Println("FAIL  建目录失败:", path, err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		fmt.Println("FAIL  写文件失败:", path, err)
		os.Exit(1)
	}
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

// 注：本程序原来有一个 `warn()`（不计入失败）。第 2.2 条从 `WARN` 翻成硬判据之后它没有
// 调用点了 —— 留着会变成 `unused`（lint 会红），所以删掉；要报"不算失败的观察"时再按
// PLAYBOOK §2.3 加回来。
func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 200 {
		return string([]rune(joined)[:200]) + "…"
	}
	return joined
}
