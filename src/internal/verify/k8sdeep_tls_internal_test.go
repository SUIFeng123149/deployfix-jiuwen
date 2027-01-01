package verify

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// certSpec 描述一张要签的证书（只取判据用得到的几格）。
type certSpec struct {
	commonName string
	ca         bool
	notBefore  time.Time
	notAfter   time.Time
}

// makeCert 签一张证书；parent 为 nil 表示自签。
func makeCert(t *testing.T, spec certSpec, parent *x509.Certificate,
	parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成私钥失败：%v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: spec.commonName},
		NotBefore:             spec.notBefore,
		NotAfter:              spec.notAfter,
		BasicConstraintsValid: true,
		IsCA:                  spec.ca,
	}
	if spec.ca {
		template.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
	}
	signerCert, signerKey := template, key
	if parent != nil {
		signerCert, signerKey = parent, parentKey
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signerCert, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatalf("签发证书失败：%v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("解析刚签的证书失败：%v", err)
	}
	return cert, key, der
}

// pemOf 把 DER 包成 PEM。
func pemOf(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// validWindow 是"离过期还早"的时间窗（跟真实时钟无关：往前 1 天、往后 1 年）。
func validWindow() (time.Time, time.Time) {
	now := time.Now()
	return now.Add(-24 * time.Hour), now.Add(365 * 24 * time.Hour)
}

// fakeSecretDeps 造一个只回答 kubectl get secret 的 Deps（Ingress / Service / Endpoints 那几条
// 由 deepExposure 自己问，这里只关心证书那一段，所以直接喂空清单）。
func fakeSecretDeps(t *testing.T, tlsCRTPEM []byte, env map[string]string) Deps {
	t.Helper()
	secret := "{\"data\":{\"tls.crt\":\"" +
		base64.StdEncoding.EncodeToString(tlsCRTPEM) + "\"}}"
	return Deps{
		Which: func(name string) string { return "/usr/bin/" + name },
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			key := strings.Join(argv, " ")
			if strings.HasPrefix(key, "kubectl get secret") {
				return &RunResult{Code: 0, Stdout: secret}, nil
			}
			return &RunResult{Code: 0, Stdout: "{}"}, nil
		},
		Getenv: func(name string) string { return env[name] },
	}
}

func TestTLSChainSelfSignedRootInBundle(t *testing.T) {
	before, after := validWindow()
	root, rootKey, rootDER := makeCert(t, certSpec{"Miaoshou Test Root", true, before, after}, nil, nil)
	_, _, leafDER := makeCert(t, certSpec{"app.example.com", false, before, after}, root, rootKey)

	dir := t.TempDir()
	bundle := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(bundle, pemOf(rootDER), 0o644); err != nil {
		t.Fatalf("写 bundle 失败：%v", err)
	}
	// tls.crt 惯例：叶子 + 中间证书整条链都塞进去（这里没有中间证书，只有叶子）。
	deps := fakeSecretDeps(t, pemOf(leafDER), map[string]string{EnvCABundle: bundle})
	ok, line := checkTLSSecret(deps, "web-tls", "default", "web-ing")
	if !ok {
		t.Fatalf("链验得过时不许判失败：%q", line)
	}
	if line != "" {
		t.Fatalf("链验得过时不该多说话（与今天一样安静），实际：%q", line)
	}
	// 顺带钉住"根确实是自签根"这个前提（否则上面那条是空判据）。
	if err := root.CheckSignatureFrom(root); err != nil {
		t.Fatalf("测试前提不成立：根不是自签的：%v", err)
	}
}

func TestTLSChainDetectsBrokenChain(t *testing.T) {
	before, after := validWindow()
	otherRoot, otherKey, _ := makeCert(t, certSpec{"Another Root", true, before, after}, nil, nil)
	_, _, leafDER := makeCert(t, certSpec{"app.example.com", false, before, after}, otherRoot, otherKey)

	trustedRoot, _, trustedDER := makeCert(t, certSpec{"Trusted Root", true, before, after}, nil, nil)
	_ = trustedRoot
	dir := t.TempDir()
	bundle := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(bundle, pemOf(trustedDER), 0o644); err != nil {
		t.Fatalf("写 bundle 失败：%v", err)
	}
	deps := fakeSecretDeps(t, pemOf(leafDER), map[string]string{EnvCABundle: bundle})
	ok, line := checkTLSSecret(deps, "web-tls", "default", "web-ing")
	if !ok {
		t.Fatalf("断链只是「确认不了」，不许判失败（D74/D78/D81）：%q", line)
	}
	if !strings.Contains(line, "确认不了") {
		t.Fatalf("断链要如实说「确认不了」，实际：%q", line)
	}
	if !strings.Contains(line, "链不全") {
		t.Errorf("断链要说清是「链不全」（而不是含糊的失败）：%q", line)
	}
}

func TestTLSChainMissingBundleIsUnknown(t *testing.T) {
	before, after := validWindow()
	root, rootKey, _ := makeCert(t, certSpec{"Miaoshou Test Root", true, before, after}, nil, nil)
	_, _, leafDER := makeCert(t, certSpec{"app.example.com", false, before, after}, root, rootKey)

	deps := fakeSecretDeps(t, pemOf(leafDER),
		map[string]string{EnvCABundle: filepath.Join(t.TempDir(), "not-exist.pem")})
	ok, line := checkTLSSecret(deps, "web-tls", "default", "web-ing")
	if !ok {
		t.Fatalf("bundle 读不到是「我们没读到」，不是部署失败：%q", line)
	}
	if !strings.Contains(line, "确认不了") {
		t.Fatalf("bundle 读不到要说「确认不了」：%q", line)
	}
	if !strings.Contains(line, EnvCABundle) {
		t.Errorf("要说清是哪个环境变量指错了（用户才知道去改什么）：%q", line)
	}
	if strings.Contains(line, "链不全") || strings.Contains(line, "链验不过") {
		t.Errorf("不许把「bundle 没读到」说成「用户的链有问题」：%q", line)
	}
}

func TestTLSChainExpiredStillFails(t *testing.T) {
	oldBefore := time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC)
	oldAfter := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	root, rootKey, _ := makeCert(t, certSpec{"Miaoshou Test Root", true, oldBefore, oldAfter}, nil, nil)
	_, _, leafDER := makeCert(t, certSpec{"app.example.com", false, oldBefore, oldAfter}, root, rootKey)

	deps := fakeSecretDeps(t, pemOf(leafDER), nil)
	ok, line := checkTLSSecret(deps, "web-tls", "default", "web-ing")
	if ok {
		t.Fatalf("证书过期必须判失败（今天那条判据不动）：%q", line)
	}
	if !strings.Contains(line, "过期 ✗") {
		t.Errorf("过期要给「过期 ✗」这个形状：%q", line)
	}
}

func TestTLSChainParsesWholeBundle(t *testing.T) {
	before, after := validWindow()
	root, rootKey, rootDER := makeCert(t, certSpec{"Miaoshou Test Root", true, before, after}, nil, nil)
	inter, interKey, interDER := makeCert(t, certSpec{"Miaoshou Intermediate", true, before, after}, root, rootKey)
	_, _, leafDER := makeCert(t, certSpec{"app.example.com", false, before, after}, inter, interKey)

	bundlePEM := append(pemOf(interDER), pemOf(leafDER)...)
	certs, err := parsePEMChain(bundlePEM)
	if err != nil {
		t.Fatalf("解 PEM 链失败：%v", err)
	}
	if len(certs) != 2 {
		t.Fatalf("两块的证书包应当解出两张（叶子 + 中间），实际 %d 张", len(certs))
	}
	dir := t.TempDir()
	bundle := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(bundle, pemOf(rootDER), 0o644); err != nil {
		t.Fatalf("写 bundle 失败：%v", err)
	}
	deps := fakeSecretDeps(t, append(pemOf(leafDER), pemOf(interDER)...),
		map[string]string{EnvCABundle: bundle})
	ok, line := checkTLSSecret(deps, "web-tls", "default", "web-ing")
	if !ok {
		t.Fatalf("叶子 + 中间 + 根都在时不该判失败：%q", line)
	}
	if line != "" {
		t.Errorf("整条链验得过时不该多说话：%q", line)
	}
}

func TestTLSChainNoHostnameCheck(t *testing.T) {
	before, after := validWindow()
	root, rootKey, rootDER := makeCert(t, certSpec{"Miaoshou Test Root", true, before, after}, nil, nil)
	// 叶子的 CN 与 Ingress 规则里的 host 完全对不上（也没有任何 SAN）。
	_, _, leafDER := makeCert(t, certSpec{"totally-unrelated.example.org", false, before, after},
		root, rootKey)

	dir := t.TempDir()
	bundle := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(bundle, pemOf(rootDER), 0o644); err != nil {
		t.Fatalf("写 bundle 失败：%v", err)
	}
	deps := fakeSecretDeps(t, pemOf(leafDER), map[string]string{EnvCABundle: bundle})
	ok, line := checkTLSSecret(deps, "web-tls", "default", "web-ing")
	if !ok {
		t.Fatalf("主机名对不上不许判失败（卡里写死了不做主机名校验）：%q", line)
	}
	if line != "" {
		t.Errorf("主机名对不上不该被说成问题：%q", line)
	}
}

func TestTLSChainNoBundleFallsBackToSystemRoots(t *testing.T) {
	before, after := validWindow()
	root, rootKey, _ := makeCert(t, certSpec{"Miaoshou Test Root", true, before, after}, nil, nil)
	_, _, leafDER := makeCert(t, certSpec{"app.example.com", false, before, after}, root, rootKey)

	deps := fakeSecretDeps(t, pemOf(leafDER), nil)
	ok, line := checkTLSSecret(deps, "web-tls", "default", "web-ing")
	if !ok {
		t.Fatalf("自签链在系统根池里找不到只是「确认不了」，不许判失败：%q", line)
	}
	if !strings.Contains(line, "确认不了") {
		t.Fatalf("验不到根要如实说「确认不了」：%q", line)
	}
}
