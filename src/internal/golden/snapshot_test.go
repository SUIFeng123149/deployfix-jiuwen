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

const snapshotName = "snapshot.json"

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
