package intake

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/netproxy"
)

// helmRenderFS 只实现 Exists —— 渲染预检只问"Chart.yaml 在不在"。
type helmRenderFS map[string]bool

func (f helmRenderFS) Exists(path string) bool          { return f[path] }
func (f helmRenderFS) IsDir(string) bool                { return false }
func (f helmRenderFS) ListDir(string) ([]string, error) { return nil, nil }
func (f helmRenderFS) MkdirAll(string) error            { return nil }
func (f helmRenderFS) WriteText(string, string) error   { return nil }
func (f helmRenderFS) ReadText(string) (string, error)  { return "", nil }
func (f helmRenderFS) RemoveAll(string) error           { return nil }

func helmRunner(result netproxy.RunResult, err error, calls *[][]string) Runner {
	return func(argv []string, _ time.Duration) (netproxy.RunResult, error) {
		if calls != nil {
			*calls = append(*calls, argv)
		}
		return result, err
	}
}

func TestExplainHelmRenderErrorNamesTheTemplateAndLine(t *testing.T) {
	lines := ExplainHelmRenderError("Error: execution error at (web/templates/deploy.yaml:12): env DATABASE_URL is required\n\nsome noise")
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"web/templates/deploy.yaml:12", "模板执行出错", "DATABASE_URL"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少 %q：\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "some noise") {
		t.Fatalf("不该把后面那些噪音行也带上：\n%s", joined)
	}
}

func TestExplainHelmRenderErrorRecognisesValuesSchema(t *testing.T) {
	lines := ExplainHelmRenderError("Error: values don't meet the specifications of the schema(s) in the following chart(s):\nweb:\n- (root): Additional property foo is not allowed")
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "values.schema.json") {
		t.Fatalf("没认出 values 校验失败：\n%s", joined)
	}
}

func TestExplainHelmRenderErrorRecognisesYAMLAndDependency(t *testing.T) {
	cases := []struct {
		stderr string
		want   string
	}{
		{"Error: YAML parse error on web/templates/svc.yaml:5: did not find expected key", "YAML 本身不合法"},
		{"Error: found in Chart.yaml, but missing in charts/ directory: mysql", "Chart.yaml"},
		{"Error: failed to download \"mysql\" at version \"9.0.0\" (repository not found)", "拉不下来"},
	}
	for _, item := range cases {
		joined := strings.Join(ExplainHelmRenderError(item.stderr), "\n")
		if !strings.Contains(joined, item.want) {
			t.Fatalf("%q 应认出 %q：\n%s", item.stderr, item.want, joined)
		}
	}
}

func TestExplainHelmRenderErrorSaysSoWhenHelmIsSilent(t *testing.T) {
	lines := ExplainHelmRenderError("   \n  ")
	if len(lines) != 1 || !strings.Contains(lines[0], "一个字的错误也没输出") {
		t.Fatalf("空 stderr 应如实说没输出：%v", lines)
	}
}

func TestRenderHelmChartReportsRenderFailure(t *testing.T) {
	var calls [][]string
	deps := Deps{
		HelmRender: true,
		FS:         helmRenderFS{"/repo/Chart.yaml": true},
		Runner:     helmRunner(netproxy.RunResult{Code: 1, Stderr: "Error: execution error at (web/templates/deploy.yaml:12): missing value"}, nil, &calls),
	}
	ok, lines := RenderHelmChart(deps, "/repo")
	if ok {
		t.Fatalf("helm 报了错就应判失败")
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "web/templates/deploy.yaml:12") {
		t.Fatalf("警告里要带模板位置：\n%s", joined)
	}
	if len(calls) != 1 || strings.Join(calls[0], " ") != "helm template deployfix-preview /repo --namespace default" {
		t.Fatalf("命令形状变了：%v", calls)
	}
}

func TestRenderHelmChartIsSilentWhenItRenders(t *testing.T) {
	var calls [][]string
	deps := Deps{
		HelmRender: true,
		FS:         helmRenderFS{"/repo/Chart.yaml": true},
		Runner:     helmRunner(netproxy.RunResult{Code: 0, Stdout: "kind: Deployment"}, nil, &calls),
	}
	if ok, lines := RenderHelmChart(deps, "/repo"); !ok || len(lines) != 0 {
		t.Fatalf("渲染通过时不该产生警告：ok=%v lines=%v", ok, lines)
	}
}

func TestRenderHelmChartSkipsProjectsWithoutAChart(t *testing.T) {
	var calls [][]string
	deps := Deps{
		HelmRender: true,
		FS:         helmRenderFS{},
		Runner:     helmRunner(netproxy.RunResult{}, nil, &calls),
	}
	if ok, lines := RenderHelmChart(deps, "/repo"); !ok || len(lines) != 0 {
		t.Fatalf("没有 chart 的项目不该有警告：ok=%v lines=%v", ok, lines)
	}
	if len(calls) != 0 {
		t.Fatalf("没有 chart 还去跑 helm 了：%v", calls)
	}
}

func TestRenderHelmChartSkipsWhenTheGateIsClosed(t *testing.T) {
	deps := Deps{
		HelmRender: true,
		FS:         helmRenderFS{"/repo/Chart.yaml": true},
		Runner:     helmRunner(netproxy.RunResult{}, ErrSubprocessGateClosed, nil),
	}
	if ok, lines := RenderHelmChart(deps, "/repo"); !ok || len(lines) != 0 {
		t.Fatalf("闸门关着是「没做」不是「做失败」：ok=%v lines=%v", ok, lines)
	}
}

func TestRenderHelmChartSkipsWhenHelmIsMissing(t *testing.T) {
	deps := Deps{
		HelmRender: true,
		FS:         helmRenderFS{"/repo/chart/Chart.yaml": true},
		Runner:     helmRunner(netproxy.RunResult{}, errHelmMissingForTest, nil),
	}
	ok, lines := RenderHelmChart(deps, "/repo")
	if !ok {
		t.Fatalf("helm 没装不该判渲染失败")
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "渲染预检没跑起来") {
		t.Fatalf("应如实说这一项跳过了：%v", lines)
	}
}

// TestRenderHelmChartStaysOffByDefault 钉住开关的默认值：金标假件不设 HelmRender
// ⇒ 连 `Exists` 都不该多问（否则 intake 金标的 calls 序列会当场变）。
func TestRenderHelmChartStaysOffByDefault(t *testing.T) {
	var calls [][]string
	deps := Deps{
		FS:     helmRenderFS{"/repo/Chart.yaml": true},
		Runner: helmRunner(netproxy.RunResult{Code: 1}, nil, &calls),
	}
	if ok, lines := RenderHelmChart(deps, "/repo"); !ok || len(lines) != 0 {
		t.Fatalf("开关关着时不该有任何裁决：ok=%v lines=%v", ok, lines)
	}
	if len(calls) != 0 {
		t.Fatalf("开关关着还去跑 helm 了：%v", calls)
	}
}

// errHelmMissingForTest 模拟"机器上没有 helm"（exec 起不来）。
var errHelmMissingForTest = &helmMissingError{}

type helmMissingError struct{}

func (*helmMissingError) Error() string { return "exec: \"helm\": executable file not found in $PATH" }
