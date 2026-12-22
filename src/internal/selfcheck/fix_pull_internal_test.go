package selfcheck

import (
	"strings"
	"testing"
)

// 2026-10-25 真机复测里的两条原话（Docker Desktop 没配 HTTPS 代理）。
const unreachableMirror = "Error response from daemon: failed to do request: Head \"https://m1.example.com/v2/library/nginx/manifests/1.25\": context deadline exceeded"
const unreachableDirect = "dialing registry-1.docker.io:443 container via direct connection because Docker Desktop has no HTTPS proxy: ... dial tcp 108.160.166.9:443: connectex: A connection attempt failed"

// fakePullDeps 只装配 PullImage 真正用到的两个注入点（Proc / Environ）。
// PullImage 不调 Require()，所以这里不摆整张表；没写进 script 的命令一律判失败，
// 免得「多跑了一条不该跑的子进程」被静默放过。
func fakePullDeps(t *testing.T, script map[string]*ProcResult, calls *[]string) Deps {
	t.Helper()
	return Deps{
		Proc: func(argv []string, timeoutSeconds int, env map[string]string, stream bool) (*ProcResult, error) {
			key := strings.Join(argv, " ")
			*calls = append(*calls, key)
			if result, present := script[key]; present {
				return result, nil
			}
			t.Fatalf("没有预期的命令：%s", key)
			return nil, nil
		},
		Environ: func() map[string]string { return map[string]string{} },
	}
}

func hasCall(calls []string, want string) bool {
	for _, call := range calls {
		if call == want {
			return true
		}
	}
	return false
}

func TestPullImageFallsBackToALocalCopyWhenEverySourceIsUnreachable(t *testing.T) {
	mirror := "m1.example.com/library/nginx:1.25"
	calls := []string{}
	deps := fakePullDeps(t, map[string]*ProcResult{
		"docker pull " + mirror:                {Code: 1, Stderr: []byte(unreachableMirror)},
		"docker pull nginx:1.25":               {Code: 1, Stderr: []byte(unreachableDirect)},
		"docker image inspect " + mirror:       {Code: 0},
		"docker tag " + mirror + " nginx:1.25": {Code: 0},
	}, &calls)

	ok, why := PullImage(deps, "nginx:1.25", 600, "", []string{"https://m1.example.com"}, nil)
	if !ok {
		t.Fatalf("本地已有加速源那份镜像时应当能用，实际失败：%s", why)
	}
	for _, want := range []string{"本地已有", mirror, "没联网", "可能不是最新"} {
		if !strings.Contains(why, want) {
			t.Fatalf("结论要如实说清（缺 %q）：%s", want, why)
		}
	}
	if !hasCall(calls, "docker tag "+mirror+" nginx:1.25") {
		t.Fatalf("只认下不算数：必须真的打回原始标签，实际调用：%v", calls)
	}
}

func TestPullImageStillFailsWhenNoLocalCopyExists(t *testing.T) {
	mirror := "m1.example.com/library/nginx:1.25"
	calls := []string{}
	deps := fakePullDeps(t, map[string]*ProcResult{
		"docker pull " + mirror:          {Code: 1, Stderr: []byte(unreachableMirror)},
		"docker pull nginx:1.25":         {Code: 1, Stderr: []byte(unreachableDirect)},
		"docker image inspect " + mirror: {Code: 1},
	}, &calls)

	ok, why := PullImage(deps, "nginx:1.25", 600, "", []string{"https://m1.example.com"}, nil)
	if ok {
		t.Fatalf("本地也没有那份镜像时不该假称成功：%s", why)
	}
	if !strings.Contains(why, "context deadline exceeded") {
		t.Fatalf("失败原因要带上源自己的话：%s", why)
	}
	if hasCall(calls, "docker tag "+mirror+" nginx:1.25") {
		t.Fatalf("本地没有那份镜像，不该打标签：%v", calls)
	}
}

// 源是通的、只是没有这个标签（manifest unknown）—— 这不是「连不上」，
// 不该去翻本地镜像库，更不该拿一份旧镜像顶上去。
func TestPullImageDoesNotProbeTheLocalStoreOnADefinitiveFailure(t *testing.T) {
	mirror := "m1.example.com/library/nginx:1.25"
	calls := []string{}
	deps := fakePullDeps(t, map[string]*ProcResult{
		"docker pull " + mirror:  {Code: 1, Stderr: []byte("Error response from daemon: manifest unknown")},
		"docker pull nginx:1.25": {Code: 1, Stderr: []byte("Error response from daemon: manifest for nginx:1.25 not found")},
	}, &calls)

	ok, _ := PullImage(deps, "nginx:1.25", 600, "", []string{"https://m1.example.com"}, nil)
	if ok {
		t.Fatal("没有这个标签时不该成功")
	}
	if len(calls) != 2 {
		t.Fatalf("只该有两次拉取，不该多问本地库：%v", calls)
	}
}
