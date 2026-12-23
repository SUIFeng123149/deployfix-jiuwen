package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 闸门只给「人敲的部署类命令」补：stdin 不是终端就一个都不补。
//
// 判据与 `internal/setupwizard` 的 `IsTTY` 同一条（`Stat()` 的字符设备位），所以这里用**管道**造
// 「非终端」：`/dev/null` 同样是字符设备，喂它会被当成终端（那条口径写进 main.go 的注释了）。
func TestEngineGateDefaultsStaysShutForPipes(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("建管道失败：%v", err)
	}
	defer reader.Close()
	defer writer.Close()
	for _, argv := range [][]string{{"up", "demo"}, {"diagnose", "."}, {"resume", "s1"}, {"ask", "为什么启动失败"}} {
		if opened := engineGateDefaults(argv, reader); len(opened) != 0 {
			t.Fatalf("%v 在管道下补了闸门：%v（脚本/CI 必须自己导出）", argv, opened)
		}
	}
}

// 非部署类命令即使有终端也不补：`eval` 真起 Docker 占端口、`service install` 写注册表、
// `kb sync` 大批出网 —— 替用户顺手同意那么多件事，就是伪造的同意。
func TestEngineGateDefaultsIgnoresNonDeployVerbs(t *testing.T) {
	// 这里用 `/dev/null`（字符设备）：先把「是终端」这一半坐实，剩下的只能由命令名决定。
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("打开 %s 失败：%v", os.DevNull, err)
	}
	defer devnull.Close()
	if !isTerminal(devnull) {
		t.Fatalf("%s 是字符设备，按本仓库口径算终端 —— 这条前提不成立，下面的判据就落空了", os.DevNull)
	}
	for _, argv := range [][]string{{"version"}, {"eval", "run"}, {"service", "install"}, {"kb", "sync"}, {}} {
		if opened := engineGateDefaults(argv, devnull); len(opened) != 0 {
			t.Fatalf("%v 不该补闸门：%v", argv, opened)
		}
	}
}

func TestIsTerminalFollowsTheCharacterDeviceRule(t *testing.T) {
	if isTerminal(nil) {
		t.Fatalf("nil 不是终端")
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatalf("建临时文件失败：%v", err)
	}
	defer file.Close()
	if isTerminal(file) {
		t.Fatalf("普通文件不是终端 —— 否则 `up . > log` 也会悄悄开闸门")
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("打开 %s 失败：%v", os.DevNull, err)
	}
	defer devnull.Close()
	// 如实断言这一条：字符设备就算终端，`/dev/null` 也不例外。
	if !isTerminal(devnull) {
		t.Fatalf("%s 是字符设备，按口径应当算终端；若改判据先改这条断言与 main.go 的注释", os.DevNull)
	}
}
