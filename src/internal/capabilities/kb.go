package capabilities

import (
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 知识库探测面 —— `src/deployfix/capabilities.py` 的第四批（后半）：
// `_kb_path` / `_kb_cases` / `_vector_deps_available` / `_kb`。
//
// 这一层回答"知识库此刻真正生效的检索模式是什么"（v0.13.1 语义）：
//
//   - `bm25`（默认）：纯 FTS5 trigram 关键词检索，不需要任何可选依赖；
//   - `vector`：要**三件事同时成立** —— `[kb].vector = true`、可选依赖（chromadb + fastembed）
//     已装、向量库目录（`<path>/chroma`）已存在（没索引过就没得检索）。
//
// `missing_capabilities` 的 `kb_vector` 缺口与 `advisory_notes` 的两句话术都吃这里的结果。
//
// **整层都是注入的，而且注入面比前几批都"野"**：
//
//   - `ExpandUser` —— `os.path.expanduser`（**HOME 是跑测试这台机器的状态**，必须注入）；
//   - `FS` —— `Path.is_file` / `Path.is_dir`（假文件系统）；
//   - `SQLite` —— **假 sqlite3**（`kb.db` 的只读计数连接：`file:<db>?mode=ro`）；
//   - `FindSpec` —— `importlib.util.find_spec`（可选向量依赖：**只回答"装没装"，绝不导入
//     ONNX**；`all(...)` 的短路也是契约）。
//
// 能力上报是**纯只读**的（模块 docstring 的第一条纪律）：`_kb_cases` 只读打开、绝不建库建表，
// 任何失败都降级成"没有"，绝不抛异常（一次探测炸掉不该把 `/api/v1/capabilities` 打成 500）。

// KBPathDefault 知识库默认目录（`"~/deployfix-data/kb"`，逐字）。
const KBPathDefault = "~/deployfix-data/kb"

// KBCountSQL `_kb_cases` 的计数语句（逐字；进金标 —— "读了什么"也是契约）。
const KBCountSQL = "SELECT count(*) FROM cases"

// vectorDepNames `_vector_deps_available` 要看的两个可选依赖（顺序即探测顺序）。
var vectorDepNames = []string{"chromadb", "fastembed"}

// SpecFinder 是"这个模块装没装"的注入点，与 Python
// `importlib.util.find_spec(name) is not None` 同形。
//
// 为什么不让它直接调 `importlib`：`find_spec` 只查不导入（参考实现的原始理由：不加载 ONNX），
// 而它在金标里同样必须注入 —— "跑金标那台机器装没装 chromadb" 会直接改变契约。
type SpecFinder func(name string) bool

// KBCounter 是"只读计数连接"的注入点（对应 `sqlite3.connect(...)` 之后的
// `conn.execute(sql).fetchone()` / `conn.close()`）。
//
// `Count` 的第二个返回值区分"拿到一行"与 `fetchone()` 返回 `None`（后者在参考实现里是 0）；
// `error` 对应 `except sqlite3.Error` 那条分支。
//
// **登记在案的有意差异**：参考实现只吞 `sqlite3.Error`，其它异常会冒泡；Go 侧把该接口的
// **任何** error 都按"读不出来"吞掉（与上一批 `Resolver` 同一条登记）。
type KBCounter interface {
	Count(sql string) (value int64, hasRow bool, err error)
	Close()
}

// KBDB 是 `sqlite3.connect` 的注入点：拿一个**只读**的计数连接（或一个 error）。
type KBDB interface {
	Open(dsn string) (KBCounter, error)
}

// KBFS 是知识库这条路上用到的文件系统原语：
// `Path.is_file`（`kb.db` 在不在）与 `Path.is_dir`（`chroma` 目录在不在）。
type KBFS interface {
	IsFile(path string) bool
	IsDir(path string) bool
}

// KBDeps 是知识库探测面的四个注入点，**全部必填**（零值 = 装配缺口）。
type KBDeps struct {
	ExpandUser func(path string) string
	FS         KBFS
	SQLite     KBDB
	FindSpec   SpecFinder
}

// require 断言四个部件都接上了 —— 缺一个都会静默给出假结论（没有家目录 → 路径错、
// 没有文件系统 → 永远"没建索引"、没有 sqlite → 永远 0 条、没有 find_spec → 永远"依赖没装"）。
func (d KBDeps) require() KBDeps {
	if d.ExpandUser == nil || d.FS == nil || d.SQLite == nil || d.FindSpec == nil {
		panic("capabilities: KBDeps 缺 ExpandUser/FS/SQLite/FindSpec（知识库探测面必须注入，" +
			"不许回落到真机）")
	}
	return d
}

// KBPath 知识库目录（`_kb_path`）：`str(config["kb"]["path"] or "~/deployfix-data/kb")`
// 经 `os.path.expanduser` 展开，再走 `PurePosixPath` 的词法归一。
//
// 归一那一步不是装饰：这串文本会直接进能力表并用于拼 `chroma` / `kb.db`，
// 而 `Path("a//b")` / `Path("./x")` / `Path("/x/")` 都会**变样**（见 `pytext.PosixPathNormalize`）。
func KBPath(deps KBDeps, config any) string {
	raw := asTable(asTable(config).get("kb")).get("path")
	if !truthy(raw) {
		raw = KBPathDefault
	}
	return pytext.PosixPathNormalize(deps.ExpandUser(pyStr(raw)))
}

// KBCases 案例数（`_kb_cases`）：库不存在 → 0；**只读打开**（绝不建库建表）。
//
// 调用顺序与"该关的都要关"逐条照抄参考实现：
//
//	is_file（没有就直接 0，一个 sqlite 调用都不发）→ connect → execute → **close**
//
// `execute` 炸掉时 `finally: conn.close()` 仍会执行（金标 `kb_cases_execute_error_still_closes`
// 记下了这一点）；`connect` 炸掉则没有连接可关，**close 一次都不该有**
// （金标 `kb_cases_connect_error_is_zero` 的 calls 只有两条）。
func KBCases(deps KBDeps, path string) int {
	dbFile := pytext.PosixPathJoin(path, "kb.db")
	if !deps.FS.IsFile(dbFile) {
		return 0
	}
	counter, err := deps.SQLite.Open("file:" + dbFile + "?mode=ro")
	if err != nil {
		return 0
	}
	value, hasRow, err := counter.Count(KBCountSQL)
	counter.Close() // 参考实现的 `finally`：两条分支都要关
	if err != nil || !hasRow {
		return 0
	}
	return int(value)
}

// VectorDepsAvailable 可选向量依赖是否已装（`_vector_deps_available`）：
// `all(find_spec(name) is not None for name in ("chromadb", "fastembed"))`。
//
// **短路是契约**：chromadb 没装就不该再问 fastembed（金标
// `vector_deps_chromadb_missing_short_circuits` 的 calls 只有一条）。
func VectorDepsAvailable(find SpecFinder) bool {
	for _, name := range vectorDepNames {
		if !find(name) {
			return false
		}
	}
	return true
}

// KB §2.4 的 `kb` 对象（`_kb`）。
//
// 键序 = 参考实现 dict 字面量的顺序（mode / vector / vector_requested / vector_deps /
// vector_index_present / cases），`vector_error` 只在"开了 vector 但没生效"时**追加在最后**。
// 保序对象是必须的：它原样进 `/api/v1/capabilities` 的 JSON（docs §10.4 第 49 条）。
func KB(deps KBDeps, config any) *pyjson.Object {
	deps = deps.require()
	requested := truthy(asTable(asTable(config).get("kb")).get("vector"))
	path := KBPath(deps, config)
	depsOK := VectorDepsAvailable(deps.FindSpec)
	indexed := deps.FS.IsDir(pytext.PosixPathJoin(path, "chroma"))
	active := requested && depsOK && indexed

	out := pyjson.NewObjectFrom(
		pyjson.F("mode", vectorMode(active)),
		pyjson.F("vector", active),
		pyjson.F("vector_requested", requested),
		pyjson.F("vector_deps", depsOK),
		pyjson.F("vector_index_present", indexed),
		pyjson.F("cases", KBCases(deps, path)),
	)
	// 依赖缺失 / 没建索引是两条**不同**的话术，而且 `if/elif`（依赖缺失优先）。
	if requested && !depsOK {
		out.Set("vector_error", "已开启 [kb].vector 但缺少可选依赖（chromadb / fastembed）："+
			"安装 `pip install 'deployfix[vector]'` 后重启引擎；当前自动降级为纯 BM25")
	} else if requested && !indexed {
		out.Set("vector_error", "已开启 [kb].vector 但向量库为空（未建索引）："+
			"运行 `deployfix kb reindex` 后生效；当前降级为纯 BM25")
	}
	return out
}

// vectorMode 复刻 `"vector" if active else "bm25"`。
func vectorMode(active bool) string {
	if active {
		return "vector"
	}
	return "bm25"
}
