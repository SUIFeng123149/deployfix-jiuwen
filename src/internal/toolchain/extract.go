package toolchain

import (
	"errors"
	"slices"
	"strings"
)

// 归档解包的**路径裁决** —— `_safe_extract_tar` / `_safe_extract_zip` 的等价物。
//
// 参考实现在 `tarfile` / `zipfile` 之上自己写了一遍"哪些条目能落盘"：
//
//	for member in getmembers():
//	    parts = Path(member.name).parts
//	    if member.name.startswith("/") or ".." in parts:
//	        raise RuntimeError(f"归档含非法路径: {member.name}")
//	    if strip:
//	        if len(parts) <= strip: continue
//	        member.name = str(Path(*parts[strip:]))
//	    tar.extract(member, dest)
//
// Go 侧把"裁决"（`SafePlan`：纯函数，金标 `extract` 组逐例冻住）与"读归档 + 落盘"（生产的
// `Extractor` 实现）**拆开**：这样 `install` 的调用序列与参考实现一样是
// `open` → 逐条 `extract`，而"非法路径 / strip 剥几层"这两条语义又真的是本包在跑。

// 归档里的一条（名字 + 内容 + 是不是目录）。
type ArchiveEntry struct {
	// Name = 归档里的原始条目名（tar 的 `member.name` / zip 的 `info.filename`）。
	Name string
	// Data = 条目内容（目录为空）。
	Data []byte
	// Dir = 目录条目（名字通常以 `/` 结尾）。
	Dir bool
}

// ErrArchiveMismatch 说明「按声明的归档类型解不开，文件本身其实是另一种」（v0.56.168）。
//
// 它是**可重试**的信号，不是失败结论：`installFrom` 认到它就用另一种方式再解一次。
// 为什么不让调用方事先猜：同一个 URL 在不同平台回的格式不同（go / dotnet），Adoptium 的
// 直链连扩展名都没有 —— 只有打开文件的那一刻才真的知道。
type ErrArchiveMismatch struct {
	// Actual 是实际认出来的类型（"zip" / "tar"）。
	Actual string
}

func (e ErrArchiveMismatch) Error() string {
	return "归档实际是 " + e.Actual + "，与声明的类型不符"
}

// ErrIllegalArchivePath 的文案前缀（参考实现是 `RuntimeError(f"归档含非法路径: {name}")`）。
const illegalArchivePathPrefix = "归档含非法路径: "

// SafePlan 复刻 `_safe_extract_*` 的**裁决**那一半：给一批条目名，返回"该落盘的条目"。
//
// 两条规则（**照抄，不许"顺手修好"**）：
//
//  1. 名字以 `/` 开头、或任一分量是 `..` → 报错（文案逐字：`归档含非法路径: <原名>`；
//     报错用的是**原始**名字，不是剥过的）；
//  2. `strip_components` 非 0 时，先剥掉前 N 层；**剥空了就跳过**这条（`len(parts) <= strip`）。
//     注意"先判非法、再剥层"的顺序 —— 剥完之后的相对性**不再**检查（照抄）。
//
// `Dir` 只用来决定落盘时建目录还是写文件；判定与它无关（参考实现按名字判断）。
func SafePlan(entries []ArchiveEntry, strip int) ([]ArchiveEntry, error) {
	out := make([]ArchiveEntry, 0, len(entries))
	for _, entry := range entries {
		parts := posixParts(entry.Name)
		if strings.HasPrefix(entry.Name, "/") || slices.Contains(parts, "..") {
			return nil, errors.New(illegalArchivePathPrefix + entry.Name)
		}
		name := entry.Name
		if strip != 0 {
			if len(parts) <= strip {
				continue
			}
			name = PosixJoin(parts[strip:]...)
		}
		item := entry
		item.Name = name
		out = append(out, item)
	}
	return out, nil
}

// posixParts 复刻 `pathlib.PurePosixPath(p).parts` 的词法语义。
//
//	""        → []          （`PurePosixPath("")` 的 parts 是空元组）
//	"a/b"     → [a b]
//	"./x"     → [x]          （`.` 分量丢掉）
//	"a//b"    → [a b]        （空分量丢掉）
//	"/a/b"    → [/ a b]      （绝对路径的第一个分量是根）
//	"//x"     → [// x]       （**恰好**两个前导斜杠被当成 drive）
//	"///x"    → [/ x]        （三个及以上 → 只剩一个根）
//	"a/../b"  → [a .. b]     （`..` 保留）
func posixParts(path string) []string {
	if path == "" {
		return nil
	}
	parts := []string{}
	body := path
	if strings.HasPrefix(body, "//") && !strings.HasPrefix(body, "///") {
		parts = append(parts, "//")
		body = body[2:]
	} else if strings.HasPrefix(body, "/") {
		parts = append(parts, "/")
		body = strings.TrimLeft(body, "/")
	}
	for _, part := range strings.Split(body, "/") {
		if part == "" || part == "." {
			continue
		}
		parts = append(parts, part)
	}
	return parts
}

// posixParent 复刻 `pathlib.PurePosixPath(p).parent`（只用到"绝对、无 `..`"的形态：
// 安装目录 / shim 路径的父目录）。
//
//	"/a/b" → "/a"   "/a" → "/"   "a/b" → "a"   "a" → "."
func posixParent(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		if strings.HasPrefix(path, "/") {
			return "/"
		}
		return "."
	}
	if index := strings.LastIndex(trimmed, "/"); index > 0 {
		return trimmed[:index]
	} else if index == 0 {
		return "/"
	}
	return "."
}

// asURISafe 是 `urllib.parse.quote_from_bytes(bytes, safe="/")` 的"永不转义"集合
// （Python 的 `_ALWAYS_SAFE` = ASCII 字母 + 数字 + `_.-~`，再加 `/`）。
const asURISafe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.-~"

const hexDigits = "0123456789ABCDEF"

// AsURI 复刻 `PurePath(p).as_uri()`：`"file://" + quote_from_bytes(p, safe="/")`。
//
// 为什么值得逐字节对齐：`install` 的离线目录分支把候选包折成 URI 之后传给下载器
// （参考实现那个 URI 会在进度文案里念给用户听），**转义规则是用户可见的**
// （金标 `install_offline_dir_glob_uri_quotes_space` 钉住 `%20`）。
//
// 两种形态（与 `pathlib` 的两个 flavour 对应）：
//
//	POSIX 绝对路径   `/home/x/off line/a.tgz`  → `file:///home/x/off%20line/a.tgz`
//	Windows 盘符路径 `C:\x\off line\a.tgz`     → `file:///C:/x/off%20line/a.tgz`
//
// 后者是**真机上补的**：`config.ExpandUser("~/offline")` 在 Windows 上给的是
// `C:\Users\…\offline`，而第一版只认前导 `/` → 离线目录这个功能在 Windows 上**直接报错**
// （参考实现的 `WindowsPath.as_uri()` 是给 `file:///C:/…`）。两平台的真机验收都跑过。
//
// 相对路径报错（参考实现抛 `ValueError("relative path can't be expressed as a file URI")`）。
func AsURI(path string) (string, error) {
	if strings.HasPrefix(path, "/") {
		return "file://" + quoteURIPath(path), nil
	}
	if len(path) >= 2 && path[1] == ':' && isASCIILetter(path[0]) {
		// `_WindowsFlavour.make_uri`：`'file:///%s/%s' % (drive, quote(rest))`，
		// `rest` = `path.as_posix()[2:].lstrip('/')` —— 盘符的冒号**不进转义**（照抄）。
		rest := strings.TrimLeft(strings.ReplaceAll(path[2:], `\`, "/"), "/")
		return "file:///" + path[:2] + "/" + quoteURIPath(rest), nil
	}
	return "", errors.New("relative path can't be expressed as a file URI")
}

func isASCIILetter(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

// quoteURIPath 按**字节**转义（`urllib.parse.quote_from_bytes(bytes, safe="/")`：
// Python 的 `_ALWAYS_SAFE` = ASCII 字母 + 数字 + `_.-~`，再加 `/`）。
func quoteURIPath(path string) string {
	var builder strings.Builder
	builder.Grow(len(path))
	for index := 0; index < len(path); index++ {
		ch := path[index]
		if strings.IndexByte(asURISafe, ch) >= 0 || ch == '/' {
			builder.WriteByte(ch)
			continue
		}
		builder.WriteByte('%')
		builder.WriteByte(hexDigits[ch>>4])
		builder.WriteByte(hexDigits[ch&0x0f])
	}
	return builder.String()
}
