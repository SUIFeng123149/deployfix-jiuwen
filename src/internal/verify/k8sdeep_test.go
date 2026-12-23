package verify_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/models"
	"deployfix/src/internal/verify"
)

// 云原生深检（P1）四条判据：端点空 / 后端不存在 / 证书过期 ⇒ 判失败；
// Pending 的 Ingress ⇒ 只提醒；`DeepCluster` 关着 ⇒ 一次 kubectl 都不多跑。
const podsReadyJSON = `{"items":[{"metadata":{"name":"web-1","labels":{"app":"web"}},"status":{"phase":"Running","containerStatuses":[{"ready":true,"restartCount":0}]}}]}`

func deepTargets(app, namespace string) []models.HealthTarget {
	return []models.HealthTarget{{K8sApp: &app, K8sNamespace: &namespace}}
}

func fakeKubectl(answers map[string]string, calls *[]string) verify.Deps {
	return verify.Deps{
		Which: func(name string) string { return "/usr/bin/" + name },
		Run: func(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
			key := strings.Join(argv, " ")
			*calls = append(*calls, key)
			for prefix, answer := range answers {
				if strings.HasPrefix(key, prefix) {
					return &verify.RunResult{Code: 0, Stdout: answer}, nil
				}
			}
			return &verify.RunResult{Code: 0, Stdout: "{}"}, nil
		},
	}
}

func TestK8sDeepFailsWhenServiceHasNoEndpoints(t *testing.T) {
	calls := []string{}
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  `{"items":[{"metadata":{"name":"web"}}]}`,
		"kubectl get endpoints": `{"items":[{"metadata":{"name":"web"},"subsets":[]}]}`,
		"kubectl get ingress":   `{"items":[]}`,
	}, &calls)
	deps.DeepCluster = true
	ok, lines, err := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if err != nil {
		t.Fatalf("意外错误：%v", err)
	}
	if ok {
		t.Fatalf("Service 没有就绪端点时必须判失败，实际通过：%v", lines)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "没有就绪端点") {
		t.Fatalf("缺少端点判据的文案：%v", lines)
	}
}

func TestK8sDeepFailsWhenIngressBackendMissing(t *testing.T) {
	calls := []string{}
	services := `{"items":[{"metadata":{"name":"web"}}]}`
	endpoints := `{"items":[{"metadata":{"name":"web"},"subsets":[{"addresses":[{"ip":"10.0.0.1"}]}]}]}`
	ingress := `{"items":[{"metadata":{"name":"web-ing"},"spec":{"rules":[{"http":{"paths":[{"backend":{"service":{"name":"web-db"}}}]}}]}}]}`
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  services,
		"kubectl get endpoints": endpoints,
		"kubectl get ingress":   ingress,
	}, &calls)
	deps.DeepCluster = true
	ok, lines, _ := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if ok {
		t.Fatalf("Ingress 指向不存在的 Service 时必须判失败：%v", lines)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "指向的 Service web-db 不存在") {
		t.Fatalf("缺少后端不存在的文案：%v", lines)
	}
}

func TestK8sDeepFailsWhenCertificateExpired(t *testing.T) {
	calls := []string{}
	services := `{"items":[{"metadata":{"name":"web"}}]}`
	endpoints := `{"items":[{"metadata":{"name":"web"},"subsets":[{"addresses":[{"ip":"10.0.0.1"}]}]}]}`
	ingress := `{"items":[{"metadata":{"name":"web-ing"},"spec":{"tls":[{"secretName":"web-tls"}],"rules":[{"http":{"paths":[{"backend":{"service":{"name":"web"}}}]}}]},"status":{"loadBalancer":{"ingress":[{"ip":"1.2.3.4"}]}}}]}`
	secret := `{"data":{"tls.crt":"` + base64PEM(expiredCert(t)) + `"}}`
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  services,
		"kubectl get endpoints": endpoints,
		"kubectl get ingress":   ingress,
		"kubectl get secret":    secret,
	}, &calls)
	deps.DeepCluster = true
	ok, lines, _ := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if ok {
		t.Fatalf("证书过期必须判失败：%v", lines)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "过期 ✗") || !strings.Contains(joined, "2019-01-01") {
		t.Fatalf("缺少证书过期的文案：%v", lines)
	}
}

func TestK8sDeepWarnsButPassesWhenIngressPending(t *testing.T) {
	calls := []string{}
	services := `{"items":[{"metadata":{"name":"web"}}]}`
	endpoints := `{"items":[{"metadata":{"name":"web"},"subsets":[{"addresses":[{"ip":"10.0.0.1"}]}]}]}`
	ingress := `{"items":[{"metadata":{"name":"web-ing"},"spec":{"rules":[{"http":{"paths":[{"backend":{"service":{"name":"web"}}}]}}]}}]}`
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  services,
		"kubectl get endpoints": endpoints,
		"kubectl get ingress":   ingress,
	}, &calls)
	deps.DeepCluster = true
	ok, lines, _ := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if !ok {
		t.Fatalf("Ingress 还没分配地址只是「确认不了」，不该判失败：%v", lines)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "还没有分配外部地址") {
		t.Fatalf("缺少 Pending 提示：%v", lines)
	}
}

func TestK8sDeepStaysOffByDefault(t *testing.T) {
	calls := []string{}
	deps := fakeKubectl(map[string]string{"kubectl get pods": podsReadyJSON}, &calls)
	ok, _, _ := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if !ok {
		t.Fatalf("开关关着时应当维持老判据（只看 Pod）")
	}
	if len(calls) != 1 {
		t.Fatalf("开关关着时不该多跑 kubectl，实际 %d 次：%v", len(calls), calls)
	}
}

func TestProductionTurnsDeepClusterOn(t *testing.T) {
	deps := verify.System(verify.SystemOptions{GateEnv: func(string) string { return "" }})
	if !deps.DeepCluster {
		t.Fatal("生产装配必须打开 DeepCluster —— 否则深检是「写了没人走」")
	}
}

// expiredCert 造一张 2018 年签、2019 年到期的自签证书（判定与真实时钟无关）。
func expiredCert(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成私钥失败：%v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "example.com"},
		NotBefore:    time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("签发证书失败：%v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func base64PEM(pemText string) string {
	return base64.StdEncoding.EncodeToString([]byte(pemText))
}

const nodePortServicesJSON = `{"items":[{"metadata":{"name":"web"},"spec":{"type":"NodePort","ports":[{"port":80,"nodePort":30080}]}}]}`

func TestK8sDeepProbesTheNodePortItFinds(t *testing.T) {
	calls := []string{}
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  nodePortServicesJSON,
		"kubectl get endpoints": `{"items":[{"metadata":{"name":"web"},"subsets":[{"addresses":[{"ip":"10.0.0.1"}]}]}]}`,
		"kubectl get ingress":   `{"items":[]}`,
	}, &calls)
	deps.DeepCluster = true
	probed := 0
	deps.Connect = func(host string, port int, timeoutSeconds float64) error {
		probed++
		if host != "127.0.0.1" || port != 30080 {
			t.Fatalf("应当探 127.0.0.1:30080，实际 %s:%d", host, port)
		}
		return nil
	}
	ok, lines, err := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if err != nil {
		t.Fatalf("意外错误：%v", err)
	}
	if !ok {
		t.Fatalf("NodePort 连得上时不该判失败：%v", lines)
	}
	if probed != 1 {
		t.Fatalf("分配了 nodePort 就该真探一次，实际探了 %d 次", probed)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "NodePort 30080") || !strings.Contains(joined, "✓") {
		t.Fatalf("探通了要在结论里留一条正面证据：%v", lines)
	}
}

func TestK8sDeepDoesNotFailWhenTheNodePortIsUnreachable(t *testing.T) {
	calls := []string{}
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  nodePortServicesJSON,
		"kubectl get endpoints": `{"items":[{"metadata":{"name":"web"},"subsets":[{"addresses":[{"ip":"10.0.0.1"}]}]}]}`,
		"kubectl get ingress":   `{"items":[]}`,
	}, &calls)
	deps.DeepCluster = true
	deps.Connect = func(string, int, float64) error { return errors.New("connect: connection refused") }
	ok, lines, _ := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if !ok {
		t.Fatalf("探不通不是部署失败（集群可能在别的机器上 / 防火墙挡着）：%v", lines)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "不据此判失败") {
		t.Fatalf("探不通要留一条如实说明：%v", lines)
	}
	if strings.Contains(joined, "从本机连得上") {
		t.Fatalf("没探通却写了连得上：%v", lines)
	}
}

func TestK8sDeepSaysSoWhenThePortProbeIsNotWired(t *testing.T) {
	calls := []string{}
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  nodePortServicesJSON,
		"kubectl get endpoints": `{"items":[{"metadata":{"name":"web"},"subsets":[{"addresses":[{"ip":"10.0.0.1"}]}]}]}`,
		"kubectl get ingress":   `{"items":[]}`,
	}, &calls)
	deps.DeepCluster = true
	// Connect 留空：手拼 Deps 的常见形态，不许 panic，也不许把「没探」说成「连不上」。
	ok, lines, _ := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if !ok {
		t.Fatalf("探不了时判定必须保持原样：%v", lines)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "确认不了") {
		t.Fatalf("探不了要如实说确认不了：%v", lines)
	}
}

func TestK8sDeepSaysSoWhenTheNetworkGateIsClosed(t *testing.T) {
	calls := []string{}
	deps := fakeKubectl(map[string]string{
		"kubectl get pods":      podsReadyJSON,
		"kubectl get services":  nodePortServicesJSON,
		"kubectl get endpoints": `{"items":[{"metadata":{"name":"web"},"subsets":[{"addresses":[{"ip":"10.0.0.1"}]}]}]}`,
		"kubectl get ingress":   `{"items":[]}`,
	}, &calls)
	deps.DeepCluster = true
	deps.Connect = func(string, int, float64) error { return verify.ErrNetworkGateClosed }
	ok, lines, _ := verify.VerifyK8s(deps, deepTargets("web", "default"))
	if !ok {
		t.Fatalf("闸门关着 = 没探，不是没通：%v", lines)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "确认不了") || !strings.Contains(joined, verify.EnvAllowNetwork) {
		t.Fatalf("闸门关着时要如实说确认不了并点名环境变量：%v", lines)
	}
}
