package golden

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// ─────────────────────────────────────────────────────────────────────────────
// 冻结契约快照守卫（2026-10-07 起取代"跨语言金标对账"）
//
// 背景：迁移期（strangler）要求"同一个行为用 Python 和 Go 各写一遍、逐字节对账"。
// Python 参考实现已归档（`python-reference/`），Go 是唯一实现 ⇒ 再要求"每个新功能
// 都用 Python 写一遍"就成了纯重复劳动（用户 2026-10-07 明确点名这件事）。
//
// 现在这套的语义：
//   · `testdata/golden/<域>/{cases,expected}.json` 是**冻结的契约快照**（唯一准据）；
//   · 每个域有一份 `snapshot.json` = 该域**非 .py 文件**的逐文件 sha256；
//   · 本测试钉住"数据没被偷偷改"：改了数据却没重算指纹 ⇒ **红**。
//
// 要**有意**改契约时（改行为）：跑一次重算、看 diff、把 diff 写进提交 ——
//
//	python3 _scratch/round_src/make_snapshots.py
//
// ⚠ 纪律：**不许**为了让测试变绿而重算指纹却不说清为什么；提交信息里要写"哪一域、
// 为什么变、变更前后的关键差异"。
//
// 为什么不把 `regen.py` 一起进指纹：它已退役（只留档）。改它不影响任何契约。
// ─────────────────────────────────────────────────────────────────────────────

const snapshotName = "snapshot.json"

// 不进指纹的扩展名（与 `_scratch/round_src/make_snapshots.py` 保持同一口径）。
var snapshotSkipExt = map[string]bool{".py": true, ".pyc": true}

type snapshotFile struct {
	Note  string            `json:"_note"`
	Files map[string]string `json:"files"`
}

// TestGoldenSnapshots 逐域核对冻结快照的指纹。
func TestGoldenSnapshots(t *testing.T) {
	root := filepath.Join(Root(), "testdata", "golden")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("读金标根失败：%v", err)
	}

	domains := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && e.Name() != "__pycache__" {
			domains = append(domains, e.Name())
		}
	}
	sort.Strings(domains)
	if len(domains) == 0 {
		t.Fatal("金标域一个都没有 —— 路径推导坏了？")
	}

	for _, dom := range domains {
		dom := dom
		t.Run(dom, func(t *testing.T) {
			dir := filepath.Join(root, dom)
			snapPath := filepath.Join(dir, snapshotName)
			raw, err := os.ReadFile(snapPath)
			if err != nil {
				t.Fatalf("缺 %s（跑 `python3 _scratch/round_src/make_snapshots.py` 生成）：%v",
					snapshotName, err)
			}
			var snap snapshotFile
			if err := json.Unmarshal(raw, &snap); err != nil {
				t.Fatalf("解析 %s 失败：%v", snapPath, err)
			}
			if len(snap.Files) == 0 {
				t.Fatalf("%s 的 files 是空的 —— 它没冻住任何东西", snapPath)
			}

			got, err := hashDomain(dir)
			if err != nil {
				t.Fatalf("遍历 %s 失败：%v", dir, err)
			}

			var added, removed, changed []string
			for name, want := range snap.Files {
				g, ok := got[name]
				switch {
				case !ok:
					removed = append(removed, name)
				case g != want:
					changed = append(changed, name)
				}
			}
			for name := range got {
				if _, ok := snap.Files[name]; !ok {
					added = append(added, name)
				}
			}
			sort.Strings(added)
			sort.Strings(removed)
			sort.Strings(changed)

			if len(added)+len(removed)+len(changed) > 0 {
				t.Errorf(
					"%s 的冻结快照与指纹不一致（新增 %v / 删除 %v / 改动 %v）\n"+
						"  这是**契约数据被改动**：要么回退数据，要么**有意变更**时重算指纹并把 diff 写进提交：\n"+
						"      python3 _scratch/round_src/make_snapshots.py\n"+
						"      git diff -- testdata/golden/%s/",
					dom, added, removed, changed, dom)
			}
		})
	}
}

// hashDomain 算出域目录下所有"进指纹"文件的 sha256（相对路径 → hex）。
func hashDomain(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "__pycache__" {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if name == snapshotName || snapshotSkipExt[strings.ToLower(filepath.Ext(name))] {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		sum, err := sha256File(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = sum
		return nil
	})
	return out, err
}

func sha256File(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
