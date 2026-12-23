package netproxy

import "testing"

func TestClassifyCloneFailureReadsGitAndServerWording(t *testing.T) {
	cases := []struct {
		detail string
		want   CloneFailure
	}{
		{"fatal: could not read Username for 'https://github.com': terminal prompts disabled", CloneFailedAuth},
		{"remote: Invalid username or password.", CloneFailedAuth},
		{"git@github.com: Permission denied (publickey).", CloneFailedAuth},
		{"fatal: repository 'https://github.com/x/y.git/' not found", CloneFailedMissing},
		{"fatal: 无法访问 ... Could not resolve host: github.com", CloneFailedUnknown},
	}
	for _, item := range cases {
		if got := ClassifyCloneFailure(item.detail); got != item.want {
			t.Fatalf("%q 应归为 %v，实际 %v", item.detail, item.want, got)
		}
	}
}

func TestRedactCloneTextHidesTokens(t *testing.T) {
	got := RedactCloneText("fatal: unable to access 'https://alice:ghp_abcdefghijklmnopqrstuvwxyz@github.com/acme/app.git/'")
	if stringsContains(got, "alice:") == false {
		t.Fatalf("用户名该留着（便于认人）：%s", got)
	}
	if stringsContains(got, "ghp_abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("令牌没脱干净：%s", got)
	}
	if !stringsContains(got, "alice:***@") {
		t.Fatalf("用户信息段应写成 alice:***@：%s", got)
	}
}

func TestRedactCloneTextDoesNotTouchOrdinaryText(t *testing.T) {
	const plain = "fatal: 无法访问 'https://github.com/x/y.git/'：Failed to connect"
	if got := RedactCloneText(plain); got != plain {
		t.Fatalf("没有令牌的文本不该被动：%s", got)
	}
}

func TestWithCloneGuidanceSpeaksOnlyWhenItKnows(t *testing.T) {
	auth := withCloneGuidance("fatal: could not read Username for 'https://github.com': terminal prompts disabled")
	if !stringsContains(auth, "credential.helper store") || !stringsContains(auth, "访问令牌") {
		t.Fatalf("认得出 auth 就该给出具体办法：%s", auth)
	}
	missing := withCloneGuidance("fatal: repository 'https://github.com/x/y.git/' not found")
	if !stringsContains(missing, "私有仓库") {
		t.Fatalf("not found 也要提一句私有仓库的可能：%s", missing)
	}
	plain := withCloneGuidance("fatal: unable to access: Could not resolve host")
	if stringsContains(plain, "credential.helper") {
		t.Fatalf("认不出就不要硬塞建议：%s", plain)
	}
}

// stringsContains 是本地别名，避免为一个判据多引一个包。
func stringsContains(text, sub string) bool { return len(sub) == 0 || indexOf(text, sub) >= 0 }

func indexOf(text, sub string) int {
	for i := 0; i+len(sub) <= len(text); i++ {
		if text[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
