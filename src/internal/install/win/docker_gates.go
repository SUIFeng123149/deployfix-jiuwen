package win

import (
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// docker 那一族的**闸门账**（先数原语再定闸门数，§10.4 第 176/193 条）。
//
// 这一族碰机器的原语有三类，**新增一道、复用两道**：
//
//	真出网：下载 Docker Desktop 安装器（进程内 HTTP）  DEPLOYFIX_WININSTALL_ALLOW_NETWORK（**新增**）
//	真起子进程：`docker version` / `docker compose version` / `sc query` / `net session` /
//	            `winget install` / 安装器 / 启动 Docker Desktop.exe
//	                                              DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（复用）
//	真写盘：把下载下来的安装器落到 `%LOCALAPPDATA%\DeployFix`
//	                                              DEPLOYFIX_INSTALL_ALLOW_WRITE（复用，与父层同一道）
//
// **为什么不并进 `GateNames()`**：那三道的账是"入口面（`win_setup` / ARP）：新增 1 道 +
// 复用 2 道"，而这一族是"`docker_setup` 面：新增 1 道 + 复用 2 道"。两张表的判据不同
// （新增几道、为什么新增），合并会让"本层新增了几道闸门"这个数说不清。
//
// ⚠ **两张表各自被谁钉着（实测，别写成空头承诺）**：
//
//	入口面那三道  `GateNames()` / `NewGateNames()` —— `assembly_test.go` 的
//	              `TestGateNamesAreFamilyDistinctAndReusedOnPurpose`（判据 `3 / 1`）+
//	              `acceptance/45` 的 ②.1 + `acceptance/49` 的 ①.5
//	docker 族这三道 `DockerGateNames()` / `NewDockerGateNames()` —— `docker_assembly_test.go` 的
//	              `TestDockerGateFamilyIsDistinctAndReusesParentGates` + `acceptance/53` 的 ②.1/②.2
//
// 所以这一族**自己一张表、自己一组判据**，不动上面那两个被既有验收钉死的函数。

const (
	// EnvAllowNet 闸门：**docker 族新增的一道** —— 真出网。
	//
	// 为什么单独一道（而不是并进子进程闸门）：`winget` 自己会出网，但它走的是**子进程**原语；
	// 而"下载官方安装器"是本层**进程内的 HTTP 原语**（`net/http`）—— 两种机器状态
	// （起进程 vs 连外网）与用户意愿不是一回事，合成一道就再也分不开了。
	EnvAllowNet = "DEPLOYFIX_WININSTALL_ALLOW_NETWORK"
)

// DockerGateNames 是这一族用到的三道闸门（新增一道 + 复用两道），供守卫/验收逐条对账。
func DockerGateNames() []string {
	return []string{EnvAllowNet, EnvAllowWrite, EnvAllowSubprocess}
}

// NewDockerGateNames 是这一族**新增**的闸门（复用那两道不在这里 —— 它们已由各自的包声明）。
func NewDockerGateNames() []string { return []string{EnvAllowNet} }

// ErrNetGateClosed 出网闸门关着。
//
// 措辞是"未执行"（不是"试过了但失败"）—— `GateClosedError` 已经把这条形状钉死。
var ErrNetGateClosed = GateClosedError{Env: EnvAllowNet, What: "下载 Docker Desktop 安装器"}

// GateClosedNet 如实回答"出网闸门是不是关着"。
func GateClosedNet(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowNet) }

// netCalls 是出网落痕哨兵（**真连外网之前** +1；关着闸门时恒 0）。
var netCalls atomic.Int64

// NetCalls 生产出网原语真的连了几次外网（docker 族新增哨兵）。
func NetCalls() int64 { return netCalls.Load() }
