package capabilities

import (
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// KBPathDefault 知识库默认目录（`"~/deployfix-data/kb"`，逐字）。
const KBPathDefault = "~/deployfix-data/kb"

const KBCountSQL = "SELECT count(*) FROM cases"

// vectorDepNames `_vector_deps_available` 要看的两个可选依赖（顺序即探测顺序）。
var vectorDepNames = []string{"chromadb", "fastembed"}

type SpecFinder func(name string) bool

type KBCounter interface {
	Count(sql string) (value int64, hasRow bool, err error)
	Close()
}

type KBDB interface {
	Open(dsn string) (KBCounter, error)
}

// KBFS 是知识库这条路上用到的文件系统原语：
// `Path.is_file`（`kb.db` 在不在）与 `Path.is_dir`（`chroma` 目录在不在）。
type KBFS interface {
	IsFile(path string) bool
	IsDir(path string) bool
}

type KBDeps struct {
	ExpandUser func(path string) string
	FS         KBFS
	SQLite     KBDB
	FindSpec   SpecFinder
}

func (d KBDeps) require() KBDeps {
	if d.ExpandUser == nil || d.FS == nil || d.SQLite == nil || d.FindSpec == nil {
		panic("capabilities: KBDeps 缺 ExpandUser/FS/SQLite/FindSpec（知识库探测面必须注入，" +
			"不许回落到真机）")
	}
	return d
}

func KBPath(deps KBDeps, config any) string {
	raw := asTable(asTable(config).get("kb")).get("path")
	if !truthy(raw) {
		raw = KBPathDefault
	}
	return pytext.PosixPathNormalize(deps.ExpandUser(pyStr(raw)))
}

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
	counter.Close()
	if err != nil || !hasRow {
		return 0
	}
	return int(value)
}

func VectorDepsAvailable(find SpecFinder) bool {
	for _, name := range vectorDepNames {
		if !find(name) {
			return false
		}
	}
	return true
}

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
	if requested && !depsOK {
		out.Set("vector_error", "已开启 [kb].vector 但缺少可选依赖（chromadb / fastembed）："+
			"安装 `pip install 'deployfix[vector]'` 后重启引擎；当前自动降级为纯 BM25")
	} else if requested && !indexed {
		out.Set("vector_error", "已开启 [kb].vector 但向量库为空（未建索引）："+
			"运行 `deployfix kb reindex` 后生效；当前降级为纯 BM25")
	}
	return out
}

func vectorMode(active bool) string {
	if active {
		return "vector"
	}
	return "bm25"
}
