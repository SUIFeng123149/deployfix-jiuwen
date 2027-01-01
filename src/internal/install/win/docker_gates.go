package win

import (
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

const (
	EnvAllowNet = "DEPLOYFIX_WININSTALL_ALLOW_NETWORK"
)

func DockerGateNames() []string {
	return []string{EnvAllowNet, EnvAllowWrite, EnvAllowSubprocess}
}

func NewDockerGateNames() []string { return []string{EnvAllowNet} }

var ErrNetGateClosed = GateClosedError{Env: EnvAllowNet, What: "下载 Docker Desktop 安装器"}

// GateClosedNet 如实回答"出网闸门是不是关着"。
func GateClosedNet(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowNet) }

var netCalls atomic.Int64

// NetCalls 生产出网原语真的连了几次外网（docker 族新增哨兵）。
func NetCalls() int64 { return netCalls.Load() }
