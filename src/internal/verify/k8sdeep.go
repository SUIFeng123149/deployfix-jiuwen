package verify

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/pytext"
)

const EnvCABundle = "DEPLOYFIX_VERIFY_CA_BUNDLE"

// deepExposure 在 Pod 就绪之后补查「用户真的打得开吗」。返回 (ok, lines)。
func deepExposure(deps Deps, app, namespace string) (bool, []string) {
	lines := []string{}
	ok := true

	var services svcDoc
	if reason := kubectlList(deps, []string{"get", "services", "-n", namespace, "-o", "json"}, &services); reason != "" {
		return true, []string{"  深检跳过（Service）：" + reason}
	}
	names := map[string]bool{}
	for _, item := range services.Items {
		names[item.Metadata.Name] = true
	}

	for _, item := range services.Items {
		if !matchesWorkload(item.Metadata.Name, app) {
			continue
		}
		port := nodePortOf(item)
		if port == 0 {
			continue
		}
		status, detail := nodePortProbe(deps, port)
		switch status {
		case "ok":
			lines = append(lines, "  Service "+item.Metadata.Name+"：NodePort "+strconv.Itoa(port)+" 从本机连得上 ✓")
		case "unreachable":
			lines = append(lines, "  Service "+item.Metadata.Name+"：NodePort "+strconv.Itoa(port)+
				" 从本机连不上（"+detail+"）—— 集群可能不在这台机器上、或被防火墙挡着，不据此判失败")
		default:
			lines = append(lines, "  Service "+item.Metadata.Name+"：NodePort "+strconv.Itoa(port)+" 确认不了（"+detail+"）")
		}
	}

	var endpoints epDoc
	if reason := kubectlList(deps, []string{"get", "endpoints", "-n", namespace, "-o", "json"}, &endpoints); reason != "" {
		lines = append(lines, "  深检跳过（Endpoints）："+reason)
	} else {
		for _, item := range endpoints.Items {
			if !matchesWorkload(item.Metadata.Name, app) {
				continue
			}
			if !hasReadyAddress(item.Subsets) {
				lines = append(lines, "  Service "+item.Metadata.Name+
					"：没有就绪端点 ✗（Pod Ready 但 Service 没选到它 —— selector 多半对不上）")
				ok = false
			}
		}
	}

	var ingresses ingDoc
	if reason := kubectlList(deps, []string{"get", "ingress", "-n", namespace, "-o", "json"}, &ingresses); reason != "" {
		lines = append(lines, "  深检跳过（Ingress）："+reason)
		return ok, lines
	}
	for _, item := range ingresses.Items {
		backends := ingressBackends(item)
		if !anyMatches(backends, app) {
			continue
		}
		for _, backend := range backends {
			if !names[backend] {
				lines = append(lines, "  Ingress "+item.Metadata.Name+"：指向的 Service "+backend+" 不存在 ✗")
				ok = false
			}
		}
		if len(item.Status.LoadBalancer.Ingress) == 0 {
			lines = append(lines, "  Ingress "+item.Metadata.Name+
				"：还没有分配外部地址（Pending）—— 此刻外部访问打不开，但可能只是还没分配完，不据此判失败")
		}
		for _, tls := range item.Spec.TLS {
			if tls.SecretName == "" {
				continue
			}
			certOK, certLine := checkTLSSecret(deps, tls.SecretName, namespace, item.Metadata.Name)
			if certLine != "" {
				lines = append(lines, certLine)
			}
			if !certOK {
				ok = false
			}
		}
	}
	return ok, lines
}

func checkTLSSecret(deps Deps, secret, namespace, ingress string) (bool, string) {
	var doc secretDoc
	if reason := kubectlList(deps, []string{"get", "secret", secret, "-n", namespace, "-o", "json"}, &doc); reason != "" {
		return true, "  Ingress " + ingress + " 的证书（secret " + secret + "）：确认不了（" + reason + "）"
	}
	raw, known := doc.Data["tls.crt"]
	if !known || raw == "" {
		return true, "  Ingress " + ingress + " 的 secret " + secret + " 里没有 tls.crt —— 证书这块确认不了"
	}
	der, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return true, "  Ingress " + ingress + " 的证书解不开（base64）—— 确认不了"
	}
	certs, err := parsePEMChain(der)
	if err != nil || len(certs) == 0 {
		return true, "  Ingress " + ingress + " 的证书不是一个 PEM 块 —— 确认不了"
	}
	cert := certs[0]
	now := time.Now()
	if now.After(cert.NotAfter) {
		return false, "  Ingress " + ingress + " 的证书（" + cert.Subject.CommonName + "）已于 " +
			cert.NotAfter.Format("2006-01-02") + " 过期 ✗"
	}
	chainNote := chainVerdict(deps, certs)
	if remaining := cert.NotAfter.Sub(now); remaining < 7*24*time.Hour {
		line := fmt.Sprintf("  Ingress %s 的证书还有 %d 天到期 ⚠",
			ingress, int(remaining.Hours()/24))
		if chainNote != "" {
			line += "；" + chainNote
		}
		return true, line
	}
	if chainNote != "" {
		return true, "  Ingress " + ingress + " 的证书（" + cert.Subject.CommonName + "）：" + chainNote
	}
	return true, ""
}

func parsePEMChain(der []byte) ([]*x509.Certificate, error) {
	certs := []*x509.Certificate{}
	rest := der
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			if len(certs) == 0 {
				return nil, err
			}
			continue
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, x509.ErrUnsupportedAlgorithm
	}
	return certs, nil
}

func chainVerdict(deps Deps, chain []*x509.Certificate) string {
	roots, note := rootPoolOf(deps)
	if note != "" {
		return note
	}
	if note, done := walkChain(roots, chain); done {
		return note
	}
	// 显式走不到根：交给 x509.Verify（系统根池 + bundle；平台验证器在这一层生效）。
	intermediates := x509.NewCertPool()
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := chain[0].Verify(x509.VerifyOptions{
		Roots:         roots.pool,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err == nil {
		return ""
	} else {
		var unknown x509.UnknownAuthorityError
		if errors.As(err, &unknown) {
			return "证书链确认不了（链不全：从「" + certName(chain[0]) +
				"」往上一级找不到签发者，验不到根）"
		}
		return "证书链确认不了（链验不过：" + pytext.TruncateRunes(err.Error(), 100) + "）"
	}
}

// chainRoots 是"链校验能用的根"的两档：整池（给 `x509.Verify`）+ 枚举得出来的那几张（给显式走链）。
type chainRoots struct {
	pool     *x509.CertPool
	explicit []*x509.Certificate
}

func rootPoolOf(deps Deps) (chainRoots, string) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	out := chainRoots{pool: pool}
	if deps.Getenv == nil {
		return out, ""
	}
	bundlePath := strings.TrimSpace(deps.Getenv(EnvCABundle))
	if bundlePath == "" {
		return out, ""
	}
	data, err := os.ReadFile(bundlePath)
	if err != nil {
		return out, "证书链确认不了（" + EnvCABundle + " 指的 " + bundlePath +
			" 读不到：" + pytext.TruncateRunes(err.Error(), 80) + "）"
	}
	certs, err := parsePEMChain(data)
	if err != nil || len(certs) == 0 {
		return out, "证书链确认不了（" + EnvCABundle + " 指的 " + bundlePath +
			" 里没有可用的 PEM 证书）"
	}
	for _, cert := range certs {
		pool.AddCert(cert)
		out.explicit = append(out.explicit, cert)
	}
	return out, ""
}

func walkChain(roots chainRoots, chain []*x509.Certificate) (string, bool) {
	candidates := append(append([]*x509.Certificate{}, chain...), roots.explicit...)
	path := []*x509.Certificate{chain[0]}
	for step := 0; step <= len(candidates)+1; step++ {
		current := path[len(path)-1]
		if containsCert(roots.explicit, current) {
			return "", true // 落在 bundle 指定的根（或包内自带且被显式信任的根）上
		}
		parent := signerOf(current, candidates, path)
		if parent == nil {
			return "", false
		}
		path = append(path, parent)
	}
	return "证书链确认不了（证书包里像是有互签的环，数不清有几级）", true
}

// signerOf 在候选里找「签了 current 的那一张」；已经在链上用过的跳过（防互签成环）。
func signerOf(current *x509.Certificate, candidates []*x509.Certificate,
	path []*x509.Certificate) *x509.Certificate {
	for _, candidate := range candidates {
		if candidate == current || containsCert(path, candidate) {
			continue
		}
		if err := current.CheckSignatureFrom(candidate); err == nil {
			return candidate
		}
	}
	return nil
}

func containsCert(list []*x509.Certificate, target *x509.Certificate) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func certName(cert *x509.Certificate) string {
	if cert.Subject.CommonName != "" {
		return cert.Subject.CommonName
	}
	return cert.Subject.String()
}

// kubectlList 跑一条只读 kubectl 并把 JSON 解进 out；返回空串表示成功，否则是人话原因。
func kubectlList(deps Deps, args []string, out any) string {
	result, err := deps.Run(append([]string{"kubectl"}, args...), "", 30)
	if err != nil {
		if isGateClosed(err) {
			return "命令闸门关着"
		}
		return "kubectl 执行失败（超时/不可用）"
	}
	if result.Code != 0 {
		if anyContains(strings.ToLower(result.Stderr), KubectlConnectErrors) {
			return "集群不可达"
		}
		return "查询失败：" + pytext.TruncateRunes(result.Stderr, 120)
	}
	if err := json.Unmarshal([]byte(orEmpty(result.Stdout, "{}")), out); err != nil {
		return "输出不可解析"
	}
	return ""
}

func nodePortOf(item svcItem) int {
	for _, port := range item.Spec.Ports {
		if port.NodePort > 0 {
			return port.NodePort
		}
	}
	return 0
}

func nodePortProbe(deps Deps, port int) (string, string) {
	if deps.Connect == nil {
		return "unknown", "这层没接网络探测（Connect 是空的）"
	}
	reachable, err := PortReachable(deps, port, "127.0.0.1", 2.0)
	if err == nil && reachable {
		return "ok", ""
	}
	if err != nil {
		if isGateClosed(err) {
			return "unknown", "网络探测闸门关着（" + EnvAllowNetwork + "=1）"
		}
		return "unreachable", pytext.TruncateRunes(err.Error(), 80)
	}
	return "unreachable", "连接被拒绝"
}

func matchesWorkload(name, app string) bool {
	return name == app || strings.HasPrefix(name, app+"-")
}

func anyMatches(names []string, app string) bool {
	for _, name := range names {
		if matchesWorkload(name, app) {
			return true
		}
	}
	return false
}

func hasReadyAddress(subsets []epSubset) bool {
	for _, subset := range subsets {
		if len(subset.Addresses) > 0 {
			return true
		}
	}
	return false
}

func ingressBackends(item ingItem) []string {
	out := []string{}
	for _, rule := range item.Spec.Rules {
		for _, path := range rule.HTTP.Paths {
			if name := path.Backend.Service.Name; name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

type svcItem struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Type  string `json:"type"`
		Ports []struct {
			Port     int `json:"port"`
			NodePort int `json:"nodePort"`
		} `json:"ports"`
	} `json:"spec"`
}

type svcDoc struct {
	Items []svcItem `json:"items"`
}

type epSubset struct {
	Addresses []struct {
		IP string `json:"ip"`
	} `json:"addresses"`
}

type epDoc struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Subsets []epSubset `json:"subsets"`
	} `json:"items"`
}

type ingItem struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		TLS []struct {
			SecretName string `json:"secretName"`
		} `json:"tls"`
		Rules []struct {
			HTTP struct {
				Paths []struct {
					Backend struct {
						Service struct {
							Name string `json:"name"`
						} `json:"service"`
					} `json:"backend"`
				} `json:"paths"`
			} `json:"http"`
		} `json:"rules"`
	} `json:"spec"`
	Status struct {
		LoadBalancer struct {
			Ingress []struct {
				IP       string `json:"ip"`
				Hostname string `json:"hostname"`
			} `json:"ingress"`
		} `json:"loadBalancer"`
	} `json:"status"`
}

type ingDoc struct {
	Items []ingItem `json:"items"`
}

type secretDoc struct {
	Data map[string]string `json:"data"`
}
