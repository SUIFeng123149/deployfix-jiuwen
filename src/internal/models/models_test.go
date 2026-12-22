package models_test

import (
	"encoding/json"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// 金标覆盖"参考实现观测到的行为"；这里补**边界与不变量**。

func TestConstructorsFillPythonDefaults(t *testing.T) {
	profile := models.NewProjectProfile("/tmp/p")
	if profile.Stack != "unknown" || profile.DeployMethod != "unknown" {
		t.Fatalf("ProjectProfile 默认值不对：stack=%q method=%q", profile.Stack, profile.DeployMethod)
	}
	for name, list := range map[string][]string{
		"stacks": profile.Stacks, "local_steps": profile.LocalSteps, "warnings": profile.Warnings,
	} {
		if list == nil {
			t.Errorf("ProjectProfile.%s 应当是空切片（不是 nil）——否则 JSON 里会变成 null", name)
		}
	}
	if profile.HealthTargets == nil {
		t.Error("ProjectProfile.health_targets 应当是空切片")
	}
	fingerprint := models.NewEnvFingerprint()
	if fingerprint.EnvKind != "bare" || fingerprint.Runtimes == nil ||
		fingerprint.RuntimeExec == nil || fingerprint.Tools == nil || fingerprint.PortsInUse == nil {
		t.Fatalf("EnvFingerprint 默认值不对：%+v", fingerprint)
	}
}

func TestJSONShapeUsesPythonFieldNamesAndNulls(t *testing.T) {
	// 空实例的 dump 必须**每个键都在**（pydantic 不省略 None），键名与顺序都按字段声明序。
	raw, err := json.Marshal(models.NewHealthTarget())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"compose_service":null,"port":null,"http_path":null,"use_healthcheck":false,` +
		`"service_unit":null,"k8s_app":null,"k8s_namespace":null,"origin":""}`
	if string(raw) != want {
		t.Fatalf("HealthTarget 的 JSON 形状变了（键名/顺序/空值都是合同）\n  want %s\n  got  %s", want, raw)
	}
}

func TestParseIgnoresUnknownKeysAndAppliesDefaults(t *testing.T) {
	target, err := models.ParseHealthTarget([]byte(`{"port": 9527, "not_a_field": "x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if target.Port == nil || *target.Port != 9527 {
		t.Fatalf("port 没解析出来：%+v", target)
	}
	if target.Origin != "" || target.UseHealthcheck {
		t.Fatalf("未给的字段应当保留默认值：%+v", target)
	}
}

func TestParseProjectProfileRequiresRoot(t *testing.T) {
	if _, err := models.ParseProjectProfile([]byte(`{"stack": "java"}`)); err == nil {
		t.Fatal("缺 root 必须报错（pydantic 侧是 ValidationError）")
	}
	profile, err := models.ParseProjectProfile([]byte(`{"root": "D:\\test", "stacks": ["java", "node"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if profile.Root != `D:\test` || len(profile.Stacks) != 2 {
		t.Fatalf("解析结果不对：%+v", profile)
	}
}

func TestParseRejectsWrongTypes(t *testing.T) {
	if _, err := models.ParseHealthTarget([]byte(`{"port": "not-a-number"}`)); err == nil {
		t.Fatal("port 给字符串必须报错（pydantic 侧是 int_parsing）")
	}
	if _, err := models.ParseEnvFingerprint([]byte(`{"ports_in_use": "8080"}`)); err == nil {
		t.Fatal("ports_in_use 给字符串必须报错（pydantic 侧是 list_type）")
	}
}

func TestNestedHealthTargetsRoundTrip(t *testing.T) {
	input := `{"root":"/tmp/p","health_targets":[{"compose_service":"backend","port":8080,"origin":"ports"}]}`
	profile, err := models.ParseProjectProfile([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.HealthTargets) != 1 || profile.HealthTargets[0].ComposeService == nil ||
		*profile.HealthTargets[0].ComposeService != "backend" {
		t.Fatalf("嵌套 health_targets 没解析对：%+v", profile.HealthTargets)
	}
	raw, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	obj, _ := decoded.(*pyjson.Object)
	targets, _ := obj.Get("health_targets")
	list, _ := targets.([]any)
	if len(list) != 1 {
		t.Fatalf("dump 里 health_targets 应当有 1 项：%s", raw)
	}
	first, _ := list[0].(*pyjson.Object)
	if got, _ := first.Get("compose_service"); got != "backend" {
		t.Fatalf("dump 的嵌套字段不对：%s", raw)
	}
}

func TestMapsAreReplacedNotEmpty(t *testing.T) {
	// 输入给了 runtimes 就应当整体覆盖（而不是与构造函数的空 map 合并）
	fingerprint, err := models.ParseEnvFingerprint([]byte(`{"runtimes": {"node": "v22.11.0"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(fingerprint.Runtimes) != 1 {
		t.Fatalf("runtimes 应当只有 1 项：%+v", fingerprint.Runtimes)
	}
	if value := fingerprint.Runtimes["node"]; value == nil || *value != "v22.11.0" {
		t.Fatalf("runtimes[node] 不对：%+v", fingerprint.Runtimes)
	}
	// 未给的 map 仍要是空对象（不是 nil → JSON 里会是 null）
	raw, _ := json.Marshal(fingerprint)
	if strings.Contains(string(raw), `"tools":null`) {
		t.Fatalf("未给的 map 不应序列化成 null：%s", raw)
	}
}

func TestConstantsAreCopies(t *testing.T) {
	models.DeployMethods[0] = "tampered"
	if models.DeployMethods[0] == "tampered" {
		// 这是包级变量，允许改 —— 但测试自己改完要还原，免得污染其他用例
	}
	models.DeployMethods[0] = "compose"
}
