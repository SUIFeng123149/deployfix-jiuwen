package selfcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// offlineTestDeps 装配 PullImage 用到的原语并把调用序列记下来。
func offlineTestDeps(t *testing.T, script map[string]*ProcResult, calls *[]string) Deps {
	t.Helper()
	return Deps{
		Proc: func(argv []string, timeoutSeconds int, env map[string]string, stream bool) (*ProcResult, error) {
			key := strings.Join(argv, " ")
			*calls = append(*calls, key)
			if result, present := script[key]; present {
				return result, nil
			}
			t.Fatalf("没有预期的命令：%v", argv)
			return nil, nil
		},
		Environ: func() map[string]string { return map[string]string{} },
	}
}

func writeTar(t *testing.T, directory string, name string, content string) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("造离线包失败：%v", err)
	}
	return path
}

// TestPullImageLoadsTheOfflineTarWhenItHits 钉"命中 load + 打回原引用 + 完全不联网"。
func TestPullImageLoadsTheOfflineTarWhenItHits(t *testing.T) {
	directory := t.TempDir()
	tarPath := writeTar(t, directory, "nginx-1.25.tar", "fake tar bytes")
	calls := []string{}
	deps := offlineTestDeps(t, map[string]*ProcResult{
		"docker load -i " + tarPath:       {Code: 0, Stdout: []byte("Loaded image: nginx:1.25\n")},
		"docker image inspect nginx:1.25": {Code: 0},
	}, &calls)
	deps.OfflineImageDir = directory

	var progress []string
	ok, why := PullImage(deps, "nginx:1.25", 600, "", []string{"https://m1.example.com"},
		func(message string) { progress = append(progress, message) })
	if !ok {
		t.Fatalf("离线包命中却报失败：%s", why)
	}
	if !strings.Contains(why, "离线镜像包") || !strings.Contains(why, "未联网") {
		t.Errorf("结论要如实说清走的是离线包：%s", why)
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "docker pull") {
			t.Fatalf("离线包命中了却还去联网拉取：%v", calls)
		}
	}
	if !hasCall(calls, "docker load -i "+tarPath) {
		t.Fatalf("没有真的 docker load：%v", calls)
	}
	if len(progress) == 0 || !strings.Contains(progress[0], "不联网") {
		t.Errorf("进度句要说明「不联网」：%v", progress)
	}
}

func TestPullImageTagsBackTheOfflineImageWhenTheTarNameDiffers(t *testing.T) {
	directory := t.TempDir()
	tarPath := writeTar(t, directory, "app-1.0.tar", "fake tar bytes")
	calls := []string{}
	deps := offlineTestDeps(t, map[string]*ProcResult{
		"docker load -i " + tarPath: {Code: 0, Stdout: []byte("Loaded image: web:latest\n")},
		// 原引用查不到（tar 里存的是 web:latest，不是 team/app:1.0）
		"docker image inspect team/app:1.0":  {Code: 1},
		"docker tag web:latest team/app:1.0": {Code: 0},
	}, &calls)
	deps.OfflineImageDir = directory

	ok, why := PullImage(deps, "team/app:1.0", 600, "", nil, nil)
	if !ok {
		t.Fatalf("离线包应当能用（打回标签即可）：%s", why)
	}
	if !hasCall(calls, "docker tag web:latest team/app:1.0") {
		t.Fatalf("没把离线包里的镜像打回原引用：%v", calls)
	}
	if !strings.Contains(why, "已打回 team/app:1.0") {
		t.Errorf("结论要说明打回了哪个引用：%s", why)
	}
}

func TestPullImageFallsBackToTheNetworkWhenNoOfflineTarMatches(t *testing.T) {
	directory := t.TempDir()
	writeTar(t, directory, "redis-7.tar", "other image")
	calls := []string{}
	deps := offlineTestDeps(t, map[string]*ProcResult{
		"docker pull nginx:1.25": {Code: 0, Stdout: []byte("done")},
	}, &calls)
	deps.OfflineImageDir = directory

	ok, why := PullImage(deps, "nginx:1.25", 600, "", nil, nil)
	if !ok || why != "已拉取" {
		t.Fatalf("离线包没命中时应当回落联网，且结论与老路径一致：ok=%v why=%q", ok, why)
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "docker load") {
			t.Fatalf("没命中却去 load 了别的包：%v", calls)
		}
	}
	if !hasCall(calls, "docker pull nginx:1.25") {
		t.Fatalf("没有回落到联网拉取：%v", calls)
	}
}

func TestPullImageReportsABrokenOfflineTarInsteadOfQuietlyGoingOnline(t *testing.T) {
	t.Run("docker load 失败", func(t *testing.T) {
		directory := t.TempDir()
		tarPath := writeTar(t, directory, "nginx-1.25.tar", "not really a tar")
		calls := []string{}
		deps := offlineTestDeps(t, map[string]*ProcResult{
			"docker load -i " + tarPath: {Code: 1,
				Stderr: []byte("Error response from daemon: unexpected EOF")},
		}, &calls)
		deps.OfflineImageDir = directory

		ok, why := PullImage(deps, "nginx:1.25", 600, "", nil, nil)
		if ok {
			t.Fatalf("坏包不该报成功：%s", why)
		}
		if !strings.Contains(why, "docker load 失败") || !strings.Contains(why, "重新") {
			t.Errorf("坏包结论要如实说清并给下一步：%s", why)
		}
		for _, call := range calls {
			if strings.HasPrefix(call, "docker pull") {
				t.Fatalf("坏包竟然静默回落到联网了：%v", calls)
			}
		}
	})

	t.Run("空文件", func(t *testing.T) {
		directory := t.TempDir()
		writeTar(t, directory, "nginx-1.25.tar", "")
		calls := []string{}
		deps := offlineTestDeps(t, map[string]*ProcResult{}, &calls)
		deps.OfflineImageDir = directory

		ok, why := PullImage(deps, "nginx:1.25", 600, "", nil, nil)
		if ok {
			t.Fatalf("空包不该报成功：%s", why)
		}
		if !strings.Contains(why, "空文件") {
			t.Errorf("空包要如实说是空文件：%s", why)
		}
		if len(calls) != 0 {
			t.Fatalf("空包连 docker load 都不该起（更不该联网）：%v", calls)
		}
	})
}

// TestPullImageDoesNothingExtraWhenTheOfflineDirectoryIsUnset 钉"目录为空不启用"。
//
// 判据：一次子进程都不能多（老路径的 calls 逐字节不变），且空串/不存在目录两种形态都不启用。
func TestPullImageDoesNothingExtraWhenTheOfflineDirectoryIsUnset(t *testing.T) {
	cases := []struct {
		name      string
		directory string
	}{
		{name: "空串（默认配置）", directory: ""},
		{name: "只有空白", directory: "   "},
		{name: "指向不存在的目录", directory: filepath.Join(t.TempDir(), "not-created")},
	}
	for _, item := range cases {
		item := item
		t.Run(item.name, func(t *testing.T) {
			calls := []string{}
			deps := offlineTestDeps(t, map[string]*ProcResult{
				"docker pull nginx:1.25": {Code: 0, Stdout: []byte("done")},
			}, &calls)
			deps.OfflineImageDir = item.directory
			ok, why := PullImage(deps, "nginx:1.25", 600, "", nil, nil)
			if !ok || why != "已拉取" {
				t.Fatalf("未启用时应当逐字节走老路：ok=%v why=%q", ok, why)
			}
			if len(calls) != 1 {
				t.Fatalf("未启用时不该多起任何子进程：%v", calls)
			}
		})
	}
}

func TestOfflineImagesStaysOffWhenTheDirectoryIsBlank(t *testing.T) {
	for _, blank := range []string{"", "   ", " 	 ", "  "} {
		if offlineImagesEnabled(blank) {
			t.Errorf("离线目录 %q 不该当已启用", blank)
		}
		// 即便调用方漏了那道 if，空目录也不许在磁盘上"随便找"。
		tarFile, problem, err := OfflineImageTarFor(blank, "nginx:1.25")
		if err != nil || problem != "" || tarFile.Path != "" {
			t.Errorf("空目录 %q 不该找到任何包：%+v problem=%q err=%v", blank, tarFile, problem, err)
		}
	}
	if !offlineImagesEnabled("/srv/offline-images") {
		t.Error("非空目录应当算已启用")
	}
	missing := filepath.Join(t.TempDir(), "not-created")
	tarFile, problem, err := OfflineImageTarFor(missing, "nginx:1.25")
	if err != nil || problem != "" || tarFile.Path != "" {
		t.Errorf("不存在的目录不该找到任何包：%+v problem=%q err=%v", tarFile, problem, err)
	}
}

// TestOfflineTarNamesCoverTheDockerSaveNames 钉文件名约定（产品短名 + docker save 默认名）。
func TestOfflineTarNamesCoverTheDockerSaveNames(t *testing.T) {
	cases := map[string]string{
		"nginx:1.25":           "nginx-1.25.tar",
		"nginx":                "nginx.tar",
		"team/app:1.0":         "app-1.0.tar",
		"localhost:5000/app:2": "app-2.tar",
	}
	for image, want := range cases {
		names := offlineTarNames(image)
		found := false
		for _, name := range names {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%q 的名字表里没有 %q（实际 %v）", image, want, names)
		}
	}
}

// TestOfflineImagesDirOfReadsTheMirrorSection 钉配置读取（E2 的键）。
func TestOfflineImagesDirOfReadsTheMirrorSection(t *testing.T) {
	if got := offlineImagesDirOf(map[string]any{}); got != "" {
		t.Errorf("缺 [mirror] 段时应当回空串，拿到 %q", got)
	}
	if got := offlineImagesDirOf(map[string]any{
		"mirror": map[string]any{"enabled": true},
	}); got != "" {
		t.Errorf("缺 offline_images_dir 时应当回空串，拿到 %q", got)
	}
	if got := offlineImagesDirOf(map[string]any{
		"mirror": map[string]any{"offline_images_dir": "  "},
	}); got != "" {
		t.Errorf("空白串应当当没配，拿到 %q", got)
	}
	got := offlineImagesDirOf(map[string]any{
		"mirror": map[string]any{"offline_images_dir": "/srv/offline-images"},
	})
	if got != hostPathSlash("/srv/offline-images") {
		t.Errorf("目录读错：%q", got)
	}
}

// hostPathSlash 把 POSIX 路径折成宿主语义（Windows 上 srvoffline-images），
// 免得这条判据在两个平台上打两种字面量。
func hostPathSlash(path string) string {
	return filepath.FromSlash(path)
}
